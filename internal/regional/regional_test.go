package regional

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

func syntheticCommit() (enterprise.EventScope, Commit) {
	b := enterprise.Binding{Tenant: "synthetic", Region: "apac", Site: "site-a", Residency: "local"}
	s := enterprise.EventScope{Binding: b, Lineage: "recovery-a"}
	dir := enterprise.Directory{Binding: b, Revision: 1, Nodes: []enterprise.DirectoryNode{{
		Assignment: enterprise.Assignment{Node: "node-01", Generation: 2, Zone: "dmz"},
	}}}
	id := uuid.MustParse("50000000-0000-4000-8000-000000000001")
	e := enterprise.EventInput{Version: 2, Origin: "exercise", Observed: time.Unix(101, 1).UTC(), Received: time.Unix(102, 2).UTC(), Clock: "unknown", Result: "success",
		Observation: model.Observation{EventID: id, SensorID: "node-01-http", Transport: "http", Method: "GET", Target: "status",
			SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Evidence: "synthetic-sealed-only"}}
	a := enterprise.EventAuthority{Node: "node-01", Generation: 2, Directory: dir, Origin: e.Origin}
	return s, Commit{Input: e, Authority: a, Reply: model.Reply{SessionID: "50000000-0000-4000-8000-000000000002", Status: 200, Body: "synthetic", Source: "rules", MediaType: "text/plain"},
		Case: &CaseRevision{ID: "50000000-0000-4000-8000-000000000003", Revision: 1, State: "open"}}
}

func sqliteURL(path string) string {
	return path + "?_pragma=busy_timeout(15000)&_pragma=foreign_keys(1)"
}

func sqliteDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteURL(filepath.Join(t.TempDir(), "shadow.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// This intentionally does not accept a general-purpose DSN. The private test
// launcher starts a fresh cluster and destroys it after the contract runs.
func postgresDB(t *testing.T) *sql.DB {
	t.Helper()
	p := os.Getenv("SAHARA_TEST_PG_PORT")
	pass := os.Getenv("SAHARA_TEST_PG_PASSWORD")
	if p == "" && pass == "" {
		t.Skip("use scripts/test_regional_postgres.py --bin <isolated PostgreSQL bin>")
	}
	port, err := strconv.ParseUint(p, 10, 16)
	if err != nil || port < 1024 || len(pass) < 20 {
		t.Fatal("invalid local test configuration")
	}
	cfg, err := pgx.ParseConfig(fmt.Sprintf("host=127.0.0.1 port=%d user=sahara_lab dbname=postgres sslmode=disable connect_timeout=5", port))
	if err != nil {
		t.Fatal("invalid test driver configuration")
	}
	cfg.Password = pass
	cfg.Fallbacks = nil
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	return db
}

func TestRegionalContract(t *testing.T) {
	if mode := os.Getenv("SAHARA_LAB_WORKER_MODE"); mode != "" {
		workerProcess(t, mode)
		return
	}
	var reference Summary
	t.Run("SQLite", func(t *testing.T) { reference = exercise(t, sqliteDB(t), SQLite) })
	t.Run("PostgreSQL", func(t *testing.T) {
		got := exercise(t, postgresDB(t), Postgres)
		if reference.Head != "" && got != reference {
			t.Fatalf("shadow state differs: %+v vs %+v", got, reference)
		}
	})
}

func exercise(t *testing.T, db *sql.DB, backend Backend) Summary {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	db.SetMaxOpenConns(24)
	l, err := Open(ctx, db, backend)
	if err != nil {
		t.Fatal(err)
	}
	s, in := syntheticCommit()
	if got, err := l.Check(ctx, s); err != nil || got != (Summary{}) {
		t.Fatal("empty", got, err)
	}
	for _, field := range []string{"status", "source", "media", "length"} {
		bad := in
		switch field {
		case "status":
			bad.Reply.Status = 199
		case "source":
			bad.Reply.Source = "test"
		case "media":
			bad.Reply.MediaType = "unknown"
		case "length":
			bad.Reply.Body = strings.Repeat("a", 8193)
		}
		if _, err := l.Accept(ctx, s, bad); !errors.Is(err, enterprise.ErrEvent) {
			t.Fatal("accepted invalid reply", field, err)
		}
	}
	var applied atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	begin := time.Now()
	for range 24 {
		wg.Go(func() {
			<-start
			result, err := l.Accept(ctx, s, in)
			if err != nil || result.Reply != in.Reply || result.Sequence != 1 {
				t.Errorf("duplicate: %v %d", err, result.Sequence)
				return
			}
			if !result.Replayed {
				applied.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if applied.Load() != 1 {
		t.Fatalf("effects=%d", applied.Load())
	}
	t.Logf("24 submissions, committed once in %s", time.Since(begin))
	// Open a second handle to the very same durable state, with a new receipt
	// time and an alternative reply. First delivery wins.
	l, err = Open(ctx, db, backend)
	if err != nil {
		t.Fatal(err)
	}
	retry := in
	retry.Input.Received = retry.Input.Received.Add(time.Hour)
	retry.Reply.Body = "discarded"
	got, err := l.Accept(ctx, s, retry)
	if err != nil || !got.Replayed || got.Reply != in.Reply || !got.Event.Received.Equal(in.Input.Received) {
		t.Fatal("replay", err)
	}
	bad := in
	bad.Input.Observation.Method = "HEAD"
	if _, err = l.Accept(ctx, s, bad); !errors.Is(err, ErrConflict) {
		t.Fatal("conflict", err)
	}
	wrong := s
	wrong.Region = "europe"
	wrongIn := in
	wrongIn.Authority.Directory.Binding = wrong.Binding
	if _, err = l.Accept(ctx, wrong, wrongIn); !errors.Is(err, enterprise.ErrScope) {
		t.Fatal("binding", err)
	}
	other := s
	other.Site = "site-b"
	otherIn := in
	otherIn.Authority.Directory.Binding = other.Binding
	if r, err := l.Accept(ctx, other, otherIn); err != nil || r.Replayed {
		t.Fatal("alias", err)
	}
	next := in
	next.Input.Observation.EventID[15] = 4
	if _, err = l.Accept(ctx, s, next); !errors.Is(err, ErrConflict) {
		t.Fatal("stale case", err)
	}
	mismatch := next
	mismatch.Case = nil
	mismatch.Input.Observation.SessionKey = strings.Repeat("e", 64)
	if _, err = l.Accept(ctx, s, mismatch); !errors.Is(err, ErrConflict) {
		t.Fatal("same ID, different session", err)
	}
	mismatch.Input.Observation.SessionKey = in.Input.Observation.SessionKey
	mismatch.Reply.SessionID = uuid.NewString()
	if _, err = l.Accept(ctx, s, mismatch); !errors.Is(err, ErrConflict) {
		t.Fatal("same session, different ID", err)
	}
	before, err := l.Check(ctx, s)
	if err != nil || before.Events != 1 || before.Sessions != 1 || before.CaseRevisions != 1 || before.Pending != 1 {
		t.Fatal("stale case rollback", before, err)
	}
	next.Case = &CaseRevision{ID: in.Case.ID, Revision: 2, State: "revoked"}
	if _, err = l.Accept(ctx, s, next); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "ALTER TABLE regional_outbox RENAME TO unavailable_outbox"); err != nil {
		t.Fatal(err)
	}
	fail := next
	fail.Input.Observation.EventID[15] = 5
	fail.Case = nil
	if _, err = l.Accept(ctx, s, fail); err == nil {
		t.Fatal("injected failure committed")
	}
	if _, err = db.ExecContext(ctx, "ALTER TABLE unavailable_outbox RENAME TO regional_outbox"); err != nil {
		t.Fatal(err)
	}
	after, err := l.Check(ctx, s)
	if err != nil || after.Events != 2 || after.Pending != 2 || after.Sessions != 1 || after.CaseRevisions != 2 || after.Head == before.Head {
		t.Fatal("outbox rollback", after, err)
	}
	if r, err := l.Accept(ctx, s, fail); err != nil || r.Replayed || r.Sequence != 3 {
		t.Fatal("retry", err)
	}
	end, err := l.Check(ctx, s)
	if err != nil || end.Events != 3 || end.Pending != 3 || end.Head == "" {
		t.Fatal(end, err)
	}
	if x, err := l.Check(ctx, other); err != nil || x.Events != 1 || x.Head == before.Head {
		t.Fatal("isolation", x, err)
	}
	verifyCrashRecovery(t, ctx, l, s, end)
	// A token that has expired without a successor must also be fenced.
	expired, err := l.Acquire(ctx, other, uuid.NewString(), 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(160 * time.Millisecond)
	if err = l.Apply(ctx, expired, 1); !errors.Is(err, ErrFenced) {
		t.Fatal("expired writer", err)
	}
	if x, err := l.Check(ctx, other); err != nil || x.Pending != 1 {
		t.Fatal("expired receipt", x, err)
	}

	if _, err = db.ExecContext(ctx, "UPDATE regional_events SET reply=REPLACE(reply,'synthetic','modified') WHERE seq=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Check(ctx, s); !errors.Is(err, ErrIntegrity) {
		t.Fatal("damaged reply", err)
	}
	if _, err := l.Accept(ctx, s, next); !errors.Is(err, ErrIntegrity) {
		t.Fatal("replayed damaged reply", err)
	}
	if _, err = db.ExecContext(ctx, "ALTER TABLE regional_events ADD COLUMN unexpected TEXT"); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(ctx, db, backend); !errors.Is(err, ErrLayout) {
		t.Fatal("accepted changed layout", err)
	}
	t.Logf("verified before damage: %+v", end)
	return end
}

func TestRegionalRejectUnrelated(t *testing.T) {
	ctx := t.Context()
	db := sqliteDB(t)
	if _, err := db.ExecContext(ctx, "CREATE TABLE unrelated(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, db, SQLite); !errors.Is(err, ErrLayout) {
		t.Fatal(err)
	}
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table'").Scan(&tables); err != nil || tables != 1 {
		t.Fatal(tables, err)
	}
}
