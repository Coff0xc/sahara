package aidecoy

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

func TestResponseTextScopeAndStream(t *testing.T) {
	h, _, rec, b, keys := fixture(t)
	h.config.ExcerptBytes = MaxExcerptBytes
	const input = `{"model":"model-1","instructions":"private-demo","input":[{"role":"user","content":"private-demo"},{"role":"developer","content":[{"type":"input_text","text":"private-demo"}]}],"stream":true}`
	w := request(h, "POST", "/v1/responses", keys[0], input)
	if w.Code != 200 || !w.Flushed || strings.Contains(w.Body.String(), "private-demo") || strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal(w.Code)
	}
	var seq int
	for block := range strings.SplitSeq(strings.TrimSpace(w.Body.String()), "\n\n") {
		first, data, ok := strings.Cut(block, "\ndata: ")
		var item struct {
			Type string
			Seq  int `json:"sequence_number"`
		}
		if !ok || json.Unmarshal([]byte(data), &item) != nil || item.Seq != seq || first != "event: "+item.Type {
			t.Fatal("invalid event", seq)
		}
		if seq == 0 && item.Type != "response.created" || seq == 8 && item.Type != "response.completed" {
			t.Fatal("invalid boundary", seq)
		}
		seq++
	}
	if seq != 9 || len(rec.events) != 1 {
		t.Fatal(seq)
	}
	e := rec.events[0]
	if e.API != ResponsesAPI || e.MessageCount != 2 || !e.Stream || e.Excerpt != "" || e.UserAgent != "" || e.CredentialID != b.Credentials[0].ID || e.PlacementID != b.Credentials[0].PlacementID {
		t.Fatal("bad independent event")
	}
	for _, path := range []string{"/v1/responses", "/v1/embeddings"} {
		bad := request(h, "POST", path, keys[0], `{"model":"unknown-model","input":"private-demo"}`)
		last := rec.events[len(rec.events)-1]
		if bad.Code != 404 || !strings.HasPrefix(last.RequestModel, "sha256:") || last.Outcome != "model_not_found" || strings.Contains(bad.Body.String(), "unknown-model") {
			t.Fatal("failed model redaction")
		}
		for _, raw := range []string{
			`{"model":"model-1","input":"x","input":"y"}`,
			`{"model":"model-1","input":[]}`,
			`{"model":"model-1","input":"x","stream":null}`,
			`{"model":"model-1","input":"x","background":true}`,
			`{"model":"model-1","input":"x","store":true}`,
			`{"model":"model-1","input":"x","tools":[{}]}`,
			`{"model":"model-1","input":"x","previous_response_id":"earlier"}`,
			`{"model":"model-1","input":"x","base_url":"https://fixture.invalid/"}`,
			`{"model":"model-1","input":[{"role":"user","content":[{"type":"input_file","file_id":"no"}]}]}`,
		} {
			if w := request(h, "POST", path, keys[0], raw); w.Code != 400 {
				t.Fatal(path, w.Code)
			}
		}
		if w := request(h, "GET", path, keys[0], ""); w.Code != 405 {
			t.Fatal(w.Code)
		}
		if w := request(h, "POST", path, "", "{}"); w.Code != 401 {
			t.Fatal(w.Code)
		}
		if w := request(h, "POST", path, keys[0], strings.Repeat("x", int(h.config.MaxBodyBytes)+1)); w.Code != 413 {
			t.Fatal(w.Code)
		}
	}
	if len(rec.events) != 3 {
		t.Fatal("malformed or unsupported input entered journal")
	}
}

func TestResponseInterruptionAndCapacity(t *testing.T) {
	const body = `{"model":"model-1","input":"local test","stream":true}`
	for _, mode := range []string{"cancel", "expire", "revoke"} {
		h, reg, rec, b, keys := fixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequestWithContext(ctx, "POST", "/v1/responses", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+keys[0])
		req.Header.Set("Content-Type", "application/json")
		interrupt := cancel
		if mode == "revoke" {
			interrupt = func() { reg.Revoke(b.Credentials[0].ID, h.config.Now()) }
		}
		if mode == "expire" {
			interrupt = func() { h.config.Now = func() time.Time { return b.Credentials[0].ExpiresAt } }
		}
		w := &cancelAfterFlush{ResponseRecorder: httptest.NewRecorder(), cancel: interrupt}
		h.ServeHTTP(w, req)
		cancel()
		if strings.Count(w.Body.String(), "event: ") != 1 || strings.Contains(w.Body.String(), "response.completed") || len(rec.events) != 1 {
			t.Fatal("late success", mode)
		}
	}
	for _, path := range []string{"/v1/responses", "/v1/embeddings"} {
		h, reg, rec, b, keys := fixture(t)
		in := body
		if path == "/v1/embeddings" {
			in = `{"model":"model-1","input":["local demo"]}`
		}
		for _, err := range []error{ErrRecorderCapacity, errors.New("private fault")} {
			rec.err = err
			w := request(h, http.MethodPost, path, keys[0], in)
			if w.Code != 503 || w.Flushed || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "embedding") {
				t.Fatal("unexpected result on recording failure")
			}
		}
		h.config.Recorder = RecorderFunc(func(context.Context, Event) error {
			reg.Revoke(b.Credentials[0].ID, h.config.Now())
			return nil
		})
		if w := request(h, "POST", path, keys[0], in); w.Code != 401 || w.Flushed {
			t.Fatal("revoked during admission")
		}
	}
	h, _, _, _, keys := fixture(t)
	h.config.RequestsPerMinute = 1
	if w := request(h, "POST", "/v1/embeddings", keys[0], `{"model":"model-1","input":"demo"}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := request(h, "POST", "/v1/responses", keys[0], body); w.Code != 429 {
		t.Fatal("rate bypass", w.Code)
	}
}
