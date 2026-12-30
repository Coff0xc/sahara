package terminal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/simflow"
	"github.com/Coff0xc/sahara/internal/swarm"
	"golang.org/x/crypto/ssh"
)

// The hub only assigns the HTTP service and acknowledges observations. There
// is no shared test book: HTTP/MCP and the SSH server open separate runtimes.
func TestSimFlowCrossProtocolRestart(t *testing.T) {
	control := &capturedControl{}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/heartbeat" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "swarm": swarm.Program{
				Generation: 1, Revision: 1, Services: []string{"fulfillment-orders"},
			}})
			return
		}
		control.ServeHTTP(w, r)
	}))
	defer hub.Close()
	cfg := config.Defaults()
	cfg.StateDir = t.TempDir()
	cfg.NodeID, cfg.SensorID = "lab-01", "lab-01-http"
	cfg.PersonaSeed = strings.Repeat("a", 64)
	cfg.SensorToken, cfg.PrivacyKey = strings.Repeat("s", 40), strings.Repeat("p", 40)
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ControlURL, cfg.EvidenceKey, cfg.RequestsPerMinute = hub.URL, key, 120
	cfg.MCPEnabled, cfg.SimFlowEnabled = true, true
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.SimFlowDir = filepath.Join(root, "ledger")
	if err := privatefile.Mkdir(cfg.SimFlowDir); err != nil {
		t.Fatal(err)
	}
	cfg.SimFlowSite, cfg.SimFlowGeneration = "lab-a", "run-1"
	var code, sshKey string
	if !t.Run("fulfill", func(t *testing.T) {
		rt := flowRuntime(t, cfg)
		web := flowBrowser(t, rt)
		created := web(`{"action":"workspace_create"}`, 200)
		code = created.ResumeCode
		if !simflow.ValidLedgerCode(code) || created.Code != "workspace_created" {
			t.Fatal("missing HTTP workspace")
		}
		draft := web(`{"action":"create","item":"SKU-1001","quantity":5,"request_id":"draft"}`, 200)
		if draft.Order == nil || draft.Order.ID != "ORD-0001" || draft.Order.Revision != 1 || draft.ResumeCode != "" {
			t.Fatal("missing HTTP draft or repeated code")
		}
		flowBrowser(t, rt) // Same HTTP peer, new cookie.
		flowMCP(t, rt, code)
		dial, _, terminalKey := newConfiguredPTYDialer(t, control, func(c *config.Config) {
			*c = cfg
			c.SensorID = "lab-01-ssh"
			c.SSHRecording = true
		})
		sshKey = terminalKey
		flowShipment(t, dial(), code)
		if r := web("list", 200); len(r.Orders) != 1 || r.Orders[0].State != "settled" {
			t.Fatal("SSH changes not visible to original HTTP session")
		}
	}) || code == "" {
		return
	}

	// Subtest cleanup has stopped the server and closed both SQLite handles.
	open := fmt.Sprintf(`{"action":"workspace_open","resume_code":%q}`, code)
	for _, isolation := range []struct{ site, generation string }{{"lab-a", "run-2"}, {"lab-b", "run-1"}} {
		t.Run(isolation.site+"-"+isolation.generation, func(t *testing.T) {
			other := cfg
			other.SimFlowSite, other.SimFlowGeneration = isolation.site, isolation.generation
			web := flowBrowser(t, flowRuntime(t, other))
			if web(open, 404).Code != "workspace_unavailable" || len(web("list", 200).Orders) != 0 {
				t.Fatal("workspace crossed an isolation boundary")
			}
		})
	}
	t.Run("restart", func(t *testing.T) {
		web := flowBrowser(t, flowRuntime(t, cfg))
		if web(open, 200).Code != "workspace_opened" {
			t.Fatal("failed to resume")
		}
		replay := web(`{"action":"receive","id":"ORD-0001","quantity":2,"request_id":"batch-a","revision":3}`, 200)
		if !replay.Replayed || replay.Order == nil || replay.Order.Revision != 4 || replay.Order.Received != 2 {
			t.Fatal("lost original SSH receipt")
		}
		list := web("list", 200)
		if len(list.Orders) != 1 || len(list.Items) == 0 || list.Items[0].Available != 21 || list.Items[0].Reserved != 0 {
			t.Fatal("incorrect stock after restart")
		}
		o := list.Orders[0]
		if o.State != "settled" || o.Revision != 7 || o.Dispatched != 5 || o.Received != 3 || o.Returned != 2 || o.InTransit != 0 || o.SettledCents != 3897 {
			t.Fatal("incorrect settlement")
		}
		h := web("history", 200).History
		if len(h) != 7 {
			t.Fatal("duplicate or missing revisions")
		}
		for i, a := range []string{"create", "confirm", "dispatch", "receive", "receive", "return", "settle"} {
			if h[i].Action != a || h[i].Order.Revision != i+1 || h[i].Order.ID != o.ID {
				t.Fatalf("wrong history at revision %d", i+1)
			}
		}
		if web(`{"action":"workspace_leave"}`, 200).Code != "workspace_left" || len(web("list", 200).Orders) != 0 {
			t.Fatal("leave retained shared orders")
		}
	})
	for _, dir := range []string{cfg.SimFlowDir, cfg.StateDir} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(path)
			if bytes.Contains(b, []byte(code)) {
				t.Error("plaintext workspace code persisted")
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	control.mu.Lock()
	defer control.mu.Unlock()
	seen := map[string]bool{}
	for _, obs := range control.observations {
		data, err := json.Marshal(obs)
		if err != nil || bytes.Contains(data, []byte(code)) {
			t.Fatal("unsafe observation")
		}
		if obs.Evidence == "" && obs.SimFlow == nil {
			continue
		}
		evidenceKey := key
		if obs.SensorID == "lab-01-ssh" {
			evidenceKey = sshKey
		}
		record, err := evidence.Open(evidenceKey, obs.Evidence)
		if err != nil {
			t.Fatal("unreadable evidence")
		}
		raw, err := json.Marshal(record)
		if err != nil || bytes.Contains(raw, []byte(code)) {
			t.Fatal("unsafe evidence")
		}
		if f := obs.SimFlow; f != nil {
			if obs.Validate() != nil || !f.MatchesEvidence(record) {
				t.Fatalf("invalid %s %s event", f.Entry, f.Action)
			}
			seen[fmt.Sprintf("%s/%s/%t", f.Entry, f.Action, f.Replayed)] = true
		}
	}
	for _, event := range []string{"http/create/false", "mcp/dispatch/false", "ssh/settle/false", "http/receive/true"} {
		if !seen[event] {
			t.Errorf("missing event %s", event)
		}
	}
}

func flowRuntime(t *testing.T, cfg config.Config) *sensor.Runtime {
	t.Helper()
	rt, err := sensor.NewHTTP(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Keep the real assignment and policy fresh while another runtime
	// completes multiple durable writes, as a running sensor would.
	done := rt.Start(t.Context())
	t.Cleanup(func() { <-done })
	return rt
}

type flowResponse struct {
	simflow.Result
	ResumeCode string `json:"resume_code"`
}

func flowBrowser(t *testing.T, rt *sensor.Runtime) func(string, int) flowResponse {
	t.Helper()
	var cookie *http.Cookie
	call := func(body string, status int) flowResponse {
		t.Helper()
		method, path := "POST", "/fulfillment/v1/orders"
		if body == "list" || body == "history" {
			method, path, body = "GET", path+"?action="+body, ""
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, req)
		var reply flowResponse
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Status != status {
			t.Fatalf("HTTP %s got %d/%d, want %d", method, w.Code, reply.Status, status)
		}
		if cookie == nil {
			cookies := w.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatal("missing cookie")
			}
			cookie = cookies[0]
		}
		return reply
	}
	if len(call("list", 200).Orders) != 0 {
		t.Fatal("new HTTP session saw shared orders")
	}
	return call
}

func flowMCP(t *testing.T, rt *sensor.Runtime, code string) {
	t.Helper()
	var session string
	send := func(body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if session != "" {
			r.Header.Set("Mcp-Session-Id", session)
			r.Header.Set("Mcp-Protocol-Version", sensor.MCPProtocolVersion)
		}
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), code) {
			t.Fatalf("unexpected MCP response, HTTP %d", w.Code)
		}
		return w
	}
	init := send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`, 200)
	session = init.Header().Get("Mcp-Session-Id")
	if session == "" {
		t.Fatal("missing MCP session")
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202)
	call := func(id int, action, args string) simflow.Result {
		t.Helper()
		meta := ""
		if action == "workspace_open" {
			meta = fmt.Sprintf(`,"_meta":{"sahara.local/resume_code":%q}`, code)
		}
		w := send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"fulfillment_%s","arguments":%s%s}}`, id, action, args, meta), 200)
		var reply struct {
			Result struct{ StructuredContent simflow.Result }
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Result.StructuredContent.Status != 200 {
			t.Fatalf("MCP %s failed", action)
		}
		return reply.Result.StructuredContent
	}
	if len(call(2, "list", "{}").Orders) != 0 || call(3, "workspace_open", "{}").Code != "workspace_opened" {
		t.Fatal("MCP binding")
	}
	if o := call(4, "confirm", `{"id":"ORD-0001","revision":1,"request_id":"confirm"}`).Order; o == nil || o.State != "confirmed" {
		t.Fatal("MCP confirmation")
	}
	if o := call(5, "dispatch", `{"id":"ORD-0001","revision":2,"request_id":"ship"}`).Order; o == nil || o.InTransit != 5 {
		t.Fatal("MCP dispatch")
	}
}

func flowShipment(t *testing.T, client *ssh.Client, code string) {
	t.Helper()
	ch, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	if err := ch.RequestPty("xterm", 24, 100, ssh.TerminalModes{ssh.ECHO: 1, ssh.ICANON: 1}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ch.Stdout = &out
	ch.Stdin = strings.NewReader("orderctl list\norderctl workspace_open\n" + code + "\n" +
		"orderctl receive ORD-0001 2 batch-a 3\norderctl receive ORD-0001 1 batch-b 4\n" +
		"orderctl return ORD-0001 unsent 5\norderctl settle ORD-0001 bill 6\nexit\n")
	if err := ch.Shell(); err != nil {
		t.Fatal(err)
	}
	// One shell runs several durable deliveries plus SQLite commits.
	done := make(chan error, 1)
	go func() { done <- ch.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("SSH fulfillment timed out")
	}
	if strings.Contains(out.String(), code) {
		t.Fatal("resume code echoed")
	}
	for _, want := range []string{"Orders: 0", "workspace_opened", "state=partially_received rev=4", "state=partially_received rev=5", "state=returned rev=6", "state=settled rev=7", "settled_cents=3897"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("SSH missing %q", want)
		}
	}
}
