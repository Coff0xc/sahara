package control

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

type interruptedClaimReviewRepo struct {
	managementRepository
	Batch store.ReviewBatch
}

var errInterruptedClaimReview = errors.New("synthetic read-only worker interrupted before commit")

func (r *interruptedClaimReviewRepo) CommitReviewBatch(ctx context.Context, batch store.ReviewBatch) error {
	r.Batch = batch
	return errInterruptedClaimReview
}

type claimedReviewBarrierRepo struct {
	managementRepository
	Started chan struct{}
	Release chan struct{}
}

func (r *claimedReviewBarrierRepo) ReviewSamples(ctx context.Context, cursor int64) ([]store.ReviewSample, error) {
	close(r.Started)
	select {
	case <-r.Release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return r.managementRepository.ReviewSamples(ctx, cursor)
}

func TestReadOnlyReviewProductionClaimFencesInterruptedController(t *testing.T) {
	f := newControlFixture(t)
	setReviewLaneRule(t, f, 1, false)
	events := []string{normalReviewEvidence(t, f, 0), normalReviewEvidence(t, f, 1), normalReviewEvidence(t, f, 2)}
	other, err := New(t.Context(), f.config)
	if err != nil {
		t.Fatal("second controller", err)
	}
	defer other.Close()
	initial := automationStatus(t, f).Rule.Cursor
	base := f.server.managementStore()
	interrupted := &interruptedClaimReviewRepo{managementRepository: base}
	f.server.management = interrupted
	if err := f.server.reviewBatch(t.Context()); !errors.Is(err, errInterruptedClaimReview) {
		t.Fatal("actual read-only worker was not interrupted", err)
	}
	if interrupted.Batch.Claim == nil || len(interrupted.Batch.Completed) != len(events) {
		t.Fatal("worker did not calculate real normal material under a persistent claim")
	}
	first := *interrupted.Batch.Claim
	if err := other.reviewBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(automationStatus(t, f).Runs) != 0 || automationStatus(t, f).Rule.Cursor != initial {
		t.Fatal("live competing controller advanced claimed work")
	}
	if wait := time.Until(time.UnixMilli(first.ExpiresMS)); wait > 0 {
		time.Sleep(wait + 10*time.Millisecond)
	}
	barrier := &claimedReviewBarrierRepo{managementRepository: other.managementStore(), Started: make(chan struct{}), Release: make(chan struct{})}
	other.management = barrier
	done := make(chan error, 1)
	go func() { done <- other.reviewBatch(t.Context()) }()
	select {
	case <-barrier.Started:
	case <-time.After(3 * time.Second):
		close(barrier.Release)
		t.Fatal("new controller did not claim expired work")
	}
	if err := f.server.Store.CommitReviewBatch(t.Context(), interrupted.Batch); !errors.Is(err, store.ErrReviewClaimStale) {
		close(barrier.Release)
		t.Fatal("late old generation could commit before new cursor", err)
	}
	close(barrier.Release)
	if err := <-done; err != nil {
		t.Fatal("new controller failed real local commit", err)
	}
	f.server.management = base
	state := automationStatus(t, f)
	if len(state.Runs) != len(events) {
		t.Fatal("recovered real work not fully committed", state.Runs)
	}
	for i, item := range state.Runs {
		if item.Event != events[len(events)-i-1] {
			t.Fatal("duplicate or lost normal material", item)
		}
	}
	if err := f.server.reviewBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	var acquired, released, completed, models int
	for query, target := range map[string]*int{
		`SELECT COUNT(*) FROM audit WHERE action='review_claim_acquired'`:                                           &acquired,
		`SELECT COUNT(*) FROM audit WHERE action='review_claim_released' AND json_extract(detail,'$.generation')=2`: &released,
		`SELECT COUNT(*) FROM audit WHERE action='review_local_run_committed'`:                                      &completed,
		`SELECT COUNT(*) FROM audit WHERE action IN ('model_call','model_call_reserved')`:                           &models,
	} {
		if err := f.server.Store.DB.QueryRow(query).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if acquired != 2 || released != 1 || completed != len(events) || models != 0 {
		t.Fatal("claim receipts or actual material not reconciled", acquired, released, completed, models)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("signed claim and completion history invalid", err)
	}
	t.Log("two real SQLite controller connections: live claim excluded competitor, interrupted generation rejected after expiry before next CAS, three actual no-model results completed once")
}

func TestReadOnlyReviewClaimReleaseAuditRollsBackMaterialAndCursor(t *testing.T) {
	f := newControlFixture(t)
	setReviewLaneRule(t, f, 1, false)
	event := normalReviewEvidence(t, f, 0)
	initial := automationStatus(t, f).Rule.Cursor
	base := f.server.managementStore()
	interrupted := &interruptedClaimReviewRepo{managementRepository: base}
	f.server.management = interrupted
	if err := f.server.reviewBatch(t.Context()); !errors.Is(err, errInterruptedClaimReview) {
		t.Fatal(err)
	}
	f.server.management = base
	batch := interrupted.Batch
	if batch.Claim == nil || len(batch.Completed) != 1 || batch.Completed[0].Event != event {
		t.Fatal("actual read-only material was not captured")
	}
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER stop_release_audit BEFORE INSERT ON audit WHEN NEW.action='review_claim_released' BEGIN SELECT RAISE(ABORT,'release audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.CommitReviewBatch(t.Context(), batch); err == nil {
		t.Fatal("release failure committed result")
	}
	state := automationStatus(t, f)
	if state.Rule.Cursor != initial || len(state.Runs) != 0 {
		t.Fatal("release failure leaked cursor or result")
	}
	var completed int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_local_run_committed'`).Scan(&completed); err != nil || completed != 0 {
		t.Fatal("release failure leaked signed completion", err)
	}
	var active bool
	if err := f.server.Store.DB.QueryRow(`SELECT active FROM review_readonly_claims WHERE slot=1 AND generation=?`, batch.Claim.Generation).Scan(&active); err != nil || !active {
		t.Fatal("release rollback lost live claim", err)
	}
	if _, err := f.server.Store.DB.Exec(`DROP TRIGGER stop_release_audit`); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.CommitReviewBatch(t.Context(), batch); err != nil {
		t.Fatal("valid owner retry failed", err)
	}
	if state = automationStatus(t, f); len(state.Runs) != 1 || state.Rule.Cursor != batch.End {
		t.Fatal("atomic owner retry did not commit result")
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_local_run_committed'`).Scan(&completed); err != nil || completed != 1 {
		t.Fatal("owner retry duplicated signed material", err, completed)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("claim rollback audit", err)
	}
}

func TestReadOnlyReviewClaimRevokedScopeRejectsComputedBatch(t *testing.T) {
	f := newControlFixture(t)
	base := "/api/v1/scenarios/atlas/nodes/edge-01"
	digest := strings.Repeat("a", 64)
	automationRequest(t, f, "PUT", base+"/deployment", f.admin, map[string]any{"revision": 1, "sha256": digest, "expected_version": 0}, 200)
	automationRequest(t, f, "POST", "/internal/v1/scenario/report", f.node, map[string]any{"scenario_id": "atlas", "revision": 1, "sha256": digest}, 200)
	scope := reviewScope{Scenario: "atlas", Node: "edge-01", Revision: 1, Version: 1, Generation: 1}
	rule := reviewRule{Enabled: true, Triggers: []string{"visit"}, Task: "check_event_gap", Scope: scope}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"confirm": true, "expected": 0, "config": rule}, 200)
	event := normalReviewEvidence(t, f, 0)
	initial := automationStatus(t, f).Rule.Cursor
	repo := f.server.managementStore()
	interrupted := &interruptedClaimReviewRepo{managementRepository: repo}
	f.server.management = interrupted
	if err := f.server.reviewBatch(t.Context()); !errors.Is(err, errInterruptedClaimReview) {
		t.Fatal(err)
	}
	f.server.management = repo
	batch := interrupted.Batch
	if batch.Claim == nil || len(batch.Completed) != 1 || batch.Completed[0].Event != event || batch.Scope != scope {
		t.Fatal("actual authorized scope material not captured")
	}
	automationRequest(t, f, "POST", base+"/revoke", f.admin, map[string]any{"expected_version": 1}, 200)
	if err := f.server.Store.CommitReviewBatch(t.Context(), batch); !errors.Is(err, store.ErrReviewVersion) && !errors.Is(err, store.ErrReviewClaimStale) {
		t.Fatal("revoked scope retained claim commit authority", err)
	}
	if err := f.server.reviewBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	state := automationStatus(t, f)
	if state.Current || len(state.Runs) != 0 || state.Rule.Cursor != initial {
		t.Fatal("revoked scope consumed review evidence")
	}
	var completed int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action IN ('review_local_run_committed','review_claim_released')`).Scan(&completed); err != nil || completed != 0 {
		t.Fatal("revoked scope left committed result or release", completed, err)
	}
}
