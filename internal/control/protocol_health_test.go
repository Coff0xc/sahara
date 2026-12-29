package control

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/lureproto"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/traffic"
)

func TestProtocolHealthRegisteredLoopback(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.PilotCounters = true })
	v := registeredRuntime(t, f, "http")
	v.Config.MCPEnabled = true
	dir, err := privatefile.MkdirTemp(t.TempDir(), "template")
	if err != nil {
		t.Fatal(err)
	}
	v.Config.StatusTemplateFile = filepath.Join(dir, "local-private-fixture.status.json")
	if err := privatefile.WriteExclusive(v.Config.StatusTemplateFile, []byte(lureproto.SampleStatusTemplateV2())); err != nil {
		t.Fatal(err)
	}
	const loopback = "127.0.0.1:0"
	services, err := lureproto.Open(v, lureproto.Bind{Redis: loopback, FTP: loopback, MySQL: loopback, SMTP: loopback, Telnet: loopback, Status: loopback})
	if err != nil {
		t.Fatal(err)
	}
	v.ProtocolServices = services.ProtocolServices
	v.LureReport = services.Report
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- services.Serve(ctx) }()
	defer func() {
		cancel()
		if err := services.Close(); err != nil {
			t.Error(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("listener did not stop")
		}
	}()
	web := httptest.NewUnstartedServer(v.Handler())
	web.Listener = v.Traffic.Listener("http", web.Listener)
	web.Start()
	defer web.Close()
	v.SetListening(true)
	fixture, err := web.Client().Get(web.URL + "/_sensor/models/cloud/inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture.Body.Close()
	if fixture.StatusCode != 200 {
		t.Fatal("local inventory was not available")
	}
	query := func(protocol, text, want string) {
		t.Helper()
		c, err := net.DialTimeout("tcp", services.Addr(protocol), 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(c, text); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(io.LimitReader(c, 8192))
		if err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("unexpected %s response: %v", protocol, err)
		}
	}
	query("redis", "PING\r\nQUIT\r\n", "+PONG")
	query("status", "STATUS\r\nPREV\r\nNEXT\r\nQUIT\r\n", "409 Phase boundary")
	query("telnet", "LIST\r\nQUIT\r\n", "200 renderer")
	query("smtp", "NOOP\r\nQUIT\r\n", "221 ")
	query("ftp", "SYST\r\nQUIT\r\n", "215 ")
	request, err := http.NewRequestWithContext(ctx, "POST", web.URL+"/mcp/readonly", strings.NewReader(`{"jsonrpc":"2.0","id":"private-fixture-request","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Mcp-Method", "server/discover")
	request.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	resp, err := web.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal("discovery", resp.StatusCode)
	}
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	diagnostics := diagnostic(t, f)
	if diagnostics.ProtocolCatalog.Version != 1 || diagnostics.ProtocolCatalog.Release != Version {
		t.Fatal("protocol catalog version missing")
	}
	capabilities := map[string]bool{}
	for _, capability := range diagnostics.ProtocolCatalog.Services {
		if capabilities[capability.Protocol] || len(capability.Versions) == 0 || len(capability.Config) == 0 || len(capability.Operations) == 0 || len(capability.Clients) == 0 || capability.Observation == "" || capability.Boundary == "" || capability.Source == "" {
			t.Fatalf("incomplete protocol capability: %s", capability.Protocol)
		}
		if capability.Protocol == "modbus" || capability.Protocol == "mqtt" {
			if capability.Source != "standalone:"+capability.Protocol || len(capability.Config) != 1 || !strings.HasPrefix(capability.Config[0], "serve local-"+capability.Protocol+" --port ") {
				t.Fatalf("expected standalone local capability: %s", capability.Protocol)
			}
		}
		capabilities[capability.Protocol] = true
	}
	for _, protocol := range []string{"http", "ssh", "mcp", "redis", "mysql", "ftp", "smtp", "status", "telnet", "file-model", "cloud-model", "dns", "postgresql", "modbus", "mqtt"} {
		if !capabilities[protocol] {
			t.Fatalf("missing protocol capability: %s", protocol)
		}
	}
	h := diagnostics.Readings.Nodes["edge-01"]
	if h.ProtocolHealth == nil || h.ProtocolHealth.State != "fresh" || !h.ProtocolHealth.Summary.Valid() || h.Registration != 1 || len(h.ListenerTraffic["http"].Listeners) != 7 {
		t.Fatal("fresh protocol health with pilot and traffic required")
	}
	summary := h.ProtocolHealth.Summary
	if len(summary.LocalModels) != model.LocalModelCount || !summary.LocalModels[model.LocalCloud].Enabled || summary.LocalModels[model.LocalCloud].Served != 1 || summary.LocalModels[model.LocalDNS].Enabled {
		t.Fatal("registered model health missing", summary.LocalModels)
	}
	if summary.MCP.Counters["discover"] != 1 || summary.MCP.Counters["recorded"] != 1 || summary.MCP.Counters["readonly_accepted"] != 1 {
		t.Fatal("MCP totals")
	}
	for i, s := range summary.Services {
		if !s.Enabled || s.LoginRecords != (i < 4) || s.Recorded+s.Queued+s.RecordErrors != 0 {
			t.Fatal("unexpected login or capability", i)
		}
		if s.Protocol == "mysql" {
			if s.Accepted != 0 || s.Commands != 0 {
				t.Fatal("idle listener totals")
			}
		} else if s.Accepted != 1 || s.Commands < 2 {
			t.Fatal("connection and operation totals", s)
		}
	}
	if r := summary.Services[5]; !r.Navigation || r.Next != 1 || r.Boundary != 1 || r.Refused != 1 || r.Status != 1 || r.Commands != 4 {
		t.Fatal("navigation and refusal", r)
	}
	var events int
	if err := f.server.Store.DB.QueryRow("SELECT COUNT(*) FROM events").Scan(&events); err != nil || events != 1 {
		t.Fatal("health created synthetic records", events, err)
	}
	m := f.request(t, "GET", "/metrics", f.admin, nil)
	for _, line := range []string{
		`sahara_protocol_report_fresh{node="edge-01"} 1`,
		`sahara_protocol_enabled{node="edge-01",protocol="mysql"} 1`,
		`sahara_protocol_value{node="edge-01",protocol="cloud-model",field="served"} 1`,
		`sahara_protocol_feature{node="edge-01",protocol="status",feature="navigation"} 1`,
		`sahara_protocol_value{node="edge-01",protocol="status",field="boundary"} 1`,
		`sahara_protocol_value{node="edge-01",protocol="mcp",field="discover"} 1`,
		`sahara_protocol_value{node="edge-01",protocol="redis",field="commands"} 2`,
	} {
		if !strings.Contains(m.Body.String(), line) {
			t.Fatal("missing metric", line)
		}
	}
	if strings.Contains(m.Body.String(), `protocol="status",field="recorded"`) {
		t.Fatal("status handler pretended to record logins")
	}
	data, _ := json.Marshal(summary)
	var protocolLines strings.Builder
	for line := range strings.SplitSeq(m.Body.String(), "\n") {
		if strings.HasPrefix(line, "sahara_protocol_") {
			protocolLines.WriteString(line + "\n")
		}
	}
	for _, marker := range []string{"print-queue", "renderer", "scheduler", "private-fixture", "sahara.status", "127.0.0.1", "status_template", v.Config.EvidenceKey, f.node} {
		if marker == "" || strings.Contains(protocolLines.String(), marker) || strings.Contains(string(data), marker) {
			t.Fatal("protocol health contained local fixture or request data")
		}
	}
	for _, role := range []string{operator.Auditor, operator.Analyst} {
		token := loginTestOperator(t, f, provisionTestOperator(t, f, role))
		w := f.request(t, "GET", "/api/v1/health", token, nil)
		if role == operator.Auditor && (w.Code != 200 || !strings.Contains(w.Body.String(), `"discover":1`)) || role == operator.Analyst && w.Code != 403 {
			t.Fatal(role, w.Code)
		}
	}
	for _, path := range []string{"/api/v1/health", "/metrics", "/healthz", "/readyz"} {
		w := f.request(t, "GET", path, f.node, nil)
		if strings.Contains(w.Body.String(), "protocol_catalog") || strings.Contains(w.Body.String(), "protocol_health") || strings.Contains(w.Body.String(), "sahara_protocol_") {
			t.Fatal("protocol health outside administration", path)
		}
	}
}

func TestProtocolHealthRoleExpiryRestartAndRegistration(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.AllowLegacy = true })
	h := model.ProtocolHealth{Version: 1, MCP: model.MCPHealth{Counters: map[string]uint64{}}, Services: model.EmptyProtocolServices()}
	h.Services[0] = model.ProtocolService{Protocol: "redis", Enabled: true, LoginRecords: true, Accepted: 3, Commands: 9, Refused: 1, Recorded: 2, Queued: 1, RecordErrors: 1}
	data, _ := json.Marshal(h)
	input := heartbeatInput{SensorID: "edge-01-http", Protocols: data}
	call := func(token string, want int, negotiated bool) {
		t.Helper()
		w := f.request(t, "POST", "/internal/v1/heartbeat", token, input)
		if w.Code != want || strings.Contains(w.Body.String(), `"protocol_health_version":1`) != negotiated {
			t.Fatal(input.SensorID, w.Code, want)
		}
	}
	status := func(state string, commands uint64) {
		t.Helper()
		s := diagnostic(t, f).Readings.Nodes["edge-01"].ProtocolHealth
		if s == nil || s.State != state || state == "fresh" && (s.Summary == nil || s.Summary.Services[0].Commands != commands) || state != "fresh" && s.Summary != nil {
			t.Fatal("bad state", state, s)
		}
		metrics := f.request(t, "GET", "/metrics", f.admin, nil).Body.String()
		if strings.Contains(metrics, `sahara_protocol_value{node="edge-01"`) != (state == "fresh") {
			t.Fatal("metrics state", state)
		}
	}
	input.SensorID = "unregistered-http"
	call(f.config.SensorToken, 403, false)
	input.Protocols = nil
	call(f.config.SensorToken, 200, false)
	for _, role := range []string{"ssh", "agent"} {
		input.SensorID = "edge-01-" + role
		input.Protocols = data
		call(f.node, 422, false)
		input.Protocols = nil
		call(f.node, 200, false)
	}
	input.SensorID = "edge-01-http"
	call(f.node, 200, true)
	status("unknown", 0)
	input.Protocols = data
	call(f.node, 200, true)
	status("fresh", 9)
	for _, body := range []map[string]any{
		{"sensor_id": input.SensorID, "Protocol_Health": h},
		{"sensor_id": input.SensorID, "protocol_health": h, "Protocol_Health": h},
		{"sensor_id": input.SensorID, "other": 1},
		{"sensor_id": input.SensorID, "listener_traffic": []any{map[string]any{"protocol": "http", "other": 1}}},
	} {
		if w := f.request(t, "POST", "/internal/v1/heartbeat", f.node, body); w.Code != 422 {
			t.Fatal("unexpected heartbeat field accepted", w.Code)
		}
	}
	input.Traffic = traffic.Snapshot{{Protocol: "http"}}
	call(f.node, 422, false)
	input.Traffic = nil
	for _, bad := range []string{"null", "{}", strings.Replace(string(data), "redis", "private-service", 1), strings.Replace(string(data), `"enabled":true`, `"unexpected":"private"`, 1)} {
		input.Protocols = json.RawMessage(bad)
		call(f.node, 422, false)
	}
	status("fresh", 9)
	input.Protocols = nil
	input.SensorID = "edge-01-ssh"
	call(f.node, 200, false)
	status("fresh", 9)
	input.SensorID = "edge-01-http"
	call(f.node, 200, true)
	status("unknown", 0)
	h.Services[0] = model.ProtocolService{Protocol: "redis", Enabled: true, LoginRecords: true}
	input.Protocols, _ = json.Marshal(h)
	call(f.node, 200, true)
	status("fresh", 0)
	now := time.Now()
	f.server.terminalMu.Lock()
	f.server.recordProtocolSample("edge-01", 1, &h, now.Add(-capacityReportTTL))
	f.server.terminalMu.Unlock()
	status("stale", 0)
	if x := f.server.protocolHealth("edge-01", 1, now.Add(-time.Second)); x.Summary != nil || x.State != "stale" {
		t.Fatal("expired reading resurrected")
	}
	call(f.node, 200, true)
	rotated, err := f.server.Registry.Credential(t.Context(), "edge-01", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	status("unknown", 0)
	newToken := rotated["sensor_token"].(string)
	call(newToken, 200, true)
	f.server.terminalMu.Lock()
	f.server.recordProtocolSample("edge-01", 1, nil, time.Now())
	f.server.terminalMu.Unlock()
	status("fresh", 0)
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 2, false); err != nil {
		t.Fatal(err)
	}
	if diagnostic(t, f).Readings.Nodes["edge-01"].ProtocolHealth != nil || strings.Contains(f.request(t, "GET", "/metrics", f.admin, nil).Body.String(), `sahara_protocol_report_fresh{node="edge-01"}`) {
		t.Fatal("revoked sample exposed")
	}
}
