package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestInvestigationCompleteHistoryLossIsNotLegacy(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.issue()
	f.redeem(true)
	known := f.history("destination_missing", "evidence_supplemented")
	var commitment, detail string
	if err := f.DB.QueryRowContext(ctx, `SELECT json_extract(detail,'$.origin_commitment'),detail FROM audit WHERE id=?`, known[1].Watermark).Scan(&commitment, &detail); err != nil || commitment != f.investigationOriginCommitment(f.h.Origin) ||
		strings.Contains(detail, f.h.Origin) || strings.Contains(detail, f.receipt.ID) {
		t.Fatal("missing private origin commitment or raw identifiers", err)
	}
	searchExec(t, f.Store, "DELETE FROM workflow_investigation_revisions WHERE origin_event=?", f.h.Origin)
	if history, err := f.WorkflowInvestigation(ctx, f.h.Origin, 1, 0); !errors.Is(err, ErrWorkflowInvestigationAuthority) || history != nil {
		t.Fatal("missing signed group was served as ordinary legacy history", history, err)
	}
	point, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 1, known[1].Watermark, 110)
	if err != nil || point.State != "unknown" || point.HistoryAvailability != investigationHistoryUnavailable || point.Decision != nil {
		t.Fatal("unavailable history falsely classified", point, err)
	}
	if err := f.Read(ctx, func(tx *sql.Tx) error {
		requested := []handoffInvestigationCandidate{{f.h.Origin, f.receipt.ID, f.h.NodeID}, {"never-recorded", "legacy-receipt", f.h.NodeID}}
		support, err := f.currentHandoffSupport(ctx, tx, requested)
		if err != nil || support[f.h.Origin] || !support["never-recorded"] {
			t.Fatal("batch confused complete missing history with a never-recorded reference", support, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.Write(ctx, func(tx *sql.Tx) error {
		r := WorkflowInvestigationRevision{OriginEvent: f.h.Origin, Generation: 1, NodeID: f.h.NodeID}
		return f.appendInvestigation(ctx, tx, r, "missing", "destination_missing", 111)
	}); !errors.Is(err, ErrWorkflowInvestigationAuthority) {
		t.Fatal("recreated a previously recorded group after loss", err)
	}
	if ok, err := f.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("test must preserve authentic original receipts", err)
	}
}

func TestInvestigationRetirementProof(t *testing.T) {
	for _, mode := range []string{"automatic", "online", "archived"} {
		t.Run(mode, func(t *testing.T) {
			f := investigationLab(t)
			ctx := t.Context()
			f.issue()
			f.redeem(true)
			if err := f.WithdrawWorkflowEvidence(ctx, f.h.Origin, 1, time.Unix(110, 0)); err != nil {
				t.Fatal(err)
			}
			before := f.history("destination_missing", "evidence_supplemented", "evidence_withdrawn")
			now := time.Now().UTC()
			for range 2 {
				switch mode {
				case "automatic":
					if _, err := f.Prune(ctx, 7); err != nil {
						t.Fatal(err)
					}
				case "online":
					result, err := f.PruneOnline(ctx, now, 7, 64, 24)
					if err != nil || !result.Complete {
						t.Fatal(result, err)
					}
				case "archived":
					plan, err := RetentionPlan(ctx, f.DB, now, 7)
					if err != nil {
						t.Fatal(err)
					}
					if err := f.Write(ctx, func(tx *sql.Tx) error {
						_, err := f.PruneArchived(ctx, tx, now, 7, plan, strings.Repeat("a", 64))
						return err
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			f.history()
			var detail string
			if err := f.DB.QueryRowContext(ctx, "SELECT detail FROM audit WHERE action='workflow_investigation_retired'").Scan(&detail); err != nil {
				t.Fatal(err)
			}
			var proof investigationRetirementReceipt
			if json.Unmarshal([]byte(detail), &proof) != nil || proof.OriginCommitment != f.investigationOriginCommitment(f.h.Origin) || proof.Generation != 1 ||
				proof.HeadWatermark != before[2].Watermark || proof.Revisions != len(before) || strings.Contains(detail, f.h.Origin) || strings.Contains(detail, f.receipt.ID) {
				t.Fatal("retirement receipt does not identify the original signed head privately", detail)
			}
			point, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 1, before[1].Watermark, 110)
			if err != nil || point.Decision != nil || point.HistoryAvailability != investigationHistoryRetired || point.State != "unknown" {
				t.Fatal("retired history not distinguished from incomplete recovery", point, err)
			}
			if err := f.Read(ctx, func(tx *sql.Tx) error {
				supported, err := f.currentHandoffSupport(ctx, tx, []handoffInvestigationCandidate{{f.h.Origin, f.receipt.ID, f.h.NodeID}})
				if err != nil || supported[f.h.Origin] {
					t.Fatal("lawful retirement permits no new relationship", supported, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if ok, err := f.VerifyAudit(ctx); err != nil || !ok {
				t.Fatal("invalid retirement audit", err)
			}
			// Simulate restoring only stale materialized investigation facts
			// into the current database. Authentic receipts remain valid, but
			// the later signed retirement must prevent serving those facts.
			for _, row := range before {
				searchExec(t, f.Store, "INSERT INTO workflow_investigation_revisions ("+investigationColumns+") VALUES (?,?,?,?,?,?,?,?,?)",
					row.Watermark, row.OriginEvent, row.Generation, row.Revision, row.DestinationEvent, row.NodeID, row.Status, row.Reason, row.RecordedAt)
			}
			if _, err := f.WorkflowInvestigation(ctx, f.h.Origin, 1, 0); !errors.Is(err, ErrWorkflowInvestigationAuthority) {
				t.Fatal("restored retired materialization was presented as current history", err)
			}
			if _, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 1, before[1].Watermark, 110); !errors.Is(err, ErrWorkflowInvestigationAuthority) {
				t.Fatal("restored retired materialization resurrected an old point", err)
			}
		})
	}
}

func TestInvestigationLegacyReceiptRetiresWithScopedProof(t *testing.T) {
	s, _ := searchFixture(t)
	ctx := t.Context()
	r := WorkflowInvestigationRevision{OriginEvent: uuid.NewString(), DestinationEvent: uuid.NewString(), Generation: 1, Revision: 1, NodeID: "node-01", Status: "review", Reason: "evidence_withdrawn", RecordedAt: 1}
	// The historical writer signed exactly this row, without the new private
	// origin commitment. The existing digest remains verifiable after upgrade.
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := s.ensureInvestigations(ctx, tx); err != nil {
			return err
		}
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(raw)
		if err := s.Audit(ctx, tx, "workflow_investigation_recorded", map[string]any{
			"revision_sha256": hex.EncodeToString(digest[:]), "generation": 1, "revision": 1, "reason": r.Reason, "status": r.Status, "previous_watermark": 0,
		}); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO workflow_investigation_revisions (`+investigationColumns+`) VALUES
 ((SELECT max(id) FROM audit),?,?,?,?,?,?,?,?)`, r.OriginEvent, r.Generation, r.Revision, r.DestinationEvent, r.NodeID, r.Status, r.Reason, r.RecordedAt)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.WorkflowInvestigation(ctx, r.OriginEvent, 1, 0); err != nil || len(rows) != 1 || rows[0].Status != "review" {
		t.Fatal("legitimate old signed revision was rejected", rows, err)
	}
	if _, err := s.Prune(ctx, 7); err != nil {
		t.Fatal(err)
	}
	point, err := s.WorkflowInvestigationAt(ctx, r.OriginEvent, 1, 0, 100)
	if err != nil || point.HistoryAvailability != investigationHistoryRetired || point.Decision != nil {
		t.Fatal("legacy history retirement is not independently distinguishable", point, err)
	}
}
