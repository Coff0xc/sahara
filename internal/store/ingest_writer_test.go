package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
			}
			if callbacks.Load() != 0 {
				t.Fatal("callback before writer")
			}
			s.writeMu.Unlock()
			held = false
			for i, c := range results {
				select {
				case err := <-c:
					switch {
					case i == 0 && tc.cancelFirst:
						if !errors.Is(err, context.Canceled) {
							t.Fatal(i, err)
						}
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
			groups := uint64((tc.count + maxIngestBatch - 1) / maxIngestBatch)
			if after.Batches-before.Batches != groups || after.Items-before.Items != uint64(tc.count) || after.Commits-before.Commits != groups || after.MaxGroup != uint64(min(tc.count, maxIngestBatch)) {
				t.Fatal("wrong durable group count", before, after)
			}
			t.Logf("requests=%d groups=%d durable_effects=%d", tc.count, groups, n)
		})
	}
}
