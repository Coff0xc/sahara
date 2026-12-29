package sensor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/privacy"
)

const mcpTestPeer = "203.0.113.55:4231"

func openTestMCP(t *testing.T, runtime *Runtime) map[string]string {
	t.Helper()
	headers := map[string]string{"Content-Type": "application/json", "Accept": mcpAccept}
	// The client proposes an older version in its handshake. The server
	// responds with the version it actually supports.
	request := []byte(`{"jsonrpc":"2.0","id":"start","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fixture","title":"Test","version":"1"},"_meta":{}}}`)
	reply := performRequest(runtime, http.MethodPost, "/mcp", request, mcpTestPeer, headers)
	var initial struct {
		Result struct {
			ProtocolVersion string                     `json:"protocolVersion"`
			Capabilities    map[string]map[string]bool `json:"capabilities"`
		}
	}
	if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &initial) != nil || initial.Result.ProtocolVersion != MCPProtocolVersion {
		t.Fatalf("initialization: %d %s", reply.Code, reply.Body.String())
	}
	capabilities := initial.Result.Capabilities
	for _, key := range []string{"tools", "resources", "prompts"} {
		if capabilities[key] == nil || capabilities[key]["listChanged"] || capabilities[key]["subscribe"] != (key == "resources") {
			t.Fatalf("bad capabilities: %v", capabilities)
		}
	}
	headers["Mcp-Session-Id"] = reply.Header().Get("Mcp-Session-Id")
	headers["Mcp-Protocol-Version"] = MCPProtocolVersion
	if headers["Mcp-Session-Id"] == "" {
		t.Fatal("missing session")
	}
	reply = performRequest(runtime, http.MethodPost, "/mcp", []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), mcpTestPeer, headers)
	if reply.Code != 202 || reply.Body.Len() != 0 {
		t.Fatalf("notification: %d %s", reply.Code, reply.Body.String())
	}
	return headers
}

func TestMCPReadOnlyCatalogAndEvidence(t *testing.T) {
	fixture := newSensorFixture(t, true, 100)
	runtime := fixture.runtime
	headers := openTestMCP(t, runtime)
	build := runtime.Persona.Build
	const privateText = "untrusted-argument"
	cases := []struct {
		method   string
		params   string
		contains string
		code     int
	}{
		{"resources/list", `{"_meta":{"progressToken":23}}`, "current_release", 0},
		{"resources/templates/list", `{}`, mcpBuildPrefix + "{build}", 0},
		{"resources/read", `{"uri":"ops://staging/release"}`, runtime.Persona.Service, 0},
		{"resources/read", `{"uri":"ops://staging/review"}`, build, 0},
		{"resources/read", `{"uri":"ops://staging/builds/` + build + `"}`, "read-only", 0},
		{"prompts/list", `{}`, mcpReviewPrompt, 0},
		{"prompts/get", `{"name":"review_release","arguments":{"build":"` + build + `"}}`, "verification", 0},
		{"prompts/get", `{"name":"review_release","arguments":{"build":"` + build + `","focus":"compatibility"}}`, "compatibility", 0},
		{"prompts/get", `{"name":"review_release","arguments":{"build":"` + build + `","focus":null}}`, "", -32602},
		{"prompts/get", `{"name":"review_release","arguments":{"build":"` + build + `","focus":"untrusted-argument"}}`, "", -32602},
		{"prompts/get", `{"name":"review_release","arguments":{"build":"` + build + `","extra":"x"}}`, "", -32602},
		{"prompts/get", `{"name":"review_release","arguments":{"build":"old"}}`, "", -32602},
		{"prompts/get", `{"name":"review_release"}`, "", -32602},
		{"prompts/get", `{"name":"untrusted-argument"}`, "", -32602},
		{"resources/read", `{"uri":"ops://staging/builds/other"}`, "", -32002},
		{"resources/read", `{"uri":"file:///untrusted-argument"}`, "", -32002},
		{"resources/read", `{"uri":"https://example.invalid/untrusted-argument"}`, "", -32002},
		{"resources/read", `{"uri":"ops://staging/release?key=untrusted-argument"}`, "", -32002},
		{"resources/read", `{"uri":4}`, "", -32602},
		{"resources/list", `{"cursor":"missing"}`, "", -32602},
		{"resources/templates/list", `null`, "", -32602},
		{"prompts/list", `{"cursor":null}`, "", -32602},
		{"resources/subscribe", `{}`, "", -32602},
		{"resources/subscribe", `{"uri":"https://example.invalid/untrusted-argument"}`, "", -32002},
		{"resources/unsubscribe", `{"uri":"ops://staging/builds/other"}`, "", -32002},
		{"resources/unsubscribe", `{"uri":"ops://staging/release","extra":1}`, "", -32602},
	}
	for i, tc := range cases {
		request := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, i+1, tc.method, tc.params)
		reply := performRequest(runtime, http.MethodPost, "/mcp", []byte(request), mcpTestPeer, headers)
		var envelope struct {
			ID     int
			Result json.RawMessage
			Error  struct{ Code int }
		}
		if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &envelope) != nil || envelope.ID != i+1 ||
			envelope.Error.Code != tc.code || (tc.code == 0) != (envelope.Result != nil) ||
			!strings.Contains(string(envelope.Result), tc.contains) || strings.Contains(reply.Body.String(), privateText) ||
			strings.Contains(reply.Body.String(), runtime.Persona.AppKey) || strings.Contains(reply.Body.String(), "nextCursor") {
			t.Fatalf("case %d %s: %d %s", i, tc.method, reply.Code, reply.Body.String())
		}
		var sealed string
		if err := fixture.database.DB.QueryRow("SELECT sealed FROM event_evidence ORDER BY rowid DESC LIMIT 1").Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		record, err := evidence.Open(runtime.Config.EvidenceKey, sealed)
		if err != nil || !strings.HasPrefix(record.Summary, "POST /mcp method="+safeMethod(tc.method)) ||
			strings.Contains(record.Summary, privateText) || strings.Contains(record.Summary, headers["Mcp-Session-Id"]) ||
			tc.code != 0 && !strings.Contains(record.Summary, "error="+strconv.Itoa(tc.code)) {
			t.Fatalf("case %d evidence: %q %v", i, record.Summary, err)
		}
	}
	var count, sessions int
	if err := fixture.database.DB.QueryRow("SELECT COUNT(*),COUNT(DISTINCT session_id) FROM events").Scan(&count, &sessions); err != nil || count != len(cases)+2 || sessions != 1 {
		t.Fatalf("events=%d sessions=%d err=%v", count, sessions, err)
	}
}

func TestMCPTerminationAndBoundaries(t *testing.T) {
	fixture := newSensorFixture(t, true, 100)
	runtime := fixture.runtime
	first, second := openTestMCP(t, runtime), openTestMCP(t, runtime)
	ping := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	for _, tc := range []struct {
		peer    string
		headers map[string]string
		body    []byte
		want    int
	}{
		{mcpTestPeer, nil, nil, 400},
		{mcpTestPeer, first, ping, 400},
		{mcpTestPeer, map[string]string{"Mcp-Session-Id": first["Mcp-Session-Id"], "Origin": "https://example.invalid"}, nil, 403},
		{mcpTestPeer, map[string]string{"Mcp-Session-Id": first["Mcp-Session-Id"], "Mcp-Protocol-Version": "other"}, nil, 400},
		{"203.0.113.56:4231", first, nil, 404},
	} {
		if reply := performRequest(runtime, http.MethodDelete, "/mcp", tc.body, tc.peer, tc.headers); reply.Code != tc.want {
			t.Fatalf("invalid DELETE got %d want %d", reply.Code, tc.want)
		}
	}
	reply := performRequest(runtime, http.MethodPut, "/mcp", nil, mcpTestPeer, first)
	if reply.Code != 405 || reply.Header().Get("Allow") != "GET, POST, DELETE" {
		t.Fatalf("unexpected method response: %d", reply.Code)
	}
	var wg sync.WaitGroup
	results := make(chan int, 4)
	for range cap(results) {
		wg.Go(func() {
			response := performRequest(runtime, http.MethodDelete, "/mcp", nil, mcpTestPeer, first)
			results <- response.Code
		})
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for code := range results {
		counts[code]++
	}
	if counts[204] != 1 || counts[404] != 3 {
		t.Fatalf("concurrent DELETE responses: %v", counts)
	}
	var sealed, method string
	if err := fixture.database.DB.QueryRow("SELECT e.method,r.sealed FROM events e JOIN event_evidence r ON r.event_id=e.id ORDER BY r.rowid DESC LIMIT 1").Scan(&method, &sealed); err != nil {
		t.Fatal(err)
	}
	record, err := evidence.Open(runtime.Config.EvidenceKey, sealed)
	if err != nil || method != "OTHER" || record.Summary != "DELETE /mcp" {
		t.Fatalf("termination evidence: method=%s summary=%q err=%v", method, record.Summary, err)
	}
	if reply := performRequest(runtime, http.MethodPost, "/mcp", ping, mcpTestPeer, first); reply.Code != 404 {
		t.Fatalf("terminated session returned %d", reply.Code)
	}
	if reply := performRequest(runtime, http.MethodPost, "/mcp", ping, mcpTestPeer, second); reply.Code != 200 {
		t.Fatalf("independent session returned %d", reply.Code)
	}
	restarted := &Runtime{Config: runtime.Config, now: runtime.now}
	peerRef := privacy.Digest(runtime.Config.PrivacyKey, "203.0.113.55", 24)
	if !runtime.validMCPSession(second["Mcp-Session-Id"], peerRef) || restarted.validMCPSession(second["Mcp-Session-Id"], peerRef) {
		t.Fatal("session was not bound to this process")
	}
	now := runtime.now().Add(MCPSessionSeconds * time.Second)
	runtime.now = func() time.Time { return now }
	runtime.seen = now
	runtime.policy.ExpiresAt = nil
	if reply := performRequest(runtime, http.MethodPost, "/mcp", ping, mcpTestPeer, second); reply.Code != 404 {
		t.Fatalf("expired session returned %d", reply.Code)
	}
}

func TestMCPSessionCapacityAndRecovery(t *testing.T) {
	var sessions mcpSessions
	const now = 1800000000
	for i := range maxMCPSessions {
		if !sessions.add(strconv.Itoa(i), strconv.Itoa(i/maxMCPSessionsPerPeer), now, now+10) {
			t.Fatalf("capacity refused entry %d", i)
		}
	}
	if sessions.add("one more", "new peer", now, now+11) || !sessions.active("0", now+10) {
		t.Fatal("full table exceeded capacity or removed a live session")
	}
	status := sessions.capacityStatus(now)
	if status["global_refused"] != 1 || status["source_refused"] != 0 || status["active"] != maxMCPSessions {
		t.Fatal("global capacity diagnostics are inconsistent")
	}
	if !sessions.add("replacement", "new peer", now+10, now+11) || len(sessions.expires) != 1 {
		t.Fatal("expired slots did not become available")
	}
}

func TestMCPSessionCapacityIsSharedFairly(t *testing.T) {
	var sessions mcpSessions
	const now = 1800000000
	for i := range maxMCPSessionsPerPeer {
		if !sessions.add(strconv.Itoa(i), "first peer", now, now+10) {
			t.Fatal("source budget refused an available slot")
		}
	}
	if sessions.add("extra", "first peer", now, now+11) || !sessions.add("second", "second peer", now, now+11) {
		t.Fatal("source capacity was not isolated")
	}
	status := sessions.capacityStatus(now)
	if status["source_refused"] != 1 || status["global_refused"] != 0 ||
		status["max_active_per_source"] != maxMCPSessionsPerPeer || status["active"] != maxMCPSessionsPerPeer+1 {
		t.Fatal("source capacity diagnostics are inconsistent")
	}
	if !sessions.remove("0") || !sessions.add("replacement", "first peer", now, now+11) {
		t.Fatal("closed session did not return its source budget")
	}
	if !sessions.add("after-expiry", "first peer", now+10, now+11) {
		t.Fatal("expired sessions did not return their source budget")
	}
	status = sessions.capacityStatus(now + 10)
	if status["active"] != 3 || status["max_active_per_source"] != 2 {
		t.Fatal("expired sessions still appear in capacity gauges")
	}
}

func TestMCPUnavailableAndPassive(t *testing.T) {
	fixture := newSensorFixture(t, true, 100)
	runtime := fixture.runtime
	headers := openTestMCP(t, runtime)
	read := []byte(`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"ops://staging/release"}}`)
	runtime.policy.Mode = "paused"
	reply := performRequest(runtime, http.MethodPost, "/mcp", read, mcpTestPeer, headers)
	if reply.Code != 503 || strings.Contains(reply.Body.String(), runtime.Persona.Build) || runtime.HTTPPassiveQueued.Load() != 1 {
		t.Fatalf("passive request: %d %s", reply.Code, reply.Body.String())
	}
	runtime.policy.Mode = "adaptive"
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer offline.Close()
	runtime.Config.ControlURL = offline.URL
	reply = performRequest(runtime, http.MethodPost, "/mcp", read, mcpTestPeer, headers)
	if reply.Code != 503 || strings.Contains(reply.Body.String(), runtime.Persona.Build) {
		t.Fatalf("offline request: %d %s", reply.Code, reply.Body.String())
	}
	reply = performRequest(runtime, http.MethodDelete, "/mcp", nil, mcpTestPeer, headers)
	if reply.Code != 503 {
		t.Fatalf("offline DELETE: %d", reply.Code)
	}
	runtime.Config.ControlURL = fixture.hub.URL
	if reply = performRequest(runtime, http.MethodPost, "/mcp", read, mcpTestPeer, headers); reply.Code != 404 {
		t.Fatalf("offline DELETE reactivated on reconnect: %d", reply.Code)
	}
	if pending, err := runtime.Outbox.Pending(t.Context()); err != nil || pending != 3 {
		t.Fatalf("local records=%d err=%v", pending, err)
	}
}
