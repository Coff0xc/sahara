package control

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

func TestWorkflowTimelineTracesRetainedEventsAndSignedProvenance(t *testing.T) {
	f := newControlFixture(t)
	ctx := context.Background()
	node, ok, err := f.server.Registry.Authenticate(ctx, f.node)
	if err != nil || !ok {
		t.Fatal(err)
	}
	policy := model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 600}
	if _, changed, err := f.server.Store.ChangePolicy(ctx, policy, node.ID); err != nil || !changed {
		t.Fatalf("policy update: %t %v", changed, err)
	}
	f.server.terminalMu.Lock()
	for _, protocol := range []string{"http", "ssh"} {
		f.server.workflows[node.ID+"-"+protocol] = workflowSample{
			model.WorkflowCapabilities{Version: Version, Listening: true, Workflow: true, Chain: true, MCP: protocol == "http"},
			time.Now(),
		}
	}
	f.server.terminalMu.Unlock()
	raw, err := os.ReadFile("../../docs/scenarios/artifact-search.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := scenario.DecodeSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	const publish = "/api/v1/scenario-workflow-releases"
	bundle := strings.Repeat("b", 64)
	input := map[string]any{"spec": spec, "bundle_sha256": bundle}
	if w := f.request(t, http.MethodPost, publish, f.node, input); w.Code != 401 {
		t.Fatalf("node published release: %d", w.Code)
	}
	if w := f.request(t, http.MethodPost, publish, f.admin, input); w.Code != 200 {
		t.Fatalf("publish: %d %s", w.Code, w.Body.String())
	}
	deployment := "/api/v1/scenarios/artifact-search/nodes/" + node.ID + "/deployment"
	if w := f.request(t, http.MethodPut, deployment, f.admin, map[string]any{"revision": 1, "sha256": bundle, "expected_version": 0}); w.Code != 200 {
		t.Fatalf("assign: %d %s", w.Code, w.Body.String())
	}
	if w := f.request(t, http.MethodPost, "/internal/v1/scenario/report", f.node, map[string]any{
		"scenario_id": spec.ID, "revision": 1, "sha256": bundle, "workflow_sha256": scenario.WorkflowDigest(spec.Workflow),
	}); w.Code != 200 || !strings.Contains(w.Body.String(), `"applied":true`) {
		t.Fatalf("report: %d %s", w.Code, w.Body.String())
	}
	send := func(protocol, key, target, ref, choice string, status int) (string, model.Reply) {
		t.Helper()
		wire := protocol
		if protocol == "mcp" {
			wire = "http"
		}
		method := model.Method("POST")
		if protocol == "ssh" {
			method = "SSH"
		} else if target == job.Open {
			method = "GET"
		}
		obs := model.Observation{EventID: uuid.New(), SensorID: node.ID + "-" + wire, Transport: wire,
			SessionKey: strings.Repeat(key, 64), PeerRef: strings.Repeat("a", 24), Target: model.Target(target), Method: method,
			WorkflowBundle: bundle, WorkflowChain: target == job.Preview || target == job.Receipt || target == job.Open && ref != "", Respond: true}
		if target == job.Receipt || target == job.Open && ref != "" {
			obs.HandoffProof, _ = job.HandoffProof(ref)
		} else {
			obs.JobProof, _ = job.Proof(target, ref, choice)
		}
		obs.Evidence, err = evidence.Capture(node.EvidenceKey, "192.0.2.44", wire, "synthetic workflow", "", obs.EventID, obs.SensorID, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, obs)
		var reply model.Reply
		if err := json.Unmarshal(w.Body.Bytes(), &reply); w.Code != 200 || err != nil || reply.Status != status {
			t.Fatalf("%s %s failed: %d/%d %s", protocol, target, w.Code, reply.Status, reply.Body)
		}
		return obs.EventID.String(), reply
	}
	read := func(reply model.Reply) (out struct {
		Ticket  string
		Board   job.Board
		Handoff struct{ Reference string }
	}) {
		t.Helper()
		if err := json.Unmarshal([]byte(reply.Body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	pick := func(board job.Board) string {
		var chosen job.Option
		for _, option := range board.Options {
			if option.Ready && (chosen.ID == "" || board.Priority == "highest" && option.Value > chosen.Value ||
				board.Priority == "lowest" && option.Value < chosen.Value) {
				chosen = option
			}
		}
		return chosen.ID
	}
	mint := func(protocol, key, handoff string) (string, string) {
		t.Helper()
		_, opened := send(protocol, key, job.Open, handoff, "", 200)
		_, listed := send(protocol, key, job.List, read(opened).Ticket, "", 200)
		board := read(listed).Board
		_, revised := send(protocol, key, job.Preview, board.Revision, pick(board), 409)
		board = read(revised).Board
		id, plan := send(protocol, key, job.Preview, board.Revision, pick(board), 200)
		return id, read(plan).Handoff.Reference
	}
	httpEvent, sshRef := mint("http", "1", "")
	sshEvent, mcpRef := mint("ssh", "2", sshRef)
	mcpEvent, receipt := send("mcp", "3", job.Receipt, mcpRef, "", 200)
	_, directRef := mint("ssh", "4", "")
	_, direct := send("mcp", "5", job.Receipt, directRef, "", 200)
	path := "/api/v1/sessions/" + receipt.SessionID
	for _, token := range []string{"", f.node} {
		for _, endpoint := range []struct{ method, path string }{
			{http.MethodGet, path + "/analysis"}, {http.MethodPost, path + "/report"}, {http.MethodGet, "/api/v1/workflow-timeline"},
		} {
			if w := f.request(t, endpoint.method, endpoint.path, token, nil); w.Code != 401 {
				t.Fatalf("unauthorized timeline or export: %s %d", endpoint.path, w.Code)
			}
		}
	}
	w := f.request(t, http.MethodGet, "/api/v1/workflow-timeline?stage=receipt&risk=low&version=artifact-search@1&gap=none", f.admin, nil)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), receipt.SessionID) || !strings.Contains(w.Body.String(), direct.SessionID) {
		t.Fatalf("filtered timeline: %d %s", w.Code, w.Body.String())
	}
	analysis := func(session string) workflow.Task {
		t.Helper()
		w := f.request(t, http.MethodGet, "/api/v1/sessions/"+session+"/analysis", f.admin, nil)
		var result struct {
			Tasks []workflow.Task `json:"workflow_tasks"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != 200 || err != nil || len(result.Tasks) != 1 {
			t.Fatalf("timeline evidence: %d %v", w.Code, err)
		}
		return result.Tasks[0]
	}
	task := analysis(receipt.SessionID)
	if task.Entry != "http" || len(task.Edges) != 2 || !slices.ContainsFunc(task.Edges, func(edge workflow.Edge) bool {
		return edge.OriginEvent == sshEvent && edge.DestinationEvent == mcpEvent && edge.Association == "verified_reference"
	}) || !slices.ContainsFunc(task.Edges, func(edge workflow.Edge) bool {
		return edge.OriginEvent == httpEvent && edge.Destination == "ssh" && edge.Association == "verified_reference"
	}) {
		t.Fatal("receipt is missing verified upstream provenance")
	}
	if task := analysis(direct.SessionID); task.Entry != "ssh" || len(task.Edges) != 1 {
		t.Fatalf("direct SSH task gained an upstream: %s %d", task.Entry, len(task.Edges))
	}
	w = f.request(t, http.MethodPost, path+"/report", f.admin, nil)
	var report evidence.SignedReport
	decoder := json.NewDecoder(w.Body)
	decoder.UseNumber()
	reportBody := w.Body.String()
	if err := decoder.Decode(&report); w.Code != 200 || err != nil || !evidence.VerifyReport(f.server.Store.AuditKey, report) {
		t.Fatalf("signed report failed verification: %d %v", w.Code, err)
	}
	for _, field := range []string{mcpEvent, sshEvent, httpEvent, "artifact-search@1", workflow.Version, "permission-risk-v1", node.ID} {
		if !strings.Contains(reportBody, field) {
			t.Fatal("signed report omitted provenance:", field)
		}
	}
	for _, value := range []string{sshRef, mcpRef, directRef} {
		if value == "" || strings.Contains(reportBody, value) {
			t.Fatal("raw handoff reference reached the export")
		}
	}
	fetch := func(path string) (siem.Page, string) {
		t.Helper()
		response := f.request(t, http.MethodGet, path, f.admin, nil)
		var page siem.Page
		if err := json.Unmarshal(response.Body.Bytes(), &page); response.Code != 200 || err != nil {
			t.Fatalf("SIEM page: %d %v", response.Code, err)
		}
		return page, response.Body.String()
	}
	const siemPath = "/api/v1/events/siem"
	page, exported := fetch(siemPath)
	if page.SchemaVersion != siem.Version || page.Missing != 0 || page.HasMore ||
		!slices.ContainsFunc(page.Events, func(event siem.Event) bool {
			return event.Event.ID == mcpEvent && event.Network.Protocol == "mcp" && event.Sahara.Task != nil &&
				event.Sahara.Task.Entry == "http" && event.Sahara.Task.DefinitionVersion == workflow.Version &&
				slices.Contains(event.Sahara.Stages, workflow.Receipt) && event.Sahara.Risk != nil
		}) {
		t.Fatalf("missing mapped MCP provenance: %+v", page)
	}
	for _, secret := range []string{sshRef, mcpRef, directRef, "192.0.2.44", "synthetic workflow", "peer_ref", "policy_window"} {
		if strings.Contains(exported, secret) {
			t.Fatal("default SIEM export included private evidence")
		}
	}
	if response := f.request(t, http.MethodGet, siemPath, f.node, nil); response.Code != http.StatusUnauthorized {
		t.Fatal("node could access the administrative SIEM feed")
	}
	if response := f.request(t, http.MethodGet, siemPath+"?stream_id="+uuid.NewString(), f.admin, nil); response.Code != http.StatusConflict {
		t.Fatal("unrelated SIEM stream cursor accepted")
	}

	if _, err := f.server.Store.DB.ExecContext(ctx, "DELETE FROM events WHERE id=?", httpEvent); err != nil {
		t.Fatal(err)
	}
	task = analysis(receipt.SessionID)
	if task.Entry != "unknown" || len(task.Edges) != 1 || !slices.Contains(task.Gaps, "origin_unavailable") {
		t.Fatalf("pruned edge was presented as proven: %s %+v", task.Entry, task.Gaps)
	}
	pruned, _ := fetch(siemPath)
	if pruned.HighWatermark != page.HighWatermark || pruned.Missing != 1 ||
		!slices.ContainsFunc(pruned.Events, func(event siem.Event) bool {
			return event.Event.ID == mcpEvent && event.Sahara.Task != nil && event.Sahara.Task.Entry == "unknown" &&
				slices.Contains(event.Sahara.EvidenceGaps, "origin_unavailable")
		}) {
		t.Fatal("SIEM returned a proven source after retention removed it")
	}

	revokeEvent, revokeRef := mint("http", "6", "")
	revokePath := "/api/v1/workflow-handoffs/" + revokeEvent
	for _, token := range []string{"", f.node} {
		if denied := f.request(t, http.MethodPost, revokePath+"/revoke", token, nil); denied.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized handoff revocation returned %d", denied.Code)
		}
	}
	if state := f.request(t, http.MethodGet, revokePath, f.admin, nil); state.Code != http.StatusOK ||
		!strings.Contains(state.Body.String(), `"status":"issued"`) || strings.Contains(state.Body.String(), revokeRef) {
		t.Fatalf("issued operation not visible to administrator: %d %s", state.Code, state.Body.String())
	}
	for range 2 {
		if state := f.request(t, http.MethodPost, revokePath+"/revoke", f.admin, nil); state.Code != http.StatusOK ||
			!strings.Contains(state.Body.String(), `"status":"revoked"`) || strings.Contains(state.Body.String(), revokeRef) {
			t.Fatalf("revocation failed: %d %s", state.Code, state.Body.String())
		}
	}
	_, rejected := send("ssh", "7", job.Open, revokeRef, "", http.StatusConflict)
	if retained := analysis(rejected.SessionID); len(retained.Events) != 1 || retained.Events[0].Failure != "handoff_revoked" {
		t.Fatalf("timeline omitted the confirmed revocation: %+v", retained)
	}
	if state := f.request(t, http.MethodPost, "/api/v1/workflow-handoffs/"+sshEvent+"/revoke", f.admin, nil); state.Code != http.StatusConflict ||
		!strings.Contains(state.Body.String(), `"status":"redeemed"`) {
		t.Fatalf("already redeemed handoff was modified: %d %s", state.Code, state.Body.String())
	}

}
