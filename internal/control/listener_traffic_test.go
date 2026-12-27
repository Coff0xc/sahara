package control

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/terminal"
	"github.com/Coff0xc/sahara/internal/traffic"
)

func TestListenerTrafficRegisteredLoopback(t *testing.T) {
	f := newControlFixture(t)
	if _, ok, err := f.server.Store.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 1, Mode: "paused", TTLSeconds: 300}, ""); err != nil || !ok {
		t.Fatal(err)
	}
	web := registeredRuntime(t, f, "http")
	ssh := registeredRuntime(t, f, "ssh")
	s := httptest.NewUnstartedServer(web.Handler())
	s.Listener = web.Traffic.Listener("http", s.Listener)
	s.Start()
	defer s.Close()
	resp, err := s.Client().Get(s.URL + "/_sensor/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	s.Close()
	if err := web.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	server, err := terminal.NewServer(ssh)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := server.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, addr.String()) }()
	// A paused listener refuses the connection before application traffic.
	conn, err := net.DialTimeout("tcp", addr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := conn.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatal("expected a closed, paused listener")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not stop")
	}
	if err := ssh.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := diagnostic(t, f).Readings.Nodes["edge-01"].ListenerTraffic
	for _, role := range []string{"http", "ssh"} {
		status := rows[role]
		if status.State != "fresh" || status.ReportedAt <= 0 || !status.Listeners.Valid(role) || len(status.Listeners) != 1 {
			t.Fatal(role, status)
		}
		r := status.Listeners[0]
		if r.Accepted != 1 || r.Closed != 1 || r.Active != 0 || role == "ssh" && r.Rejected != 1 || role == "http" && (r.Received == 0 || r.Sent == 0) {
			t.Fatal(role, r)
		}
	}
	scrape := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
	if scrape.Code != 200 || !strings.Contains(scrape.Body.String(), `sahara_listener_rejected{node="edge-01",role="ssh",protocol="ssh"} 1`) {
		t.Fatal("missing SSH counter")
	}
}

func TestListenerTrafficExpiryRevocationAndRoles(t *testing.T) {
	f := newControlFixture(t)
	input := heartbeatInput{SensorID: "edge-01-http"}
	call := func(want int) {
		t.Helper()
		got := f.request(t, "POST", "/internal/v1/heartbeat", f.node, input)
		if got.Code != want || want == 200 && !strings.Contains(got.Body.String(), `"listener_traffic_version":1`) {
			t.Fatal(got.Code)
		}
	}
	call(200)
	if got := diagnostic(t, f).Readings.Nodes["edge-01"].ListenerTraffic["http"]; got.State != "unknown" || got.Listeners != nil {
		t.Fatal(got)
	}
	for _, role := range []string{"ssh", "http", "agent"} {
		input.SensorID = "edge-01-" + role
		input.Traffic = traffic.Snapshot{{Protocol: "control"}}
		call(422)
	}
	input.SensorID = "edge-01-http"
	input.Traffic = traffic.Snapshot{{Protocol: "http", Accepted: 3, Active: 1, Closed: 2, DurationMS: 1783, Received: 501, Sent: 78, Limited: 2}, {Protocol: "redis", Accepted: 1, Closed: 1, Rejected: 1}}
	call(200)
	metrics := func() string { return f.request(t, "GET", "/metrics", f.admin, nil).Body.String() }
	const tag = `{node="edge-01",role="http",protocol="http"}`
	const fresh = `sahara_listener_report_fresh{node="edge-01",role="http"}`
	m := metrics()
	for _, part := range []string{fresh + " 1", "sahara_listener_received_bytes" + tag + " 501", "sahara_listener_closed_duration_seconds" + tag + " 1.783", `sahara_listener_rejected{node="edge-01",role="http",protocol="redis"} 1`} {
		if !strings.Contains(m, part) {
			t.Fatal("missing traffic gauge", part)
		}
	}
	legacy := input.Traffic
	input.Traffic = nil
	call(200)
	if strings.Contains(metrics(), tag) {
		t.Fatal("previous report survived a legacy heartbeat")
	}
	input.Traffic = legacy
	call(200)
	for _, role := range []string{operator.Auditor, operator.Analyst} {
		auth := loginTestOperator(t, f, provisionTestOperator(t, f, role))
		w := f.request(t, "GET", "/api/v1/health", auth, nil)
		if role == operator.Auditor && (w.Code != 200 || !strings.Contains(w.Body.String(), `"received_bytes":501`)) || role == operator.Analyst && w.Code != 403 {
			t.Fatal(role, w.Code)
		}
	}
	if w := f.request(t, "GET", "/api/v1/health", f.node, nil); w.Code != 401 {
		t.Fatal("node was able to read health")
	}
	f.server.terminalMu.Lock()
	f.server.recordListenerSample(input.SensorID, input.Traffic, time.Now().Add(-capacityReportTTL))
	f.server.terminalMu.Unlock()
	got := diagnostic(t, f).Readings.Nodes["edge-01"].ListenerTraffic["http"]
	m = metrics()
	if got.State != "stale" || got.ReportedAt == 0 || got.Listeners != nil || strings.Contains(m, tag) || !strings.Contains(m, fresh+" 0") {
		t.Fatal("stale report exposed", got)
	}
	call(200)
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 1, false); err != nil {
		t.Fatal(err)
	}
	if diagnostic(t, f).Readings.Nodes["edge-01"].ListenerTraffic != nil || strings.Contains(metrics(), fresh) {
		t.Fatal("revoked report exposed")
	}
}
