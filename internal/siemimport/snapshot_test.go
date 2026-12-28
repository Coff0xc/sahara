package siemimport

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestVerifySnapshotChecksLedgerAndUnrelatedTables(t *testing.T) {
	now := time.Now().UTC()
	dir := filepath.Join(t.TempDir(), "ledger")
	batch := Batch{Version: Version, Source: "a1000000-0000-4000-8000-000000000001", Authorization: "a1000000-0000-4000-8000-000000000002",
		First: 1, Through: 1, Events: []Event{{ID: "a1000000-0000-4000-8000-000000000003", Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"}}}
	raw, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Import(t.Context(), dir, batch.Source, batch.Authorization, bytes.NewReader(raw), now); err != nil {
		t.Fatal(err)
	}
	db, err := open(t.Context(), dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := VerifySnapshot(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE unrelated(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if VerifySnapshot(t.Context(), db) == nil {
		t.Fatal("unrelated table accepted")
	}
	if _, err := db.Exec("DROP TABLE unrelated"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE records SET outcome='denied'"); err != nil {
		t.Fatal(err)
	}
	if VerifySnapshot(t.Context(), db) == nil {
		t.Fatal("changed observation accepted")
	}
}
