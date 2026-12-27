package control

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/google/uuid"
)

func TestAgentQuarantineHealthLifecycle(t *testing.T) {
	f := newControlFixture(t)
	const sensor = "edge-01-agent"
	summary := delivery.AgentDeadSummary{Limit: 10, Total: 4, Invalid: 1, Control422: 2, Control409: 1, UnderHour: 2, Older: 1, UnknownAge: 1}
	call := func(sensor string, in *delivery.AgentDeadSummary, want int) {
		t.Helper()
		w := f.request(t, "POST", "/internal/v1/heartbeat", f.node, heartbeatInput{SensorID: sensor, AgentDead: in})
		if w.Code != want || want == 200 && !strings.Contains(w.Body.String(), `"agent_dead_version":1`) {
			t.Fatal("heartbeat", w.Code)
		}
	}
	status := func() *agentDeadStatus { return diagnostic(t, f).Readings.Nodes["edge-01"].AgentDead }
	metrics := func() string { return f.request(t, "GET", "/metrics", f.admin, nil).Body.String() }
	const depth = `sahara_agent_deadletter_depth{node="edge-01"}`
	const fresh = `sahara_agent_deadletter_report_fresh{node="edge-01"}`
	call(sensor, nil, 200)
	if got := status(); got.State != "unknown" || got.Summary != nil || strings.Contains(metrics(), depth) {
		t.Fatal("missing sample looked empty")
	}
	call("edge-01-http", &summary, 422)
	call("edge-02-agent", &summary, 403)
	bad := summary
	bad.Invalid++
	call(sensor, &bad, 422)
	bad = summary
	bad.UnderHour--
	call(sensor, &bad, 422)
	call(sensor, &summary, 200)
	if got := status(); got.State != "fresh" || got.ReportedAt == 0 || got.Summary == nil || *got.Summary != summary {
		t.Fatalf("%+v", got)
	}
	m := metrics()
	for _, line := range []string{fresh + " 1", depth + " 4", `sahara_agent_deadletter_by_reason{node="edge-01",reason="control_422"} 2`, `sahara_agent_deadletter_by_age{node="edge-01",age="older"} 1`} {
		if !strings.Contains(m, line) {
			t.Fatal("missing measurement", line)
		}
	}
	call(sensor, nil, 200)
	if status().State != "unknown" {
		t.Fatal("legacy heartbeat did not withdraw sample")
	}
	f.server.terminalMu.Lock()
	f.server.recordAgentDeadSample("edge-01", 1, &summary, time.Now().Add(-capacityReportTTL))
	f.server.terminalMu.Unlock()
	if got := status(); got.State != "stale" || got.ReportedAt == 0 || got.Summary != nil || strings.Contains(metrics(), depth) {
		t.Fatal("expired values exposed")
	}
	call(sensor, &summary, 200)
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 1, true); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.State != "unknown" || got.Summary != nil || strings.Contains(metrics(), depth) {
		t.Fatal("rotated gateway values exposed")
	}
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 2, false); err != nil {
		t.Fatal(err)
	}
	if status() != nil || strings.Contains(metrics(), fresh) {
		t.Fatal("revoked node values exposed")
	}
}

func TestAgentQuarantinePreflight(t *testing.T) {
	f := newControlFixture(t)
	const path = "/internal/v1/agent-actions/preflight"
	now := time.Now()
	identity := nodes.Identity{ID: "edge-01", Version: 1}
	action := insider.Action{EventID: uuid.NewString(), AgentID: "test-agent", Principal: "demo", Action: "read", Resource: "/test", ObservedAt: model.Epoch(now.Add(-time.Second))}
	input := agentPreflight{identity.ID + "-agent", action.EventID, action.ObservedAt}
	check := func(in agentPreflight, want int) {
		t.Helper()
		w := f.request(t, "POST", path, f.node, in)
		if w.Code != want {
			t.Fatalf("preflight got %d want %d", w.Code, want)
		}
		if want == 200 {
			if !strings.Contains(w.Body.String(), `"status":"eligible"`) || !strings.Contains(w.Body.String(), in.EventID) {
				t.Fatal("missing decision")
			}
		} else if strings.Contains(w.Body.String(), in.EventID) || !strings.Contains(w.Body.String(), "agent_review_unavailable") {
			t.Fatal("denial contains record detail")
		}
	}
	if w := f.request(t, "POST", path, f.admin, input); w.Code != 401 {
		t.Fatal("admin is not gateway")
	}
	check(input, 409)
	earlier := now.Add(-4 * time.Minute)
	malformed := action
	malformed.AgentID = ""
	f.server.agentRejections.remember(identity, malformed, earlier)
	check(input, 409)
	f.server.agentRejections.remember(nodes.Identity{ID: identity.ID, Version: 2}, action, earlier)
	check(input, 409)
	f.server.agentRejections.remember(identity, action, earlier)
	check(input, 200)
	if _, found, err := f.server.Store.AgentEvent(t.Context(), input.EventID); err != nil || found {
		t.Fatal("preflight inserted data", err)
	}
	wrong := input
	wrong.SensorID = "edge-02-agent"
	check(wrong, 409)
	wrong = input
	wrong.ObservedAt++
	check(wrong, 409)
	wrong = input
	wrong.EventID = uuid.NewString()
	check(wrong, 409)
	if w := f.request(t, "POST", "/internal/v1/agent-actions", f.node, action); w.Code != http.StatusAccepted {
		t.Fatal(w.Code)
	}
	check(input, 409)
	action.EventID = uuid.NewString()
	action.ObservedAt = model.Epoch(now.Add(4 * time.Minute))
	if w := f.request(t, "POST", "/internal/v1/agent-actions", f.node, action); w.Code != 422 {
		t.Fatal(w.Code)
	}
	input = agentPreflight{identity.ID + "-agent", action.EventID, action.ObservedAt}
	check(input, 409)
	key := agentClockKey{input, 1}
	if !f.server.agentRejections.allows(key, now.Add(5*time.Minute)) || f.server.agentRejections.allows(key, now.Add(15*time.Minute)) {
		t.Fatal("clock recheck window")
	}
	action.EventID = uuid.NewString()
	action.ObservedAt = model.Epoch(now.Add(-time.Second))
	input = agentPreflight{identity.ID + "-agent", action.EventID, action.ObservedAt}
	f.server.agentRejections.remember(identity, action, earlier)
	check(input, 200)
	if ok, err := f.server.Store.AgentReviewEligible(t.Context(), identity.ID, identity.Version, input.EventID, 1, time.Now()); err != nil || ok {
		t.Fatal("accepted at quota", err)
	}
	if ok, err := f.server.Store.AgentReviewEligible(t.Context(), identity.ID, identity.Version+1, input.EventID, 100, time.Now()); err != nil || ok {
		t.Fatal("wrong revision", err)
	}
	if _, ok, err := f.server.Store.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 1, Mode: "paused", TTLSeconds: 300}, ""); err != nil || !ok {
		t.Fatal(err)
	}
	check(input, 409)
	if _, err := f.server.Registry.Credential(t.Context(), identity.ID, 1, false); err != nil {
		t.Fatal(err)
	}
	if w := f.request(t, "POST", path, f.node, input); w.Code != 401 {
		t.Fatal("revoked gateway")
	}
}
