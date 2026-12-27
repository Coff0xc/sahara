package sensor

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/model"
)

func TestProtocolHealthNegotiationAndFallback(t *testing.T) {
	f := newSensorFixture(t, true, 120)
	v := f.runtime
	v.Config.NodeID = "edge-01"
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	v.Traffic.Listener("http", l)
	var calls atomic.Int32
	const modern = `{"status":"ok","listener_traffic_version":1,"pilot_counters_version":1,"protocol_health_version":1}`
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		b, err := io.ReadAll(r.Body)
		var in heartbeatInput
		if err != nil || r.Method != "POST" || r.URL.Path != "/internal/v1/heartbeat" || len(b) > api.MaxDocumentBody || json.Unmarshal(b, &in) != nil || in.Queue == nil {
			t.Error("bad heartbeat", n)
			return
		}
		modernExpected := n == 2 || n == 4 || n == 6 || n == 10
		othersExpected := n >= 2 && n <= 7 || n == 10
		if (in.Protocols != nil) != modernExpected || (len(in.Traffic) > 0) != othersExpected || (in.Queue.Admission != nil) != othersExpected {
			t.Errorf("send %d protocol=%t traffic=%t pilot=%t", n, in.Protocols != nil, len(in.Traffic) > 0, in.Queue.Admission != nil)
		}
		if in.Protocols != nil && (!in.Protocols.Valid() || !in.Protocols.MCP.Enabled) {
			t.Error("invalid report")
		}
		switch n {
		case 2, 6, 7:
			w.WriteHeader(422)
		case 4:
			w.WriteHeader(413)
		case 8:
			_, _ = io.WriteString(w, `{"status":"ok","protocol_health_version":2}`)
		case 10:
			w.WriteHeader(403)
		default:
			_, _ = io.WriteString(w, modern)
		}
	}))
	defer hub.Close()
	v.Config.ControlURL = hub.URL
	v.Client = hub.Client()
	input := heartbeatInput{SensorID: v.Config.SensorID, Queue: &model.QueueUsage{}}
	for _, expected := range []int32{1, 3, 5, 8, 9, 10} {
		err := v.sendHeartbeat(t.Context(), input)
		if (err != nil) != (expected == 10) || calls.Load() != expected {
			t.Fatal(expected, calls.Load(), err)
		}
		if input.Queue.Admission != nil {
			t.Fatal("shared input mutated")
		}
	}
}

func TestProtocolHealthExplicitCapability(t *testing.T) {
	for _, bad := range []string{
		`{"status":"ok","Protocol_Health_Version":1}`,
		`{"status":"ok","protocol_health_version":1,"Protocol_Health_Version":1}`,
		`{"status":"ok","protocol_health_version":1,"protocol_health_version":1}`,
		`{"status":"ok","protocol_health_version":"1"}`,
		`{"Status":"ok","protocol_health_version":1}`,
		`{"status":"ok","protocol_health_version":1,"STATUS":"ok"}`,
		`{"status":"ok","protocol_health_version":2}`,
		`{"status":"ok","protocol_health_version":null}`,
	} {
		if protocolAcknowledged([]byte(bad)) {
			t.Fatal("ambiguous capability accepted")
		}
	}
}

func TestProtocolHealthTransportScopeAndSize(t *testing.T) {
	f := newSensorFixture(t, true, 100)
	v := f.runtime
	v.Config.NodeID = "edge-01"
	var observed atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var input heartbeatInput
		if len(b) > api.MaxDocumentBody || json.Unmarshal(b, &input) != nil || input.Protocols != nil {
			t.Error("unexpected report or oversized heartbeat")
		}
		_, _ = io.WriteString(w, `{"status":"ok","protocol_health_version":1}`)
		observed.Add(1)
	}))
	defer hub.Close()
	v.Config.ControlURL = hub.URL
	v.Client = hub.Client()
	send := func(in heartbeatInput) {
		t.Helper()
		v.reportProtocols = true
		if err := v.sendHeartbeat(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	send(heartbeatInput{SensorID: "edge-01-ssh"})
	send(heartbeatInput{SensorID: "edge-01-agent"})
	send(heartbeatInput{SensorID: "other-http"})
	input := heartbeatInput{SensorID: "edge-01-http"}
	v.Config.NodeID = ""
	send(input)
	v.Config.NodeID = "edge-01"
	v.ProtocolServices = func() []model.ProtocolService { return []model.ProtocolService{{Protocol: "private-label"}} }
	send(input)
	v.ProtocolServices = nil
	v.Config.RedisPort = 1234
	send(input)
	v.Config.RedisPort = 0
	input.Workflow = &model.WorkflowCapabilities{Version: strings.Repeat("x", 14<<10)}
	send(input)
	if observed.Load() != 7 {
		t.Fatal("unexpected retries")
	}
}

func TestProtocolHealthMCPAndDurability(t *testing.T) {
	f := newSensorFixture(t, true, 100)
	v := f.runtime
	headers := openTestMCP(t, v)
	for _, method := range []string{"resources/list", "resources/templates/list", "prompts/list", "tools/list", "private-method-fixture"} {
		raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":{}}`)
		w := performRequest(v, "POST", "/mcp", raw, mcpTestPeer, headers)
		if w.Code != 200 {
			t.Fatal("legacy response", w.Code)
		}
	}
	if w := performRequest(v, "DELETE", "/mcp", nil, mcpTestPeer, headers); w.Code != 204 {
		t.Fatal(w.Code)
	}
	send := func(method string, params map[string]any, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		v.Handler().ServeHTTP(w, modernRequest(method, params, mcpReadOnlyVersion))
		if w.Code != want {
			t.Fatal("readonly response", w.Code)
		}
	}
	send("server/discover", nil, 200)
	send("resources/read", map[string]any{"uri": mcpReleaseURI}, 200)
	send("prompts/list", nil, 200)
	send("private-method-fixture", nil, 404)
	h := v.protocolHealth()
	if !h.Valid() {
		t.Fatal("invalid protocol snapshot")
	}
	counters := h.MCP.Counters
	for name, want := range map[string]uint64{"initialize": 1, "resources_list": 1, "templates_list": 1, "prompts_list": 2, "tools_list": 1, "discover": 1, "resources_read": 1, "readonly_accepted": 3, "readonly_rejected": 1, "rpc_errors": 2, "recorded": 12, "queued": 0, "record_errors": 0, "sessions": 0} {
		if counters[name] != want {
			t.Errorf("%s = %d want %d", name, counters[name], want)
		}
	}
	raw, _ := json.Marshal(h)
	for _, private := range []string{headers["Mcp-Session-Id"], mcpReleaseURI, "private-method-fixture", "request-1", "client.invalid", "203.0.113.", v.Config.EvidenceKey, v.Config.SensorToken, v.Persona.Service} {
		if private != "" && strings.Contains(string(raw), private) {
			t.Fatal("unexpected client or service material in summary")
		}
	}
	if _, err := model.DecodeProtocolHealth(raw); err != nil {
		t.Fatal(err)
	}
	f.hub.Close()
	send("prompts/list", nil, 503)
	v.Config.EvidenceKey = "invalid-fixture"
	send("resources/list", nil, 503)
	c := v.protocolHealth().MCP.Counters
	if c["recorded"] != 12 || c["queued"] != 1 || c["record_errors"] != 1 {
		t.Fatal("durability mixed up", c["recorded"], c["queued"], c["record_errors"])
	}
	if pending, err := v.Outbox.Pending(t.Context()); err != nil || pending != 1 {
		t.Fatal("telemetry changed queue", pending, err)
	}
	v.Config.MCPEnabled = false
	h = v.protocolHealth()
	if !h.Valid() || h.MCP.Enabled || len(h.MCP.Counters) != 0 {
		t.Fatal("disabled MCP disclosed previous counts")
	}
}
