package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const approvedAdvice = `{
  "version":1,"purpose":"investigation",
  "facts":[
    {"id":"local-event-122","kind":"permission","state":"observed"},
    {"id":"local-event-130","kind":"handoff","state":"missing"}
  ],
  "candidates":[
    {"id":"scenario-ref-a","kind":"verify_denial","facts":["local-event-122"]},
    {"id":"scenario-ref-b","kind":"check_event_gap","facts":["local-event-130"]}
  ]
}`

func TestAdviceKeepsReferencesLocalAndValidatesProviderOrder(t *testing.T) {
	input, err := ParseAdviceInput(strings.NewReader(approvedAdvice))
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := Advise(t.Context(), input, AdviceConfig{})
	if err != nil || baseline.Source != "deterministic" || baseline.Reason != "disabled" ||
		baseline.Ranked[0].ID != "scenario-ref-a" || baseline.Usage != nil || baseline.UsageState != "not_requested" {
		t.Fatalf("offline advice = %+v, %v", baseline, err)
	}
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "" || strings.Contains(string(data), "local-event-") ||
			strings.Contains(string(data), "scenario-ref-") || !strings.Contains(string(data), "check_event_gap") {
			t.Errorf("unexpected provider request: %s %s %s", r.Method, r.URL.Path, data)
		}
		var payload struct {
			MaxCompletionTokens int `json:"max_completion_tokens"`
		}
		if err := json.Unmarshal(data, &payload); err != nil || payload.MaxCompletionTokens != 256 {
			t.Errorf("completion budget = %d, %v", payload.MaxCompletionTokens, err)
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":109,"completion_tokens":8}}`)
	}))
	defer server.Close()
	got, err := Advise(t.Context(), input, AdviceConfig{Endpoint: server.URL + "/v1/chat/completions", Model: "test-model", Timeout: time.Second})
	if err != nil || got.Source != "model" || got.Reason != "ranked" || got.Model != "test-model" ||
		got.Ranked[0].ID != "scenario-ref-b" || got.Ranked[0].Facts[0] != "local-event-130" ||
		got.Usage == nil || got.Usage.CompletionTokens != 8 || got.UsageState != "complete" || requests.Load() != 1 {
		t.Fatalf("ranked advice = %+v, %v; requests=%d", got, err, requests.Load())
	}
}

func TestAdviceFallsBackForUnusableProviderResponse(t *testing.T) {
	input, err := ParseAdviceInput(strings.NewReader(approvedAdvice))
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		reply  string
		reason string
	}{
		"duplication":          {`{"choices":[{"message":{"content":"[1,1]"},"finish_reason":"stop"}]}`, "invalid_response"},
		"null index":           {`{"choices":[{"message":{"content":"[null,1]"},"finish_reason":"stop"}]}`, "invalid_response"},
		"outside approval":     {`{"choices":[{"message":{"content":"[2,0]"},"finish_reason":"stop"}]}`, "invalid_response"},
		"tool call":            {`{"choices":[{"message":{"content":"[1,0]","tool_calls":[{}]},"finish_reason":"stop"}]}`, "invalid_response"},
		"legacy function call": {`{"choices":[{"message":{"content":"[1,0]","function_call":{"name":"unexpected"}},"finish_reason":"stop"}]}`, "invalid_response"},
		"inconsistent tokens":  {`{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":3}}`, "invalid_response"},
		"ambiguous fields":     {`{"choices":[{"message":{"content":"[1,0]","CONTENT":"[1,0]"},"finish_reason":"stop"}]}`, "invalid_response"},
		"budget":               {`{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":257}}`, "budget_exceeded"},
		"excess data":          {strings.Repeat(" ", (16<<10)+1), "invalid_response"},
		"redirect":             {"", "unavailable"},
		"timeout":              {"", "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			var redirected atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/target":
					redirected.Store(true)
				case name == "redirect":
					http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
				case name == "timeout":
					select {
					case <-r.Context().Done():
					case <-time.After(250 * time.Millisecond):
					}
				default:
					_, _ = io.WriteString(w, test.reply)
				}
			}))
			defer server.Close()
			timeout := time.Second
			if name == "timeout" {
				timeout = 30 * time.Millisecond
			}
			got, err := Advise(t.Context(), input, AdviceConfig{Endpoint: server.URL + "/rank", Model: "test", Timeout: timeout})
			if err != nil || got.Source != "deterministic" || got.Reason != test.reason ||
				got.Ranked[0].ID != "scenario-ref-a" || redirected.Load() {
				t.Fatalf("fallback = %+v, %v; redirected=%v", got, err, redirected.Load())
			}
		})
	}
}

func TestAdviceDoesNotImputeMissingTokenCounts(t *testing.T) {
	input, err := ParseAdviceInput(strings.NewReader(approvedAdvice))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}],"usage":{"completion_tokens":8}}`)
	}))
	defer server.Close()
	got, err := Advise(t.Context(), input, AdviceConfig{Endpoint: server.URL + "/rank", Model: "test", Timeout: time.Second})
	if err != nil || got.Source != "model" || got.Usage != nil || got.UsageState != "partial" ||
		got.PartialUsage == nil || got.PartialUsage.PromptTokens != nil || got.PartialUsage.CompletionTokens == nil || *got.PartialUsage.CompletionTokens != 8 {
		t.Fatalf("partial provider usage must not become complete zero-valued accounting: %+v, %v", got, err)
	}
}

func TestAdviceRejectsExternalEndpointsAndUnknownFactReferences(t *testing.T) {
	input, err := ParseAdviceInput(strings.NewReader(approvedAdvice))
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"http://localhost:80/rank", "https://192.0.2.1:8080/rank",
		"http://127.0.0.1/rank", "http://user@127.0.0.1:80/rank", "http://127.0.0.1:80/rank?name=secret"} {
		if _, err := Advise(t.Context(), input, AdviceConfig{Endpoint: address, Model: "test", Timeout: time.Second}); err == nil {
			t.Fatalf("invalid endpoint accepted: %s", address)
		}
	}
	input.Candidates[0].Facts = []string{"invented"}
	if _, err := Advise(t.Context(), input, AdviceConfig{}); err == nil {
		t.Fatal("candidate without a known evidence reference accepted")
	}
	if _, err := ParseAdviceInput(strings.NewReader(approvedAdvice + "{}")); err == nil {
		t.Fatal("second JSON value accepted")
	}
}
