package regional

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

// Re-enter only through this test executable. Each child opens its own
// connection pool, owns a lease, and terminates without a deferred cleanup.
func workerProcess(t *testing.T, mode string) {
	if mode != "before" && mode != "after" {
		t.Fatal("unexpected worker mode")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	backend := Backend(os.Getenv("SAHARA_LAB_WORKER_BACKEND"))
	var db *sql.DB
	if backend == SQLite {
		path := os.Getenv("SAHARA_LAB_WORKER_SQLITE")
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		var err error
		db, err = sql.Open("sqlite", sqliteURL(path))
		if err != nil {
			t.Fatal(err)
		}
	} else if backend == Postgres {
		db = postgresDB(t)
	} else {
		t.Fatal("invalid worker backend")
	}
	l, err := Open(ctx, db, backend)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := syntheticCommit()
	lease := acquireEventually(t, ctx, l, s, os.Getenv("SAHARA_LAB_WORKER_ID"), 1200*time.Millisecond)
	if lease.Position != 0 {
		t.Fatal("uncommitted receipt persisted")
	}
	if mode == "before" {
		tx, err := l.begin(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if err = l.apply(ctx, tx, lease, 1); err != nil {
			t.Fatal(err)
		}
		os.Exit(41)
	}
	if err = l.Apply(ctx, lease, 1); err != nil {
		t.Fatal(err)
	}
	os.Exit(42)
}

func acquireEventually(t *testing.T, ctx context.Context, l *Ledger, s enterprise.EventScope, id string, ttl time.Duration) Lease {
	t.Helper()
	for {
		lease, err := l.Acquire(ctx, s, id, ttl)
		if err == nil {
			return lease
		}
		if !errors.Is(err, ErrFenced) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func verifyCrashRecovery(t *testing.T, ctx context.Context, l *Ledger, s enterprise.EventScope, ref Summary) {
	t.Helper()
	var path string
	if l.backend == SQLite {
		var n int
		var dbName string
		if err := l.db.QueryRowContext(ctx, "PRAGMA database_list").Scan(&n, &dbName, &path); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var prior Lease
	for i, mode := range []string{"before", "after"} {
		id := uuid.NewString()
		child := exec.CommandContext(ctx, exe, "-test.run=^TestRegionalContract$", "-test.timeout=20s")
		child.Env = append(os.Environ(), "SAHARA_LAB_WORKER_MODE="+mode, "SAHARA_LAB_WORKER_ID="+id, "SAHARA_LAB_WORKER_SQLITE="+path, "SAHARA_LAB_WORKER_BACKEND="+string(l.backend))
		data, err := child.CombinedOutput()
		var stopped *exec.ExitError
		if !errors.As(err, &stopped) || stopped.ExitCode() != 41+i {
			t.Fatalf("child %s: %v %s", mode, err, data)
		}
		report, err := l.Check(ctx, s)
		if err != nil || report.Head != ref.Head || report.Pending != ref.Pending-int64(i) {
			t.Fatal("recovery", report, err)
		}
		t.Logf("worker %s commit exited %d, pending=%d", mode, stopped.ExitCode(), report.Pending)
		prior = Lease{Scope: s, Worker: id, Epoch: int64(i + 1)}
	}
	next := acquireEventually(t, ctx, l, s, uuid.NewString(), time.Minute)
	if next.Epoch != 3 || next.Position != 1 {
		t.Fatal("wrong checkpoint", next)
	}
	if _, err = l.Acquire(ctx, s, uuid.NewString(), time.Minute); !errors.Is(err, ErrFenced) {
		t.Fatal("second owner", err)
	}
	if err = l.Apply(ctx, prior, 2); !errors.Is(err, ErrFenced) {
		t.Fatal("prior writer", err)
	}
	if err = l.Apply(ctx, next, 3); !errors.Is(err, ErrFenced) {
		t.Fatal("skipped position", err)
	}
	// Even if the same worker receives the same item twice, it advances once.
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- l.Apply(ctx, next, 2) }()
	}
	a, b := <-done, <-done
	if (a == nil) == (b == nil) || !(errors.Is(a, ErrFenced) || errors.Is(b, ErrFenced)) {
		t.Fatal("duplication", a, b)
	}
	if err = l.Apply(ctx, next, 3); err != nil {
		t.Fatal(err)
	}
	got, err := l.Check(ctx, s)
	if err != nil || got.Pending != 0 || got.Head != ref.Head {
		t.Fatal("unreconciled", got, err)
	}
	t.Log("verified three receipts, old worker fenced at epoch " + strconv.FormatInt(next.Epoch, 10))
}
