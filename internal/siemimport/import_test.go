package siemimport

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImportReconcileAndRestart(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "ledger")
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	source := "a1000000-0000-4000-8000-000000000001"
	auth := "a1000000-0000-4000-8000-000000000002"
	b := Batch{Version: Version, Source: source, Authorization: auth, First: 1, Through: 3, Events: []Event{
		{ID: "a1000000-0000-4000-8000-000000000003", Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"},
		{ID: "a1000000-0000-4000-8000-000000000004", Sequence: 3, Observed: now, Protocol: "ssh", Outcome: "denied"},
	}}
	submit := func(batch Batch) (Receipt, error) {
		raw, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		return Import(ctx, dir, source, auth, bytes.NewReader(raw), now)
	}
	r, err := submit(b)
	if err != nil || r.Replay || r.Accepted != 2 || r.Missing != 1 {
		t.Fatal(r, err)
	}
	again, err := submit(b)
	if err != nil || !again.Replay || again.SHA256 != r.SHA256 {
		t.Fatal(again, err)
	}
	conflict := b
	conflict.Through = 4
	if _, err := submit(conflict); err != ErrConflict {
		t.Fatal(err)
	}
	conflict.First = 4
	conflict.Events = []Event{{ID: b.Events[0].ID, Sequence: 4, Observed: now, Protocol: "http", Outcome: "unknown"}}
	if _, err := submit(conflict); err != ErrConflict {
		t.Fatal(err)
	}
	next := Batch{Version: Version, Source: source, Authorization: auth, First: 4, Through: 5, Events: []Event{}}
	if _, err := submit(next); err != nil {
		t.Fatal(err)
	}
	report, err := Status(ctx, dir)
	if err != nil || len(report.Sources) != 1 || len(report.Receipts) != 2 {
		t.Fatal(report, err)
	}
	s := report.Sources[0]
	if s.Accepted != 2 || s.Through != 5 || s.Missing != 3 || s.Protocols["http"] != 1 || s.Outcomes["denied"] != 1 {
		t.Fatal(s)
	}
	db, err := open(ctx, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE records SET outcome='unknown' WHERE source=? AND sequence=1", source); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Status(ctx, dir); err != ErrLedger {
		t.Fatal("modified receipt records were accepted", err)
	}
}

func TestRejectUnapprovedAndRawExport(t *testing.T) {
	source := "a1000000-0000-4000-8000-000000000001"
	auth := "a1000000-0000-4000-8000-000000000002"
	valid := `{"schema_version":1,"source_id":"a1000000-0000-4000-8000-000000000001","authorization_id":"a1000000-0000-4000-8000-000000000002","first_sequence":1,"through_sequence":1,"events":[]}`
	if _, err := Decode(strings.NewReader(valid), source, auth); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		strings.Replace(valid, `"events":[]`, `"message":"synthetic private text","events":[]`, 1),
		strings.Replace(valid, "schema_version", "schema_version_x", 1),
		strings.Replace(valid, `1,"source_id"`, `1,"schema_version":1,"source_id"`, 1),
		valid + "{}",
	} {
		if _, err := Decode(strings.NewReader(raw), source, auth); err != ErrInput {
			t.Fatal("accepted input", err)
		}
	}
	if _, err := Decode(strings.NewReader(valid), auth, source); err != ErrInput {
		t.Fatal(err)
	}
}

func TestSupplementReceiptAndSeparateRetention(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "ledger")
	source, auth := "a1000000-0000-4000-8000-000000000001", "a1000000-0000-4000-8000-000000000002"
	now := time.Now().UTC()
	e := Event{ID: "a1000000-0000-4000-8000-000000000003", Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"}
	b := Batch{Version, source, auth, 1, 3, []Event{e}}
	raw, _ := json.Marshal(b)
	parent, err := Import(ctx, dir, source, auth, bytes.NewReader(raw), now)
	if err != nil {
		t.Fatal(err)
	}
	b.First, b.Through = 2, 2
	b.Events[0].Sequence = 2
	add := func() (Receipt, error) {
		data, _ := json.Marshal(b)
		return Supplement(ctx, dir, source, auth, bytes.NewReader(data), now.AddDate(0, 0, 5), false)
	}
	if _, err := add(); err != ErrConflict {
		t.Fatal("duplicate identity", err)
	}
	b.Events[0].ID = "a1000000-0000-4000-8000-000000000004"
	fill, err := add()
	if err != nil || fill.Parent != parent.SHA256 {
		t.Fatal(err, fill)
	}
	result, err := Prune(ctx, dir, now.AddDate(0, 0, 8), 7, nil)
	if err != nil || result.Records != 1 {
		t.Fatal(err, result)
	}
	if ref, err := Lookup(ctx, dir, source, e.ID); err != nil || ref.Receipt.SHA256 != parent.SHA256 || ref.Observation != nil {
		t.Fatal("old parent", err, ref)
	}
	if ref, err := Lookup(ctx, dir, source, b.Events[0].ID); err != nil || ref.Receipt.SHA256 != fill.SHA256 || ref.Observation == nil {
		t.Fatal("fresh fill", err, ref)
	}
	page, err := Sources(ctx, dir, "", 2)
	if err != nil || page.Items[0].Accepted != 2 || page.Items[0].Pruned != 1 || page.Items[0].Missing != 1 {
		t.Fatal(page, err)
	}
	status, err := Status(ctx, dir)
	if err != nil || status.Sources[0].Missing != 1 || len(status.Receipts) != 2 || status.Receipts[0].Missing != 2 {
		t.Fatal(err, status)
	}
	if r, err := Import(ctx, dir, source, auth, bytes.NewReader(raw), now); err != nil || !r.Replay || r.SHA256 != parent.SHA256 {
		t.Fatal("original replay", err, r)
	}
	if _, err := Prune(ctx, dir, now.AddDate(0, 0, 15), 7, nil); err != nil {
		t.Fatal(err)
	}
	if r, err := add(); err != nil || !r.Replay || r.Pruned != 1 {
		t.Fatal("retired replay", err, r)
	}
	db, err := open(ctx, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := VerifySnapshot(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE supplements SET parent_digest=digest"); err != nil || VerifySnapshot(ctx, db) == nil {
		t.Fatal("unbound supplement", err)
	}
}

func TestRetentionPreservesReferencesAndOldLedger(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "ledger")
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	source := "a1000000-0000-4000-8000-000000000001"
	auth := "a1000000-0000-4000-8000-000000000002"
	id := "a1000000-0000-4000-8000-000000000003"
	b := Batch{Version: Version, Source: source, Authorization: auth, First: 1, Through: 2,
		Events: []Event{{ID: id, Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"}}}
	raw, _ := json.Marshal(b)
	r, err := Import(ctx, dir, source, auth, bytes.NewReader(raw), now)
	if err != nil {
		t.Fatal(err)
	}
	db, err := open(ctx, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE retired_records; PRAGMA user_version=1;"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if status, err := Status(ctx, dir); err != nil || status.Sources[0].Retained != 1 {
		t.Fatal(status, err)
	}
	if page, err := Sources(ctx, dir, "", 1); err != nil || page.Items[0].Pruned != 0 {
		t.Fatal(page, err)
	}
	if ref, err := Lookup(ctx, dir, source, id); err != nil || ref.State != "retained" {
		t.Fatal(ref, err)
	}
	prepared := 0
	result, err := Prune(ctx, dir, now.AddDate(0, 0, 8), 7, func(v RetentionResult) error { prepared = v.Records; return nil })
	if err != nil || result.Records != 1 || prepared != 1 {
		t.Fatal(result, err)
	}
	ref, err := Lookup(ctx, dir, source, id)
	if err != nil || ref.State != "retention_pruned" || ref.Observation != nil || ref.Receipt.SHA256 != r.SHA256 {
		t.Fatal(ref, err)
	}
	status, err := Status(ctx, dir)
	if err != nil || status.Sources[0].Pruned != 1 || status.Sources[0].Missing != 1 || status.Receipts[0].Verification != "records_pruned" {
		t.Fatal(status, err)
	}
	replay, err := Import(ctx, dir, source, auth, bytes.NewReader(raw), now.AddDate(0, 0, 8))
	if err != nil || !replay.Replay || replay.Pruned != 1 || replay.SHA256 != r.SHA256 {
		t.Fatal(replay, err)
	}
}
