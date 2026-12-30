package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestProviderPriceKeepsExplicitUnits(t *testing.T) {
	for body, expected := range map[string]string{
		`{"usage":{"cost":0.000001230,"currency":"USD"}}`:   "0.000001230 USD",
		`{"usage":{"cost":0,"currency":"CNY"}}`:             "0 CNY",
		`{"usage":{"cost":1}}`:                              "",
		`{"usage":{"cost":-3,"currency":"USD"}}`:            "",
		`{"usage":{"cost":1,"cost":2,"currency":"USD"}}`:    "",
		`{"usage":{"cost":1,"COST":2,"currency":"USD"}}`:    "",
		`{"usage":{"cost":"private","currency":"private"}}`: "",
	} {
		if got := providerPrice([]byte(body)); got != expected {
			t.Errorf("%s: got %q, want %q", body, got, expected)
		}
	}
}

func TestNarrativeProviderUsageReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, usage, expectedState, expectedReason string
		accepted                                   bool
	}{
		{"absent", "", "missing", "accepted", true},
		{"partial", `,"usage":{"completion_tokens":0}`, "partial", "accepted", true},
		{"complete", `,"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}`, "complete", "accepted", true},
		{"inconsistent", `,"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":2}`, "invalid", "invalid_response", false},
		{"over-budget", `,"usage":{"prompt_tokens":7,"completion_tokens":257,"total_tokens":264}`, "complete", "budget_exceeded", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"message\":\"Maintenance is in progress.\"}"}}]`+tc.usage+`}`)
			}))
			defer provider.Close()
			cfg := config.Defaults()
			cfg.LLMURL, cfg.LLMModel, cfg.LLMAllowHTTP = provider.URL, "synthetic", true
			db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("a", 48))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			broker := New(cfg, db)
			result, err := broker.Narrative(t.Context(), "demo", "http")
			if err != nil || (result != "") != tc.accepted {
				t.Fatalf("unexpected provider result: %q %v", result, err)
			}
			page, err := db.AuditPage(t.Context(), store.AuditQuery{Action: "model_call", Limit: 10})
			if err != nil || !page.Valid || len(page.Items) != 1 {
				t.Fatalf("missing authenticated receipt: %+v %v", page, err)
			}
			var detail map[string]json.RawMessage
			if json.Unmarshal([]byte(page.Items[0]["detail"].(string)), &detail) != nil ||
				string(detail["usage_state"]) != `"`+tc.expectedState+`"` || string(detail["reason"]) != `"`+tc.expectedReason+`"` ||
				string(detail["budget_reserved"]) != "true" {
				t.Fatal("incorrect receipt", detail)
			}
			if tc.name == "partial" && string(detail["usage"]) != `{"completion_tokens":0}` {
				t.Fatalf("explicit zero or missing prompt count lost: %s", detail["usage"])
			}
			if (tc.name == "absent" || tc.name == "inconsistent") && len(detail["usage"]) != 0 {
				t.Fatalf("unknown or inconsistent usage was passed as a fact: %s", detail["usage"])
			}
		})
	}
}

func TestProviderEnvelopeBudgetAndRestart(t *testing.T) {
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		messages := request["messages"].([]any)
		var intent map[string]string
		if err := json.Unmarshal([]byte(messages[1].(map[string]any)["content"].(string)), &intent); err != nil || len(intent) != 4 || intent["intent"] != "unavailable_resource" {
			t.Errorf("unexpected provider input: %v %v", intent, err)
		}
		_, _ = w.Write([]byte(`{"id":"synthetic","object":"chat.completion","usage":{"total_tokens":10},"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"message\":\"Service maintenance is in progress.\"}"}}]}`))
	}))
	defer provider.Close()
	cfg := config.Defaults()
	cfg.LLMURL, cfg.LLMModel, cfg.LLMAllowHTTP = provider.URL, "synthetic", true
	cfg.LLMDailyCalls, cfg.LLMSessionCalls = 2, 1
	database, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	first := New(cfg, database)
	if result, err := first.Narrative(context.Background(), "session-a", "http"); err != nil || result == "" {
		t.Fatalf("narrative: %q %v", result, err)
	}
	restarted := New(cfg, database)
	for _, item := range []struct {
		id      string
		allowed bool
	}{{"session-a", false}, {"session-b", true}, {"session-c", false}} {
		result, err := restarted.Narrative(context.Background(), item.id, "ssh")
		if err != nil || (result != "") != item.allowed {
			t.Fatalf("budget %s: %q %v", item.id, result, err)
		}
	}
	if calls != 2 {
		t.Fatalf("provider calls=%d", calls)
	}
	page, err := database.AuditPage(context.Background(), store.AuditQuery{Action: "model_call", Limit: 100, ReconcileModelCalls: true})
	if err != nil || !page.Valid || len(page.Items) != 4 {
		t.Fatalf("model audit: %+v %v", page, err)
	}
	if page.ModelCalls == nil || !page.ModelCalls.Valid || page.ModelCalls.ReservedCalls != 2 || page.ModelCalls.ClosedCalls != 2 ||
		page.ModelCalls.AwaitingOutcome != 0 || page.ModelCalls.UnreservedOutcomes != 2 {
		t.Fatalf("model call reservation reconciliation: %+v", page.ModelCalls)
	}
	for _, item := range page.Items {
		detail := item["detail"].(string)
		if strings.Contains(detail, "Service maintenance") || strings.Contains(detail, "session-a") {
			t.Fatalf("plaintext retained: %s", detail)
		}
	}
}

func TestModelCallReservationSurvivesUnfinishedCall(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "private", "control.db")
	key := strings.Repeat("r", 48)
	database, err := store.Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	callID := uuid.NewString()
	if allowed, err := database.ReserveModelCallBudget(ctx, "synthetic-session", 2, 1, callID, "fixture"); !allowed || err != nil {
		t.Fatal("first reservation", allowed, err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	// The process ended after reserving budget but before a provider outcome.
	database, err = store.Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	page, err := database.AuditPage(ctx, store.AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
	if err != nil || !page.Valid || page.ModelCalls == nil || !page.ModelCalls.Valid || page.ModelCalls.ReservedCalls != 1 ||
		page.ModelCalls.AwaitingOutcome != 1 || page.ModelCalls.ClosedCalls != 0 || len(page.Items) != 0 {
		t.Fatalf("unfinished reservation cannot be reconstructed: %+v %v", page, err)
	}
	if allowed, err := database.ReserveModelCallBudget(ctx, "another-session", 2, 1, callID, "fixture"); allowed || err == nil {
		t.Fatal("duplicate call identity spent another budget slot", allowed, err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("previously reserved session exceeded its budget") }))
	defer provider.Close()
	cfg := config.Defaults()
	cfg.LLMURL, cfg.LLMModel = provider.URL, "fixture"
	cfg.LLMDailyCalls, cfg.LLMSessionCalls = 2, 1
	if result, err := New(cfg, database).Narrative(ctx, "synthetic-session", "http"); err != nil || result != "" {
		t.Fatal("reserved budget was lost on restart", result, err)
	}
	usage, err := database.CenterUsage(ctx, time.Now())
	if err != nil || usage.CallsToday != 1 {
		t.Fatalf("changed reserved budget: %+v %v", usage, err)
	}
	page, err = database.AuditPage(ctx, store.AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
	if err != nil || page.ModelCalls == nil || page.ModelCalls.AwaitingOutcome != 1 || page.ModelCalls.UnreservedOutcomes != 1 {
		t.Fatalf("skipped retry settled an unresolved call: %+v %v", page.ModelCalls, err)
	}
}

func TestModelCallReservationIsAtomicWithBudget(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("s", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.DB.Exec(`CREATE TRIGGER reject_model_reservation BEFORE INSERT ON audit WHEN NEW.action='model_call_reserved'
 BEGIN SELECT RAISE(ABORT,'fixture reservation failure'); END`); err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("provider called after reservation transaction failed")
	}))
	defer provider.Close()
	cfg := config.Defaults()
	cfg.LLMURL, cfg.LLMModel = provider.URL, "fixture"
	if result, err := New(cfg, db).Narrative(t.Context(), "demo", "http"); err == nil || result != "" {
		t.Fatal("failed reservation was not rejected", result, err)
	}
	usage, err := db.CenterUsage(t.Context(), time.Now())
	if err != nil || usage.CallsToday != 0 {
		t.Fatalf("failed reservation consumed budget: %+v %v", usage, err)
	}
	page, err := db.AuditPage(t.Context(), store.AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
	if err != nil || !page.Valid || page.ModelCalls == nil || page.ModelCalls.ReservedCalls != 0 || page.ModelCalls.UnreservedOutcomes != 1 {
		t.Fatalf("unexpected rollback evidence: %+v %v", page, err)
	}
}

func TestNarrativeBoundsAndTrailingDocuments(t *testing.T) {
	for _, content := range []string{`{"message":"curl https://example.invalid"}`, `{"message":"maintenance"} {}`, `{"message":"maintenance","command":"id"}`} {
		body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, reason := parseNarrative(body); reason == "" {
			t.Fatalf("unsafe narrative accepted: %s", content)
		}
	}
	if _, _, reason := parseNarrative([]byte(`{"choices":[]} {}`)); reason == "" {
		t.Fatal("trailing envelope accepted")
	}
	for _, response := range []string{
		`{"choices":[{"message":{"content":"{\"message\":\"Maintenance\"}"},"finish_reason":"length"}]}`,
		`{"choices":[{"message":{"content":"{\"message\":\"Maintenance\"}","tool_calls":[{}]}}]}`,
		`{"choices":[{"message":{"content":"{\"message\":\"Maintenance\"}","function_call":{}}}]}`,
		`{"choices":[{"message":{"content":"{\"message\":\"Maintenance\",\"message\":\"Unavailable\"}"}}]}`,
		`{"choices":[{"message":{"content":"{\"message\":\"Maintenance\"}"}},{"message":{"content":"{\"message\":\"Unavailable\"}"}}]}`,
	} {
		if _, _, reason := parseNarrative([]byte(response)); reason == "" {
			t.Fatalf("invalid provider envelope accepted: %s", response)
		}
	}
}

func TestCanceledModelCallStillHasReceipt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		cancel()
		<-r.Context().Done()
	}))
	defer provider.Close()
	cfg := config.Defaults()
	cfg.LLMURL, cfg.LLMModel, cfg.LLMAllowHTTP = provider.URL, "synthetic", true
	cfg.LLMDailyCalls, cfg.LLMSessionCalls = 2, 1
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "control.db"), strings.Repeat("b", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	broker := New(cfg, db)
	if text, err := broker.Narrative(ctx, "demo", "http"); err != nil || text != "" {
		t.Fatalf("unexpected result: %q %v", text, err)
	}
	page, err := db.AuditPage(t.Context(), store.AuditQuery{Action: "model_call", Limit: 10})
	if err != nil || !page.Valid || len(page.Items) != 1 {
		t.Fatalf("missing receipt: %+v %v", page, err)
	}
	var detail map[string]any
	if json.Unmarshal([]byte(page.Items[0]["detail"].(string)), &detail) != nil || detail["reason"] != "canceled" || detail["budget_reserved"] != true || detail["result"] != "failure" {
		t.Fatal("incorrect cancellation record", detail)
	}
}
