package sensor

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func mcpBusinessRequest(rt *Runtime, headers map[string]string, name, args string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"business_%s","arguments":%s}}`, name, args)
	return performRequest(rt, "POST", "/mcp", []byte(body), mcpTestPeer, headers)
}

func mcpBusinessCall(t *testing.T, rt *Runtime, headers map[string]string, name, args string, status int) businessReply {
	t.Helper()
	w := mcpBusinessRequest(rt, headers, name, args)
	var envelope struct {
		Result struct {
			StructuredContent businessReply
			Content           []struct{ Text string }
			IsError           bool
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
		t.Fatalf("%s transport %d", name, w.Code)
	}
	r := envelope.Result.StructuredContent
	if !r.Simulated || r.Status != status || envelope.Result.IsError != (status >= 400) || len(envelope.Result.Content) != 1 ||
		strings.Contains(w.Body.String(), "resume_code") || strings.Contains(w.Body.String(), "private-marker") {
		t.Fatalf("%s unexpected result %d %s", name, r.Status, r.Code)
	}
	return r
}

func TestMCPBusinessWorkspace(t *testing.T) {
	f := newSensorFixture(t, true, 120)
	rt := f.runtime
	var err error
	cfg := simulationConfig(t)
	cfg.EnterpriseSite = "tenant-a/region-a/lab-a/region-a"
	rt.simFlow, err = openSimFlow(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc, _ := swarm.Lookup("factory-production-output")
	rt.swarm.apply(&swarm.Program{Generation: 1, Revision: 1, Services: []string{svc.ID, "factory-quality-inspections"}}, rt.now())
	web := fulfillmentHTTP(t, rt, "", svc.Path+"?action=list", "", 200)
	var start businessReply
	if json.Unmarshal(web.Body.Bytes(), &start) != nil || start.Version == "" || len(web.Result().Cookies()) != 1 {
		t.Fatal("missing web workspace")
	}
	c := web.Result().Cookies()[0]
	cookie := c.Name + "=" + c.Value
	ws := businessHTTP(t, rt, cookie, svc.Path, fmt.Sprintf(`{"action":"workspace_create","workspace_version":%q}`, start.Version), 200)
	created := businessHTTP(t, rt, cookie, svc.Path, fmt.Sprintf(`{"action":"create","quantity":5,"request_id":"private-marker","workspace_version":%q}`, ws.Version), 200)
	if created.Record == nil || !created.Shared {
		t.Fatal("missing shared batch")
	}

	headers := openTestMCP(t, rt)
	const read = `{"resource":"factory-quality-inspections"}`
	local := mcpBusinessCall(t, rt, headers, "list", read, 200)
	if local.Shared || len(local.Records) != 0 {
		t.Fatal("unattached session inherited shared records")
	}
	open := fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fulfillment_workspace_open","arguments":{},"_meta":{%q:%q}}}`, mcpResumeCode, ws.Resume)
	reply := performRequest(rt, "POST", "/mcp", []byte(open), mcpTestPeer, headers)
	if reply.Code != 200 || !strings.Contains(reply.Body.String(), "workspace_opened") || strings.Contains(reply.Body.String(), ws.Resume) {
		t.Fatal("private attachment failed")
	}
	view := mcpBusinessCall(t, rt, headers, "list", read, 200)
	if !view.Shared || len(view.Records) != 1 || view.Records[0].ID != created.Record.ID || view.Version == local.Version {
		t.Fatal("web batch not resumed")
	}
	change := fmt.Sprintf(`{"resource":"factory-quality-inspections","action":"inspect","id":%q,"revision":1,"fields":{"defects":"0"},"request_id":"private-marker-inspect","workspace_version":%q}`, created.Record.ID, view.Version)
	if mcpBusinessCall(t, rt, headers, "change", strings.Replace(change, view.Version, local.Version, 1), 409).Code != "workspace_changed" {
		t.Fatal("stale binding accepted")
	}
	for i, mode := range []string{"paused", "observe"} {
		if _, _, err := f.database.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 2 + i, Mode: mode, SamplePercent: 100, TTLSeconds: 300}, ""); err != nil {
			t.Fatal(err)
		}
		if mode == "paused" && mcpBusinessRequest(rt, headers, "change", change).Code != 503 {
			t.Fatal("center pause ignored")
		}
	}
	inspected := mcpBusinessCall(t, rt, headers, "change", change, 200)
	if inspected.Replayed || inspected.Record == nil || inspected.Record.Revision != 2 || inspected.Record.State != "graded" ||
		!mcpBusinessCall(t, rt, headers, "change", change, 200).Replayed {
		t.Fatal("inspection receipt incorrect")
	}
	var sealed, response string
	if err := f.database.DB.QueryRow("SELECT e.response,r.sealed FROM events e JOIN event_evidence r ON r.event_id=e.id WHERE e.target='simflow' ORDER BY r.rowid DESC LIMIT 1").Scan(&response, &sealed); err != nil {
		t.Fatal(err)
	}
	opened, err := evidence.Open(rt.Config.EvidenceKey, sealed)
	var event struct{ SimFlow model.SimFlow }
	if err != nil || json.Unmarshal([]byte(response), &event) != nil || event.SimFlow.Entry != "mcp" || event.SimFlow.Kind != "business" || !event.SimFlow.Replayed ||
		!event.SimFlow.MatchesEvidence(opened) || strings.Contains(response, view.Version) || strings.Contains(response, "private-marker") ||
		strings.Contains(response, created.Record.ID) || strings.Contains(response, ws.Resume) {
		t.Fatal("invalid business evidence")
	}
	stock := fmt.Sprintf(`{"action":"stock","revision":2,"id":%q,"request_id":"stock","workspace_version":%q}`, created.Record.ID, ws.Version)
	stocked := businessHTTP(t, rt, cookie, svc.Path, stock, 200)
	if stocked.Record == nil || stocked.Record.Fields["on_hand"] != "5" {
		t.Fatal("web stock did not use MCP grade")
	}
	history := mcpBusinessCall(t, rt, headers, "history", read, 200).History
	if len(history) != 3 || history[1].Action != "inspect" || history[2].Action != "stock" {
		t.Fatal("cross-entry history mismatch")
	}
	fulfillmentCall(t, rt, headers, "workspace_leave", "{}", 200, "workspace_left")
	if mcpBusinessCall(t, rt, headers, "change", change, 409).Code != "workspace_changed" || len(mcpBusinessCall(t, rt, headers, "list", read, 200).Records) != 0 {
		t.Fatal("detached session retained workspace")
	}
	// The other tenant has the same publication and DB, and knows the
	// continuation code. Its ledger realm must still prevent attachment.
	other := newSensorFixture(t, true, 60).runtime
	cfg.EnterpriseSite = "tenant-b/region-a/lab-a/region-a"
	other.simFlow, err = openSimFlow(cfg)
	if err != nil {
		t.Fatal(err)
	}
	other.swarm.apply(&swarm.Program{Generation: 1, Revision: 1, Services: []string{"factory-quality-inspections"}}, other.now())
	unrelated := openTestMCP(t, other)
	denied := performRequest(other, "POST", "/mcp", []byte(open), mcpTestPeer, unrelated)
	if denied.Code != 200 || !strings.Contains(denied.Body.String(), "workspace_unavailable") ||
		len(mcpBusinessCall(t, other, unrelated, "history", read, 200).History) != 0 {
		t.Fatal("cross-tenant workspace access")
	}
}

func TestMCPBusinessPublication(t *testing.T) {
	rt := newSensorFixture(t, true, 120).runtime
	headers := openTestMCP(t, rt)
	listed := func() string {
		w := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), mcpTestPeer, headers)
		if w.Code != 200 {
			t.Fatal("tools/list", w.Code)
		}
		return w.Body.String()
	}
	reject := func(name, args string) {
		t.Helper()
		w := mcpBusinessRequest(rt, headers, name, args)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "-32602") {
			t.Fatal("invalid operation accepted", name, w.Code)
		}
	}
	if strings.Contains(listed(), "business_") {
		t.Fatal("unpublished tools")
	}
	p := &swarm.Program{Generation: 1, Revision: 1, Services: []string{"directory", "logistics-fleet-dispatch"}, Scene: syntheticSceneUpdate()}
	rt.swarm.apply(p, rt.now())
	initHeaders := map[string]string{"Content-Type": "application/json", "Accept": mcpAccept}
	init := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`), mcpTestPeer, initHeaders)
	initHeaders["Mcp-Session-Id"] = init.Header().Get("Mcp-Session-Id")
	if initHeaders["Mcp-Session-Id"] == "" || mcpBusinessRequest(rt, initHeaders, "catalog", "{}").Code != 400 {
		t.Fatal("uninitialized access")
	}
	tools := listed()
	if !strings.Contains(tools, "business_change") || !strings.Contains(tools, "logistics-fleet-dispatch") || strings.Contains(tools, "factory-production-output") {
		t.Fatal("incorrect tool discovery")
	}
	catalog := mcpBusinessRequest(rt, headers, "catalog", "{}").Body.String()
	if !strings.Contains(catalog, "logistics-fleet-dispatch") || !strings.Contains(catalog, "vehicle") || strings.Contains(catalog, "logistics-shipment-batches") || strings.Contains(catalog, "directory") {
		t.Fatal("incorrect business catalog")
	}
	const read = `{"resource":"logistics-fleet-dispatch"}`
	view := mcpBusinessCall(t, rt, headers, "list", read, 200)
	if view.Tick < 3 || len(view.Records) == 0 || view.Records[0].Fields["pulse"] == "" {
		t.Fatal("missing synthetic arrivals")
	}
	allocate := fmt.Sprintf(`{"resource":"logistics-fleet-dispatch","action":"allocate","id":%q,"revision":1,"request_id":"dispatch","workspace_version":%q,"fields":{"vehicle":"V3"}}`, view.Records[0].ID, view.Version)
	allocated := mcpBusinessCall(t, rt, headers, "change", allocate, 200)
	if allocated.Record == nil || allocated.Record.State != "allocated" || allocated.Record.Fields["vehicle"] != "V3" || allocated.ReceiptsRemaining != view.ReceiptsRemaining-1 {
		t.Fatal("could not allocate the simulated arrival")
	}
	reject("list", `{"resource":"logistics-shipment-batches"}`)
	reject("history", `{"resource":"directory"}`)
	reject("list", `{"resource":"logistics-fleet-dispatch","tenant":"x"}`)
	for _, extra := range []string{`"target":"invalid"`, `"fields":{"identity":"x"}`, `"fields":{"vehicle":"other"}`, `"fields":{"vehicle":null}`, `"resume_code":"x"`} {
		reject("change", fmt.Sprintf(`{"resource":"logistics-fleet-dispatch","action":"allocate","id":"x","revision":1,"request_id":"a","workspace_version":%q,%s}`, view.Version, extra))
	}
	rt.swarm.apply(p, rt.now().Add(-policyStaleAfter-time.Second))
	reject("list", read)
	rt.swarm.apply(nil, rt.now())
	reject("catalog", "{}")
	reject("history", read)
	reject("change", allocate)
}
