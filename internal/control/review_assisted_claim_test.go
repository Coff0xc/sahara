package control

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func writeReviewAnalysis(w http.ResponseWriter, order, ref string, usage any) {
	content := `{"order":` + order + `,"idea":"unclear","path":["` + ref + `"],"alternative":"routine","contrast":["` + ref + `"],"limit":"intent","next":"compare_sessions","at":"` + ref + `"}`
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{
		"message": map[string]string{"content": content}, "finish_reason": "stop"}}, "usage": usage})
}

func TestAssistedReviewParallelSlots(t *testing.T) {
	started, release := make(chan struct{}, 3), make(chan struct{})
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			writeReviewAnalysis(w, "[0,1]", "0:other", nil)
		case <-r.Context().Done():
		}
	}))
	defer provider.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review"
	})
	for slot := 1; slot <= 3; slot++ {
		setReviewLaneRule(t, f, slot, true)
	}
	normalReviewEvidence(t, f, 1)
	peer, err := New(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	done := make(chan error, 1)
	go func() { done <- f.server.reviewBatch(t.Context()) }()
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("two independent slots did not reach the provider concurrently")
		}
	}
	if err := peer.reviewBatch(t.Context()); err != nil || calls.Load() != 2 {
		t.Fatal("peer exceeded shared capacity", calls.Load(), err)
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(DISTINCT slot) FROM review_runs`).Scan(&n); err != nil || n != 3 || calls.Load() != 3 {
		t.Fatal("queued rule did not receive its turn", n, calls.Load(), err)
	}
}

func TestAssistedReviewRequiredDefaultAndFixedTask(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeReviewAnalysis(w, "[0,1]", "0:other", nil)
	}))
	defer provider.Close()
	f := newControlFixture(t)
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"confirm": true, "config": map[string]any{
		"enabled": true, "task": "check_event_gap", "triggers": []string{"visit"},
	}}, 200)
	event := normalReviewEvidence(t, f, 0)
	before := automationTick(t, f)
	if !before.Rule.Config.Assist || len(before.Runs) != 0 || before.Pending == nil || before.Pending.Reason != "model_unconfigured" || before.Pending.Reserved || before.Pending.Sequence <= before.Rule.Cursor {
		t.Fatal("unconfigured review was silently completed", before)
	}
	var overview struct {
		AI struct {
			Blocked int `json:"pending_rules"`
			First   int `json:"first_pending_slot"`
		} `json:"review_ai"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", "/api/v1/overview", f.admin, nil, 200), &overview); err != nil || overview.AI.Blocked != 1 || overview.AI.First != 1 {
		t.Fatal("missing pending overview", overview, err)
	}
	f.server.Config.ReviewURL, f.server.Config.ReviewModel = provider.URL+"/rank", "local-review"
	got := automationTick(t, f)
	if calls.Load() != 1 || got.Pending != nil || len(got.Runs) != 1 || got.Runs[0].Event != event || got.Runs[0].Result.Focus != "check_event_gap" || got.Runs[0].Result.Analysis == nil || !got.Runs[0].Result.Reserved {
		t.Fatal("fixed task did not use model on recovery", got, calls.Load())
	}
	setReviewLaneRule(t, f, 2, false)
	automationRequest(t, f, "PUT", automationURL+"?slot=2", f.admin, map[string]any{"confirm": true, "expected": 1, "config": map[string]any{
		"enabled": true, "task": "check_event_gap", "triggers": []string{"visit"},
	}}, 200)
	states, err := f.server.reviewStates(t.Context())
	if err != nil || reviewAt(states, 2).Config.Assist {
		t.Fatal("legacy edit enabled model calls on a local rule", err)
	}
}

func TestAssistedReviewProcessTakeover(t *testing.T) {
	if dir := os.Getenv("SAHARA_TEST_REVIEW_WORKER_DIR"); dir != "" {
		cfg := config.Defaults()
		cfg.StateDir, cfg.AllowLegacy = dir, false
		cfg.AdminToken, cfg.SensorToken = strings.Repeat("a", 48), strings.Repeat("s", 48)
		cfg.PrivacyKey, cfg.AuditKey = strings.Repeat("p", 48), strings.Repeat("u", 48)
		cfg.ReviewURL, cfg.ReviewModel = os.Getenv("SAHARA_TEST_REVIEW_WORKER_URL"), "local-review"
		worker, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer worker.Close()
		pending := &interruptedClaimReviewRepo{managementRepository: worker.managementStore()}
		worker.management = pending
		if err := worker.reviewBatch(t.Context()); !errors.Is(err, errInterruptedClaimReview) {
			t.Fatal("worker did not reach batch commit", err)
		}
		b := pending.Batch
		if b.Claim == nil || !b.Claim.Assist || b.Pending == nil || len(b.Completed) != 0 {
			t.Fatal("missing assisted batch")
		}
		var event string
		if err := worker.Store.DB.QueryRow("SELECT source_id FROM siem_offsets WHERE sequence=?", b.Pending.Sequence).Scan(&event); err != nil {
			t.Fatal(err)
		}
		ctx := store.WithReviewExecution(t.Context(), *b.Claim, b.Scope, b.Pending.Sequence, event)
		if ok, err := worker.Store.ReserveReviewModelCallBudget(ctx, 1, 2, reviewLimit, uuid.NewString(), cfg.ReviewModel, "review_rank"); ok || !errors.Is(err, store.ErrReviewClaimStale) {
			t.Fatal("live owner could reserve a second call for the same event", err)
		}
		b.Claim = nil
		if err := worker.Store.CommitReviewBatch(t.Context(), b); !errors.Is(err, store.ErrReviewVersion) {
			t.Fatal("assisted batch committed without its claim", err)
		}
		return
	}
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review"
	})
	rule := reviewRule{Enabled: true, Assist: true, Triggers: []string{"visit"}, DailyCap: 2}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"confirm": true, "config": rule}, 200)
	normalReviewEvidence(t, f, 1)
	db := f.server.Store.DB
	// Simulate loss of the outcome after actual HTTP dispatch.
	if _, err := db.Exec(`CREATE TRIGGER lose_outcome BEFORE INSERT ON audit WHEN NEW.action='model_call'
 BEGIN SELECT RAISE(ABORT,'outcome unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAssistedReviewProcessTakeover$")
	cmd.Env = append(os.Environ(), "SAHARA_TEST_REVIEW_WORKER_DIR="+f.config.StateDir, "SAHARA_TEST_REVIEW_WORKER_URL="+f.config.ReviewURL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child worker: %v %s", err, out)
	}
	if _, err := db.Exec("DROP TRIGGER lose_outcome"); err != nil {
		t.Fatal(err)
	}
	if got := automationTick(t, f); len(got.Runs) != 0 || calls.Load() != 1 {
		t.Fatal("live owner was bypassed", got.Runs, calls.Load())
	}
	var sequence int64
	var id string
	if err := db.QueryRow(`SELECT json_extract(detail,'$.review_sequence'), json_extract(detail,'$.call_id')
 FROM audit WHERE action='model_call_reserved'`).Scan(&sequence, &id); err != nil {
		t.Fatal(err)
	}
	// Advance just the test lease to its expiry without a 25-second sleep.
	if _, err := db.Exec("UPDATE review_readonly_claims SET expires_ms=1 WHERE slot=1"); err != nil {
		t.Fatal(err)
	}
	got := automationTick(t, f)
	if len(got.Runs) != 0 || got.Rule.Cursor != sequence-1 || got.Pending == nil || got.Pending.Sequence != sequence || calls.Load() != 1 {
		t.Fatal("takeover replayed or lost reserved work", got, calls.Load())
	}
	r := got.Pending
	if !r.Reserved || r.CallID != id || r.Retryable || r.Reason != "prior_result_unavailable" {
		t.Fatal("uncertain reservation was misrepresented", r)
	}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"expected": 1, "confirm": true, "retry_sequence": sequence, "retry_call_id": id}, 409)
	var global, local, outcomes, generation int
	if err := db.QueryRow(`SELECT u.calls,b.calls,(SELECT COUNT(*) FROM audit WHERE action='model_call'),c.generation
 FROM review_usage u,review_budget b,review_readonly_claims c WHERE b.slot=1 AND c.slot=1`).Scan(&global, &local, &outcomes, &generation); err != nil || global != 1 || local != 1 || outcomes != 0 || generation != 2 {
		t.Fatal("invalid accounting after takeover", global, local, outcomes, generation, err)
	}
	if ok, err := f.server.Store.ReserveReviewModelCallBudget(t.Context(), 1, 2, reviewLimit, uuid.NewString(), "local-review", "review_rank"); ok || !errors.Is(err, store.ErrReviewClaimStale) {
		t.Fatal("unclaimed automatic call admitted", err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); !ok || err != nil {
		t.Fatal("invalid audit after takeover", err)
	}
}
