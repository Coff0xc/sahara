package publicai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
)

func TestEmbeddingsSharePersistentBudgetsAndFailClosed(t *testing.T) {
	const marker = "test-only-never-record-this"
	for _, endpoint := range []string{"/v1/embeddings", "http://127.0.0.1/api/embed"} {
		t.Run(strings.TrimPrefix(endpoint, "http://127.0.0.1"), func(t *testing.T) {
			cfg := ollamaConfig()
			cfg.KeyDailyCalls, cfg.IPDailyCalls = 1, 1
			s, sink, rt := fixture(t, cfg, ollamaTestKey)
			input := map[string]any{"input": []string{marker, "second"}, "model": defaultModel}
			secret := rt.Config.EvidenceKey
			rt.Config.EvidenceKey = "invalid"
			if w := post(t, s, endpoint, ollamaTestKey, input, localOllamaPeer); w.Code != 503 || !strings.Contains(w.Body.String(), "recording_unavailable") || strings.Contains(w.Body.String(), "embedding") {
				t.Fatal("successful response without evidence", w.Code)
			}
			rt.Config.EvidenceKey = secret
			if _, err := s.budget.db.Exec("PRAGMA query_only=ON"); err != nil {
				t.Fatal(err)
			}
			if w := post(t, s, endpoint, ollamaTestKey, input, localOllamaPeer); w.Code != 503 || !strings.Contains(w.Body.String(), "budget_unavailable") {
				t.Fatal(w.Code)
			}
			if _, err := s.budget.db.Exec("PRAGMA query_only=OFF"); err != nil {
				t.Fatal(err)
			}
			if w := post(t, s, endpoint, ollamaTestKey, input, localOllamaPeer); w.Code != 200 || strings.Contains(w.Body.String(), marker) || !strings.Contains(w.Body.String(), "embedding") {
				t.Fatal("budget was not refunded", w.Code)
			}
			sink.mu.Lock()
			events := append(sink.observations[:0:0], sink.observations...)
			sink.mu.Unlock()
			if len(events) == 0 {
				t.Fatal("missing events")
			}
			for i, item := range events {
				rec, err := evidence.Open(secret, item.Evidence)
				plain, _ := json.Marshal(rec)
				if err != nil || strings.Contains(string(plain), marker) || strings.Contains(string(plain), ollamaTestKey) {
					t.Fatal("unexpected embedding evidence", i)
				}
				if i == len(events)-1 && (!strings.Contains(rec.Summary, "inference_requested messages=2") || !strings.Contains(rec.Summary, strings.TrimPrefix(endpoint, "http://127.0.0.1"))) {
					t.Fatal("missing operation or count")
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			next, err := New(rt, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			for _, path := range []string{"/v1/responses", "/v1/embeddings", "http://127.0.0.1/api/embed"} {
				if w := post(t, next, path, ollamaTestKey, input, localOllamaPeer); w.Code != 429 || !strings.Contains(w.Body.String(), "insufficient_quota") {
					t.Fatal("quota bypass", w.Code)
				}
			}
		})
	}
}

func TestEmbeddingsInputLimitsAndCancellation(t *testing.T) {
	cfg := ollamaConfig()
	cfg.KeyDailyTokens = 15
	s, _, _ := fixture(t, cfg, ollamaTestKey)
	for _, endpoint := range []string{"/v1/embeddings", "http://127.0.0.1/api/embed"} {
		for _, bad := range []map[string]any{
			{"input": "x"}, {"model": defaultModel, "input": []any{1}}, {"model": defaultModel, "input": "x", "dimensions": 128},
			{"model": defaultModel, "input": "private", "stream": true}, {"model": defaultModel, "input": strings.Repeat("z", 8193)},
		} {
			if w := post(t, s, endpoint, ollamaTestKey, bad, localOllamaPeer); w.Code != 400 {
				t.Fatal(endpoint, w.Code)
			}
		}
		if w := post(t, s, endpoint, ollamaTestKey, map[string]any{"model": defaultModel, "input": []string{"x", "y"}}, localOllamaPeer); w.Code != 429 {
			t.Fatal("batch undercharged", endpoint, w.Code)
		}
		if w := post(t, s, endpoint, ollamaTestKey, map[string]any{"model": "private-demo", "input": "x"}, localOllamaPeer); w.Code != 404 || strings.Contains(w.Body.String(), "private-demo") {
			t.Fatal("model name exposed", w.Code)
		}
	}
	cfg = ollamaConfig()
	cfg.KeyDailyCalls = 1
	cfg.LatencyMedian = time.Second
	cfg.LatencySigma = 0
	held, _, _ := fixture(t, cfg, ollamaTestKey)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"northstar-assistant-v1","input":"sample"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ollamaTestKey)
	req.RemoteAddr = localOllamaPeer
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); held.Handler().ServeHTTP(w, req) }()
	deadline := time.Now().Add(2 * time.Second)
	for held.acceptedCenter.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if w.Body.Len() != 0 || held.acceptedCenter.Load() != 1 {
		t.Fatal("cancelled embedding emitted")
	}
	if next := post(t, held, "/v1/responses", ollamaTestKey, map[string]any{"input": "x"}, localOllamaPeer); next.Code != 429 {
		t.Fatal("cancelled admitted request lost its charge", next.Code)
	}
}
