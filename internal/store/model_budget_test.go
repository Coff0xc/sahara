package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestModelAuditReconciliationRejectsConflictingFacts(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("r", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, skipped, malformed := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if allowed, err := db.ReserveModelCallBudget(ctx, "synthetic-session", 2, 1, first, "model-one"); !allowed || err != nil {
		t.Fatal("reservation", allowed, err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, record := range []map[string]any{
			{"call_id": first, "function": "narrative", "version": 1, "model": "different-model", "budget_reserved": true, "result": "success"},
			{"call_id": skipped, "function": "narrative", "version": 1, "model": "model-one", "budget_reserved": false, "result": "skipped"},
			{"call_id": malformed, "function": "narrative", "version": 1, "model": "model-one", "budget_reserved": false, "result": "success"},
			{"function": "narrative", "version": 1, "model": "old-model", "budget_reserved": true, "result": "success"},
		} {
			if err := db.Audit(ctx, tx, "model_call", record); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Even when the requested quota is exhausted, an already completed call ID
	// is an identity conflict and cannot become a new reservation.
	if allowed, err := db.ReserveModelCallBudget(ctx, "new-session", 0, 0, skipped, "model-one"); allowed || err == nil {
		t.Fatal("prior unreserved outcome accepted as a new identity", allowed, err)
	}
	page, err := db.AuditPage(ctx, AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
	if err != nil || !page.Valid || page.ModelCalls == nil || page.ModelCalls.Valid || page.ModelCalls.ConflictingIDs != 1 ||
		page.ModelCalls.InvalidRecords != 1 || page.ModelCalls.ReservedCalls != 1 || page.ModelCalls.ClosedCalls != 0 ||
		page.ModelCalls.UnreservedOutcomes != 1 || page.ModelCalls.LegacyOutcomes != 1 ||
		page.ModelBudget == nil || page.ModelBudget.CallsToday != 1 || page.ModelBudget.Day != time.Now().UTC().Format(time.DateOnly) {
		t.Fatalf("inconsistent signed model facts were treated as settled: %+v %v", page, err)
	}
}

func TestReviewModelReservationsRejectDuplicateAndCounterLoss(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("e", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Existing deployments may have legitimate usage which predates call IDs.
	if allowed, err := db.ReserveReview(ctx, 0, 0, 6); !allowed || err != nil {
		t.Fatal("historical counter", allowed, err)
	}
	var wg sync.WaitGroup
	type candidate struct {
		id      string
		slot    int
		allowed bool
		err     error
	}
	results := make(chan candidate, 12)
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, slot := uuid.NewString(), i%2+1
			allowed, err := db.ReserveReviewModelCallBudget(ctx, slot, 2, 6, id, "review-local", "review_rank")
			results <- candidate{id, slot, allowed, err}
		}()
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	var reservedID string
	var reservedSlot int
	for candidate := range results {
		if candidate.err != nil {
			t.Fatal(candidate.err)
		}
		if candidate.allowed {
			counts[candidate.slot]++
			reservedID = candidate.id
			reservedSlot = candidate.slot
		}
	}
	if counts[1] != 2 || counts[2] != 2 || reservedID == "" {
		t.Fatal("per-rule cap bypassed", counts)
	}
	if allowed, err := db.ReserveReviewModelCallBudget(ctx, 0, 0, 6, reservedID, "review-local", "indicator_screen"); allowed || err == nil {
		t.Fatal("duplicate ID changed its function", allowed, err)
	}
	if allowed, err := db.ReserveReviewModelCallBudget(ctx, 0, 0, 6, uuid.NewString(), "review-local", "indicator_screen"); !allowed || err != nil {
		t.Fatal("remaining global slot", allowed, err)
	}
	if allowed, err := db.ReserveReviewModelCallBudget(ctx, 0, 0, 6, uuid.NewString(), "review-local", "pattern_screen"); allowed || err != nil {
		t.Fatal("global cap bypassed", allowed, err)
	}
	outcome := map[string]any{"call_id": reservedID, "model": "review-local", "function": "indicator_screen", "version": 1, "result": "success", "reason": "accepted", "budget_reserved": true,
		"review_slot": reservedSlot, "rule_call_budget": 2, "daily_call_budget": 6}
	if err := db.RecordReviewModelCall(ctx, outcome); err == nil {
		t.Fatal("mismatched function closed an existing reservation")
	}
	outcome["function"] = "review_rank"
	outcome["review_slot"] = 3
	if err := db.RecordReviewModelCall(ctx, outcome); err == nil {
		t.Fatal("mismatched rule budget closed an existing reservation")
	}
	outcome["review_slot"] = reservedSlot
	if err := db.RecordReviewModelCall(ctx, outcome); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordReviewModelCall(ctx, outcome); err == nil {
		t.Fatal("duplicate outcome accepted")
	}
	page, err := db.AuditPage(ctx, AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
	if err != nil || !page.Valid || !page.ModelCalls.Valid || page.ModelCalls.ReservedCalls != 5 || page.ModelCalls.AwaitingOutcome != 4 ||
		page.ModelCalls.ClosedCalls != 1 || page.ModelBudget.ReviewCallsToday != 6 || page.ModelCalls.ReviewReservationsToday != 5 || !page.ModelBudget.ReviewBudgetConsistent {
		t.Fatal("budget did not account for historical and linked calls", page, err)
	}
	if _, err := db.DB.Exec(`UPDATE review_usage SET calls=0 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if allowed, err := db.ReserveReviewModelCallBudget(ctx, 0, 0, 6, uuid.NewString(), "review-local", "publisher_screen"); allowed || err == nil {
		t.Fatal("counter undercount allowed a new model call", allowed, err)
	}
	page, err = db.AuditPage(ctx, AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
	if err != nil || !page.Valid || !page.ModelCalls.Valid || page.ModelBudget.ReviewBudgetConsistent || page.ModelCalls.ReviewReservationsToday != 5 {
		t.Fatal("signed receipt and corrupted counter were presented as consistent", page, err)
	}
	if _, err := db.DB.Exec(`UPDATE review_usage SET calls=6 WHERE id=1; UPDATE review_budget SET calls=0 WHERE slot=1`); err != nil {
		t.Fatal(err)
	}
	if allowed, err := db.ReserveReviewModelCallBudget(ctx, 1, 2, 8, uuid.NewString(), "review-local", "review_rank"); allowed || err == nil {
		t.Fatal("per-rule counter undercount allowed a new model call", allowed, err)
	}
	page, err = db.AuditPage(ctx, AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
	if err != nil || page.ModelBudget.ReviewBudgetConsistent || len(page.ModelBudget.ReviewRuleBudgets) != 2 ||
		page.ModelBudget.ReviewRuleBudgets[0].Consistent || page.ModelBudget.ReviewRuleBudgets[0].LinkedReservations != 2 || !page.ModelBudget.ReviewRuleBudgets[1].Consistent {
		t.Fatal("per-rule corruption not visible in same audit snapshot", page, err)
	}
}
