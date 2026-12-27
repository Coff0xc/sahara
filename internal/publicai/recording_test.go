package publicai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/sensor"
)

func recordingStats(t *testing.T, s *Server) map[string]int {
	t.Helper()
	for _, address := range []string{"192.0.2.1:4321", "127.0.0.1:4321"} {
		req := httptest.NewRequest("GET", "/_publicai/recording", nil)
		req.RemoteAddr = address
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		if address != "127.0.0.1:4321" {
			if res.Code != 404 {
				t.Fatal("public counter disclosure", res.Code)
			}
			continue
		}
		var stats map[string]int
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &stats) != nil || len(stats) != 4 || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid counters")
		}
		return stats
	}
	return nil
}

func TestRecordingFailsBeforeSuccessOrStreamAndRefunds(t *testing.T) {
	const peer = "192.0.2.1:4321"
	ctx := context.Background()
	key := "sk-sahara-" + strings.Repeat("11", 32)
	for _, failure := range []string{"full", "query_only", "sealing"} {
		t.Run(failure, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.KeyDailyCalls, cfg.IPDailyCalls = 1, 1
			s, sink, rt := fixture(t, cfg, key)
			saved := rt.Config.EvidenceKey
			code, counter := "recording_unavailable", "recording_failed"
			switch failure {
			case "full":
				code, counter = "recording_capacity_reached", "capacity_refused"
				rt.Outbox.Limit = 10
				for range rt.Outbox.Limit {
					o := rt.Observation("192.0.2.1", strings.Repeat("a", 64), "http", "root", nil, "GET", "")
					if err := rt.Outbox.Put(ctx, o); err != nil {
						t.Fatal(err)
					}
				}
			case "query_only":
				rt.Outbox.DB.SetMaxOpenConns(1)
				if _, err := rt.Outbox.DB.Exec("PRAGMA query_only=ON"); err != nil {
					t.Fatal(err)
				}
			case "sealing":
				rt.Config.EvidenceKey = "invalid"
			}
			body := map[string]any{"messages": []map[string]string{{"role": "user", "content": "fixture input"}}, "input": "fixture input", "stream": true}
			for _, path := range []string{"/v1/models", "/v1/models/" + cfg.Model, "/v1/chat/completions", "/v1/responses"} {
				var res *httptest.ResponseRecorder
				if strings.HasPrefix(path, "/v1/models") {
					req := httptest.NewRequest("GET", path, nil)
					req.RemoteAddr = peer
					req.Header.Set("Authorization", "Bearer "+key)
					res = httptest.NewRecorder()
					s.Handler().ServeHTTP(res, req)
				} else {
					res = post(t, s, path, key, body, peer)
				}
				if res.Code != 503 || !strings.Contains(res.Body.String(), code) || res.Header().Get("Retry-After") == "" || strings.Contains(res.Body.String(), "data:") || strings.Contains(res.Body.String(), key) {
					t.Fatalf("%s did not fail closed: %d %s", path, res.Code, res.Body.String())
				}
			}
			if res := post(t, s, "/v1/responses", "unknown", body, peer); res.Code != 401 {
				t.Fatalf("rejected request exposed storage status: %d", res.Code)
			}
			if stats := recordingStats(t, s); stats[counter] != 5 || stats["confirmed"]+stats["queued"] != 0 {
				t.Fatal(stats)
			}
			sink.mu.Lock()
			n := len(sink.observations)
			sink.mu.Unlock()
			if n != 0 {
				t.Fatal("unrecorded event reached sink")
			}
			if _, err := rt.Outbox.DB.Exec("PRAGMA query_only=OFF"); err != nil {
				t.Fatal(err)
			}
			rt.Config.EvidenceKey = saved
			if failure == "full" {
				usage, err := rt.Outbox.Usage(ctx)
				if err != nil || usage.Refused != 5 || usage.Ordinary.Depth != 10 {
					t.Fatal(usage, err)
				}
				if err = rt.Synchronize(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if res := post(t, s, "/v1/responses", key, body, peer); res.Code != 200 {
				t.Fatalf("daily reservation not refunded: %d", res.Code)
			}
			if res := post(t, s, "/v1/responses", key, body, peer); res.Code != 429 {
				t.Fatal("successful request was not charged")
			}
		})
	}
}

func TestRecordingPendingSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	key := "sk-sahara-" + strings.Repeat("11", 32)
	for _, mode := range []string{"limited", "offline", "ollama-limited", "ollama-offline"} {
		t.Run(mode, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.EnableOllama = strings.HasPrefix(mode, "ollama-")
			s, sink, rt := fixture(t, cfg, key)
			saved := rt.Config
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "10"); w.WriteHeader(429) }))
			defer hub.Close()
			if strings.HasSuffix(mode, "offline") {
				hub.Close()
			}
			rt.Config.ControlURL = hub.URL
			path, peer, body := "/v1/responses", "192.0.2.2:1234", map[string]any{"input": "test"}
			if cfg.EnableOllama {
				path, peer, body = "http://127.0.0.1/api/generate", localOllamaPeer, map[string]any{"model": defaultModel, "prompt": "synthetic-only-in-memory"}
			}
			res := post(t, s, path, key, body, peer)
			stats := recordingStats(t, s)
			if res.Code != 200 || stats["queued"] != 1 || stats["confirmed"] != 0 {
				t.Fatal(res.Code, stats)
			}
			batch, err := rt.Outbox.Batch(ctx)
			if err != nil || len(batch) != 1 || batch[0].Evidence == "" {
				t.Fatal("not durably queued", err)
			}
			if cfg.EnableOllama {
				opened, err := decodeEvidence(rt, batch[0].Evidence)
				if err != nil || !strings.Contains(opened, "/api/generate") || strings.Contains(opened, key) || strings.Contains(opened, "synthetic-only-in-memory") {
					t.Fatalf("invalid or unredacted queued observation: %v", err)
				}
			}
			if err = rt.Close(); err != nil {
				t.Fatal(err)
			}
			resumed, err := sensor.NewHTTP(ctx, saved)
			if err != nil {
				t.Fatal(err)
			}
			defer resumed.Close()
			// Advance the test fixture past the recorded Retry-After deadline.
			if _, err = resumed.Outbox.DB.Exec("UPDATE outbox SET available_at=0"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err = resumed.Synchronize(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if n, err := resumed.Outbox.Pending(ctx); err != nil || n != 0 {
				t.Fatal("queue not drained", err)
			}
			sink.mu.Lock()
			defer sink.mu.Unlock()
			if len(sink.observations) != 1 || sink.observations[0].EventID != batch[0].EventID || sink.observations[0].Evidence != batch[0].Evidence {
				t.Fatal("replay changed or duplicated evidence")
			}
		})
	}
}
