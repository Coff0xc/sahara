package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
)

func TestAssistantServiceCooldown(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			_, _ = io.WriteString(w, "{}")
		case 2:
			w.WriteHeader(504)
		case 3:
			w.WriteHeader(429)
		default:
			w.WriteHeader(403)
		}
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/chat", "assistant-local"
	})
	status := func() llm.ReviewServiceStatus {
		var reply struct {
			Configured bool
			Service    llm.ReviewServiceStatus
		}
		raw := automationRequest(t, f, "GET", "/api/v1/assistant/model", f.admin, nil, 200)
		if json.Unmarshal(raw, &reply) != nil || !reply.Configured || reply.Service.RecentSuccess || strings.Contains(string(raw), provider.URL) {
			t.Fatal("invalid service state", string(raw))
		}
		return reply.Service
	}
	if got := status(); got.State != "closed" || got.LastReason != "" || calls.Load() != 0 {
		t.Fatal(got)
	}
	req := llm.AssistantRequest{Phase: "plan", Language: "en", Question: "Read site", Skills: []string{"site-health"}}
	for _, tc := range []struct {
		code   int
		reason string
	}{
		{502, "invalid_response"}, {504, "timeout"}, {502, "provider_rejected"}, {502, "provider_rejected"}, {503, "circuit_open"},
	} {
		raw := automationRequest(t, f, "POST", "/api/v1/assistant/reason", f.admin, req, tc.code)
		if !strings.Contains(string(raw), `"code":"`+tc.reason+`"`) {
			t.Fatalf("want %s, got %s", tc.reason, raw)
		}
	}
	if got := status(); got.State != "open" || got.LastReason != "provider_rejected" || got.RetryAfter < 1 || got.RetryAfter > 30 || calls.Load() != 4 {
		t.Fatal(got, calls.Load())
	}
	assertStructuredModelAudit(t, f, 4, 5, 1, "assistant_plan", "skipped", "circuit_open")
}

func TestAssistantModelReasoning(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "192.0.2.99") || !strings.Contains(string(raw), "[redacted]") || !strings.Contains(string(raw), "local/org:1") || r.Header.Get("Authorization") != "" {
			t.Error("wrong request or leaked identifier")
		}
		answer := `{"steps":["site-health","node-status"]}`
		switch calls.Add(1) {
		case 2:
			if !strings.Contains(string(raw), "nodes=12 online=8") {
				t.Error("missing summary")
			}
			answer = `{"answer":"Of 12 nodes, 8 report online. Check heartbeat freshness.","citations":["node-status","site-health"]}`
		case 3:
			answer = `{"steps":["swarm-withdraw"]}`
		case 4:
			answer = `{"answer":"Cannot verify.","citations":["audit-review"]}`
		case 5:
			answer = `{"answer":"12 nodes.","citations":["site-health"]}`
		case 6:
			answer = `{"answer":"Review.","citations":["node-status"],"steps":["node-status"]}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": answer}, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL = provider.URL + "/chat"
		c.ReviewModel = "local/org:1"
		c.ReviewAlias = "assistant-local"
	})
	const status = "/api/v1/assistant/model"
	const endpoint = "/api/v1/assistant/reason"
	get := func(token string) []string {
		var state struct {
			Configured bool
			Model      string
			Skills     []string
		}
		raw := automationRequest(t, f, "GET", status, token, nil, 200)
		if json.Unmarshal(raw, &state) != nil || !state.Configured || state.Model != "assistant-local" || strings.Contains(string(raw), provider.URL) {
			t.Fatal("invalid public model status")
		}
		return state.Skills
	}
	if len(get(f.admin)) != 11 {
		t.Fatal("administrator catalog")
	}
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	if ids := get(analyst); slices.Contains(ids, "site-health") || !slices.Contains(ids, "event-search") {
		t.Fatal(ids)
	}
	plan := llm.AssistantRequest{Phase: "plan", Language: "en", Question: "Check heartbeat for 192.0.2.99", Skills: []string{"site-health", "node-status"}}
	synth := plan
	synth.Phase = "synthesize"
	synth.Facts = []llm.AssistantFact{{Skill: "site-health", Summary: "offline=4"}, {Skill: "node-status", Summary: "nodes=12 online=8"}}
	automationRequest(t, f, "POST", endpoint, analyst, plan, 403)
	automationRequest(t, f, "POST", endpoint, f.node, plan, 401)
	invalid := plan
	invalid.Question = "token=private"
	automationRequest(t, f, "POST", endpoint, f.admin, invalid, 422)
	invalid = synth
	invalid.Facts = slices.Clone(synth.Facts)
	invalid.Facts[0].Summary = "offline=4 session_id=10"
	automationRequest(t, f, "POST", endpoint, f.admin, invalid, 422)
	if calls.Load() != 0 {
		t.Fatal("unapproved provider use")
	}
	request := func(req llm.AssistantRequest) llm.AssistantResponse {
		var response llm.AssistantResponse
		raw := automationRequest(t, f, "POST", endpoint, f.admin, req, 200)
		if json.Unmarshal(raw, &response) != nil || response.Model != "assistant-local" || response.CallID == "" {
			t.Fatal("invalid response", string(raw))
		}
		return response
	}
	first := request(plan)
	if !slices.Equal(first.Steps, plan.Skills) || first.Answer != "" {
		t.Fatal(first)
	}
	assertStructuredModelAudit(t, f, 1, 1, 0, "assistant_plan", "success", "accepted")
	last := request(synth)
	if len(last.Steps) != 0 || len(last.Citations) != 2 || last.Answer == "" || last.Verified || last.FactSource != "client_reported" || last.CallID == first.CallID {
		t.Fatal(last)
	}
	assertStructuredModelAudit(t, f, 2, 2, 0, "assistant_synthesize", "success", "accepted")
	var budget struct {
		Calls          int  `json:"review_calls_today"`
		Consistent     bool `json:"review_budget_consistent"`
		Reconciliation struct {
			Reservations int `json:"review_reservations_today"`
		} `json:"model_call_reconciliation"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", "/api/v1/model-audit", f.admin, nil, 200), &budget); err != nil ||
		budget.Calls != 2 || !budget.Consistent || budget.Reconciliation.Reservations != 2 {
		t.Fatal("both phases must count toward the shared review budget", budget, err)
	}
	for _, req := range []llm.AssistantRequest{plan, synth, synth, synth} {
		automationRequest(t, f, "POST", endpoint, f.admin, req, 502)
	}
	assertStructuredModelAudit(t, f, 6, 6, 0, "assistant_synthesize", "failure", "invalid_response")
	var leaked int
	if err := f.server.Store.DB.QueryRow("SELECT COUNT(*) FROM audit WHERE detail LIKE '%heartbeat for%' OR detail LIKE '%nodes=12%' OR detail LIKE '%local/org%'").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatal("request material persisted", err)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE review_usage SET calls=? WHERE id=1", reviewLimit); err != nil {
		t.Fatal(err)
	}
	automationRequest(t, f, "POST", endpoint, f.admin, plan, 429)
	assertStructuredModelAudit(t, f, 6, 7, 1, "assistant_plan", "skipped", "daily_limit")
	if calls.Load() != 6 {
		t.Fatal("replayed or over-budget request")
	}
	f.server.Config.ReviewURL = "https://example.invalid:443/model"
	automationRequest(t, f, "POST", endpoint, f.admin, plan, 503)
	var statusReply struct {
		Configured bool
		Model      string
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", status, f.admin, nil, 200), &statusReply); err != nil || statusReply.Configured || statusReply.Model != "" {
		t.Fatal("non-loopback model exposed", statusReply, err)
	}
}
