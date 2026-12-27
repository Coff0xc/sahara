package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/testutil"
)

func TestProtectedWriterAndDivergence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "control.db")
	replicaPath := filepath.Join(t.TempDir(), "protected #1.db")
	key := strings.Repeat("s", 48)
	stale, err := Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	open := func() *Store {
		db, err := OpenWriter(ctx, path, key, replicaPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open()
	if err = stale.Heartbeat(ctx, "proxy", 1); err == nil {
		t.Fatal("unprotected writer entered paired control")
	}
	if err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO sensors VALUES('single',0,2)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.DB.QueryRow("SELECT count(*) FROM sensors WHERE id='single'").Scan(&n); err != nil || n != 1 {
		t.Fatal("single mutation lost", err)
	}
	if err = db.Heartbeat(ctx, "proxy", 2); err != nil {
		t.Fatal(err)
	}
	if err = db.Heartbeat(ctx, "proxy", 3); err != nil {
		t.Fatal(err)
	}
	if err = db.Write(ctx, func(tx *sql.Tx) error { return db.Audit(ctx, tx, "paired", nil) }); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if other, err := OpenWriter(ctx, path, key, ""); err == nil {
		other.Close()
		t.Fatal("downgraded to unprotected writer")
	}
	if other, err := OpenWriter(ctx, path, key, filepath.Join(t.TempDir(), "absent")); err == nil {
		other.Close()
		t.Fatal("replaced a missing paired volume")
	}
	db = open()
	if err = db.Heartbeat(ctx, "proxy", 4); err != nil {
		t.Fatal(err)
	}
	if _, err = db.replica.writer.ExecContext(ctx, "UPDATE recovery.manifest SET commit_id='diverged'"); err != nil {
		t.Fatal(err)
	}
	if err = db.Heartbeat(ctx, "proxy", 5); !errors.Is(err, ErrReplica) {
		t.Fatal("divergence was acknowledged", err)
	}
	var pending int
	if err = db.DB.QueryRow("SELECT pending FROM sensors WHERE id='proxy'").Scan(&pending); err != nil || pending != 4 {
		t.Fatal("failed write committed", pending, err)
	}
	db.Close()
	if other, err := OpenWriter(ctx, path, key, replicaPath); err == nil {
		other.Close()
		t.Fatal("reused diverged replica")
	}
	if err = MaterializeReplica(ctx, replicaPath, filepath.Join(t.TempDir(), "d.db"), key); err == nil {
		t.Fatal("restored tampered head")
	}
}

func TestReplicaRebuildPreservesBindingsCountersAndCursor(t *testing.T) {
	ctx := context.Background()
	seeded := seedCredentials(t)
	key := string(seeded.AuditKey)
	ref := strings.Repeat("a", 32)
	id := appendUse(t, seeded, "edge-01", "edge-01-http", "http", ref, "cred", "place", 1)
	if err := seeded.Close(); err != nil {
		t.Fatal(err)
	}
	secondary := filepath.Join(t.TempDir(), "replica.db")
	db, err := OpenWriter(ctx, seeded.Path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	second := appendUse(t, db, "edge-02", "edge-02-http", "http", ref, "cred", "place", 2)
	err = db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM events WHERE id=?", second); err != nil {
			return err
		}
		return db.Audit(ctx, tx, "removal", map[string]any{"count": 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.EnqueueNotification(ctx, "evt", "alert.raised", map[string]any{"fixture": "safe"}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenWriter(ctx, seeded.Path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	if err = reopened.Close(); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "restore.db")
	if err = MaterializeReplica(ctx, secondary, filepath.Join(t.TempDir(), "wrong.db"), "not-the-key"); err == nil {
		t.Fatal("wrong-key restoration")
	}
	if err = MaterializeReplica(ctx, secondary, dest, key); err != nil {
		t.Fatal(err)
	}
	if err = MaterializeReplica(ctx, secondary, dest, key); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote destination")
	}
	restored, err := Open(ctx, dest, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if valid, err := restored.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal("lost audit", err)
	}
	chain, err := restored.TraceByEvent(ctx, id)
	if err != nil || len(chain.Events) != 1 || chain.Warning != "retention_gap" {
		t.Fatal(chain, err)
	}
	var highWater, total, notifications int
	err = restored.DB.QueryRow(`SELECT seq,(SELECT total FROM center_counts WHERE kind='total' AND name='events'),
 (SELECT count(*) FROM notification_events) FROM sqlite_sequence WHERE name='siem_offsets'`).Scan(&highWater, &total, &notifications)
	if err != nil || highWater != 2 || total != 1 || notifications != 1 {
		t.Fatal(highWater, total, notifications, err)
	}
}

func TestConcurrentCommitSavepointsAndReplicaFailure(t *testing.T) {
	for _, breakReplica := range []bool{false, true} {
		t.Run(map[bool]string{false: "isolated", true: "lost-replica"}[breakReplica], func(t *testing.T) {
			ctx := context.Background()
			file := filepath.Join(t.TempDir(), "control.db")
			second := filepath.Join(t.TempDir(), "replica.db")
			db, err := OpenWriter(ctx, file, strings.Repeat("r", 48), second)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			started, unblock := make(chan struct{}), make(chan struct{})
			result := make(chan error, 1)
			go func() { result <- db.Ingest(ctx, func(tx *sql.Tx) error { close(started); <-unblock; return nil }) }()
			<-started
			invalid := errors.New("bad request")
			canceled, cancel := context.WithCancel(ctx)
			defer cancel()
			outcomes := make([]chan error, 4)
			starts := db.WriteWait().Starts
			for i := range outcomes {
				outcomes[i] = make(chan error, 1)
				reqCtx := ctx
				if i == 2 {
					reqCtx = canceled
				}
				go func() {
					outcomes[i] <- db.Ingest(reqCtx, func(tx *sql.Tx) error {
						if _, err := tx.Exec("INSERT INTO sensors VALUES(?,0,0)", string(rune('a'+i))); err != nil {
							return err
						}
						if i == 1 {
							return invalid
						}
						if i == 3 && breakReplica {
							_, err := testutil.InterruptReplica(second)
							return err
						}
						return nil
					})
				}()
				deadline := time.Now().Add(3 * time.Second)
				for {
					db.ingest.mu.Lock()
					queued := len(db.ingest.pending)
					db.ingest.mu.Unlock()
					if queued == i+1 {
						break
					}
					if time.Now().After(deadline) {
						close(unblock)
						t.Fatal("failed to enqueue")
					}
					time.Sleep(time.Millisecond)
				}
			}
			cancel()
			close(unblock)
			if err = <-result; err != nil {
				t.Fatal(err)
			}
			want := []error{nil, invalid, context.Canceled, nil}
			for i, ch := range outcomes {
				expected := want[i]
				if breakReplica {
					expected = ErrReplica
				}
				if err = <-ch; !errors.Is(err, expected) {
					t.Fatalf("request %d error %v want %v", i, err, expected)
				}
			}
			if db.WriteWait().Starts-starts != 1 {
				t.Fatal("queued requests not grouped")
			}
			var ids string
			if err = db.DB.QueryRow("SELECT COALESCE(group_concat(id,''),'') FROM (SELECT id FROM sensors ORDER BY id)").Scan(&ids); err != nil {
				t.Fatal(err)
			}
			if breakReplica && (ids != "" || db.ReplicaReady()) || !breakReplica && ids != "ad" {
				t.Fatalf("incorrect group commit %q", ids)
			}
		})
	}
}

func TestReplicaSurvivesProcessExit(t *testing.T) {
	const child = "SAHARA_TEST_REPLICA_CHILD"
	const key = "synthetic-recovery-key-for-crash-fixture"
	ctx := context.Background()
	if dir := os.Getenv(child); dir != "" {
		db, err := OpenWriter(ctx, filepath.Join(dir, "primary", "db"), key, filepath.Join(dir, "secondary.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Heartbeat(ctx, "edge-http", 71); err != nil {
			t.Fatal(err)
		}
		// No Close, WAL checkpoint or deferred cleanup.
		os.Exit(23)
	}
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReplicaSurvivesProcessExit$")
	cmd.Env = append(os.Environ(), child+"="+dir)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("helper: %v %s", err, output)
	}
	if err = os.RemoveAll(filepath.Join(dir, "primary")); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "rebuilt.db")
	if err = MaterializeReplica(ctx, filepath.Join(dir, "secondary.db"), dest, key); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, dest, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var pending int
	if err = restored.DB.QueryRow("SELECT pending FROM sensors WHERE id='edge-http'").Scan(&pending); err != nil || pending != 71 {
		t.Fatal("last acknowledged state missing", pending, err)
	}
}
