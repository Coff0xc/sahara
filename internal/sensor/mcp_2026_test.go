package sensor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/privacy"
)

func modernRequest(method string, params map[string]any, version string) *http.Request {
	if params == nil {
		params = map[string]any{}
	}
	if _, ok := params["_meta"]; !ok {
		params["_meta"] = map[string]any{
			mcpMetaPrefix + "protocolVersion":    version,
			mcpMetaPrefix + "clientCapabilities": map[string]any{},
			mcpMetaPrefix + "clientInfo":         map[string]any{"name": "https://client.invalid/no-log", "version": "1"},
		}
	}
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "request-1", "method": method, "params": params})
	r := httptest.NewRequest("POST", mcpReadOnlyPath, strings.NewReader(string(raw)))
	r.RemoteAddr = mcpTestPeer
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", mcpAccept)
	r.Header.Set("Mcp-Protocol-Version", version)
	r.Header.Set("Mcp-Method", method)
	if uri, ok := params["uri"].(string); ok && method == "resources/read" {
		r.Header.Set("Mcp-Name", uri)
	}
	if name, ok := params["name"].(string); ok && (method == "tools/call" || method == "prompts/get") {
		r.Header.Set("Mcp-Name", name)
	}
	return r
}

func TestMCPReadOnlyProtocolAndEvidence(t *testing.T) {
	f := newSensorFixture(t, true, 160)
	rt := f.runtime
	old := openTestMCP(t, rt)
	rpc := func(r *http.Request, status, code int) rpcResult {
		t.Helper()
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, r)
		var result rpcResult
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.JSONRPC != "2.0" || w.Header().Get("Mcp-Session-Id") != "" ||
			(code == 0 && (result.Error != nil || result.Result == nil)) || (code != 0 && (result.Error == nil || result.Error.Code != code)) ||
			strings.Contains(w.Body.String(), "invalid/no-log") || strings.Contains(w.Body.String(), rt.Persona.AppKey) {
			t.Fatalf("%s response %d: %s", r.Header.Get("Mcp-Method"), w.Code, w.Body.String())
		}
		return result
	}
	discover := func() *http.Request { return modernRequest("server/discover", nil, mcpReadOnlyVersion) }
	read := func() *http.Request {
		return modernRequest("resources/read", map[string]any{"uri": mcpReleaseURI}, mcpReadOnlyVersion)
	}
	data, _ := json.Marshal(rpc(discover(), 200, 0).Result)
	if !strings.Contains(string(data), `"ttlMs":0`) || !strings.Contains(string(data), `"cacheScope":"private"`) || !strings.Contains(string(data), `"subscribe":true`) || strings.Contains(string(data), `"tools"`) {
		t.Fatalf("discovery overclaims: %s", data)
	}
	data, _ = json.Marshal(rpc(modernRequest("server/discover", nil, MCPProtocolVersion), 400, -32022).Error.Data)
	if !strings.Contains(string(data), `"supported":["2026-07-28"]`) || !strings.Contains(string(data), `"requested":"2025-11-25"`) {
		t.Fatalf("bad version negotiation: %s", data)
	}
	for _, edit := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Mcp-Protocol-Version") },
		func(r *http.Request) { r.Header.Set("Mcp-Protocol-Version", MCPProtocolVersion) },
		func(r *http.Request) { r.Header.Add("Mcp-Protocol-Version", mcpReadOnlyVersion) },
		func(r *http.Request) { r.Header.Set("Mcp-Method", "resources/list") },
		func(r *http.Request) { r.Header.Add("Mcp-Method", "resources/read") },
		func(r *http.Request) { r.Header.Del("Mcp-Name") },
		func(r *http.Request) { r.Header.Set("Mcp-Name", mcpReviewURI) },
		func(r *http.Request) { r.Header.Set("Mcp-Name", "=?base64?invalid?=") },
		func(r *http.Request) { r.Header.Add("Mcp-Name", mcpReleaseURI) },
		func(r *http.Request) { r.Header.Set("Last-Event-ID", strings.Repeat("b", 32)) },
		func(r *http.Request) { r.Header.Set("Mcp-Session-Id", old["Mcp-Session-Id"]) },
	} {
		r := read()
		edit(r)
		rpc(r, 400, -32020)
	}
	r := read()
	r.Header.Set("Mcp-Name", "=?base64?"+base64.StdEncoding.EncodeToString([]byte(mcpReleaseURI))+"?=")
	rpc(r, 200, 0)
	r = discover()
	r.Body = io.NopCloser(strings.NewReader("{"))
	rpc(r, 400, -32700)
	r = discover()
	r.Body = io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"a","id":"b","method":"server/discover","params":{}}`))
	rpc(r, 400, -32600)
	rpc(modernRequest("server/discover", map[string]any{"_meta": map[string]any{mcpMetaPrefix + "protocolVersion": mcpReadOnlyVersion}}, mcpReadOnlyVersion), 200, -32602)
	for _, method := range []string{"ping", "initialize", "tools/list", "resources/subscribe", "resources/write", "tools/call"} {
		rpc(modernRequest(method, map[string]any{"name": "list_projects"}, mcpReadOnlyVersion), 404, -32601)
	}
	for _, uri := range []string{"https://source.invalid/no-log", "file:///local.invalid/no-log", mcpBuildPrefix + "not-current"} {
		rpc(modernRequest("resources/read", map[string]any{"uri": uri}, mcpReadOnlyVersion), 200, -32602)
		rpc(modernRequest(mcpListen, map[string]any{"notifications": map[string]any{"resourceSubscriptions": []string{mcpReleaseURI, uri}}}, mcpReadOnlyVersion), 200, -32602)
	}
	rpc(read(), 200, 0)
	stats := mcpStreamStats(t, rt)
	if stats["sessions"] != 1 || stats["subscriptions"] != 0 || stats["readonly_accepted"] != 3 || stats["readonly_rejected"] == 0 {
		t.Fatal(stats)
	}
	var sealed string
	if err := f.database.DB.QueryRow("SELECT sealed FROM event_evidence ORDER BY rowid DESC LIMIT 1").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	record, err := evidence.Open(rt.Config.EvidenceKey, sealed)
	if err != nil || record.Summary != "POST /mcp/readonly method=resources/read item=current_release" {
		t.Fatalf("unsafe summary %q", record.Summary)
	}
	rows, err := f.database.DB.Query("SELECT sealed FROM event_evidence ORDER BY rowid LIMIT -1 OFFSET 2")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
		if err := rows.Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		rec, err := evidence.Open(rt.Config.EvidenceKey, sealed)
		b, _ := json.Marshal(rec)
		if err != nil || strings.Contains(string(b), ".invalid") || strings.Contains(string(b), "request-1") || strings.Contains(string(b), old["Mcp-Session-Id"]) {
			t.Fatalf("unexpected evidence %d: %v", n, err)
		}
	}
	if err := rows.Err(); err != nil || n != int(stats["readonly_accepted"]+stats["readonly_rejected"]) {
		t.Fatal("evidence mismatch", n, err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	var distinct int
	if err := f.database.DB.QueryRow("SELECT COUNT(DISTINCT session_id) FROM events").Scan(&distinct); err != nil || distinct != n+1 {
		t.Fatal("stateless requests were correlated as a session", distinct, n, err)
	}
	if w := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), mcpTestPeer, old); w.Code != 200 {
		t.Fatal("legacy session affected")
	}
}

func modernSubscription(uris ...string) *http.Request {
	return modernRequest(mcpListen, map[string]any{"notifications": map[string]any{"toolsListChanged": true, "resourceSubscriptions": uris}}, mcpReadOnlyVersion)
}

func TestMCPReadOnlySubscriptionLimits(t *testing.T) {
	rt := newSensorFixture(t, true, 160).runtime
	move := mcpTestClock(rt)
	headers := openTestMCP(t, rt)
	s := &rt.mcpSessions
	var reserved []func()
	for i := range maxMCPFeeds {
		release := s.reserveModern(string(rune('a'+i)), true)
		if release == nil {
			t.Fatal("under capacity")
		}
		reserved = append(reserved, release)
	}
	w := httptest.NewRecorder()
	rt.Handler().ServeHTTP(w, mcpGetFeed(headers, ""))
	if w.Code != 429 {
		t.Fatal("legacy GET bypassed shared feed limit", w.Code)
	}
	for _, release := range reserved {
		release()
	}
	reserved = nil
	for i := range maxMCPReads {
		release := s.reserveModern(string(rune('a'+i)), false)
		if release == nil {
			t.Fatal("under capacity")
		}
		reserved = append(reserved, release)
	}
	if w := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), mcpTestPeer, headers); w.Code != 429 {
		t.Fatal("legacy read bypassed shared limit", w.Code)
	}
	for _, release := range reserved {
		release()
	}
	peer := privacy.Digest(rt.Config.PrivacyKey, "203.0.113.55", 24)
	first := s.reserveModern(peer, true)
	second := s.reserveModern(peer, true)
	w = httptest.NewRecorder()
	rt.Handler().ServeHTTP(w, modernSubscription(mcpReleaseURI))
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" {
		t.Fatal("peer limit", w.Code)
	}
	first()
	second()
	if len(s.modern.byPeer) != 0 {
		t.Fatal("source budget retained")
	}
	for _, reason := range []string{"cancel", "paused", "blocked", "write"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			stream := &feedWriter{ResponseRecorder: httptest.NewRecorder()}
			stream.onFlush = func(n int) {
				if n != 1 || time.Until(stream.deadline) > mcpFeedWriteLimit {
					t.Fatal("unbounded or late update", n)
				}
				move(time.Minute)
				switch reason {
				case "cancel":
					cancel()
				case "paused":
					rt.policy.Mode = "paused"
				case "blocked":
					rt.directives = map[string]Directive{rt.Config.SensorID + ":" + peer: {ExpiresAt: float64(rt.now().Unix() + 100)}}
				case "write":
					stream.fail = true
				}
			}
			rt.Handler().ServeHTTP(stream, modernSubscription(mcpReleaseURI, mcpReleaseURI).WithContext(ctx))
			body := stream.Body.String()
			if stream.Code != 200 || stream.count != 1 || !strings.Contains(body, `"notifications/subscriptions/acknowledged"`) || !strings.Contains(body, `"io.modelcontextprotocol/subscriptionId":"request-1"`) || strings.Count(body, mcpReleaseURI) != 1 || strings.Contains(body, "toolsListChanged") || strings.Contains(body, "resources/updated") || strings.Contains(body, "id: ") || strings.Contains(body, "resultType") || len(s.modern.byPeer) != 0 {
				t.Fatal("unexpected stream", stream.Code, body)
			}
			rt.policy.Mode = "adaptive"
			rt.directives = nil
		})
	}
	if stats := mcpStreamStats(t, rt); stats["feeds_active"] != 0 || stats["readonly_refused"] != 1 || stats["readonly_write_failures"] != 1 || stats["readonly_updates"] != 0 || stats["readonly_completed"] != 0 || stats["readonly_acknowledged"] != 3 {
		t.Fatal(stats)
	}
}

func TestMCPReadOnlyTransportAndAvailability(t *testing.T) {
	f := newSensorFixture(t, true, 150)
	rt := f.runtime
	check := func(r *http.Request, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), mcpReleaseURI) || strings.Contains(w.Body.String(), rt.Persona.Build) {
			t.Fatal(status, w.Code, w.Body.String())
		}
	}
	for _, method := range []string{"GET", "DELETE", "HEAD"} {
		r := modernSubscription(mcpReleaseURI)
		r.Method = method
		check(r, 405)
	}
	r := modernSubscription(mcpReleaseURI)
	r.Header.Set("Origin", "https://fixture.invalid")
	check(r, 403)
	r = modernSubscription(mcpReleaseURI)
	r.Header.Set("Accept", "text/event-stream")
	check(r, 406)
	r = modernSubscription(mcpReleaseURI)
	r.Header.Set("Content-Type", "text/plain")
	check(r, 415)
	rt.policy.Mode = "paused"
	check(modernSubscription(mcpReleaseURI), 503)
	if rt.HTTPPassiveQueued.Load() != 1 {
		t.Fatal("passive admission")
	}
	rt.policy.Mode = "adaptive"
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer offline.Close()
	rt.Config.ControlURL = offline.URL
	check(modernRequest("resources/list", nil, mcpReadOnlyVersion), 503)
	check(modernSubscription(mcpReleaseURI), 503)
	if stats := mcpStreamStats(t, rt); stats["readonly_acknowledged"] != 0 || stats["readonly_accepted"] != 0 || stats["readonly_feeds_active"] != 0 {
		t.Fatal(stats)
	}
	rt.Config.ControlURL = f.hub.URL
	w := performRequest(rt, "GET", "/_sensor/healthz", nil, "127.0.0.1:1234", nil)
	if !strings.Contains(w.Body.String(), mcpReadOnlyPath) || !strings.Contains(w.Body.String(), mcpReadOnlyVersion) || !strings.Contains(w.Body.String(), `"read_only":true`) {
		t.Fatal("missing capability report")
	}
	rt.Config.MCPEnabled = false
	w = performRequest(rt, "GET", "/_sensor/healthz", nil, "127.0.0.1:1234", nil)
	if strings.Contains(w.Body.String(), mcpReadOnlyPath) {
		t.Fatal("reported disabled endpoint")
	}
	w = httptest.NewRecorder()
	rt.Handler().ServeHTTP(w, modernRequest("server/discover", nil, mcpReadOnlyVersion))
	if strings.Contains(w.Body.String(), mcpReadOnlyVersion) || strings.Contains(w.Body.String(), "supportedVersions") {
		t.Fatal("disabled protocol served discovery")
	}
}
