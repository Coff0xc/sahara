package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/google/uuid"
)

type investigationFixture struct {
	*Store
	t               *testing.T
	h               Handoff
	source, receipt Event
}

func investigationLab(t *testing.T) investigationFixture {
	t.Helper()
	s, session := searchFixture(t)
	ctx := t.Context()
	target := uuid.NewString()
	searchExec(t, s, `INSERT INTO sessions SELECT ?, 'node-01-ssh','receiver',peer_ref,'ssh',
 first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets,'','' FROM sessions WHERE id=?`, target, session)
	searchExec(t, s, `UPDATE policy SET value=json_set(value,'$.mode','adaptive','$.challenge_enabled',json('true'))`)
	p, err := s.Policy(ctx, "node-01")
	if err != nil {
		t.Fatal(err)
	}
	h := Handoff{Origin: uuid.NewString(), Proof: "hidden-proof", NodeID: "node-01", Destination: "ssh", Scope: HandoffScope(p, WorkflowDeployment{}), Expires: 120, FromHTTP: true}
	source := Event{ID: h.Origin, SessionID: session, Seq: 1, Target: job.Open, Signals: []string{job.Offered, job.SSHOffered}, Created: 100, Response: []byte("{}")}
	receipt := Event{ID: uuid.NewString(), SessionID: target, Seq: 1, Target: job.Open, Signals: []string{job.SSHJoined}, Created: 102, Response: []byte("{}")}
	return investigationFixture{s, t, h, source, receipt}
}

func (f investigationFixture) issue() {
	f.t.Helper()
	ctx := f.t.Context()
	if err := f.Write(ctx, func(tx *sql.Tx) error {
		if err := f.InsertEvent(ctx, tx, f.source, "hidden-fp", f.h.NodeID, "hidden-envelope", ""); err != nil {
			return err
		}
		return f.InsertHandoffTx(ctx, tx, f.h, 103)
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f investigationFixture) redeem(insert bool) {
	f.t.Helper()
	ctx := f.t.Context()
	if err := f.Write(ctx, func(tx *sql.Tx) error {
		ok, _, err := RedeemHandoff(ctx, tx, f.h.Proof, f.h.NodeID, f.h.Destination, f.h.Scope, f.receipt.ID, 104)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("fixture redemption rejected")
		}
		if insert {
			return f.InsertEvent(ctx, tx, f.receipt, "hidden-fp", f.h.NodeID, "hidden-envelope", "")
		}
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f investigationFixture) history(reasons ...string) []WorkflowInvestigationRevision {
	f.t.Helper()
	got, err := f.WorkflowInvestigation(f.t.Context(), f.h.Origin, 1, 0)
	if err != nil || len(got) != len(reasons) {
		f.t.Fatal(got, err)
	}
	for i, r := range got {
		if r.Reason != reasons[i] || r.Revision != i+1 || r.OriginEvent != f.h.Origin || r.NodeID != f.h.NodeID || r.Generation != 1 || r.Watermark <= 0 || i > 0 && r.Watermark <= got[i-1].Watermark {
			f.t.Fatal(got)
		}
	}
	return got
}

func TestWorkflowInvestigationLateOriginAndReopen(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.history()
	if err := f.Write(ctx, func(tx *sql.Tx) error {
		return f.InsertEvent(ctx, tx, f.receipt, "hidden-fp", f.h.NodeID, "hidden-envelope", "")
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.RecordWorkflowReceipt(ctx, f.h.Origin, f.receipt.ID, f.h.NodeID, 2, time.Unix(102, 0)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("accepted wrong generation", err)
	}
	for range 2 {
		if err := f.RecordWorkflowReceipt(ctx, f.h.Origin, f.receipt.ID, f.h.NodeID, 1, time.Unix(102, 0)); err != nil {
			t.Fatal(err)
		}
	}
	first := f.history("origin_missing")[0]
	if first.Status != "missing" || first.DestinationEvent != f.receipt.ID {
		t.Fatal(first)
	}
	f.issue()
	if err := f.RefreshWorkflowInvestigations(ctx, time.Unix(103, 0)); err != nil {
		t.Fatal(err)
	}
	f.history("origin_missing")
	f.redeem(false)
	for range 2 {
		if err := f.RefreshWorkflowInvestigations(ctx, time.Unix(105, 0)); err != nil {
			t.Fatal(err)
		}
	}
	confirmed := f.history("origin_missing", "evidence_supplemented")
	if confirmed[1].Status != "confirmed" || confirmed[0] != first {
		t.Fatal(confirmed)
	}
	for range 2 {
		if err := f.WithdrawWorkflowEvidence(ctx, f.h.Origin, 1, time.Unix(106, 0)); err != nil {
			t.Fatal(err)
		}
	}
	path := f.Path
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f.Store = s
	if err := s.RefreshWorkflowInvestigations(ctx, time.Unix(107, 0)); err != nil {
		t.Fatal(err)
	}
	got := f.history("origin_missing", "evidence_supplemented", "evidence_withdrawn")
	if !slices.Equal(got[:2], confirmed) || got[2].Status != "review" {
		t.Fatal(got)
	}
	for i, r := range got {
		rows, err := s.WorkflowInvestigation(ctx, f.h.Origin, 1, r.Watermark)
		if err != nil || !slices.Equal(rows, got[:i+1]) {
			t.Fatal("backfilled past conclusion", rows, err)
		}
	}
	if rows, err := s.WorkflowInvestigation(ctx, f.h.Origin, 2, 0); err != nil || len(rows) != 0 {
		t.Fatal("generation leaked", rows, err)
	}
	page, err := s.WorkflowInvestigationPage(ctx, 0, 2)
	if err != nil || len(page) != 2 || page[0] != got[2] || page[1] != got[1] {
		t.Fatal(page, err)
	}
	page, err = s.WorkflowInvestigationPage(ctx, page[1].Watermark, 2)
	if err != nil || len(page) != 1 || page[0] != first {
		t.Fatal(page, err)
	}
	if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("invalid audit", err)
	}
}

func TestWorkflowInvestigationLiveRetention(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.issue()
	f.redeem(true)
	before := f.history("destination_missing", "evidence_supplemented")
	if before[0].DestinationEvent != "" || before[1].DestinationEvent != f.receipt.ID || before[1].Status != "confirmed" {
		t.Fatal(before)
	}
	if err := f.RefreshWorkflowInvestigations(ctx, time.Unix(120, 0)); err != nil {
		t.Fatal(err)
	}
	f.history("destination_missing", "evidence_supplemented")
	now := time.Now().UTC()
	searchExec(t, f.Store, `INSERT INTO evidence_access_requests (id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
 VALUES ('hold','operator','p','session',?,'triage','pending',1,?,1)`, f.receipt.SessionID, now.Add(time.Hour).Unix())
	if count, err := f.Prune(ctx, 7); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	got := f.history("destination_missing", "evidence_supplemented", "evidence_pruned")
	if !slices.Equal(got[:2], before) || got[2].Status != "review" {
		t.Fatal(got)
	}
	body, err := json.Marshal(got)
	if err != nil || strings.Contains(string(body), "hidden-") || strings.Contains(string(body), f.receipt.SessionID) {
		t.Fatal("private data copied into revisions", err)
	}
	// Release the hold, then drop the history only on a later retention pass.
	for i := 1; i <= 2; i++ {
		at := now.AddDate(0, 0, 8*i)
		plan, err := RetentionPlan(ctx, f.DB, at, 7)
		if err != nil || plan["workflow_investigation_revisions"] != int64(3*(i-1)) {
			t.Fatal(plan, err)
		}
		if err := f.Write(ctx, func(tx *sql.Tx) error {
			_, err := f.PruneArchived(ctx, tx, at, 7, plan, strings.Repeat("c", 64))
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	f.history()
}

func TestWorkflowInvestigationExpiryRotationAndRevocation(t *testing.T) {
	for _, reason := range []string{"handoff_expired", "generation_changed", "handoff_revoked"} {
		t.Run(reason, func(t *testing.T) {
			f := investigationLab(t)
			ctx := t.Context()
			f.issue()
			switch reason {
			case "generation_changed":
				searchExec(t, f.Store, "UPDATE nodes SET version=2 WHERE id=?", f.h.NodeID)
			case "handoff_revoked":
				state, err := f.ChangeHandoff(ctx, f.h.Origin, func() time.Time { return time.Unix(111, 0) }, true)
				if err != nil || state.Status != "revoked" {
					t.Fatal(state, err)
				}
				f.history("destination_missing", reason)
			}
			for range 2 {
				if err := f.RefreshWorkflowInvestigations(ctx, time.Unix(120, 0)); err != nil {
					t.Fatal(err)
				}
			}
			if last := f.history("destination_missing", reason)[1]; last.Status != "review" {
				t.Fatal(last)
			}
		})
	}
}

func TestWorkflowInvestigationAtomicRetryAndTableLoss(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.issue()
	if err := f.Write(ctx, func(tx *sql.Tx) error { return f.InsertHandoffTx(ctx, tx, f.h, 104) }); err != nil {
		t.Fatal(err)
	}
	f.history("destination_missing")
	searchExec(t, f.Store, `CREATE TRIGGER fail_revision BEFORE INSERT ON workflow_investigation_revisions
 WHEN NEW.status='confirmed' BEGIN SELECT RAISE(ABORT,'revision unavailable'); END`)
	err := f.Write(ctx, func(tx *sql.Tx) error {
		ok, _, err := RedeemHandoff(ctx, tx, f.h.Proof, f.h.NodeID, f.h.Destination, f.h.Scope, f.receipt.ID, 104)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("redemption rejected before revision write")
		}
		return f.InsertEvent(ctx, tx, f.receipt, "hidden-fp", f.h.NodeID, "hidden-envelope", "")
	})
	if err == nil || !strings.Contains(err.Error(), "revision unavailable") {
		t.Fatal("history write was not part of event transaction", err)
	}
	f.history("destination_missing")
	var audits, events int
	if err := f.DB.QueryRowContext(ctx, `SELECT count(*),(SELECT count(*) FROM events WHERE id=?)
 FROM audit WHERE action='workflow_investigation_recorded'`, f.receipt.ID).Scan(&audits, &events); err != nil || audits != 1 || events != 0 {
		t.Fatal("partial commit", audits, events, err)
	}
	searchExec(t, f.Store, "DROP TRIGGER fail_revision")
	f.redeem(true)
	f.history("destination_missing", "evidence_supplemented")
	searchExec(t, f.Store, "DROP TABLE workflow_investigation_revisions")
	if _, err := f.WorkflowInvestigationPage(ctx, 0, 10); err == nil {
		t.Fatal("lost table reported as empty")
	}
	if _, err := f.Prune(ctx, 7); err == nil {
		t.Fatal("allowed cleanup after losing recorded history")
	}
}

func TestWorkflowInvestigationRejectsUnauthenticatedHistory(t *testing.T) {
	for _, fault := range []string{"alter_receipt", "remove_predecessor", "remove_successor"} {
		t.Run(fault, func(t *testing.T) {
			f := investigationLab(t)
			ctx := t.Context()
			f.issue()
			f.redeem(true)
			original := f.history("destination_missing", "evidence_supplemented")
			switch fault {
			case "alter_receipt":
				searchExec(t, f.Store, "UPDATE workflow_investigation_revisions SET reason='evidence_withdrawn' WHERE watermark=?", original[1].Watermark)
			case "remove_predecessor":
				searchExec(t, f.Store, "DELETE FROM workflow_investigation_revisions WHERE watermark=?", original[0].Watermark)
			case "remove_successor":
				searchExec(t, f.Store, "DELETE FROM workflow_investigation_revisions WHERE watermark=?", original[1].Watermark)
			}
			if ok, err := f.VerifyAudit(ctx); err != nil || !ok {
				t.Fatal("fixture must preserve the signed audit chain", err)
			}
			if history, err := f.WorkflowInvestigation(ctx, f.h.Origin, 1, 0); !errors.Is(err, ErrWorkflowInvestigationAuthority) || history != nil {
				t.Fatal("unauthenticated investigation history returned", history)
			}
			if page, err := f.WorkflowInvestigationPage(ctx, 0, 1); !errors.Is(err, ErrWorkflowInvestigationAuthority) || page != nil {
				t.Fatal("unauthenticated investigation page returned", page)
			}
			if err := f.WithdrawWorkflowEvidence(ctx, f.h.Origin, 1, time.Unix(110, 0)); !errors.Is(err, ErrWorkflowInvestigationAuthority) {
				t.Fatal("signed a correction to unverified history", err)
			}
			if ok, err := f.VerifyAudit(ctx); err != nil || !ok {
				t.Fatal("refusal damaged the audit chain", err)
			}
		})
	}
}

func TestWorkflowInvestigationRejectsIgnoredRevisionReceipt(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.issue()
	before := f.history("destination_missing")
	searchExec(t, f.Store, `CREATE TRIGGER ignore_revision BEFORE INSERT ON workflow_investigation_revisions
 WHEN NEW.status='confirmed' BEGIN SELECT RAISE(IGNORE); END`)
	err := f.Write(ctx, func(tx *sql.Tx) error {
		ok, _, err := RedeemHandoff(ctx, tx, f.h.Proof, f.h.NodeID, f.h.Destination, f.h.Scope, f.receipt.ID, 104)
		if err != nil || !ok {
			return errors.New("fixture redemption failed")
		}
		return f.InsertEvent(ctx, tx, f.receipt, "hidden-fp", f.h.NodeID, "hidden-envelope", "")
	})
	if !errors.Is(err, ErrWorkflowInvestigationAuthority) {
		t.Fatal("committed an audit receipt without its investigation", err)
	}
	var audits, events int
	if err := f.DB.QueryRowContext(ctx, `SELECT count(*),(SELECT count(*) FROM events WHERE id=?)
 FROM audit WHERE action='workflow_investigation_recorded'`, f.receipt.ID).Scan(&audits, &events); err != nil || audits != 1 || events != 0 {
		t.Fatal("ignored revision did not roll back the transaction", audits, events, err)
	}
	if got := f.history("destination_missing"); !slices.Equal(got, before) {
		t.Fatal("previous signed history changed")
	}
	searchExec(t, f.Store, "DROP TRIGGER ignore_revision")
	f.redeem(true)
	f.history("destination_missing", "evidence_supplemented")
}

func TestWorkflowInvestigationEffectiveAndKnowledgeTime(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.issue()      // missing is effective at 103.
	f.redeem(true) // the later received confirmation is effective at 102.
	if err := f.WithdrawWorkflowEvidence(ctx, f.h.Origin, 1, time.Unix(110, 0)); err != nil {
		t.Fatal(err)
	}
	rows := f.history("destination_missing", "evidence_supplemented", "evidence_withdrawn")
	var auditHead int64
	if err := f.DB.QueryRowContext(ctx, "SELECT max(id) FROM audit").Scan(&auditHead); err != nil {
		t.Fatal(err)
	}
	// Independent reference: the fixture creates three decisions in this
	// signed knowledge order, with the confirmation arriving late. The
	// expected effective times and statuses come from the input operations.
	type transition struct {
		watermark int64
		at        float64
		status    string
		reason    string
	}
	truth := []transition{{rows[0].Watermark, 103, "missing", "destination_missing"},
		{rows[1].Watermark, 102, "confirmed", "evidence_supplemented"},
		{rows[2].Watermark, 110, "review", "evidence_withdrawn"}}
	for _, requested := range []int64{0, rows[0].Watermark, rows[1].Watermark, rows[2].Watermark} {
		known := requested
		if known == 0 {
			known = auditHead
		}
		for _, at := range []float64{0, 101, 102, 103, 109, 110, 111} {
			var want *transition
			for _, item := range truth {
				if item.watermark <= known && item.at <= at {
					want = &item
				}
			}
			point, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 1, requested, at)
			if err != nil || point.KnowledgeWatermark != known || point.EffectiveAt != at {
				t.Fatal(requested, at, point, err)
			}
			if want == nil {
				if point.State != "unknown" || point.Decision != nil {
					t.Fatal("invented a prior decision", requested, at, point)
				}
			} else if point.State != "known" || point.Decision == nil || point.Decision.Watermark != want.watermark ||
				point.Decision.Status != want.status || point.Decision.Reason != want.reason || point.Decision.RecordedAt != want.at {
				t.Fatal("effective/knowledge query disagrees with independent fixture", requested, at, point, want)
			}
		}
	}
	for _, at := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 1, 0, at); !errors.Is(err, ErrWorkflowInvestigationPoint) {
			t.Fatal("accepted invalid effective time", at, err)
		}
	}
	if _, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 1, auditHead+1, 110); !errors.Is(err, ErrWorkflowInvestigationPoint) {
		t.Fatal("accepted knowledge beyond the signed head", err)
	}
	if point, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 2, 0, 111); err != nil || point.State != "unknown" || point.Decision != nil {
		t.Fatal("crossed registration generation", point, err)
	}
	var after int64
	if err := f.DB.QueryRowContext(ctx, "SELECT max(id) FROM audit").Scan(&after); err != nil || after != auditHead {
		t.Fatal("historical read changed the knowledge head", after, err)
	}
}
