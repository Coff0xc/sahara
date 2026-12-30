package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/store"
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
		Plan    string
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
	mint := func(protocol, key, handoff string) (string, string, string) {
		t.Helper()
		_, opened := send(protocol, key, job.Open, handoff, "", 200)
		_, listed := send(protocol, key, job.List, read(opened).Ticket, "", 200)
		board := read(listed).Board
		_, revised := send(protocol, key, job.Preview, board.Revision, pick(board), 409)
		board = read(revised).Board
		id, plan := send(protocol, key, job.Preview, board.Revision, pick(board), 200)
		return id, read(plan).Handoff.Reference, read(plan).Plan
	}
	httpEvent, sshRef, _ := mint("http", "1", "")
	sshEvent, mcpRef, sshPlan := mint("ssh", "2", sshRef)
	mcpEvent, receipt := send("mcp", "3", job.Receipt, mcpRef, "", 200)
	_, directRef, _ := mint("ssh", "4", "")
	directEvent, direct := send("mcp", "5", job.Receipt, directRef, "", 200)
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
	const filtered = "/api/v1/workflow-timeline?stage=receipt&risk=low&version=artifact-search@1&gap=none"
	w := f.request(t, http.MethodGet, filtered, f.admin, nil)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), receipt.SessionID) || !strings.Contains(w.Body.String(), direct.SessionID) {
		t.Fatalf("filtered timeline: %d %s", w.Code, w.Body.String())
	}
	firstPage := f.server.timeline.Load()
	if again := f.request(t, http.MethodGet, filtered, f.admin, nil); firstPage == nil || f.server.timeline.Load() != firstPage || again.Body.String() != w.Body.String() {
		t.Fatal("unchanged workflow page was not reused")
	}
	if other := f.request(t, http.MethodGet, filtered+"&offset=20", f.admin, nil); other.Code != http.StatusOK || strings.Contains(other.Body.String(), receipt.SessionID) {
		t.Fatal("cached workflow page leaked across offsets")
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
	review := func(session string) reviewResult {
		t.Helper()
		var got reviewResult
		if err := json.Unmarshal(automationRequest(t, f, "POST", "/api/v1/sessions/"+session+"/review", f.admin, map[string]bool{"confirm": true}, 200), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	task := analysis(receipt.SessionID)
	if r := review(receipt.SessionID); r.Focus != "trace_task" || r.Continuity != "verified" || r.Task != task.ID || len(r.Handoffs) != 2 || r.Automation != "unknown" {
		t.Fatalf("manual task review lost verified evidence: %+v", r)
	}
	if r, err := f.server.reviewSession(t.Context(), task.ID, 4, nil, false, "auto", 0, 0); err != nil || len(r.Handoffs) > 0 || !slices.Contains(r.TaskGaps, "issued_only") {
		t.Fatalf("later receipt entered earlier decision: %+v %v", r, err)
	}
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
	denied, _ := send("ssh", "2", job.Submit, sshPlan, "", 403)
	verifyCaseRetention := testCaseDelivery(t, f, node.ID, mcpEvent, denied, directEvent, []string{sshRef, mcpRef, directRef})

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

	const unfiltered = "/api/v1/workflow-timeline"
	beforePrune := f.request(t, http.MethodGet, unfiltered, f.admin, nil)
	beforeGeneration := f.server.timeline.Load().generation
	if _, err := f.server.Store.DB.ExecContext(ctx, "DELETE FROM events WHERE id=?", httpEvent); err != nil {
		t.Fatal(err)
	}
	if after := f.request(t, http.MethodGet, unfiltered, f.admin, nil); after.Code != http.StatusOK ||
		f.server.timeline.Load().generation <= beforeGeneration || after.Body.String() == beforePrune.Body.String() {
		t.Fatal("cached timeline hid a retention gap")
	}
	task = analysis(receipt.SessionID)
	if r := review(receipt.SessionID); r.Task != "" || r.Continuity != "unknown" || !slices.Contains(r.TaskGaps, "origin_unavailable") || len(r.Handoffs) != 1 {
		t.Fatalf("broken upstream was not isolated: %+v", r)
	}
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
	verifyCaseRetention()

	revokeEvent, revokeRef, _ := mint("http", "6", "")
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

func testCaseDelivery(t *testing.T, f *controlFixture, nodeID, anchor, denied, benignEvent string, privateRefs []string) func() {
	t.Helper()
	ctx := context.Background()
	const path = "/api/v1/cases"
	decode := func(method, url string, input, target any) string {
		t.Helper()
		w := f.request(t, method, url, f.admin, input)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("case route %s returned %d: %s", url, w.Code, w.Body.String())
		}
		raw := w.Body.String()
		if target != nil {
			if err := json.Unmarshal([]byte(raw), target); err != nil {
				t.Fatal(err)
			}
		}
		return raw
	}
	input := map[string]string{"event_id": anchor}
	if w := f.request(t, http.MethodPost, path, f.node, input); w.Code != 401 {
		t.Fatalf("case opened by node token: %d", w.Code)
	}
	var opened, retried, benign casework.Case
	decode(http.MethodPost, path, input, &opened)
	decode(http.MethodPost, path, input, &retried)
	if opened != retried || opened.Revision != 1 {
		t.Fatalf("case opening was not idempotent: %+v %+v", opened, retried)
	}
	decode(http.MethodPost, path, map[string]string{"event_id": benignEvent}, &benign)
	var hits struct{ Items []casework.Case }
	decode(http.MethodGet, path+"?event_id="+anchor, nil, &hits)
	if len(hits.Items) != 1 || hits.Items[0] != opened {
		t.Fatalf("SIEM event lookup: %+v", hits)
	}
	url := path + "/" + opened.ID
	var current casework.Snapshot
	decode(http.MethodGet, url, nil, &current)
	if len(current.Edges) != 2 || len(current.Findings) != 1 || current.Findings[0].Result != "matched" ||
		!slices.Contains(current.Findings[0].Support, denied) || len(current.Findings[0].Counter) == 0 {
		t.Fatalf("missing verified denial shadow evidence: %+v", current)
	}
	samples := []casework.ShadowSample{{CaseID: opened.ID, Expected: "positive"}, {CaseID: benign.ID, Expected: "benign"}}
	var shadow casework.ShadowResult
	decode(http.MethodPost, "/api/v1/case-shadow", map[string]any{"samples": samples}, &shadow)
	if shadow.TruePositive != 1 || shadow.TrueNegative != 1 || shadow.FalsePositive != 0 || shadow.FalseNegative != 0 || shadow.Insufficient != 0 {
		t.Fatalf("shadow accounting changed: %+v", shadow)
	}
	assertShadowSampleAccounting(t, f, opened, benign, false, false)

	inventory := casework.AdvisoryInput{CatalogVersion: "exercise-1", Fact: casework.InventoryFact{
		Product: "synthetic/catalog", Version: "1.0", Behavior: "read_only"},
		Advisories: []casework.Advisory{{ID: "CVE-2099-4242", Product: "synthetic/catalog",
			Versions: []string{"1.0"}, Behavior: "permission_denied"}}}
	observe := func(event string) (casework.AdvisoryGroup, bool) {
		t.Helper()
		var triage struct {
			Sample    casework.AdvisoryGroup `json:"sample"`
			Duplicate bool                   `json:"duplicate"`
		}
		decode(http.MethodPost, url+"/advisories", map[string]any{"event_id": event, "inventory": inventory}, &triage)
		return triage.Sample, triage.Duplicate
	}
	unknown, duplicate := observe(anchor)
	if duplicate || unknown.Result.Classification != "unclassified" || len(unknown.Events) != 1 {
		t.Fatalf("first observation not queued: %+v", unknown)
	}
	repeated, duplicate := observe(anchor)
	if !duplicate || repeated.ID != unknown.ID || len(repeated.Events) != 1 || repeated.First != unknown.First || repeated.Last != unknown.Last {
		t.Fatalf("advisory sample was not deduplicated: %+v", repeated)
	}
	second, duplicate := observe(denied)
	if duplicate || second.ID != unknown.ID || len(second.Events) != 2 {
		t.Fatalf("second event did not extend the group: %+v", second)
	}
	var groups struct{ Items []casework.AdvisoryGroup }
	decode(http.MethodGet, url+"/advisories?classification=unclassified", nil, &groups)
	if len(groups.Items) != 1 || len(groups.Items[0].Events) != 2 {
		t.Fatalf("unclassified queue: %+v", groups)
	}
	inventory.CatalogVersion = "exercise-2"
	inventory.Fact.Behavior = "permission_denied"
	later, duplicate := observe(denied)
	if duplicate || later.ID == second.ID || later.Result.Classification != "known_advisory_candidate" {
		t.Fatalf("updated inventory lost its own evidence: %+v", later)
	}

	review := store.CaseReviewInput{Operation: uuid.NewString(), Expected: 1, Action: "associate", Event: benignEvent, Reason: "possible_common_context"}
	var associated casework.Review
	reviewURL := url + "/reviews"
	decode(http.MethodPost, reviewURL, review, &associated)
	decode(http.MethodGet, url, nil, &current)
	if len(current.Related) != 1 || current.Related[0].ID != benignEvent || len(current.Edges) != 2 {
		t.Fatalf("reviewed case fact was not isolated from authoritative handoffs %+v", current)
	}

	withdraw := store.CaseReviewInput{Operation: uuid.NewString(), Expected: 2, Action: "withdraw", Withdraws: review.Operation, Reason: "independent_activity"}
	var withdrawn casework.Review
	decode(http.MethodPost, reviewURL, withdraw, &withdrawn)
	var replay casework.Review
	decode(http.MethodPost, reviewURL, review, &replay)
	if associated != replay || withdrawn.Withdraws != associated.ID {
		t.Fatalf("review receipts are unstable: %+v %+v %+v", associated, withdrawn, replay)
	}
	review.Reason = "material_overlap"
	if w := f.request(t, http.MethodPost, reviewURL, f.admin, review); w.Code != 409 {
		t.Fatalf("changed idempotency request returned %d", w.Code)
	}
	withdraw.Operation = uuid.NewString()
	if w := f.request(t, http.MethodPost, reviewURL, f.admin, withdraw); w.Code != 409 {
		t.Fatalf("stale case revision returned %d", w.Code)
	}

	decoy, err := f.server.Store.CreateDecoy(ctx, store.DecoyInput{NodeID: nodeID, Transport: "http",
		Label: "Case exercise", Body: "redact-this-original", MediaType: "text/plain", Discoverable: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.Write(ctx, func(tx *sql.Tx) error {
		return f.server.Store.RecordDecoyHitTx(ctx, tx, decoy.ID, denied, decoy.Version)
	}); err != nil {
		t.Fatal(err)
	}
	revoke := store.CaseReviewInput{Operation: uuid.NewString(), Expected: 3, Action: "revoke_decoy",
		Event: benignEvent, Decoy: decoy.ID, DecoyVersion: decoy.Version, Reason: "decoy_exposure"}
	if w := f.request(t, http.MethodPost, reviewURL, f.admin, revoke); w.Code != 404 {
		t.Fatalf("out-of-case decoy action returned %d", w.Code)
	}
	revoke.Event = denied
	var disposition, dispositionRetry casework.Review
	decode(http.MethodPost, reviewURL, revoke, &disposition)
	decode(http.MethodPost, reviewURL, revoke, &dispositionRetry)
	decoys, err := f.server.Store.ListDecoys(ctx, nodeID)
	if err != nil || len(decoys) != 1 || decoys[0].Status != "revoked" || decoys[0].Discoverable ||
		dispositionRetry != disposition || disposition.DecoyVersion != decoys[0].Version {
		t.Fatalf("local revocation not confirmed: %+v %+v %v", disposition, decoys, err)
	}

	if w := f.request(t, http.MethodPost, url+"/export", f.admin, nil); w.Code != 503 {
		t.Fatalf("unsigned case export returned %d", w.Code)
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.server.caseSigningKey = private
	raw := decode(http.MethodPost, url+"/export", nil, nil)
	signed, err := casework.Verify(strings.NewReader(raw), public)
	if err != nil || signed.Snapshot.Case.Revision != 4 || len(signed.Snapshot.Reviews) != 3 || len(signed.Snapshot.Related) != 0 {
		t.Fatalf("case signature or state verification failed: %+v %v", signed, err)
	}
	checkRedaction := func(document string) {
		t.Helper()
		for _, secret := range append(privateRefs, f.admin, f.node, "192.0.2.44", "synthetic workflow", "peer_ref", "policy_window", "redact-this-original", "sealed") {
			if secret == "" || strings.Contains(document, secret) {
				t.Fatal("signed case failed the private value redaction check")
			}
		}
	}
	checkRedaction(raw)
	if _, err := casework.Verify(bytes.NewBufferString(strings.Replace(raw, `"result":"matched"`, `"result":"not_matched"`, 1)), public); err == nil {
		t.Fatal("case verifier accepted a modified redacted bundle")
	}
	if ok, err := f.server.Store.VerifyAudit(ctx); err != nil || !ok {
		t.Fatalf("case operations broke audit chain: %t %v", ok, err)
	}
	return func() {
		pruned := decode(http.MethodPost, url+"/export", nil, nil)
		signed, err := casework.Verify(strings.NewReader(pruned), public)
		if err != nil || signed.Snapshot.Findings[0].Result != "insufficient_evidence" ||
			!slices.ContainsFunc(signed.Snapshot.Gaps, func(gap casework.Gap) bool { return gap.Code == "handoff_origin_missing" }) {
			t.Fatalf("signed retention gaps cannot support independent replay: %+v %v", signed, err)
		}
		assertShadowSampleAccounting(t, f, opened, benign, false, true)
		// The same enrolled identities are unavailable on another empty local
		// instance. Both must remain in the evaluation denominator.
		assertShadowSampleAccounting(t, newControlFixture(t), opened, benign, true, true)
		checkRedaction(pruned)
		if directory := os.Getenv("SAHARA_TEST_CASE_CAPTURE_DIR"); directory != "" {
			t.Cleanup(func() {
				if !t.Failed() {
					captureVerifiedCases(t, directory, raw, pruned, public)
				}
			})
		}
	}
}

// The capture path exports the already verified synthetic responses exactly
// as served by the control API. The independently generated signer stays in memory.
func captureVerifiedCases(t *testing.T, directory, original, pruned string, public ed25519.PublicKey) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("read signed case capture directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatal("signed case capture requires an empty directory")
	}
	files := []struct {
		name string
		body string
	}{
		{"case.json", original},
		{"case-after-retention.json", pruned},
		{"case.pub", hex.EncodeToString(public) + "\n"},
	}
	created := make([]string, 0, len(files))
	for _, output := range files {
		path := filepath.Join(directory, output.name)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			created = append(created, path)
			_, writeErr := file.WriteString(output.body)
			err = errors.Join(writeErr, file.Close())
		}
		if err != nil {
			for _, path := range created {
				err = errors.Join(err, os.Remove(path))
			}
			t.Fatalf("write %s: %v", output.name, err)
		}
	}
}
