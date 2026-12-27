package publicai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestModelDetailSharesListLimitsAndRedaction(t *testing.T) {
	key := "sk-sahara-" + strings.Repeat("ab", 32)
	cfg := DefaultConfig()
	cfg.ModelListPerMin = 3
	s, sink, runtime := fixture(t, cfg, key)
	const untrusted = "untrusted-client-input"
	for _, tc := range []struct {
		path       string
		credential string
		status     int
	}{
		{"/v1/models/" + untrusted, "", 401},
		{"/v1/models", key, 200},
		{"/v1/models/" + cfg.Model, key, 200},
		{"/v1/models/" + untrusted, key, 404},
		{"/v1/models/" + cfg.Model, key, 429},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("Authorization", "Bearer "+tc.credential)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tc.status || strings.Contains(w.Body.String(), untrusted) {
			t.Fatalf("response %d, want %d: %s", w.Code, tc.status, w.Body.String())
		}
		if tc.status == 200 && tc.path != "/v1/models" {
			var model struct{ ID, Object string }
			if json.Unmarshal(w.Body.Bytes(), &model) != nil || model.Object != "model" || model.ID != cfg.Model {
				t.Fatal("model details disagree with listing")
			}
		}
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.observations) != 5 {
		t.Fatalf("record count %d", len(sink.observations))
	}
	for _, event := range sink.observations {
		opened, err := decodeEvidence(runtime, event.Evidence)
		if err != nil || event.Method != "GET" || strings.Contains(opened, untrusted) {
			t.Fatalf("unbounded detail in evidence or incorrect method: %v", err)
		}
	}
}

func TestResponsesStreamMatchesJSONAndBudget(t *testing.T) {
	key := "sk-sahara-" + strings.Repeat("ca", 32)
	cfg := DefaultConfig()
	cfg.KeyDailyCalls = 2
	s, _, _ := fixture(t, cfg, key)
	send := func(stream bool) *httptest.ResponseRecorder {
		return post(t, s, "/v1/responses", key, map[string]any{"input": "private-text-never-echo", "stream": stream}, "203.0.113.10:1234")
	}
	plain := send(false)
	stream := send(true)
	if plain.Code != 200 || stream.Code != 200 || stream.Header().Get("Content-Type") != "text/event-stream" ||
		strings.Contains(stream.Body.String(), "private-text-never-echo") || strings.Contains(stream.Body.String(), "[DONE]") {
		t.Fatalf("unexpected stream response %d", stream.Code)
	}
	type output struct {
		ID      string
		Content []struct{ Text string }
	}
	type response struct {
		ID, Status string
		Usage      map[string]any
		Output     []output
	}
	var reference response
	if json.Unmarshal(plain.Body.Bytes(), &reference) != nil || len(reference.Output) != 1 || len(reference.Output[0].Content) != 1 {
		t.Fatal("missing reference output")
	}
	order := []string{"response.created", "response.in_progress", "response.output_item.added", "response.content_part.added", "response.output_text.delta", "response.output_text.done", "response.content_part.done", "response.output_item.done", "response.completed"}
	frames := strings.Split(strings.TrimSuffix(stream.Body.String(), "\n\n"), "\n\n")
	if len(frames) != len(order) {
		t.Fatalf("frames=%d", len(frames))
	}
	var id, itemID, text string
	for i, frame := range frames {
		var event struct {
			Type, Delta, Text string
			Sequence          *int `json:"sequence_number"`
			Response          response
			Item              output
			ItemID            string `json:"item_id"`
		}
		name, raw, ok := strings.Cut(frame, "\ndata: ")
		if !ok || name != "event: "+order[i] || json.Unmarshal([]byte(raw), &event) != nil || event.Type != order[i] || event.Sequence == nil || *event.Sequence != i {
			t.Fatalf("malformed frame %d: %s", i, frame)
		}
		switch event.Type {
		case "response.created":
			id = event.Response.ID
			if id == "" || event.Response.Status != "in_progress" || len(event.Response.Output) != 0 {
				t.Fatal("initial response")
			}
		case "response.output_item.added":
			itemID = event.Item.ID
			if itemID == "" {
				t.Fatal("missing item ID")
			}
		case "response.output_text.delta":
			text += event.Delta
		case "response.output_text.done":
			if event.Text != text || event.ItemID != itemID {
				t.Fatal("delta mismatch")
			}
		case "response.completed":
			final := event.Response
			if final.ID != id || final.Status != "completed" || len(final.Output) != 1 || final.Output[0].ID != itemID ||
				len(final.Output[0].Content) != 1 || final.Output[0].Content[0].Text != text ||
				reference.Output[0].Content[0].Text != text || mustJSON(reference.Usage) != mustJSON(final.Usage) {
				t.Fatal("final result did not match the streamed message and JSON response")
			}
		}
	}
	if rejected := send(true); rejected.Code != 429 || strings.Contains(rejected.Body.String(), "data:") {
		t.Fatal("stream did not consume the shared quota")
	}
}

type interruptedStream struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
	writes int
}

func (w *interruptedStream) Write(data []byte) (int, error) {
	w.writes++
	if w.cancel == nil {
		return 0, errors.New("client disconnected")
	}
	n, err := w.ResponseRecorder.Write(data)
	w.cancel()
	return n, err
}

func TestStreamInterruptionStopsEmissionAndPreservesAcceptedCharge(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
		for _, mode := range []string{"cancel", "error"} {
			t.Run(path+"/"+mode, func(t *testing.T) {
				key := "sk-sahara-" + strings.Repeat("fe", 32)
				cfg := DefaultConfig()
				cfg.KeyDailyCalls = 1
				s, _, _ := fixture(t, cfg, key)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				raw := `{"stream":true,"input":"hello","messages":[{"role":"user","content":"hello"}]}`
				r := httptest.NewRequest("POST", path, strings.NewReader(raw)).WithContext(ctx)
				r.Header.Set("Authorization", "Bearer "+key)
				w := &interruptedStream{ResponseRecorder: httptest.NewRecorder()}
				if mode == "cancel" {
					w.cancel = cancel
				}
				s.Handler().ServeHTTP(w, r)
				if w.writes != 1 || strings.Contains(w.Body.String(), "[DONE]") || strings.Contains(w.Body.String(), "response.completed") {
					t.Fatalf("writes=%d body=%q", w.writes, w.Body.String())
				}
				if stats := recordingStats(t, s); stats["confirmed"] != 1 {
					t.Fatalf("missing accepted request: %v", stats)
				}
				if reply := post(t, s, "/v1/responses", key, map[string]any{"input": "x"}, "203.0.113.19:1234"); reply.Code != http.StatusTooManyRequests {
					t.Fatal("cancel refunded a recorded operation")
				}
			})
		}
	}
}

func TestStreamOptionValidationAndUsage(t *testing.T) {
	key := "sk-sahara-" + strings.Repeat("ed", 32)
	cfg := DefaultConfig()
	cfg.KeyDailyCalls = 1
	server, _, _ := fixture(t, cfg, key)
	base := map[string]any{"messages": []any{map[string]string{"role": "user", "content": "hello"}}, "stream": true}
	send := func() *httptest.ResponseRecorder {
		return post(t, server, "/v1/chat/completions", key, base, "192.0.2.22:1234")
	}
	for _, invalid := range []any{nil, "true", map[string]any{"include_usage": "yes"}} {
		base["stream_options"] = invalid
		if reply := send(); reply.Code != 400 || strings.Contains(reply.Body.String(), "data: ") {
			t.Fatal("invalid stream options accepted")
		}
	}
	base["stream_options"] = map[string]bool{"include_usage": false}
	if reply := send(); reply.Code != 200 || strings.Contains(reply.Body.String(), `"usage"`) || strings.Count(reply.Body.String(), "[DONE]") != 1 {
		t.Fatal("usage opt-out did not produce a normal stream")
	}
}

func TestAIHardLimitsDoNotEvictActiveCounters(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, _, _ := fixture(t, Config{IPDailyCalls: 1, Now: func() time.Time { return now }}, "")
	fillDailyBudget(t, s, maxBudgetSubjects-3)
	ctx := t.Context()
	if _, err := s.reserve(ctx, "one", "0", 1); err != nil {
		t.Fatal(err)
	}
	r, err := s.reserve(ctx, "one", "1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserve(ctx, "one", "new", 1); !errors.Is(err, errQuota) {
		t.Fatal("accepted beyond limit")
	}
	if _, err := s.reserve(ctx, "one", "0", 1); !errors.Is(err, errQuota) {
		t.Fatal("lost a live quota")
	}
	if err := s.budget.refund(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserve(ctx, "one", "new", 1); err != nil {
		t.Fatal("refunded slot was not released")
	}
	now = now.AddDate(0, 0, 1)
	var count int
	if _, err := s.reserve(ctx, "one", "0", 1); err != nil || s.budget.db.QueryRow("SELECT COUNT(*) FROM budget_daily").Scan(&count) != nil || count != 2 {
		t.Fatal("daily rollover")
	}
}

func fillDailyBudget(t *testing.T, s *Server, n int) {
	t.Helper()
	_, err := s.budget.db.Exec(`WITH RECURSIVE rows(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM rows WHERE i<?)
 INSERT INTO budget_daily SELECT printf('%064x',i),'ip',1,1 FROM rows`, n)
	if err != nil {
		t.Fatal(err)
	}
}
