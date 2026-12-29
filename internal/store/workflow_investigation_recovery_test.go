package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A legacy event without an envelope may still be retained for diagnostics.
// It cannot supply either endpoint of a confirmed investigation.
func TestWorkflowInvestigationRequiresBothEnvelopes(t *testing.T) {
	for _, side := range []string{"source", "destination"} {
		for _, fault := range []string{"absent", "empty", "other_node"} {
			t.Run(side+"/"+fault, func(t *testing.T) {
				ctx := t.Context()
				f := investigationLab(t)
				f.issue()
				f.redeem(false)
				if err := f.Write(ctx, func(tx *sql.Tx) error {
					return f.InsertEvent(ctx, tx, f.receipt, "hidden-fp", "", "", "")
				}); err != nil {
					t.Fatal(err)
				}
				f.history("destination_missing")
				id := f.receipt.ID
				if side == "source" {
					id = f.source.ID
					searchExec(t, f.Store, "DELETE FROM event_evidence WHERE event_id=?", id)
					searchExec(t, f.Store, "INSERT INTO event_evidence VALUES(?,?,'fixture','')", f.receipt.ID, f.h.NodeID)
				}
				switch fault {
				case "empty":
					searchExec(t, f.Store, "INSERT INTO event_evidence VALUES(?,?,'','')", id, f.h.NodeID)
				case "other_node":
					searchExec(t, f.Store, "INSERT INTO nodes VALUES('node-02','fixture','other','other',1,0,0,'')")
					searchExec(t, f.Store, "INSERT INTO event_evidence VALUES(?,'node-02','fixture','')", id)
				}
				refresh := func(at int64) {
					t.Helper()
					if err := f.RefreshWorkflowInvestigations(ctx, time.Unix(at, 0)); err != nil {
						t.Fatal(err)
					}
				}
				refresh(105)
				rows, err := f.WorkflowInvestigation(ctx, f.h.Origin, 1, 0)
				if err != nil || len(rows) == 0 || rows[len(rows)-1].Status != "missing" {
					t.Fatal("invalid envelope confirmed a handoff", rows, err)
				}
				searchExec(t, f.Store, "DELETE FROM event_evidence WHERE event_id=?", id)
				searchExec(t, f.Store, "INSERT INTO event_evidence VALUES(?,?,'fixture','')", id, f.h.NodeID)
				refresh(106)
				before, err := f.WorkflowInvestigation(ctx, f.h.Origin, 1, 0)
				if err != nil || len(before) != len(rows)+1 || before[len(rows)].Status != "confirmed" {
					t.Fatal("missing confirmation after supplement", before, err)
				}
				searchExec(t, f.Store, "DELETE FROM event_evidence WHERE event_id=?", id)
				refresh(107)
				refresh(108)
				after, err := f.WorkflowInvestigation(ctx, f.h.Origin, 1, 0)
				if err != nil || len(after) != len(before)+1 || after[len(before)].Status != "review" || after[len(before)].Reason != "evidence_pruned" || !slices.Equal(before, after[:len(before)]) {
					t.Fatal("lost historical proof or retained confirmation after cleanup", after, err)
				}
			})
		}
	}
}

func TestWorkflowInvestigationPairedRecovery(t *testing.T) {
	ctx := t.Context()
	f := investigationLab(t)
	key, path := string(f.AuditKey), f.Path
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	secondary := filepath.Join(t.TempDir(), "secondary.db")
	openPair := func() {
		t.Helper()
		db, err := OpenWriter(ctx, path, key, secondary)
		if err != nil {
			t.Fatal(err)
		}
		f.Store = db
		t.Cleanup(func() { _ = db.Close() })
	}
	openPair()
	f.issue()
	first := f.history("destination_missing")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	openPair()
	f.redeem(true)
	confirmed := f.history("destination_missing", "evidence_supplemented")
	if confirmed[0] != first[0] || confirmed[1].Status != "confirmed" {
		t.Fatal(confirmed)
	}
	if err := f.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM event_evidence WHERE event_id=?", f.source.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.RefreshWorkflowInvestigations(ctx, time.Unix(107, 0)); err != nil {
		t.Fatal(err)
	}
	before := f.history("destination_missing", "evidence_supplemented", "evidence_pruned")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored.db")
	if err := MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.RefreshWorkflowInvestigations(ctx, time.Unix(108, 0)); err != nil {
		t.Fatal(err)
	}
	for n, mark := range before {
		got, err := db.WorkflowInvestigation(ctx, f.source.ID, 1, mark.Watermark)
		if err != nil || !slices.Equal(got, before[:n+1]) {
			t.Fatal("wrong state at recorded watermark", n, got, err)
		}
	}
	page, err := db.WorkflowInvestigationPage(ctx, 0, 10)
	if err != nil || len(page) != 3 || page[0].Status != "review" || page[0] != before[2] {
		t.Fatal(page, err)
	}
	if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
