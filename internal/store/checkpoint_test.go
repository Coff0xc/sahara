package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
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
	await(func(c ReplicaCheckpoint) bool { return c.PrimaryPending == 0 && c.ReplicaPending == 0 })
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
