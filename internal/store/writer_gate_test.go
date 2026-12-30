package store

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Neither a control-plane write nor an observation elected but not dispatched
// may retain its request when its caller cancels behind an unrelated write.
func TestStandaloneQueuedWriterReturnsOnCancel(t *testing.T) {
	for _, ingest := range []bool{false, true} {
		name := "control"
		if ingest {
			name = "ingest-leader"
		}
		t.Run(name, func(t *testing.T) {
			s := seedCredentials(t)
			entered, release := make(chan struct{}), make(chan struct{})
			owner := make(chan error, 1)
			done := make(chan error, 1)
			returned := false
			go func() {
				owner <- s.Write(t.Context(), func(*sql.Tx) error {
					close(entered)
					<-release
					return nil
				})
			}()
			<-entered
			defer func() {
				close(release)
				if err := <-owner; err != nil {
					t.Error(err)
				}
				if !returned {
					<-done
				}
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan struct{})
			var called atomic.Bool
			go func() {
				fn := s.Write
				if ingest {
					fn = s.Ingest
				}
				close(started)
				done <- fn(ctx, func(*sql.Tx) error {
					called.Store(true)
					return nil
				})
			}()
			<-started
			deadline := time.Now().Add(3 * time.Second)
			for s.WriteWait().WritePending != 1 {
				if time.Now().After(deadline) {
					t.Fatal("write was never queued")
				}
				time.Sleep(time.Millisecond)
			}
			cancel()
			select {
			case err := <-done:
				returned = true
				if !errors.Is(err, context.Canceled) || called.Load() {
					t.Fatal(err, called.Load())
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("canceled request retained until the unrelated writer completed")
			}
			if s.WriteWait().IngestPending != 0 {
				t.Fatal("canceled request retained its pending place")
			}
		})
	}
}

func TestWriterGateFIFOAcrossControlAndIngest(t *testing.T) {
	s := seedCredentials(t)
	if _, err := s.DB.Exec("CREATE TABLE gate_order(seq INTEGER PRIMARY KEY, label TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	before := s.WriteWait()
	entered, release := make(chan struct{}), make(chan struct{})
	var callers sync.WaitGroup
	owner := make(chan error, 1)
	callers.Go(func() {
		owner <- s.Write(ctx, func(*sql.Tx) error {
			close(entered)
			<-release
			return nil
		})
	})
	<-entered
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	defer func() { unlock(); callers.Wait() }()
	start := func(c context.Context, ingest bool, label string) <-chan error {
		done := make(chan error, 1)
		callers.Go(func() {
			fn := s.Write
			if ingest {
				fn = s.Ingest
			}
			done <- fn(c, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(c, "INSERT INTO gate_order(label) VALUES(?)", label)
				return err
			})
		})
		return done
	}
	wait := func(pending, ordinary, ingest uint64) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			q := s.WriteWait()
			if q.WritePending == pending && q.WriteOrdinaryPending == ordinary && q.IngestPending == ingest {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("queue failed to attain depth (%d,%d,%d): %+v", pending, ordinary, ingest, q)
			}
			time.Sleep(time.Millisecond)
		}
	}
	first := start(ctx, false, "first")
	wait(1, 1, 0)
	invalidCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	invalid := start(invalidCtx, false, "canceled")
	wait(2, 2, 0)
	leader := start(ctx, true, "leader")
	wait(3, 2, 1)
	follower := start(ctx, true, "follower")
	wait(3, 2, 2)
	last := start(ctx, false, "last")
	wait(4, 3, 2)
	cancel()
	select {
	case err := <-invalid:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation waited for the holder")
	}
	wait(3, 2, 2)
	unlock()
	for _, done := range []<-chan error{owner, first, leader, follower, last} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("writer handoff did not complete")
		}
	}
	var order string
	if err := s.DB.QueryRow("SELECT group_concat(label,' ') FROM (SELECT label FROM gate_order ORDER BY seq)").Scan(&order); err != nil || order != "first leader follower last" {
		t.Fatalf("unexpected actual transaction order %q: %v", order, err)
	}
	after := s.WriteWait()
	if after.WritePending != 0 || after.IngestPending != 0 || after.WriteOldestWaitNanos != 0 || after.WriteCanceledBeforeAcquire-before.WriteCanceledBeforeAcquire != 1 || after.Items-before.Items != 2 || after.Batches-before.Batches != 1 {
		t.Fatalf("inconsistent counters before=%+v after=%+v", before, after)
	}
}

func TestWriterGateCancellationRacingHandoff(t *testing.T) {
	var g writerGate
	for range 128 {
		g.Lock()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			err := g.lock(ctx, true)
			if err == nil {
				g.Unlock()
			}
			done <- err
		}()
		deadline := time.Now().Add(3 * time.Second)
		for {
			pending, _, _ := g.pending()
			if pending == 1 {
				break
			}
			if time.Now().After(deadline) {
				cancel()
				g.Unlock()
				t.Fatal("handoff waiter did not queue")
			}
			time.Sleep(time.Millisecond)
		}
		canceled := make(chan struct{})
		go func() { cancel(); close(canceled) }()
		g.Unlock()
		<-canceled
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if pending, ordinary, _ := g.pending(); pending != 0 || ordinary != 0 || !g.TryLock() {
			t.Fatal("racing handoff retained a queue entry or writer ownership")
		}
		g.Unlock()
	}
}
