package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func reviewAdviceFixture() AdviceInput {
	return AdviceInput{Version: AdviceVersion, Purpose: "review",
		Facts: []AdviceFact{{ID: "private-local-fact", Kind: "observation", State: "observed"}},
		Candidates: []AdviceCandidate{
			{ID: "local-one", Kind: "trace_origin", Facts: []string{"private-local-fact"}},
			{ID: "local-two", Kind: "review_alternative", Facts: []string{"private-local-fact"}},
		}}
}

func readChoiceAudit(t *testing.T, db *store.Store) store.AuditPage {
	t.Helper()
	page, err := db.AuditPage(t.Context(), store.AuditQuery{Action: "model_call", Limit: 100, ReconcileModelCalls: true})
	if err != nil || !page.Valid || page.ModelCalls == nil || !page.ModelCalls.Valid || page.ModelBudget == nil || !page.ModelBudget.ReviewBudgetConsistent {
		t.Fatalf("failed to reconcile receipt and budget: %+v, %v", page, err)
	}
	return page
}

func TestManagedReviewChoiceAdmitsBeforeRequestAndSurvivesCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "control.db")
	key := strings.Repeat("m", 48)
	db, err := store.Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	started, release := make(chan struct{}, 1), make(chan struct{})
	var requests atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(body), "private-local-fact") || strings.Contains(string(body), "local-one") || strings.Contains(string(body), "local-two") {
			t.Error("private advice IDs sent to model")
		}
		if requests.Add(1) == 1 {
			started <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":0,"total_tokens":12,"cost":0.0003,"currency":"USD"}}`)
	}))
	defer provider.Close()
	defer close(release)
	var gate atomic.Bool
	cfg := AdviceConfig{Endpoint: provider.URL + "/rank", Model: "review-local", Timeout: 5 * time.Second,
		Managed: &ManagedReviewBudget{Ledger: db, Gate: &gate, Slot: 1, RuleCap: 2, Limit: 2}}
	input := reviewAdviceFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstResult := make(chan AdviceResult, 1)
	go func() {
		result, err := Advise(ctx, input, cfg)
		if err != nil {
			t.Error(err)
		}
		firstResult <- result
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not receive admitted request")
	}
	page := readChoiceAudit(t, db)
	if page.ModelCalls.ReservedCalls != 1 || page.ModelCalls.AwaitingOutcome != 1 || page.ModelBudget.ReviewCallsToday != 1 {
		t.Fatal("request preceded its durable reservation", page)
	}
	busy, err := Advise(t.Context(), input, cfg)
	if err != nil || busy.Source != "deterministic" || busy.Reason != "busy" || busy.Reserved || busy.CallID == "" || requests.Load() != 1 {
		t.Fatal("busy request bypassed capacity", busy, err)
	}
	cancel()
	var canceled AdviceResult
	select {
	case canceled = <-firstResult:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled provider request did not settle")
	}
	if canceled.Source != "deterministic" || canceled.Reason != "canceled" || !canceled.Reserved || canceled.CallID == "" || canceled.UsageState != "not_observed" || gate.Load() {
		t.Fatal("canceled reservation not preserved", canceled)
	}
	ranked, err := Advise(t.Context(), input, cfg)
	if err != nil || ranked.Source != "model" || ranked.Reason != "ranked" || ranked.Ranked[0].ID != "local-two" ||
		!ranked.Reserved || ranked.CallID == canceled.CallID || ranked.Usage == nil || ranked.Usage.CompletionTokens != 0 || gate.Load() {
		t.Fatal("next valid model call not accepted", ranked, err)
	}
	limited, err := Advise(t.Context(), input, cfg)
	if err != nil || limited.Reason != "daily_limit" || limited.Reserved || limited.Source != "deterministic" || requests.Load() != 2 {
		t.Fatal("cancellation refunded or quota bypassed", limited, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	page = readChoiceAudit(t, db)
	if page.ModelBudget.ReviewCallsToday != 2 || page.ModelBudget.CallsToday != 0 || page.ModelCalls.ReservedCalls != 2 ||
		page.ModelCalls.ClosedCalls != 2 || page.ModelCalls.AwaitingOutcome != 0 || page.ModelCalls.UnreservedOutcomes != 2 || len(page.Items) != 4 ||
		page.ModelCalls.ReviewSuccessWithExchange != 1 || page.ModelCalls.ReviewSuccessUnproven != 0 {
		t.Fatal("model receipts not preserved across restart", page)
	}
	for _, item := range page.Items {
		raw := item["detail"].(string)
		if strings.Contains(raw, "private-local-fact") || strings.Contains(raw, "local-one") || strings.Contains(raw, "local-two") || strings.Contains(raw, "[1,0]") {
			t.Fatal("raw provider content or local advice identifiers were retained")
		}
		var detail map[string]any
		if err := json.Unmarshal([]byte(raw), &detail); err != nil {
			t.Fatal(err)
		}
		if detail["call_id"] == ranked.CallID {
			usage, ok := detail["usage"].(map[string]any)
			inputSHA, _ := detail["input_sha256"].(string)
			outputSHA, _ := detail["output_sha256"].(string)
			if detail["result"] != "success" || detail["reason"] != "accepted" || detail["price"] != "0.0003 USD" ||
				!ok || usage["completion_tokens"] != float64(0) || len(inputSHA) != 64 || len(outputSHA) != 64 ||
				detail["provider_evidence_version"] != float64(1) || detail["provider_status"] != float64(200) {
				t.Fatal("provider result receipt incomplete")
			}
		}
	}
}

func TestManagedReviewChoiceFailsClosedWithoutDurableReceipt(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("z", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var calls atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}]}`)
	}))
	defer provider.Close()
	var gate atomic.Bool
	cfg := AdviceConfig{Endpoint: provider.URL + "/rank", Model: "review-local", Timeout: time.Second,
		Managed: &ManagedReviewBudget{Ledger: db, Gate: &gate, Limit: 1}}
	if _, err := db.DB.Exec(`CREATE TRIGGER reject_review_reservation BEFORE INSERT ON audit WHEN NEW.action='model_call_reserved'
BEGIN SELECT RAISE(ABORT,'fixture reservation failure'); END`); err != nil {
		t.Fatal(err)
	}
	input := reviewAdviceFixture()
	failed, err := Advise(t.Context(), input, cfg)
	if err != nil || failed.Reason != "budget_unavailable" || failed.Source != "deterministic" || failed.Reserved || calls.Load() != 0 {
		t.Fatal("model called despite failed durable reservation", failed, err)
	}
	page := readChoiceAudit(t, db)
	if page.ModelCalls.ReservedCalls != 0 || page.ModelCalls.UnreservedOutcomes != 1 || page.ModelBudget.ReviewCallsToday != 0 {
		t.Fatal("failed reservation did not roll back", page)
	}
	if _, err := db.DB.Exec(`DROP TRIGGER reject_review_reservation;
CREATE TRIGGER reject_review_outcome BEFORE INSERT ON audit WHEN NEW.action='model_call'
BEGIN SELECT RAISE(ABORT,'fixture outcome failure'); END`); err != nil {
		t.Fatal(err)
	}
	failed, err = Advise(t.Context(), input, cfg)
	if err != nil || failed.Reason != "audit_failed" || failed.Source != "deterministic" || !failed.Reserved || failed.Ranked[0].ID != "local-one" || calls.Load() != 1 {
		t.Fatal("unaudited model output was used", failed, err)
	}
	if _, err := db.DB.Exec(`DROP TRIGGER reject_review_outcome`); err != nil {
		t.Fatal(err)
	}
	page = readChoiceAudit(t, db)
	if page.ModelCalls.ReservedCalls != 1 || page.ModelCalls.AwaitingOutcome != 1 || page.ModelCalls.ClosedCalls != 0 || page.ModelBudget.ReviewCallsToday != 1 {
		t.Fatal("uncertain outcome was invented or refunded", page)
	}
	denied, err := Advise(t.Context(), input, cfg)
	if err != nil || denied.Reason != "daily_limit" || denied.Reserved || calls.Load() != 1 || gate.Load() {
		t.Fatal("uncertain outcome was retried beyond budget", denied, err)
	}
}

func TestManagedReviewChoicesShareBudgetAcrossFunctions(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("c", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/screen" {
			t.Error("other model task bypassed shared quota")
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[false]"},"finish_reason":"stop"}]}`)
	}))
	defer provider.Close()
	var gate atomic.Bool
	cfg := AdviceConfig{Endpoint: provider.URL + "/screen", Model: "review-local", Timeout: time.Second,
		Managed: &ManagedReviewBudget{Ledger: db, Gate: &gate, Limit: 1}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if result, err := Advise(ctx, reviewAdviceFixture(), cfg); err != nil || result.Reason != "canceled" || result.Reserved || calls.Load() != 0 {
		t.Fatal("pre-canceled request spent quota", result, err)
	}
	if keep, err := ScreenPublishers(t.Context(), cfg, []Publisher{{Repository: "synthetic-publisher", Stars: 1, AgeDays: 1, License: "MIT"}}); err != nil || len(keep) != 1 || keep[0] || calls.Load() != 1 {
		t.Fatal("publisher screening did not complete under durable budget", keep, err)
	}
	cfg.Endpoint = provider.URL + "/rank"
	if result, err := Advise(t.Context(), reviewAdviceFixture(), cfg); err != nil || result.Reason != "daily_limit" || result.Reserved || calls.Load() != 1 {
		t.Fatal("ranking bypassed screening quota", result, err)
	}
	page := readChoiceAudit(t, db)
	if page.ModelCalls.ReservedCalls != 1 || page.ModelCalls.ClosedCalls != 1 || page.ModelCalls.UnreservedOutcomes != 2 || page.ModelBudget.ReviewCallsToday != 1 || len(page.Items) != 3 {
		t.Fatal("cross-function account did not reconcile", page)
	}
	if page.ModelCalls.ReviewSuccessWithExchange != 1 || page.ModelCalls.ReviewSuccessUnproven != 0 {
		t.Fatal("valid provider exchange with explicitly missing usage did not reconcile", page.ModelCalls)
	}
	var receipt map[string]any
	if err := json.Unmarshal([]byte(page.Items[1]["detail"].(string)), &receipt); err != nil || receipt["function"] != "publisher_screen" || receipt["result"] != "success" {
		t.Fatal("incorrect provider outcome function", err)
	}
}
