package enterprise

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func requireFairMode(t *testing.T, q *FairQueue, expected string) {
	t.Helper()
	var mode string
	var sync int
	if err := q.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != expected {
		t.Fatal("journal", mode, err)
	}
	if err := q.db.QueryRow("PRAGMA synchronous").Scan(&sync); err != nil || sync != 2 {
		t.Fatal("durability", sync, err)
	}
}

func TestFairNewQueueWALAndExistingRollbackJournal(t *testing.T) {
	f := newFair(t, ReviewLimits{48, 48, 1000, 200}, 8, 6, 1200, 1)
	requireFairMode(t, f.FairQueue, "wal")
	ctx := t.Context()
	second, err := OpenFairQueue(ctx, f.dir, f.w.Scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	requireFairMode(t, second, "wal")
	// Pin a reader snapshot while accepting an event and advancing all rules.
	conn, err := second.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		t.Fatal(err)
	}
	var before int
	if err = conn.QueryRowContext(ctx, "SELECT count(*) FROM fair_events").Scan(&before); err != nil || before != 1 {
		t.Fatal(err, before)
	}
	if err = f.Ingest(ctx, f.w, f.samples[1:2], f.now); err != nil {
		t.Fatal(err)
	}
	if err = conn.QueryRowContext(ctx, "SELECT count(*) FROM fair_events").Scan(&before); err != nil || before != 1 {
		t.Fatal("unstable read", err, before)
	}
	if _, err = conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err = second.Close(); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	requireFairMode(t, f.FairQueue, "wal")
	if err = f.Ingest(ctx, f.w, f.samples[:2], f.now); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.report(t).Rules {
		if r.Input != 2 || r.Waiting != 2 {
			t.Fatal("replay", r)
		}
	}
	// Simulate a pre-upgrade queue. Reopening it or attempting to initialize
	// the same file again must not convert its journal or replace its data.
	var old string
	if err = f.db.QueryRow("PRAGMA journal_mode=DELETE").Scan(&old); err != nil || old != "delete" {
		t.Fatal(err, old)
	}
	if _, err = OpenFairQueue(ctx, f.dir, f.w.Scope, &f.limits); !errors.Is(err, ErrFairness) {
		t.Fatal("reinitialized", err)
	}
	f.reopen(t)
	requireFairMode(t, f.FairQueue, "delete")
	if len(f.report(t).Rules) != 8 {
		t.Fatal("old queue lost rules")
	}
}

func TestFairDurableAdmissionSamples(t *testing.T) {
	for _, mode := range []string{"delete", "wal", "wal", "delete"} {
		t.Run(mode, func(t *testing.T) {
			f := newFair(t, ReviewLimits{48, 48, 1000, 200}, 8, 6, 1200, 0)
			if mode == "delete" {
				if _, err := f.db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
					t.Fatal(err)
				}
			}
			requireFairMode(t, f.FairQueue, mode)
			events, err := classifyReview(f.w, f.samples[:128], f.now)
			if err != nil || len(events) != 128 {
				t.Fatal("fixtures", err)
			}
			samples := make([]int64, 0, len(events))
			for i := range events {
				started := time.Now()
				if err = f.enqueue(t.Context(), events[i:i+1]); err != nil {
					t.Fatal(err)
				}
				samples = append(samples, time.Since(started).Microseconds())
			}
			t.Logf("mode=%s full_sync=true admission_us=%v", mode, samples)
			slices.Sort(samples)
			t.Logf("mode=%s samples=128 p95_us=%d max_us=%d", mode, samples[121], samples[127])
			f.reopen(t)
			for _, r := range f.report(t).Rules {
				if r.Input != 128 || r.Waiting != 128 {
					t.Fatal("missing", r)
				}
			}
		})
	}
}

func TestFairWALContentionAndCancellation(t *testing.T) {
	f := newFair(t, ReviewLimits{48, 48, 1000, 200}, 8, 6, 1200, 1)
	ctx := t.Context()
	if _, err := f.db.ExecContext(ctx, "PRAGMA journal_mode=DELETE"); err != nil {
		t.Fatal(err)
	}
	requireFairMode(t, f.FairQueue, "delete")
	reader, err := OpenFairQueue(ctx, f.dir, f.w.Scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	// Force immediate SQLITE_BUSY on the mode transition. A second opener
	// may already hold an IMMEDIATE transaction when initialization resumes.
	if _, err = f.db.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	lock, err := reader.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	short, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()
	if err = activateFairWAL(short, f.db); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("busy did not wait for cancellation", err)
	}
	requireFairMode(t, f.FairQueue, "delete")
	released := make(chan error, 1)
	timer := time.AfterFunc(75*time.Millisecond, func() { released <- lock.Rollback() })
	defer timer.Stop()
	if err = activateFairWAL(ctx, f.db); err != nil {
		t.Fatal("reader released but initialization failed", err)
	}
	if err = <-released; err != nil {
		t.Fatal(err)
	}
	requireFairMode(t, f.FairQueue, "wal")
	if result := f.report(t); result.Events != 1 || len(result.Rules) != 8 {
		t.Fatal("initialization replayed or lost data", result)
	}
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err = activateFairWAL(ctx, reader.db); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("non-busy errors must be returned", err)
	}
}
