package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Hold the control writer to ensure the next requests arrive after a leader
// was elected, but before any of its observation callbacks can start.
func TestIngestAccumulatesBehindWriter(t *testing.T) {
	for _, tc := range []struct {
		name        string
		count       int
		cancelFirst bool
	}{
		{"capacity", maxIngestBatch, false},
		{"two_commits", maxIngestBatch + 3, false},
		{"cancelled_leader", 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := seedCredentials(t)
			ctx := t.Context()
			if _, err := s.DB.ExecContext(ctx, "CREATE TABLE lab_group(id INTEGER PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			before := s.WriteWait()
			s.writeMu.Lock()
			held := true
			defer func() {
				if held {
					s.writeMu.Unlock()
				}
			}()
			leader, cancel := context.WithCancel(ctx)
			defer cancel()
			results := make([]chan error, tc.count)
			var callbacks atomic.Int32
			for i := range tc.count {
				one := ctx
				if i == 0 {
					one = leader
				}
				results[i] = make(chan error, 1)
				go func() {
					results[i] <- s.Ingest(one, func(tx *sql.Tx) error {
						callbacks.Add(1)
						_, err := tx.ExecContext(one, "INSERT INTO lab_group VALUES(?)", i)
						if err == nil && i == 2 {
							return fmt.Errorf("isolated rejection %d", i)
						}
						return err
					})
				}()
				deadline := time.Now().Add(3 * time.Second)
				for {
					s.ingest.mu.Lock()
					size := len(s.ingest.pending)
					s.ingest.mu.Unlock()
					if size == i+1 {
						break
					}
					if time.Now().After(deadline) {
						s.writeMu.Unlock()
						held = false
						for _, c := range results[:i+1] {
							<-c
						}
						t.Fatal("leader removed requests before reaching the writer", i, size)
					}
					time.Sleep(time.Millisecond)
				}
			}
			if tc.cancelFirst {
				cancel()
				select {
				case err := <-results[0]:
					if !errors.Is(err, context.Canceled) || s.WriteWait().IngestPending != uint64(tc.count-1) {
						t.Fatal("canceled leader did not leave before dispatch", err, s.WriteWait())
					}
				case <-time.After(3 * time.Second):
					t.Fatal("undispatched leader retained its place")
				}
			}
			if callbacks.Load() != 0 {
				t.Fatal("callback before writer")
			}
			s.writeMu.Unlock()
			held = false
			for i, c := range results {
				if i == 0 && tc.cancelFirst {
					continue
				}
				select {
				case err := <-c:
					switch {
					case i == 2:
						if err == nil || err.Error() != "isolated rejection 2" {
							t.Fatal(i, err)
						}
					default:
						if err != nil {
							t.Fatal(i, err)
						}
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("waiting on %d", i)
				}
			}
			expected := tc.count - 1
			if tc.cancelFirst {
				expected--
			}
			var n int
			if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM lab_group").Scan(&n); err != nil || n != expected || int(callbacks.Load()) != expected+1 {
				t.Fatal("side effects", n, callbacks.Load(), err)
			}
			after := s.WriteWait()
			dispatched := tc.count
			if tc.cancelFirst {
				dispatched--
				if after.CanceledQueued-before.CanceledQueued != 1 {
					t.Fatal("canceled leader not counted", before, after)
				}
			}
			groups := uint64((dispatched + maxIngestBatch - 1) / maxIngestBatch)
			if after.Batches-before.Batches != groups || after.Items-before.Items != uint64(dispatched) || after.Commits-before.Commits != groups || after.MaxGroup != uint64(min(dispatched, maxIngestBatch)) {
				t.Fatal("wrong durable group count", before, after)
			}
			t.Logf("requests=%d groups=%d durable_effects=%d", tc.count, groups, n)
		})
	}
}

func TestIngestCancelledQueuedFollowerLeavesBeforeWriter(t *testing.T) {
	s := seedCredentials(t)
	before := s.WriteWait()
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]chan error, 3)
	received := make([]bool, len(results))
	calls := make(chan int, len(results))
	s.writeMu.Lock()
	held := true
	defer func() {
		if held {
			s.writeMu.Unlock()
		}
		// Keep the store alive until every started caller has returned.
		for i, result := range results {
			if result != nil && !received[i] {
				select {
				case <-result:
				case <-time.After(10 * time.Second):
					t.Errorf("request %d did not finish", i)
				}
			}
		}
	}()
	for i := range results {
		requestCtx := ctx
		if i == 1 {
			requestCtx = cancelled
		}
		result := make(chan error, 1)
		results[i] = result
		go func() {
			result <- s.Ingest(requestCtx, func(*sql.Tx) error {
				calls <- i
				return nil
			})
		}()
		deadline := time.Now().Add(3 * time.Second)
		for {
			s.ingest.mu.Lock()
			queued := len(s.ingest.pending)
			s.ingest.mu.Unlock()
			if queued == i+1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("request %d did not enqueue", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	cancel()
	select {
	case err := <-results[1]:
		received[1] = true
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled follower: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled follower waited for the locked writer")
	}
	s.ingest.mu.Lock()
	queued := len(s.ingest.pending)
	s.ingest.mu.Unlock()
	if queued != 2 || len(calls) != 0 {
		t.Fatalf("pending requests=%d callbacks=%d", queued, len(calls))
	}
	s.writeMu.Unlock()
	held = false
	for _, i := range []int{0, 2} {
		select {
		case err := <-results[i]:
			received[i] = true
			if err != nil {
				t.Fatalf("request %d: %v", i, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("waiting on %d", i)
		}
	}
	if len(calls) != 2 || <-calls != 0 || <-calls != 2 {
		t.Fatal("callbacks out of order or cancelled follower executed")
	}
	after := s.WriteWait()
	if after.CanceledQueued-before.CanceledQueued != 1 || after.Items-before.Items != 2 {
		t.Fatalf("wrong cancellation and dispatch counters: before=%+v after=%+v", before, after)
	}
}

func TestIngestQueueBackpressureAndRecovery(t *testing.T) {
	for _, paired := range []bool{false, true} {
		name := "standalone"
		if paired {
			name = "paired"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			primary := filepath.Join(t.TempDir(), "control.db")
			replica := ""
			if paired {
				replica = filepath.Join(t.TempDir(), "replica.db")
			}
			s, err := OpenWriter(ctx, primary, strings.Repeat("r", 48), replica)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			before := s.WriteWait()
			results := make([]chan error, 0, maxIngestPending+2)
			taken := make(map[chan error]bool)
			var callbacks atomic.Int32
			enteredBatch, releaseBatch := make(chan struct{}), make(chan struct{})
			batchHeld := true
			s.writeMu.Lock()
			held := true
			defer func() {
				if batchHeld {
					close(releaseBatch)
				}
				if held {
					s.writeMu.Unlock()
				}
				for _, result := range results {
					if !taken[result] {
						select {
						case <-result:
						case <-time.After(15 * time.Second):
							t.Error("caller did not finish")
						}
					}
				}
			}()
			start := func(reqCtx context.Context, id int) chan error {
				result := make(chan error, 1)
				results = append(results, result)
				go func() {
					result <- s.Ingest(reqCtx, func(tx *sql.Tx) error {
						if id == 0 {
							close(enteredBatch)
							<-releaseBatch
						}
						callbacks.Add(1)
						_, err := tx.ExecContext(reqCtx, "INSERT INTO sensors VALUES(?,0,0)", fmt.Sprintf("bound-%d", id))
						return err
					})
				}()
				return result
			}
			await := func(result chan error, want error) {
				t.Helper()
				select {
				case err := <-result:
					taken[result] = true
					if !errors.Is(err, want) {
						t.Fatalf("got %v want %v", err, want)
					}
				case <-time.After(15 * time.Second):
					t.Fatalf("caller did not return %v", want)
				}
			}
			waitPending := func(want uint64) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for s.WriteWait().IngestPending != want {
					if time.Now().After(deadline) {
						t.Fatalf("queue did not reach depth %d: %+v", want, s.WriteWait())
					}
					time.Sleep(time.Millisecond)
				}
			}
			start(ctx, 0)
			waitPending(1) // ensure the cancellable next request is a follower
			canceled, cancel := context.WithCancel(ctx)
			defer cancel()
			follower := start(canceled, 1)
			for i := 2; i < maxIngestPending; i++ {
				start(ctx, i)
			}
			waitPending(maxIngestPending)
			full := s.WriteWait()
			if full.IngestPendingLimit != maxIngestPending || full.IngestInFlight != 0 || full.IngestOldestWaitNanos == 0 || full.Starts != before.Starts {
				t.Fatalf("wrong saturated queue readings: %+v", full)
			}
			// A refused request never enters a batch or acquires the writer.
			await(start(ctx, maxIngestPending), ErrIngestQueueFull)
			if callbacks.Load() != 0 || s.WriteWait().IngestPending != maxIngestPending {
				t.Fatal("overflow changed the queue or executed a callback")
			}
			cancel()
			if !paired {
				await(follower, context.Canceled)
				waitPending(maxIngestPending - 1)
				start(ctx, maxIngestPending) // same refused request fits freed slot
				waitPending(maxIngestPending)
			} else {
				select {
				case <-follower:
					taken[follower] = true
					t.Fatal("paired request was released before durability outcome")
				case <-time.After(20 * time.Millisecond):
				}
				if s.WriteWait().IngestPending != maxIngestPending {
					t.Fatal("paired cancellation freed a durable queue place")
				}
			}
			s.writeMu.Unlock()
			held = false
			select {
			case <-enteredBatch:
			case <-time.After(5 * time.Second):
				t.Fatal("first batch was not dispatched")
			}
			dispatched := s.WriteWait()
			if dispatched.IngestPending != maxIngestPending-maxIngestBatch || dispatched.IngestInFlight != maxIngestBatch {
				t.Fatalf("wrong pending and in-flight accounting: %+v", dispatched)
			}
			close(releaseBatch)
			batchHeld = false
			for _, result := range results {
				if !taken[result] {
					var want error
					if result == follower {
						want = context.Canceled
					}
					await(result, want)
				}
			}
			if paired {
				await(start(ctx, maxIngestPending), nil)
			}
			var durable int
			if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM sensors WHERE id LIKE 'bound-%'").Scan(&durable); err != nil || durable != maxIngestPending || callbacks.Load() != maxIngestPending {
				t.Fatalf("wrong durable effects: rows=%d callbacks=%d err=%v", durable, callbacks.Load(), err)
			}
			after := s.WriteWait()
			if after.IngestPending != 0 || after.IngestInFlight != 0 || after.IngestOldestWaitNanos != 0 || after.IngestQueueRefusals-before.IngestQueueRefusals != 1 {
				t.Fatalf("wrong queue recovery: %+v", after)
			}
			if paired && after.CanceledQueued != before.CanceledQueued || !paired && after.CanceledQueued-before.CanceledQueued != 1 {
				t.Fatalf("wrong cancellation semantics: %+v", after)
			}
		})
	}
}
