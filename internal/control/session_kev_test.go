package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
)

func TestSessionKEVReferences(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	if refs := sessionKEVReferences(ctx, tx, "one"); refs == nil || len(refs) != 0 {
		t.Fatal("optional log missing")
	}
	exec("CREATE TABLE review_runs(session TEXT,event TEXT,record BLOB)")
	exec("CREATE TABLE events(id TEXT PRIMARY KEY,session_id TEXT)")
	exec("INSERT INTO events VALUES('trigger','one'),('kept','one'),('foreign','two')")
	add := func(session, event, recordedSession string, matches ...llm.DisclosureMatch) {
		t.Helper()
		run := reviewRun{Event: event, Result: reviewResult{Session: recordedSession}}
		run.Result.Matches = matches
		run.Result.Reason = "CVE-2025-99999993"
		raw, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO review_runs VALUES(?,?,?)", session, event, raw)
	}
	good := llm.DisclosureMatch{Event: "kept", Advisory: "CVE-2025-99999991"}
	other := llm.DisclosureMatch{Event: "foreign", Advisory: "CVE-2025-99999992"}
	add("one", "trigger", "one", good, good, other, llm.DisclosureMatch{Event: "deleted", Advisory: "CVE-2025-99999994"})
	add("two", "foreign", "two", other)
	add("one", "foreign", "one", llm.DisclosureMatch{Event: "kept", Advisory: "CVE-2025-99999995"})
	add("one", "trigger", "two", llm.DisclosureMatch{Event: "kept", Advisory: "CVE-2025-99999996"})

	admin := withOperator(ctx, operator.Session{Account: operator.Account{Role: operator.Administrator}})
	for _, allowed := range []context.Context{ctx, admin} {
		if refs := sessionKEVReferences(allowed, tx, "one"); !slices.Equal(refs, []string{good.Advisory}) {
			t.Fatalf("reference crossed session or retention boundary: %v", refs)
		}
	}
	for _, denied := range []context.Context{
		withOperator(ctx, operator.Session{Account: operator.Account{Role: operator.Analyst}}),
		withOperator(ctx, operator.Session{Account: operator.Account{Role: operator.Evidence}}),
		context.WithValue(admin, policyContextKey{}, policyContext{}),
	} {
		if sessionKEVReferences(denied, tx, "one") != nil {
			t.Fatal("disclosed restricted automation data")
		}
	}
	exec("DELETE FROM events WHERE id='kept'")
	if refs := sessionKEVReferences(ctx, tx, "one"); refs == nil || len(refs) != 0 {
		t.Fatal("stale reference survived removal")
	}
	exec("INSERT INTO review_runs VALUES('one','trigger','{')")
	if sessionKEVReferences(ctx, tx, "one") != nil {
		t.Fatal("damaged review looked like a successful lookup")
	}
}
