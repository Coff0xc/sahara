package store

import (
	"database/sql"
	"encoding/binary"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIngressBatchReplicaRestoreAndRetention(t *testing.T) {
	ctx := t.Context()
	key := strings.Repeat("s", 48)
	primary := filepath.Join(t.TempDir(), "primary", "control.db")
	secondary := filepath.Join(t.TempDir(), "replica.db")
	restored := filepath.Join(t.TempDir(), "restored.db")
	s, err := OpenWriter(ctx, primary, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UnixNano()
	write := func(at int64) error {
		payload := binary.LittleEndian.AppendUint64(nil, uint64(at))
		return s.AppendIngress(ctx, at, at+1, append(payload, 3), 7)
	}
	if err = write(now - int64(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 24)
	for i := range cap(results) {
		go func() { results <- write(now + int64(i)) }()
	}
	for range cap(results) {
		if err = <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = CheckControlUpgradeLayout(ctx, db.DB, 23); err != nil {
		t.Fatal(err)
	}
	seen := 0
	err = db.VisitIngress(ctx, 0, now+24, func(start, end int64, data []byte) error {
		if start != now+int64(seen) || end != start+1 || int64(binary.LittleEndian.Uint64(data)) != start || data[8] != 3 {
			t.Fatalf("bad row %d..%d", start, end)
		}
		seen++
		return nil
	})
	if err != nil || seen != 24 {
		t.Fatal(seen, err)
	}
	if valid, err := db.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal(valid, err)
	}
	if _, err = db.DB.Exec("DROP INDEX ingress_batches_until"); err != nil {
		t.Fatal(err)
	}
	if err = CheckControlUpgradeLayout(ctx, db.DB, 23); err == nil {
		t.Fatal("accepted incomplete layout")
	}
}

// A pre-extension schema 23 database may already hold an optional regression
// ledger. A telemetry read must leave the old table inventory untouched.
func TestIngressExisting23PreservesRegressionAndAudit(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state", "control.db")
	key := strings.Repeat("o", 48)
	reopen := func() *Store {
		db, err := Open(ctx, path, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := reopen()
	if err := db.EnsureRegressions(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO investigation_cases VALUES('case','anchor','session',1,100);
    INSERT INTO defense_regressions VALUES('original','case',7,'signed-history')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var oldHash string
	if err := db.DB.QueryRow("SELECT hash FROM audit WHERE action='regression_ledger_enabled'").Scan(&oldHash); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = reopen()
	if err := db.VisitIngress(ctx, 0, 100, func(int64, int64, []byte) error { t.Fatal("invented coverage"); return nil }); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.DB.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='ingress_batches'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := db.AppendIngress(ctx, 1, 3, append(binary.LittleEndian.AppendUint64(nil, 2), 3), 7); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = reopen()
	if err := CheckControlUpgradeLayout(ctx, db.DB, 23); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.QueryRow(`SELECT count(*) FROM defense_regressions WHERE id='original' AND revision=7 AND record='signed-history'
 AND EXISTS(SELECT 1 FROM audit WHERE hash=?) AND EXISTS(SELECT 1 FROM ingress_batches)`, oldHash).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if valid, err := db.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal(valid, err)
	}
}
