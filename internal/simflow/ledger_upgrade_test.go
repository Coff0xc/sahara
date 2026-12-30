package simflow

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestLedgerIndependentDocuments(t *testing.T) {
	path := ledgerPath(t)
	a, b := testLedger(t, path, ledgerRealm), testLedger(t, path, ledgerRealm)
	testIndependentDocuments(t, a, b, createWorkspace(t, a))
}

func TestLedgerSQLiteUpgrade(t *testing.T) {
	path := ledgerPath(t)
	old := testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, old)
	cmd := bizsim.Command{Resource: "factory-production-output", Action: "create", Quantity: 3, RequestID: "old-batch"}
	r, err := old.ApplyBusinessChecked(code, bizsim.Scene{}, cmd, nil)
	if err != nil || r.Status != 200 {
		t.Fatal("failed to seed legacy batch")
	}
	// Reproduce the original v1 inline-only storage, not a v3 head
	// pointing to a journal table the legacy server never had.
	s, _, err := old.load(code)
	if err != nil {
		t.Fatal(err)
	}
	data, err := encodeLedger(s)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if _, err := old.db.Exec("UPDATE workspaces SET snapshot=?,checksum=?", data, sum[:]); err != nil {
		t.Fatal(err)
	}
	var version, expires int64
	if err := old.db.QueryRow("SELECT version,expires FROM workspaces").Scan(&version, &expires); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"DROP TABLE business_confirmations_v1", "DROP TABLE business_journal_v1", "ALTER TABLE workspaces RENAME TO tmp_v2", ledgerSchemaV1,
		"INSERT INTO workspaces SELECT * FROM tmp_v2", "DROP TABLE tmp_v2", "PRAGMA user_version=1"} {
		if _, err := old.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	l := testLedger(t, path, ledgerRealm)
	var same bool
	if err := l.db.QueryRow("SELECT version=? AND expires=? FROM workspaces", version, expires).Scan(&same); err != nil || !same {
		t.Fatal("migration altered lifetime or revision")
	}
	if h := l.Health(); h.Backend != "sqlite" || h.State != "ready" || h.TTLHours != 24 {
		t.Fatalf("health: %+v", h)
	}
	testLargeJournal(t, l, code)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	restored := testLedger(t, path, ledgerRealm)
	replay, err := restored.ApplyBusinessChecked(code, bizsim.Scene{}, cmd, nil)
	if err != nil || !replay.Replayed || replay.Record.ID != r.Record.ID {
		t.Fatal("legacy receipt lost")
	}
	cmd.Resource = "machining-jobs"
	if got, err := restored.ApplyBusinessChecked(code, bizsim.Scene{}, cmd, nil); err != nil || got.Code != "request_conflict" {
		t.Fatal("cross-industry request reuse")
	}
	if err := restored.Close(); err != nil || restored.Health().State != "unavailable" {
		t.Fatal("unavailable ledger advertised as healthy")
	}
	if (*Ledger)(nil).Health() != nil {
		t.Fatal("disabled ledger advertised shared storage")
	}
}

// Assemble using the real domain transitions without hundreds of fsyncs.
func testLargeJournal(t *testing.T, l *Ledger, code string) {
	t.Helper()
	s, v, err := l.load(code)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1800000000, 0)
	apply := func(c bizsim.Command) bizsim.Result {
		t.Helper()
		c.RequestID = fmt.Sprintf("journal-%d", len(s.business.Receipts))
		r := s.business.Apply(bizsim.Scene{}, now, c)
		if r.Status != 200 && r.Status != 404 {
			t.Fatalf("%s %s: %s", c.Resource, c.Action, r.Code)
		}
		return r
	}
	for _, res := range []string{"machining-jobs", "electronics-boards", "automotive-sequence", "factory-production-output"} {
		for range 31 {
			row := apply(bizsim.Command{Resource: res, Action: "create", Quantity: 1}).Record
			apply(bizsim.Command{Resource: res, Action: "inspect", ID: row.ID, Revision: 1, Fields: map[string]string{"defects": "0"}})
			apply(bizsim.Command{Resource: res, Action: "stock", ID: row.ID, Revision: 2})
		}
	}
	for _, res := range bizsim.Resources() {
		if bizsim.Canonical(res) != res {
			continue
		}
		if data, _ := encodeLedger(s); len(data) > 262144 {
			break
		}
		list := s.business.Apply(bizsim.Scene{}, now, bizsim.Command{Resource: res, Action: "list"})
		if list.ReceiptsRemaining != 96 {
			continue
		}
		for range 96 {
			apply(bizsim.Command{Resource: res, Action: "inspect", ID: "absent", Revision: 1})
		}
	}
	if data, err := encodeLedger(s); err != nil || len(data) <= 262144 {
		t.Fatalf("expected expanded snapshot, got %d bytes", len(data))
	}
	if err := l.save(l.key(code), v, s); err != nil {
		t.Fatal(err)
	}
	h, err := l.ApplyBusinessChecked(code, bizsim.Scene{}, bizsim.Command{Resource: "machining-jobs", Action: "history"}, nil)
	if err != nil || len(h.History) != 93 {
		t.Fatal("expanded history missing")
	}
}

func testIndependentDocuments(t *testing.T, a, b *Ledger, code string) {
	t.Helper()
	const resource = "factory-production-output"
	run := func(l *Ledger, c bizsim.Command) bizsim.Result {
		t.Helper()
		r, err := l.ApplyBusinessChecked(code, bizsim.Scene{}, c, nil)
		if err != nil || r.Status != 200 || r.Record == nil {
			t.Fatalf("batch %s: %v %s", c.Action, err, r.Code)
		}
		return r
	}
	inspect := func(key string) bizsim.Command {
		r := run(a, bizsim.Command{Resource: resource, Action: "create", Quantity: 7, RequestID: key})
		return bizsim.Command{Resource: resource, Action: "inspect", Revision: 1, ID: r.Record.ID, RequestID: key + "-inspect", Fields: map[string]string{"defects": "0"}}
	}
	first, second := inspect("one"), inspect("two")
	calls := 0
	got, err := a.ApplyBusinessChecked(code, bizsim.Scene{}, first, func(r bizsim.Result) error {
		calls++
		run(b, second)
		return nil
	})
	if err != nil || got.Status != 200 || got.Replayed || calls != 1 || !run(b, first).Replayed || !run(a, second).Replayed {
		t.Fatalf("independent update lost: %v %s", err, got.Code)
	}
	// A change in reserved stock changes the capacity shown in the
	// projection. Even on a different document it needs a fresh preview.
	stock := func(c bizsim.Command) bizsim.Command {
		return bizsim.Command{Resource: resource, Action: "stock", ID: c.ID, Revision: 2, RequestID: c.RequestID + "-stock"}
	}
	_, err = a.ApplyBusinessChecked(code, bizsim.Scene{}, stock(first), func(bizsim.Result) error {
		calls++
		run(b, stock(second))
		return nil
	})
	if !errors.Is(err, ErrLedgerConflict) || calls != 2 || run(a, stock(first)).Replayed {
		t.Fatal("changed capacity silently merged")
	}
	third := inspect("three")
	_, err = a.ApplyBusinessChecked(code, bizsim.Scene{}, third, func(bizsim.Result) error {
		calls++
		concurrent := third
		concurrent.RequestID = "other"
		run(b, concurrent)
		return nil
	})
	stale, retryErr := b.ApplyBusinessChecked(code, bizsim.Scene{}, third, nil)
	if !errors.Is(err, ErrLedgerConflict) || calls != 3 || retryErr != nil || stale.Code != "revision_conflict" || stale.Replayed {
		t.Fatal("stale revision accepted or callback repeated")
	}
}
