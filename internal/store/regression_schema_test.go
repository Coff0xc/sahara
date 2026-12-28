package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegressionLedgerRecovery(t *testing.T) {
	ctx := t.Context()
	key := strings.Repeat("t", 48)
	primary := filepath.Join(t.TempDir(), "control.db")
	secondary := filepath.Join(t.TempDir(), "replica.db")
	restored := filepath.Join(t.TempDir(), "restored.db")
	s, err := Open(ctx, primary, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = CheckControlUpgradeLayout(ctx, s.DB, 23); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	start := func() *Store {
		s, err := OpenWriter(ctx, primary, key, secondary)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s = start()
	results := make(chan error, 8)
	for range cap(results) {
		go func() { results <- s.EnsureRegressions(ctx) }()
	}
	for range cap(results) {
		if err = <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO investigation_cases VALUES('case','anchor','session',1,100);
         INSERT INTO defense_regressions VALUES('id','case',1,'created')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = start()
	if err = s.EnsureRegressions(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE defense_regressions SET revision=2, record='reviewed' WHERE id='id'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	copyDB, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	if err = CheckControlUpgradeLayout(ctx, copyDB.DB, 23); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = copyDB.DB.QueryRow("SELECT COUNT(*) FROM defense_regressions WHERE case_id='case' AND revision=2 AND record='reviewed'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err = copyDB.DB.QueryRow("SELECT COUNT(*) FROM audit WHERE action='regression_ledger_enabled'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if ok, err := copyDB.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err = copyDB.DB.Exec("DROP INDEX defense_regressions_case"); err != nil {
		t.Fatal(err)
	}
	if err = CheckControlUpgradeLayout(ctx, copyDB.DB, 23); err == nil {
		t.Fatal("accepted incomplete ledger layout")
	}
}
