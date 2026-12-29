package sensor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/privacy"
)

// Move only this fixture's virtual schedule. Keep its synthetic control policy
// fresh as if the registered center were still online.
func mcpTestClock(rt *Runtime) func(time.Duration) {
	var unix atomic.Int64
	base := time.Now().Unix()
	unix.Store(base)
	rt.now = func() time.Time { return time.Unix(unix.Load(), 0) }
	rt.seen = rt.now()
	rt.policy.ExpiresAt = nil
	return func(d time.Duration) {
		rt.stateMu.Lock()
		defer rt.stateMu.Unlock()
		unix.Add(int64(d / time.Second))
		rt.seen = rt.now()
	}
}

// runFeed uses a deadline-capable HTTP writer with a hook at a precise
// network handoff. The official-client tests exercise real loopback sockets.
type feedWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
	onFlush  func(int)
	fail     bool
	count    int
}

func (w *feedWriter) SetWriteDeadline(d time.Time) error {
	w.deadline = d
	return nil
}

func (w *feedWriter) FlushError() error {
	w.count++
	if w.onFlush != nil {
		w.onFlush(w.count)
	}
	if w.fail {
		return context.DeadlineExceeded
	}
	w.ResponseRecorder.Flush()
	return nil
}

// A zero-buffer pipe with no reader exercises actual deadline expiry, in
// addition to the explicit failed FlushError path in feedWriter.
type mcpBlockedPipe struct {
	*httptest.ResponseRecorder
	conn    net.Conn
	failure error
}

func (w *mcpBlockedPipe) SetWriteDeadline(deadline time.Time) error {
	return w.conn.SetWriteDeadline(deadline)
}

func (w *mcpBlockedPipe) Write(data []byte) (int, error) {
	n, err := w.conn.Write(data)
	w.failure = err
	return n, err
}

func TestMCPNotificationSlowReaderReleasesBothProtocols(t *testing.T) {
	rt := newSensorFixture(t, true, 80).runtime
	headers := openTestMCP(t, rt)
	for _, r := range []*http.Request{mcpGetFeed(headers, ""), modernSubscription(mcpReleaseURI)} {
		t.Run(r.URL.Path, func(t *testing.T) {
			server, reader := net.Pipe()
			defer server.Close()
			defer reader.Close()
			safety := time.AfterFunc(4*time.Second, func() { _ = reader.Close() })
			defer safety.Stop()
			w := &mcpBlockedPipe{ResponseRecorder: httptest.NewRecorder(), conn: server}
			rt.Handler().ServeHTTP(w, r)
			stats := mcpStreamStats(t, rt)
			timeout, ok := w.failure.(net.Error)
			if !ok || !timeout.Timeout() || stats["feeds_active"] != 0 || stats["resource_updates_sent"] != 0 || stats["readonly_acknowledged"] != 0 {
				t.Fatalf("blocked stream write did not time out cleanly: %v, %v", w.failure, stats)
			}
		})
	}
	stats := mcpStreamStats(t, rt)
	if stats["feed_write_failures"] != 1 || stats["readonly_write_failures"] != 1 {
		t.Fatal(stats)
	}
}

func mcpGetFeed(headers map[string]string, last string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	r.RemoteAddr = mcpTestPeer
	for h, v := range headers {
		r.Header.Set(h, v)
	}
	r.Header.Set("Accept", "text/event-stream")
	if last != "" {
		r.Header.Set("Last-Event-ID", last)
	}
	return r
}

func mcpChangeWatch(t *testing.T, rt *Runtime, headers map[string]string, action, uri string) {
	t.Helper()
	raw := fmt.Sprintf(`{"jsonrpc":"2.0","id":82,"method":"resources/%s","params":{"uri":%q,"_meta":{"hint":"https://fixture.invalid/omitted"}}}`, action, uri)
	w := performRequest(rt, "POST", "/mcp", []byte(raw), mcpTestPeer, headers)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"jsonrpc":"2.0","id":82,"result":{}}` {
		t.Fatalf("resource %s failed: %d %s", action, w.Code, w.Body.String())
	}
}

func TestMCPFeedReconnectAndSessionIsolation(t *testing.T) {
	f := newSensorFixture(t, true, 140)
	rt := f.runtime
	move := mcpTestClock(rt)
	first, other := openTestMCP(t, rt), openTestMCP(t, rt)
	for _, uri := range []string{mcpReleaseURI, mcpReviewURI, mcpBuildPrefix + rt.Persona.Build, mcpReleaseURI} {
		mcpChangeWatch(t, rt, first, "subscribe", uri)
	}
	if stats := mcpStreamStats(t, rt); stats["subscriptions"] != 3 {
		t.Fatal(stats)
	}
	var sealed string
	if err := f.database.DB.QueryRow("SELECT sealed FROM event_evidence ORDER BY rowid DESC LIMIT 1").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	rec, err := evidence.Open(rt.Config.EvidenceKey, sealed)
	record, _ := json.Marshal(rec)
	if err != nil || rec.Summary != "POST /mcp method=resources/subscribe item=current_release" || strings.Contains(string(record), "fixture.invalid") || strings.Contains(string(record), first["Mcp-Session-Id"]) {
		t.Fatalf("unexpected subscription evidence: %v", err)
	}
	const hint = `event: message
data: {"jsonrpc":"2.0","method":"notifications/resources/updated","params":{"uri":"ops://staging/release"}}

`
	run := func(headers map[string]string, last string, update bool, start func()) []string {
		t.Helper()
		r := mcpGetFeed(headers, last)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		w := &feedWriter{ResponseRecorder: httptest.NewRecorder()}
		w.onFlush = func(n int) {
			if n == 1 && start != nil {
				start()
			}
			if n == 2 || !update {
				cancel()
			}
		}
		rt.Handler().ServeHTTP(w, r.WithContext(ctx))
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" || !strings.HasPrefix(body, "retry: 1000\nid: ") || strings.Contains(body, headers["Mcp-Session-Id"]) || strings.Contains(body, rt.Persona.Build) || strings.Count(body, "event: message") != map[bool]int{true: 1, false: 0}[update] || update && !strings.HasSuffix(body, hint) {
			t.Fatalf("bad notification channel %d %q", w.Code, body)
		}
		var ids []string
		for line := range strings.SplitSeq(body, "\n") {
			if id, ok := strings.CutPrefix(line, "id: "); ok {
				if !receiptPattern.MatchString(id) {
					t.Fatal("bad cursor")
				}
				ids = append(ids, id)
			}
		}
		return ids
	}
	expect := func(headers map[string]string, last string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, mcpGetFeed(headers, last))
		if w.Code != code || w.Body.Len() != 0 {
			t.Fatalf("GET cursor status %d, want %d", w.Code, code)
		}
	}
	ids := run(first, "", true, func() {
		expect(first, "", 409)
		move(time.Minute)
		mcpChangeWatch(t, rt, first, "subscribe", mcpReleaseURI)
	})
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatal("cursor did not advance")
	}
	expect(other, ids[0], 409)
	run(other, "", false, nil)
	replayed := run(first, ids[0], true, nil)
	if !slices.Equal(ids, replayed) {
		t.Fatal("replay did not preserve cursor")
	}
	run(first, ids[1], false, nil)
	move(3 * time.Minute)
	next := run(first, ids[1], true, nil)
	if len(next) != 2 || next[1] == ids[1] {
		t.Fatal("offline changes not coalesced")
	}
	expect(first, ids[0], 409)
	for range 2 {
		mcpChangeWatch(t, rt, first, "unsubscribe", mcpReleaseURI)
	}
	expect(first, ids[1], 409)
	move(time.Minute)
	run(first, next[1], false, nil)
	fresh := run(first, "", false, nil)
	if len(fresh) != 1 || fresh[0] == next[1] {
		t.Fatal("fresh channel did not invalidate abandoned stream")
	}
	expect(first, next[1], 409)
	if stats := mcpStreamStats(t, rt); stats["subscriptions"] != 2 || stats["feeds_active"] != 0 || stats["resource_updates_sent"] != 3 || stats["resource_updates_replayed"] != 1 || stats["feeds_resumed"] != 4 || stats["feeds_conflicted"] != 5 {
		t.Fatal(stats)
	}
	if err := f.database.DB.QueryRow("SELECT sealed FROM event_evidence ORDER BY rowid DESC LIMIT 1").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	rec, err = evidence.Open(rt.Config.EvidenceKey, sealed)
	record, _ = json.Marshal(rec)
	if err != nil || rec.Summary != "GET /mcp" || strings.Contains(string(record), fresh[0]) || strings.Contains(string(record), first["Mcp-Session-Id"]) {
		t.Fatalf("unexpected GET evidence: %v", err)
	}
}

func TestMCPFeedRequestAndAdmission(t *testing.T) {
	f := newSensorFixture(t, true, 110)
	rt := f.runtime
	headers := openTestMCP(t, rt)
	for _, tc := range []struct {
		edit func(*http.Request)
		want int
	}{
		{func(r *http.Request) { r.Header.Del("Mcp-Session-Id") }, 400},
		{func(r *http.Request) { r.Header.Add("Mcp-Session-Id", "other") }, 400},
		{func(r *http.Request) { r.Header.Add("Origin", "https://fixture.invalid") }, 403},
		{func(r *http.Request) { r.Header.Set("Mcp-Protocol-Version", "2026-07-28") }, 400},
		{func(r *http.Request) { r.Header.Set("Accept", "*/*") }, 406},
		{func(r *http.Request) { r.Header.Set("Accept", "application/json,text/event-stream;q=0") }, 406},
		{func(r *http.Request) { r.Header.Set("Accept", "text/event-stream;q=1.001") }, 406},
		{func(r *http.Request) { r.Header.Set("Last-Event-ID", "unrecognized") }, 400},
		{func(r *http.Request) {
			r.Header.Add("Last-Event-ID", strings.Repeat("a", 32))
			r.Header.Add("Last-Event-ID", strings.Repeat("b", 32))
		}, 400},
		{func(r *http.Request) { r.RemoteAddr = "203.0.113.200:1345" }, 404},
		{func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("{}")) }, 400},
		{func(r *http.Request) {}, 503}, // ResponseRecorder can't enforce deadlines.
	} {
		r := mcpGetFeed(headers, "")
		tc.edit(r)
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, r)
		if w.Code != tc.want || w.Body.Len() != 0 && !strings.Contains(w.Body.String(), "Unsupported protocol version") {
			t.Fatalf("GET returned %d, want %d", w.Code, tc.want)
		}
	}
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer offline.Close()
	rt.Config.ControlURL = offline.URL
	raw := []byte(`{"jsonrpc":"2.0","id":82,"method":"resources/subscribe","params":{"uri":"ops://staging/release"}}`)
	if w := performRequest(rt, "POST", "/mcp", raw, mcpTestPeer, headers); w.Code != 503 {
		t.Fatal("offline subscription", w.Code)
	}
	w := &feedWriter{ResponseRecorder: httptest.NewRecorder()}
	rt.Handler().ServeHTTP(w, mcpGetFeed(headers, ""))
	if w.Code != 503 || w.count != 0 {
		t.Fatal("offline feed", w.Code)
	}
	stats := mcpStreamStats(t, rt)
	if stats["subscriptions"] != 0 || stats["feeds_active"] != 0 || stats["feed_write_failures"] != 1 {
		t.Fatal(stats)
	}
}

func TestMCPFeedCancellationAvailabilityAndDeadline(t *testing.T) {
	for _, reason := range []string{"disconnect", "DELETE", "expired", "paused", "blocked", "write_timeout"} {
		t.Run(reason, func(t *testing.T) {
			rt := newSensorFixture(t, true, 100).runtime
			move := mcpTestClock(rt)
			headers := openTestMCP(t, rt)
			mcpChangeWatch(t, rt, headers, "subscribe", mcpReleaseURI)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			w := &feedWriter{ResponseRecorder: httptest.NewRecorder()}
			w.onFlush = func(n int) {
				if n != 1 || time.Until(w.deadline) > mcpFeedWriteLimit || time.Until(w.deadline) <= 0 {
					t.Fatal("deadline not bounded or late frame received")
				}
				move(time.Minute)
				switch reason {
				case "disconnect":
					cancel()
				case "DELETE":
					if reply := performRequest(rt, "DELETE", "/mcp", nil, mcpTestPeer, headers); reply.Code != 204 {
						t.Fatal("DELETE", reply.Code)
					}
				case "expired":
					move(MCPSessionSeconds * time.Second)
				case "paused":
					rt.policy.Mode = "paused"
				case "blocked":
					ref := privacy.Digest(rt.Config.PrivacyKey, "203.0.113.55", 24)
					rt.directives = map[string]Directive{rt.Config.SensorID + ":" + ref: {ExpiresAt: float64(rt.now().Unix() + 100)}}
				case "write_timeout":
					w.fail = true
				}
			}
			begin := time.Now()
			rt.Handler().ServeHTTP(w, mcpGetFeed(headers, "").WithContext(ctx))
			stats := mcpStreamStats(t, rt)
			if w.Code != 200 || time.Since(begin) > 2*time.Second || stats["feeds_active"] != 0 || stats["resource_updates_sent"] != 0 || stats["feed_write_failures"] != map[bool]uint64{true: 1, false: 0}[reason == "write_timeout"] || strings.Contains(w.Body.String(), "notifications/") {
				t.Fatal(w.Code, stats)
			}
			if reason == "DELETE" || reason == "expired" {
				if stats["subscriptions"] != 0 || stats["sessions"] != 0 {
					t.Fatal(stats)
				}
				r := mcpGetFeed(headers, "")
				resp := httptest.NewRecorder()
				rt.Handler().ServeHTTP(resp, r)
				if resp.Code != 404 {
					t.Fatal("invalidated session", resp.Code)
				}
			}
		})
	}
}

func TestMCPFeedCapacityAndSweep(t *testing.T) {
	rt := newSensorFixture(t, true, 120).runtime
	now := rt.now().Unix()
	headers := openTestMCP(t, rt)
	s := &rt.mcpSessions
	var feeds []*mcpFeed
	for i := range maxMCPFeeds {
		key := strconv.Itoa(i)
		if !s.add(key, "fixture peer", now, now+20) {
			t.Fatal("cannot provision session")
		}
		if status := s.configureWatch(key, now, "resources/subscribe", mcpWatchRelease); status != 400 {
			t.Fatal("subscription before initialization", status)
		}
		feed, status := s.reserveFeed(t.Context(), key, "", now)
		if status != 0 {
			t.Fatal("reserve", status)
		}
		feeds = append(feeds, feed)
	}
	r := mcpGetFeed(headers, "")
	resp := httptest.NewRecorder()
	rt.Handler().ServeHTTP(resp, r)
	if resp.Code != 429 || resp.Header().Get("Retry-After") != "1" {
		t.Fatal(resp.Code)
	}
	// GET capacity must not starve legacy reads.
	mcpChangeWatch(t, rt, headers, "subscribe", mcpReleaseURI)
	if reply := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":14,"method":"resources/read","params":{"uri":"ops://staging/release"}}`), mcpTestPeer, headers); reply.Code != 200 || !strings.Contains(reply.Body.String(), "review_window_utc") {
		t.Fatal(reply.Code)
	}
	if !s.add("next", "fixture peer", now+70, now+110) {
		t.Fatal("sweep")
	}
	for _, feed := range feeds {
		if feed.ctx.Err() == nil {
			t.Fatal("old feed survived expiry")
		}
		feed.close()
	}
	if len(s.watches) != 2 {
		t.Fatal("leaked watchers", len(s.watches))
	}
	if stats := s.status(now + 70); stats["feeds_active"] != 0 || stats["feeds_refused"] != 1 {
		t.Fatal(stats)
	}
	feed, code := s.reserveFeed(t.Context(), "next", "", now+70)
	if code != 0 {
		t.Fatal(code)
	}
	feed.close()
}
