package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestReviewGatewayConfiguration(t *testing.T) {
	const base = "TRAP_REVIEW_URL=http://[::1]:11434/v1/chat/completions\nTRAP_REVIEW_MODEL=team/local-2.5:7b-q4_K_M\n"
	dir := t.TempDir()
	load := func(data string) (config.Config, error) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return config.LoadDirectory(dir)
	}
	c, err := load(base + "TRAP_REVIEW_KEY=fixture-only\nTRAP_REVIEW_TIMEOUT=1.25\n")
	if err != nil || !ReviewConfigured(c) {
		t.Fatal(err)
	}
	cfg := NewAdviceConfig(c, 3*time.Second, nil)
	if cfg.Validate() != nil || cfg.Timeout != 1250*time.Millisecond || cfg.key != "fixture-only" || cfg.gatewayModel() != c.ReviewModel || !adviceID.MatchString(cfg.Model) || cfg.Model == c.ReviewModel {
		t.Fatal("gateway config or alias not resolved")
	}
	if shorter := NewAdviceConfig(c, time.Second, nil); shorter.Timeout != time.Second || shorter.Model != cfg.Model {
		t.Fatal("caller ceiling or stable audit alias lost")
	}
	for raw, want := range map[string]time.Duration{"": 60 * time.Second, "0.001": time.Millisecond, "30.1": 30100 * time.Millisecond, "120": 120 * time.Second} {
		data := base
		if raw != "" {
			data += "TRAP_REVIEW_TIMEOUT=" + raw
		}
		settings, err := load(data)
		if err != nil {
			t.Fatal(err)
		}
		managed := NewAdviceConfig(settings, settings.ReviewCallTimeout(), &ManagedReviewBudget{})
		if managed.Validate() != nil || managed.Timeout != want {
			t.Fatalf("managed timeout %q: got %v, want %v", raw, managed.Timeout, want)
		}
		managed.Managed = nil
		if want > 30*time.Second && managed.Validate() == nil {
			t.Fatal("standalone timeout limit was widened")
		}
	}
	raw, _ := json.Marshal(cfg)
	if strings.Contains(string(raw), c.ReviewKey) || strings.Contains(string(raw), c.ReviewModel) || strings.Contains(string(raw), c.ReviewURL) {
		t.Fatal("leaked private gateway configuration")
	}
	for _, data := range []string{
		"TRAP_REVIEW_MODEL=local", "TRAP_REVIEW_KEY=fixture-only", "TRAP_REVIEW_URL=http://127.0.0.1:80/path",
		base + "TRAP_REVIEW_TIMEOUT=NaN", base + "TRAP_REVIEW_TIMEOUT=0", base + "TRAP_REVIEW_TIMEOUT=120.1",
		base + "TRAP_REVIEW_ALIAS=bad/alias", base + "TRAP_REVIEW_KEY=fixture-only secret",
		strings.Replace(base, "team/", "../", 1), strings.Replace(base, "team/", "https://", 1),
		strings.Replace(base, "[::1]", "fixture-only@127.0.0.1", 1),
		strings.Replace(base, "[::1]", "localhost", 1), strings.Replace(base, "[::1]", "192.0.2.4", 1),
		strings.Replace(base, ":11434", ":0", 1), strings.Replace(base, ":11434", ":65536", 1),
		strings.Replace(base, "/v1/", "/v1/?fixture-only", 1),
	} {
		if _, err := load(data); err == nil || strings.Contains(err.Error(), "fixture-only") {
			t.Fatal("invalid config accepted or secret in diagnostics")
		}
	}
	c = config.Defaults()
	if ReviewConfigured(c) {
		t.Fatal("empty gateway reported as configured")
	}
	cfg = NewAdviceConfig(c, time.Second, nil)
	cfg.RequireAnalysis = true
	event := []ReviewEvent{{ID: "row", Created: 1}}
	if got, _ := ReviewActivity(t.Context(), event, "http", nil, cfg); got.Reason != "model_unconfigured" || got.Reserved {
		t.Fatal(got)
	}
	c.ReviewModel = "incomplete"
	if ReviewConfigured(c) {
		t.Fatal("partial gateway reported as configured")
	}
	if got, _ := ReviewActivity(t.Context(), event, "http", nil, NewAdviceConfig(c, time.Second, nil)); got.Reason != "invalid_config" || got.Reserved {
		t.Fatal(got)
	}
}

func TestReviewRequiredAnalysisAndGatewayReceipts(t *testing.T) {
	const answer = `{"order":[1,0],"idea":"unclear","path":["0:other"],"alternative":"routine","contrast":["0:other"],"limit":"intent","next":"compare_sessions","at":"0:other"}`
	c := config.Config{ReviewModel: "team/review-2.5:7b", ReviewAlias: "local-review", ReviewKey: "dedicated-test-key", LLMKey: "unrelated-test-key"}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer "+c.ReviewKey || !strings.Contains(string(raw), c.ReviewModel) || !strings.Contains(string(raw), "0:other") {
			t.Error("missing independent authorization, model ID or evidence")
		}
		for _, private := range []string{c.ReviewKey, c.ReviewAlias, c.LLMKey, "private-row", "private-signal"} {
			if strings.Contains(string(raw), private) {
				t.Error("private data reached gateway payload")
			}
		}
		content := answer
		switch calls.Add(1) {
		case 1:
			content = "[1,0]"
		case 2:
			content = strings.Replace(answer, "0:other", "0:handoff", 1)
		case 3:
			content = strings.Replace(answer, "compare_sessions", "execute", 1)
		case 4:
			w.WriteHeader(http.StatusTooManyRequests)
			return
		case 5:
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}, "finish_reason": "stop"}}})
	}))
	defer srv.Close()
	c.ReviewURL = srv.URL + "/chat"
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("s", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := NewAdviceConfig(c, 3*time.Second, &ManagedReviewBudget{Ledger: db, Gate: &atomic.Bool{}, Slot: 1, RuleCap: 6, Limit: 6})
	cfg.RequireAnalysis = true
	for _, reason := range []string{"invalid_response", "invalid_response", "invalid_response", "budget_exceeded", "timeout", "ranked", "daily_limit"} {
		got, err := ReviewActivity(t.Context(), []ReviewEvent{{ID: "private-row", Created: 123, Signals: []string{"private-signal"}}}, "http", nil, cfg)
		if err != nil || got.Reason != reason || got.CallID == "" || got.Reserved != (reason != "daily_limit") {
			t.Fatalf("%s: %+v %v", reason, got, err)
		}
		if reason == "ranked" {
			if got.Source != "model" || got.Analysis == nil || got.Analysis.Primary.Evidence[0].Event != "private-row" || got.Analysis.Alternative.Evidence[0].Cue != "other" || got.Analysis.Next != "compare_sessions" {
				t.Fatal(got)
			}
		} else if got.Source != "deterministic" || got.Analysis != nil || got.Tasks[0] != got.Baseline {
			t.Fatal(got)
		}
	}
	page := readChoiceAudit(t, db)
	if calls.Load() != 6 || page.ModelCalls.ClosedCalls != 6 || page.ModelCalls.ReviewSuccessWithExchange != 1 || page.ModelCalls.UnreservedOutcomes != 1 {
		t.Fatal("analysis acceptance and reservations disagree")
	}
	for _, item := range page.Items {
		detail := item["detail"].(string)
		if !strings.Contains(detail, c.ReviewAlias) || strings.Contains(detail, c.ReviewModel) || strings.Contains(detail, c.ReviewKey) || strings.Contains(detail, "private-row") {
			t.Fatal("unexpected gateway audit identity or private data")
		}
	}
}

func TestReviewCrossProtocolReferences(t *testing.T) {
	events := []ReviewEvent{{"private-row1", 10, []string{"handoff_ssh_joined"}}, {"private-row2", 13, []string{"verified_handoff", "handoff_review_complete", "handoff_mcp_joined"}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&request) != nil || len(request.Messages) != 2 {
			t.Error("invalid gateway request")
			return
		}
		payload := request.Messages[1].Content
		if !strings.Contains(payload, `"sequence":[{"gap":"start","refs":["0:handoff"]},{"gap":"under1m","link":"verified","refs":["1:handoff"]}]`) || strings.Contains(payload, "private") || strings.Contains(payload, "ssh") || strings.Contains(payload, "mcp") || strings.Contains(payload, "verified_handoff") {
			t.Error("handoff context lost or local data disclosed")
		}
		content := `{"order":[0,1],"idea":"reuse","path":["0:handoff","1:handoff"],"alternative":"routine","contrast":["1:handoff"],"limit":"identity","next":"check_history","at":"1:handoff"}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}, "finish_reason": "stop"}}})
	}))
	defer srv.Close()
	got, err := ReviewActivity(t.Context(), events, "http", nil, AdviceConfig{Endpoint: srv.URL + "/chat", Model: "local", Timeout: time.Second, RequireAnalysis: true})
	if err != nil || got.Analysis == nil || got.Analysis.At != 1 || got.Analysis.Primary.Evidence[1].Event != "private-row2" || got.Analysis.Primary.Evidence[1].Gap != "under1m" {
		t.Fatal(got, err)
	}
}
