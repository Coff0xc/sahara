package defensereview

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestQueueReclaimsExpiredRoleLeaseAndFencesOldWorker(t *testing.T) {
	ctx := t.Context()
	casePublic, caseSigner := testKeys(t)
	auditPublic, auditor := testKeys(t)
	path := filepath.Join(t.TempDir(), "queue.db")
	q, err := OpenQueue(ctx, path, "northwind", casePublic, auditPublic, true)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	peer, err := OpenQueue(ctx, path, "northwind", casePublic, auditPublic, false)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	now := time.Now()
	q.now, peer.now = func() time.Time { return now }, func() time.Time { return now }
	bundle := signedFixture(t, casePublic, caseSigner, true)
	wire, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	job, err := q.Enqueue(ctx, wire, "")
	if err != nil || job.Next != "architect" {
		t.Fatalf("initial job: %+v %v", job, err)
	}
	if duplicate, err := peer.Enqueue(ctx, wire, ""); err != nil || duplicate.ID != job.ID {
		t.Fatalf("retry created another job: %+v %v", duplicate, err)
	}
	if ran, err := peer.WorkOnce(ctx, "observer", nil); err != nil || ran {
		t.Fatalf("observer skipped the architect: %t %v", ran, err)
	}
	stale, err := q.claim(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.claim(ctx, 0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("two workers held the same lease: %v", err)
	}
	now = now.Add(leaseDuration)
	completeRole(t, peer, "architect")
	if err := q.complete(ctx, stale, stale.plan, nil, ""); !errors.Is(err, ErrExpiredReviewLease) {
		t.Fatalf("old worker overwrote the completed role: %v", err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	for _, role := range roles[1:5] {
		completeRole(t, peer, role)
	}
	if _, err := peer.WorkOnce(ctx, "auditor", caseSigner); err == nil {
		t.Fatal("case signing key could complete the auditor job")
	}
	if ran, err := peer.WorkOnce(ctx, "auditor", auditor); err != nil || !ran {
		t.Fatalf("auditor did not complete: %t %v", ran, err)
	}
	report, err := peer.Status(ctx, job.ID)
	if err != nil || report.State != "cleared_for_offline_regression" || len(report.Proposal.Steps) != 5 ||
		report.Audit == nil || VerifyAudit(bundle, report.Proposal, *report.Audit, auditPublic) != nil {
		t.Fatalf("invalid recorded independent audit: %+v %v", report, err)
	}
	if other, err := OpenQueue(ctx, path, "another-site", casePublic, auditPublic, false); err == nil {
		other.Close()
		t.Fatal("queue reopened under another site")
	}
	altered := *report.Audit
	altered.Result = "vetoed"
	audit, err := json.Marshal(altered)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.db.ExecContext(ctx, "UPDATE review_tasks SET audit=? WHERE id=?", audit, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Status(ctx, job.ID); err == nil {
		t.Fatal("status accepted an altered persisted audit")
	}
	t.Log("expired lease reclaimed, stale completion fenced, independent clearance survived reopen, altered verdict rejected")
}

func completeRole(t *testing.T, q *Queue, role string) {
	t.Helper()
	if ran, err := q.WorkOnce(context.Background(), role, nil); err != nil || !ran {
		t.Fatalf("%s did not complete: %t %v", role, ran, err)
	}
}
