package sensor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
)

const mcpPreferSSE = "application/json;q=0.4, text/event-stream"

func mcpStreamStats(t *testing.T, rt *Runtime) map[string]uint64 {
	t.Helper()
	w := performRequest(rt, "GET", "/_sensor/healthz", nil, "127.0.0.1:1000", nil)
	var status struct {
		MCP map[string]uint64 `json:"mcp"`
	}
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status.MCP == nil || strings.Contains(w.Body.String(), mcpTestPeer) {
		t.Fatal("missing local metrics or raw client address")
	}
	return status.MCP
}

func TestMCPReadNegotiation(t *testing.T) {
	rt := newSensorFixture(t, true, 150).runtime
	headers := openTestMCP(t, rt)
	for _, tc := range []struct {
		accept string
		code   int
		media  string
	}{
		{mcpAccept, 200, "application/json"},
		{"text/event-stream, application/json", 200, "application/json"},
		{"text/event-stream;q=0.8, application/json; q=0.9", 200, "application/json"},
		{mcpPreferSSE, 200, "text/event-stream"},
		{"TEXT/EVENT-STREAM; q=1.000, Application/JSON; Q=0.001", 200, "text/event-stream"},
		{"text/event-stream", 406, ""},
		{"application/json", 406, ""},
		{"application/json;q=0,text/event-stream", 406, ""},
		{"text/event-stream;q=-1, application/json", 406, ""},
		{"text/event-stream;q=0.1234, application/json", 406, ""},
		{"text/event-stream;q=1.1, application/json", 406, ""},
		{"text/event-stream;q=NaN, application/json", 406, ""},
		{"*/*", 406, ""},
	} {
		headers["Accept"] = tc.accept
		w := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":8,"method":"ping"}`), mcpTestPeer, headers)
		if w.Code != tc.code || !strings.HasPrefix(w.Header().Get("Content-Type"), tc.media) || w.Header().Get("Vary") != "Accept" {
			t.Fatalf("%q returned %d %v", tc.accept, w.Code, w.Header())
		}
		if tc.media == "text/event-stream" && (!w.Flushed || w.Body.String() != "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":8,\"result\":{}}\n\n") {
			t.Fatal("unexpected ping stream", w.Body.String())
		}
	}
	headers["Accept"] = mcpPreferSSE
	for _, tc := range []struct {
		body string
		code int
		want string
	}{
		{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202, ""},
		{`{"jsonrpc":"2.0","id":8,"method":"tools/list"}`, 200, `"tools":`},
		{`{"jsonrpc":"2.0","id":9,"method":"resources/subscribe"}`, 200, `"code":-32602`},
		{`{"jsonrpc":"2.0","id":9,"id":"9","method":"resources/list"}`, 400, `"code":-32600`},
	} {
		w := performRequest(rt, "POST", "/mcp", []byte(tc.body), mcpTestPeer, headers)
		if w.Code != tc.code || w.Flushed || !strings.Contains(w.Body.String(), tc.want) || tc.code == 202 && w.Body.Len() != 0 {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		body     string
		want     string
		progress bool
	}{
		{`{"jsonrpc":"2.0","id":"a\nb","method":"resources/list","params":{"_meta":{"progressToken":"a\nb"}}}`, `"id":"a\nb"`, true},
		{`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"ops://staging/release","_meta":{"progressToken":0}}}`, `"id":4`, true},
		{`{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"unknown","_meta":{"progressToken":1}}}`, `"code":-32002`, false},
		{`{"jsonrpc":"2.0","id":6,"method":"prompts/list","params":{"_meta":{"progressToken":false}}}`, `"code":-32602`, false},
	} {
		w := performRequest(rt, "POST", "/mcp", []byte(tc.body), mcpTestPeer, headers)
		raw := w.Body.String()
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" || !w.Flushed || !strings.Contains(raw, tc.want) || !strings.HasSuffix(raw, "\n\n") {
			t.Fatal(tc, w.Code, raw)
		}
		frames := strings.Split(strings.TrimSuffix(raw, "\n\n"), "\n\n")
		if tc.progress && (len(frames) != 2 || !strings.Contains(frames[0], `"method":"notifications/progress"`)) || !tc.progress && len(frames) != 1 {
			t.Fatal("wrong progress count", raw)
		}
		for _, frame := range frames {
			payload, ok := strings.CutPrefix(frame, "event: message\ndata: ")
			if !ok || strings.Contains(payload, "\n") || !json.Valid([]byte(payload)) {
				t.Fatal("invalid framing", frame)
			}
		}
	}
	if stats := mcpStreamStats(t, rt); stats["progress_sent"] != 2 || stats["streams_completed"] != 6 || stats["reads_active"] != 0 {
		t.Fatal(stats)
	}
}

type mcpPauseWriter struct {
	*httptest.ResponseRecorder
	first   func()
	fail    bool
	flushed int
}

func (w *mcpPauseWriter) FlushError() error {
	w.flushed++
	if w.fail {
		return io.ErrClosedPipe
	}
	w.Flush()
	if w.flushed == 1 && w.first != nil {
		w.first()
	}
	return nil
}

func mcpListRequest(headers map[string]string, id, token int) *http.Request {
	raw := fmt.Sprintf(`{"jsonrpc":"2.0","method":"resources/list","id":%d,"params":{"_meta":{"progressToken":%d}}}`, id, token)
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(raw))
	r.RemoteAddr = mcpTestPeer
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	r.Header.Set("Accept", mcpPreferSSE)
	return r
}

func TestMCPReadCancellationAndSessionScope(t *testing.T) {
	f := newSensorFixture(t, true, 150)
	rt := f.runtime
	first, other := openTestMCP(t, rt), openTestMCP(t, rt)
	cancel := func(headers map[string]string, params string) {
		t.Helper()
		raw := `{"jsonrpc":"2.0","method":"notifications/cancelled","params":` + params + `}`
		w := performRequest(rt, "POST", "/mcp", []byte(raw), mcpTestPeer, headers)
		if w.Code != 202 || w.Body.Len() != 0 {
			t.Fatalf("unexpected cancellation response: %d %s", w.Code, w.Body.String())
		}
	}
	w := &mcpPauseWriter{ResponseRecorder: httptest.NewRecorder()}
	w.first = func() {
		cancel(other, `{"requestId":7}`)
		cancel(first, `{"requestId":"7"}`)
		cancel(first, `{"requestId":7,"reason":true}`)
		cancel(first, `{"requestId":null}`)
		if stats := mcpStreamStats(t, rt); stats["reads_cancelled"] != 0 || stats["cancellations_ignored"] != 4 || stats["reads_active"] != 1 {
			t.Fatal(stats)
		}
		cancel(first, `{"requestId":7,"reason":"https://private.invalid/local-only"}`)
	}
	rt.Handler().ServeHTTP(w, mcpListRequest(first, 7, 9))
	if w.flushed != 1 || strings.Contains(w.Body.String(), `"result"`) {
		t.Fatal(w.Body.String())
	}
	var sealed string
	if err := f.database.DB.QueryRow("SELECT sealed FROM event_evidence ORDER BY rowid DESC LIMIT 1").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	open, err := evidence.Open(rt.Config.EvidenceKey, sealed)
	raw, _ := json.Marshal(open)
	if err != nil || !strings.Contains(open.Summary, "notifications/cancelled") || strings.Contains(string(raw), "private.invalid") {
		t.Fatal("unsafe cancellation metadata", err)
	}
	cancel(first, `{"requestId":7}`)
	if stats := mcpStreamStats(t, rt); stats["reads_cancelled"] != 1 || stats["cancellations_ignored"] != 5 || stats["reads_active"] != 0 || stats["streams_interrupted"] != 1 {
		t.Fatal(stats)
	}
	w = &mcpPauseWriter{ResponseRecorder: httptest.NewRecorder()}
	rt.Handler().ServeHTTP(w, mcpListRequest(first, 8, 10))
	if w.flushed != 2 || !strings.Contains(w.Body.String(), `"result"`) {
		t.Fatal("cancellation disabled session")
	}
}

func TestMCPReadBeforeDeliveryReturn(t *testing.T) {
	for _, mode := range []string{"disconnect", "timeout", "cancel", "delete"} {
		t.Run(mode, func(t *testing.T) {
			f := newSensorFixture(t, true, 100)
			rt := f.runtime
			headers := openTestMCP(t, rt)
			r := mcpListRequest(headers, 7, 11)
			if mode == "timeout" {
				ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
				defer stop()
				r = r.WithContext(ctx)
			}
			if mode == "disconnect" {
				ctx, stop := context.WithCancel(t.Context())
				stop()
				r = r.WithContext(ctx)
			}
			// Pause only the center exchange. Durable admission remains live.
			if err := rt.acquireOperation(t.Context()); err != nil {
				t.Fatal(err)
			}
			held := true
			defer func() {
				if held {
					rt.releaseOperation()
				}
			}()
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); rt.Handler().ServeHTTP(w, r) }()
			deadline := time.Now().Add(2 * time.Second)
			for {
				n, err := rt.Outbox.Pending(t.Context())
				if err == nil && n == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("missing durable admission", n, err)
				}
				time.Sleep(time.Millisecond)
			}
			var follow chan *httptest.ResponseRecorder
			if mode == "cancel" || mode == "delete" {
				follow = make(chan *httptest.ResponseRecorder, 1)
				go func() {
					if mode == "delete" {
						follow <- performRequest(rt, "DELETE", "/mcp", nil, mcpTestPeer, headers)
						return
					}
					msg := `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`
					follow <- performRequest(rt, "POST", "/mcp", []byte(msg), mcpTestPeer, headers)
				}()
			}
			if mode == "disconnect" {
				// No protocol cancellation: caller disconnect does not undo
				// the operation or cancel delivery.
				select {
				case <-done:
					t.Fatal("disconnected client canceled observation")
				default:
				}
				rt.releaseOperation()
				held = false
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("request hung")
			}
			if w.Body.Len() != 0 || w.Flushed {
				t.Fatal("false success", w.Code, w.Body.String())
			}
			if held {
				rt.releaseOperation()
				held = false
			}
			if follow != nil {
				select {
				case resp := <-follow:
					if mode == "delete" && resp.Code != 204 || mode == "cancel" && resp.Code != 202 || w.Code != 204 {
						t.Fatal(mode, resp.Code, w.Code)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("termination hung")
				}
			}
			if err := rt.Synchronize(t.Context()); err != nil {
				t.Fatal(err)
			}
			if pending, err := rt.Outbox.Pending(t.Context()); err != nil || pending != 0 {
				t.Fatal(pending, err)
			}
			stats := mcpStreamStats(t, rt)
			if mode == "timeout" && (stats["reads_timed_out"] != 1 || w.Code != 503) || mode == "disconnect" && stats["reads_disconnected"] != 1 ||
				stats["reads_active"] != 0 || stats["streams_started"] != 0 {
				t.Fatal(stats, w.Code)
			}
			want := 3 // initialize, initialized and resources/list
			if follow != nil {
				want++
			}
			var count int
			if err := f.database.DB.QueryRow("SELECT count(*) FROM events").Scan(&count); err != nil || count != want {
				t.Fatal("lost or duplicate event", count, err)
			}
		})
	}
}

func TestMCPReadLimitsAndRecovery(t *testing.T) {
	rt := newSensorFixture(t, true, 160).runtime
	h := rt.Handler()
	hold := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(hold)
		}
	}()
	done := make(chan *mcpPauseWriter, maxMCPReads)
	var first map[string]string
	request := func(headers map[string]string, id, token int) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, mcpListRequest(headers, id, token))
		return w
	}
	for i := 0; i < maxMCPReads; i += maxMCPReadsPerSession {
		headers := openTestMCP(t, rt)
		if first == nil {
			first = headers
		}
		for j := range maxMCPReadsPerSession {
			ready := make(chan struct{})
			w := &mcpPauseWriter{ResponseRecorder: httptest.NewRecorder(), first: func() { close(ready); <-hold }}
			go func() { h.ServeHTTP(w, mcpListRequest(headers, j, j)); done <- w }()
			select {
			case <-ready:
			case <-time.After(2 * time.Second):
				t.Fatal("stream did not start", i, j)
			}
		}
		if request(headers, 0, 99).Code != 409 || request(headers, 99, 0).Code != 409 {
			t.Fatal("duplicate ID or token shared a live read")
		}
		if w := request(headers, 99, 99); w.Code != 429 || w.Header().Get("Retry-After") != "1" {
			t.Fatal("session read cap", w.Code)
		}
	}
	other := openTestMCP(t, rt)
	if w := request(other, 98, 98); w.Code != 429 {
		t.Fatal("global read cap", w.Code)
	}
	if stats := mcpStreamStats(t, rt); stats["reads_active"] != maxMCPReads || stats["streams_started"] != maxMCPReads ||
		stats["reads_conflicted"] != 2*maxMCPReads/maxMCPReadsPerSession || stats["reads_refused"] != 1+maxMCPReads/maxMCPReadsPerSession {
		t.Fatal(stats)
	}
	if w := performRequest(rt, "DELETE", "/mcp", nil, mcpTestPeer, first); w.Code != 204 {
		t.Fatal("no capacity for DELETE", w.Code)
	}
	close(hold)
	released = true
	finished := 0
	for range maxMCPReads {
		select {
		case w := <-done:
			if strings.Contains(w.Body.String(), `"result":`) {
				finished++
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stream never released")
		}
	}
	if stats := mcpStreamStats(t, rt); finished != maxMCPReads-maxMCPReadsPerSession || stats["reads_active"] != 0 || stats["streams_interrupted"] != maxMCPReadsPerSession || stats["streams_completed"] != uint64(finished) {
		t.Fatal(finished, stats)
	}
	if w := request(other, 99, 99); w.Code != 200 || !strings.Contains(w.Body.String(), `"result":`) {
		t.Fatal("capacity did not recover", w.Code)
	}
}

func TestMCPReadStreamStopsOnFailure(t *testing.T) {
	for _, mode := range []string{"flush", "disconnected", "expired", "paused"} {
		t.Run(mode, func(t *testing.T) {
			rt := newSensorFixture(t, true, 100).runtime
			headers := openTestMCP(t, rt)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := &mcpPauseWriter{ResponseRecorder: httptest.NewRecorder(), fail: mode == "flush"}
			w.first = func() {
				switch mode {
				case "disconnected":
					cancel()
				case "paused":
					rt.policy.Mode = "paused"
				case "expired":
					now := rt.now().Add(MCPSessionSeconds * time.Second)
					rt.now = func() time.Time { return now }
					rt.seen = now
					rt.policy.ExpiresAt = nil
				}
			}
			rt.Handler().ServeHTTP(w, mcpListRequest(headers, 1, 3).WithContext(ctx))
			stats := mcpStreamStats(t, rt)
			if w.flushed != 1 || strings.Contains(w.Body.String(), `"result":`) || stats["streams_interrupted"] != 1 || stats["streams_completed"] != 0 || stats["reads_active"] != 0 {
				t.Fatal(w.flushed, stats)
			}
		})
	}
}
