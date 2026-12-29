package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReplicaCheckpointRespectsReaderAndDrainsAfterRelease(t *testing.T) {
	ctx := t.Context()
	s, err := OpenWriter(ctx, filepath.Join(t.TempDir(), "main.db"), strings.Repeat("a", 48), filepath.Join(t.TempDir(), "replica.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for query, want := range map[string]int{
		"PRAGMA main.synchronous":            2,
		"PRAGMA recovery.synchronous":        2,
		"PRAGMA main.journal_size_limit":     33554432,
		"PRAGMA recovery.journal_size_limit": 33554432,
		"PRAGMA temp_store":                  2,
	} {
		var got int
		if err := s.replica.writer.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s got %d, want %d: %v", query, got, want, err)
		}
	}
	var automatic int
	if err = s.replica.writer.QueryRowContext(ctx, "PRAGMA wal_autocheckpoint").Scan(&automatic); err != nil || automatic != 0 {
		t.Fatalf("writer auto-checkpoint=%d: %v", automatic, err)
	}
	if err = s.Heartbeat(ctx, "node-http", 1); err != nil {
		t.Fatal(err)
	}
	reader, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	var pending int
	if err = reader.QueryRowContext(ctx, "SELECT pending FROM sensors WHERE id='node-http'").Scan(&pending); err != nil || pending != 1 {
		t.Fatal(pending, err)
	}
	if err = s.Heartbeat(ctx, "node-http", 2); err != nil {
		t.Fatal(err)
	}
	await := func(predicate func(ReplicaCheckpoint) bool) {
		t.Helper()
		// Measure checkpoint progress after pairing and seeding. Replica
		// bootstrap can be slow under the race detector on a shared runner.
		deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			if latest := s.ReplicaCheckpoint(); predicate(latest) {
				return
			}
			select {
			case <-deadline.Done():
				t.Fatalf("unexpected checkpoint status: %+v", s.ReplicaCheckpoint())
			case <-ticker.C:
			}
		}
	}
	await(func(c ReplicaCheckpoint) bool { return c.PrimaryPending > 0 && c.ReplicaPending == 0 })
	if err = reader.QueryRowContext(ctx, "SELECT pending FROM sensors WHERE id='node-http'").Scan(&pending); err != nil || pending != 1 {
		t.Fatal(pending, err)
	}
	if err = reader.Commit(); err != nil {
		t.Fatal(err)
	}
	await(func(c ReplicaCheckpoint) bool {
		return c.PrimaryPending == 0 && c.ReplicaPending == 0 && c.PrimaryBackgroundRuns > 0 && c.ReplicaBackgroundRuns > 0
	})
}

func TestOnlySmallOutstandingTailCanTakeWriter(t *testing.T) {
	for _, tc := range []struct {
		busy, frames, pending int64
		catchUp               bool
	}{
		{0, checkpointCatchUpFrames - 1, 1, false},
		{0, checkpointCatchUpFrames, 0, false},
		{1, checkpointCatchUpFrames, 1, false},
		{0, checkpointCatchUpFrames, 1, true},
		{0, checkpointCatchUpFrames, checkpointTailFrames, true},
		{0, checkpointCatchUpFrames, checkpointTailFrames + 1, false},
	} {
		if shouldCatchUp(tc.busy, tc.frames, tc.pending) != tc.catchUp {
			t.Errorf("unexpected checkpoint decision for %+v", tc)
		}
	}
}

// Use 512-byte pages so a few MiB exercise the actual catch-up threshold.
// The reader pins a small tail after a large transaction, then releases it
// before we get the writer. The NOOP recheck must never backfill the WAL.
func TestCheckpointTailRechecksActualWAL(t *testing.T) {
	for _, grow := range []bool{true, false} {
		name := "stable"
		if grow {
			name = "outdated"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "volume.db")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			exec := func(query string) {
				t.Helper()
				if _, err := conn.ExecContext(ctx, query); err != nil {
					t.Fatal(err)
				}
			}
			exec(`PRAGMA page_size=512; PRAGMA journal_mode=WAL;
 PRAGMA synchronous=FULL; PRAGMA wal_autocheckpoint=0;
 CREATE TABLE rows_for_checkpoint(value BLOB);
 INSERT INTO rows_for_checkpoint VALUES(zeroblob(2097152))`)
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			c := &checkpointWorker{primary: newCheckpointVolume("main")}
			s := &Store{DB: db, replica: &replica{writer: conn, path: path, info: info, checkpoint: c}}
			reader, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Rollback()
			var rows int
			if err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM rows_for_checkpoint").Scan(&rows); err != nil || rows != 1 {
				t.Fatalf("open WAL snapshot: rows=%d err=%v", rows, err)
			}
			exec("INSERT INTO rows_for_checkpoint VALUES(zeroblob(5))")
			if !c.background(ctx, db, &c.primary) {
				t.Fatalf("expected a small pinned tail: %+v", s.ReplicaCheckpoint())
			}
			if err := reader.Rollback(); err != nil {
				t.Fatal(err)
			}
			if grow {
				exec("INSERT INTO rows_for_checkpoint VALUES(zeroblob(300000))")
			}
			// This test exercises real WAL I/O and revalidation, rather than
			// the production writer deadline measured in the timeout test.
			tailCtx, cancelTail := context.WithTimeout(ctx, 10*time.Second)
			s.checkpointTailWithinBudget(tailCtx, &c.primary)
			cancelTail()
			got := s.ReplicaCheckpoint()
			if got.Errors != 0 || got.PrimaryTailTimeouts != 0 || got.PrimaryBackgroundRuns != 1 || got.PrimaryBackgroundNanos == 0 {
				t.Fatalf("checkpoint counters: %+v", got)
			}
			if !grow {
				if got.PrimaryTailSkipped != 0 || got.PrimaryTailRuns != 1 || got.PrimaryTailNanos == 0 || got.PrimaryPending != 0 {
					t.Fatalf("stable tail did not drain under writer: %+v", got)
				}
				return
			}
			if got.PrimaryTailSkipped != 1 || got.PrimaryTailRuns != 0 || got.PrimaryTailNanos != 0 || got.PrimaryPending <= checkpointTailFrames {
				t.Fatalf("stale tail was backfilled under writer: %+v", got)
			}
			backgroundCtx, cancelBackground := context.WithTimeout(ctx, 10*time.Second)
			if c.background(backgroundCtx, db, &c.primary) {
				cancelBackground()
				t.Fatal("deferred background work still required a writer tail")
			}
			cancelBackground()
			if got = s.ReplicaCheckpoint(); got.PrimaryPending != 0 || got.PrimaryBackgroundRuns != 2 || got.PrimaryBackgroundTimeouts != 0 || got.PrimaryTailRuns != 0 {
				t.Fatalf("deferred work did not drain in background: %+v", got)
			}
		})
	}
}

type checkpointQuery func(context.Context, string) *sql.Row

func (f checkpointQuery) QueryRowContext(ctx context.Context, query string, _ ...any) *sql.Row {
	return f(ctx, query)
}

func TestCheckpointRefreshesSnapshotAndBoundsRetry(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		name     string
		pending  []int
		wantTail bool
	}{
		{"drained", []int{0}, false},
		{"concurrent commit", []int{1}, true},
		{"catch up off writer", []int{513, 5}, true},
		{"writer still ahead", []int{513, 513}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &checkpointWorker{}
			calls := 0
			query := checkpointQuery(func(ctx context.Context, query string) *sql.Row {
				want := "PRAGMA main.wal_checkpoint(PASSIVE)"
				pending := 0
				if calls%2 == 1 {
					want = "PRAGMA main.wal_checkpoint(NOOP)"
					pending = tc.pending[calls/2]
				}
				if query != want {
					t.Fatalf("query %d = %q, want %q", calls, query, want)
				}
				calls++
				return db.QueryRowContext(ctx, "SELECT 0, 4096+?, 4096", pending)
			})
			tail := c.background(t.Context(), query, &c.replica)
			if tail != tc.wantTail || calls != 2*len(tc.pending) || c.replica.backgroundRuns.Load() != uint64(len(tc.pending)) {
				t.Fatalf("tail=%t calls=%d runs=%d", tail, calls, c.replica.backgroundRuns.Load())
			}
		})
	}
}

func TestCheckpointTimeoutsAreIndependentAndCancellationIsQuiet(t *testing.T) {
	s, err := OpenWriter(t.Context(), filepath.Join(t.TempDir(), "main.db"), strings.Repeat("b", 48), filepath.Join(t.TempDir(), "replica.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := s.replica.checkpoint
	c.stop()
	before := s.ReplicaCheckpoint()
	wait := checkpointQuery(func(ctx context.Context, _ string) *sql.Row {
		<-ctx.Done()
		return s.DB.QueryRowContext(ctx, "SELECT 0, 0, 0")
	})
	s.checkpointVolume(t.Context(), wait, &c.primary)
	quick := checkpointQuery(func(ctx context.Context, _ string) *sql.Row {
		if deadline, ok := ctx.Deadline(); !ok || ctx.Err() != nil || time.Until(deadline) <= 0 {
			t.Fatal("second volume inherited an expired budget")
		}
		return s.DB.QueryRowContext(ctx, "SELECT 0, 10, 10")
	})
	s.checkpointVolume(t.Context(), quick, &c.replica)
	s.writeMu.Lock()
	s.checkpointTail(t.Context(), &c.primary)
	s.writeMu.Unlock()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	s.checkpointVolume(canceled, wait, &c.replica)
	s.checkpointTail(canceled, &c.replica)
	got := s.ReplicaCheckpoint()
	if got.PrimaryBackgroundTimeouts != before.PrimaryBackgroundTimeouts+1 || got.PrimaryBackgroundRuns != before.PrimaryBackgroundRuns+1 ||
		got.ReplicaBackgroundTimeouts != before.ReplicaBackgroundTimeouts || got.ReplicaBackgroundRuns != before.ReplicaBackgroundRuns+1 ||
		got.ReplicaLog != 10 || got.Errors != before.Errors || got.PrimaryTailTimeouts != before.PrimaryTailTimeouts+1 ||
		got.PrimaryTailRuns != before.PrimaryTailRuns || got.ReplicaTailTimeouts != before.ReplicaTailTimeouts {
		t.Fatalf("unexpected counters after timeout and cancellation: %+v", got)
	}
}

func TestCheckpointStopCancelsQueuedHandoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := &checkpointWorker{cancel: cancel, done: make(chan struct{})}
	var mu sync.Mutex
	mu.Lock()
	go func() {
		defer close(c.done)
		if c.lockWriter(ctx, &mu) {
			mu.Unlock()
			t.Error("canceled handoff took the writer")
		}
	}()
	limit := time.NewTimer(5 * time.Second)
	defer limit.Stop()
	for !c.waiting.Load() {
		select {
		case <-limit.C:
			mu.Unlock()
			t.Fatal("handoff was never queued")
		case <-time.After(time.Millisecond):
		}
	}
	if c.lockWriter(ctx, &mu) {
		t.Fatal("queued a second handoff")
	}
	go c.stop()
	select {
	case <-c.done:
		mu.Unlock()
	case <-limit.C:
		mu.Unlock()
		t.Fatal("stop waited for active writer")
	}
	for c.waiting.Load() {
		select {
		case <-limit.C:
			t.Fatal("canceled handoff did not exit")
		case <-time.After(time.Millisecond):
		}
	}
	if !mu.TryLock() {
		t.Fatal("canceled handoff left writer locked")
	}
	mu.Unlock()
}
