package backup

import (
	"database/sql"
	"strings"
	"testing"
)

func TestRollbackRefusesUnrepresentableHistory(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(stmt string) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("ATTACH DATABASE ':memory:' AS latest; CREATE TABLE main.requests(id); CREATE TABLE latest.requests(id); CREATE TABLE latest.workflow_revision(id); INSERT INTO latest.workflow_revision VALUES (1)")
	for _, table := range []string{"workflow_handoff_revocations", "investigation_cases", "investigation_case_reviews", "investigation_case_advisories", "investigation_case_advisory_events", "investigation_case_advisory_reviews", "investigation_case_advisory_evidence", "defense_regressions"} {
		exec("CREATE TABLE latest." + table + "(id)")
		if err := checkRollbackTables(ctx, tx); err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO latest." + table + " VALUES(1)")
		if err := checkRollbackTables(ctx, tx); err == nil || !strings.Contains(err.Error(), table) {
			t.Fatalf("missing guard for %s: %v", table, err)
		}
		exec("DELETE FROM latest." + table)
	}
	exec("CREATE TABLE latest.unreviewed(id)")
	if err := checkRollbackTables(ctx, tx); err == nil {
		t.Fatal("unknown empty table accepted")
	}
}
