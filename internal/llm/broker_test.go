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

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestProviderPriceKeepsExplicitUnits(t *testing.T) {
	for body, expected := range map[string]string{
		`{"usage":{"cost":0.000001230,"currency":"USD"}}`:   "0.000001230 USD",
		`{"usage":{"cost":0,"currency":"CNY"}}`:             "0 CNY",
		`{"usage":{"cost":1}}`:                              "",
		`{"usage":{"cost":-3,"currency":"USD"}}`:            "",
		`{"usage":{"cost":1,"cost":2,"currency":"USD"}}`:    "",
		`{"usage":{"cost":"private","currency":"private"}}`: "",
	} {
		if got := providerPrice([]byte(body)); got != expected {
			t.Errorf("%s: got %q, want %q", body, got, expected)
		}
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
	page, err := database.AuditPage(context.Background(), store.AuditQuery{Action: "model_call", Limit: 100})
	if err != nil || !page.Valid || len(page.Items) != 4 {
		t.Fatalf("model audit: %+v %v", page, err)
	}
	for _, item := range page.Items {
		detail := item["detail"].(string)
		if strings.Contains(detail, "Service maintenance") || strings.Contains(detail, "session-a") {
			t.Fatalf("plaintext retained: %s", detail)
		}
	}
}

func TestNarrativeBoundsAndTrailingDocuments(t *testing.T) {
	for _, content := range []string{`{"message":"curl https://example.invalid"}`, `{"message":"maintenance"} {}`, `{"message":"maintenance","command":"id"}`} {
		body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseNarrative(body); err == nil {
			t.Fatalf("unsafe narrative accepted: %s", content)
		}
	}
	if _, err := parseNarrative([]byte(`{"choices":[]} {}`)); err == nil {
		t.Fatal("trailing envelope accepted")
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
