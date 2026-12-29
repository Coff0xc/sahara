package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/hivm"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

func TestSwarmTrialStateAndRotation(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	v := registeredRuntime(t, f, "http")
	v.WorkflowBuild = Version
	v.SetListening(true)
	if _, err := f.server.Registry.Create(ctx, nodes.CreateInput{ID: "edge-02", Label: "B", ControlURL: "https://hub.example"}); err != nil {
		t.Fatal(err)
	}
	before := []swarmCard{{Node: "edge-01", Generation: 1, Services: []string{"erp"}}, {Node: "edge-02", Generation: 1, Services: []string{"crm"}}}
	desired := []swarmCard{{Node: "edge-01", Generation: 1, Services: []string{"erp", "wms"}}, {Node: "edge-02", Generation: 1, Services: []string{"finance"}}}
	publish := func(expected int, action, node string, cards []swarmCard, status int) {
		t.Helper()
		r := f.request(t, "PUT", "/api/v1/swarm", f.admin, swarmChange{Expected: expected, Action: action, Node: node, Cards: cards, Confirm: true})
		if r.Code != status {
			t.Fatalf("change %q %d wanted %d: %d %s", action, expected, status, r.Code, r.Body)
		}
	}
	sync := func() {
		t.Helper()
		if err := v.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	publish(0, "", "", before, 200)
	stale := []swarmCard{desired[0], desired[1]}
	stale[1].Generation++
	publish(1, "trial", "edge-01", stale, 409)
	publish(1, "draft", "", stale, 409)
	publish(1, "draft", "", desired, 200)
	publish(1, "draft", "", before, 409)
	publish(1, "trial", "edge-01", desired, 200)
	restored := &Server{Store: f.server.Store}
	if err := restored.loadSwarm(ctx); err != nil || restored.swarm.trial == nil || restored.swarm.current.Cards[1].Services[0] != "crm" || restored.swarm.trial.Desired[1].Services[0] != "finance" {
		t.Fatal("partial deployment was not retained", err)
	}
	publish(2, "promote", "", desired, 409)
	publish(2, "", "", desired, 409)
	sync()
	sync()
	var status struct {
		Ready   map[string]bool
		Reports map[string]swarmObservation
	}
	result := f.request(t, "GET", "/api/v1/swarm?light=1", f.admin, nil)
	if err := json.Unmarshal(result.Body.Bytes(), &status); err != nil || !status.Ready["edge-01"] || status.Reports["edge-01"].Counts["erp"] != 0 || status.Reports["edge-01"].Checks == 0 {
		t.Fatal("unexpected readiness", result.Body)
	}
	old := status.Reports["edge-01"].Report
	old.Revision--
	f.server.swarm.exchange("edge-01", 1, &old)
	publish(2, "promote", "", desired, 409)
	sync()
	f.server.swarm.exchange("edge-01", 1, nil)
	publish(2, "promote", "", desired, 409)
	sync()
	publish(2, "promote", "", desired, 200)
	publish(3, "trial", "edge-01", before, 200)
	if _, err := f.server.Registry.Credential(ctx, "edge-01", 1, true); err != nil {
		t.Fatal(err)
	}
	publish(4, "promote", "", before, 409)
	publish(4, "rollback", "", desired, 409)
	publish(4, "rollback", "", desired[1:], 200)
	var h struct {
		History []swarmRevision
		Draft   *swarmRevision
	}
	raw := f.request(t, "GET", "/api/v1/swarm?view=history", f.admin, nil)
	if err := json.Unmarshal(raw.Body.Bytes(), &h); err != nil || len(h.History) != 5 || h.Draft == nil || !sameSwarm(h.Draft.Cards, desired) || !sameSwarm(h.History[0].Cards, desired[1:]) {
		t.Fatal("history", raw.Body)
	}
}

func TestPurchaseResourceWithdrawal(t *testing.T) {
	f, v, b, _ := reviewTemplateFixture(t, "purchase-review")
	v.WorkflowBuild = Version
	v.SetListening(true)
	ctx := t.Context()
	e := b.Spec.Workflow.Enterprise
	input := e.Input
	steps := job.PurchaseSteps()
	steps[0].After = []string{"wms"}
	input.Steps = steps
	if _, err := job.CompileEnterprise(input); err == nil {
		t.Fatal("accepted cyclic dependency")
	}
	for _, event := range e.Events {
		if event.Kind != "withdrawn" {
			continue
		}
		live, _ := e.ProjectAt("http", event.At)
		terminal, _ := e.ProjectAt("ssh", event.At)
		receipt, _ := e.ProjectAt("mcp", event.At)
		if live.Record.Purchase.Reserved != 0 || live.Record.Purchase.Allocated != 0 || terminal.Record.Purchase.Reserved != terminal.Record.Purchase.Amount || live.ContentSHA256 != receipt.ContentSHA256 || live.Record.Steps[4].Reason == "visible" || terminal.Record.Steps[4].Reason != "visible" {
			t.Fatal("purchase projections", live, terminal, receipt)
		}
		break
	}
	card := swarmCard{Node: "edge-01", Generation: 1, RequirePurchase: true, Services: []string{"erp", "finance", "oa", "wms", "supply-receipts"}}
	if err := f.server.commitSwarm(ctx, swarmChange{Action: "trial", Node: card.Node, Cards: []swarmCard{card}}); err != nil {
		t.Fatal(err)
	}
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	visit := func(id string) *httptest.ResponseRecorder {
		t.Helper()
		it, _ := swarm.Lookup(id)
		w := httptest.NewRecorder()
		v.Handler().ServeHTTP(w, httptest.NewRequest("GET", it.Path, nil))
		return w
	}
	for _, id := range card.Services {
		w := visit(id)
		var view struct {
			Purchase  job.PurchaseOrder
			Step      string
			Previous  []job.PurchaseOrder
			Effective time.Time `json:"effective_at"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.Effective.IsZero() || view.Step == "" || view.Step == "undeclared" || view.Previous == nil {
			t.Fatal(id, w.Code, w.Body)
		}
		for _, rev := range view.Previous {
			if rev.Number != view.Purchase.Number || rev.Revision >= view.Purchase.Revision {
				t.Fatal("unrelated order history", rev)
			}
		}
		expected, _ := e.ProjectAt("mcp", view.Effective)
		if view.Purchase != *expected.Record.Purchase {
			t.Fatalf("catalog %s diverged from receipt", id)
		}
	}
	assertReady := func(want bool) {
		t.Helper()
		if err := v.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
		r := f.request(t, "GET", "/api/v1/swarm?light=1", f.admin, nil)
		var status struct{ Ready map[string]bool }
		if json.Unmarshal(r.Body.Bytes(), &status) != nil || status.Ready["edge-01"] != want {
			t.Fatal("deployment readiness", r.Body)
		}
	}
	assertReady(true)
	m := &f.server.swarm
	m.mu.RLock()
	wrong := m.reports[card.Node].Report
	m.mu.RUnlock()
	wrong.PurchaseDigest = strings.Repeat("f", 64)
	m.exchange(card.Node, 1, &wrong)
	promote := swarmChange{Action: "promote", Expected: 1, Confirm: true, Cards: []swarmCard{card}}
	if r := f.request(t, "PUT", "/api/v1/swarm", f.admin, promote); r.Code != 409 {
		t.Fatal("accepted inconsistent business digest", r.Code)
	}
	assertReady(true)
	if r := f.request(t, "PUT", "/api/v1/swarm", f.admin, promote); r.Code != 200 {
		t.Fatal("failed promotion", r.Body)
	}
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.request(t, "GET", "/api/v1/swarm?view=purchase&node=edge-01", f.admin, nil)
	var journal struct {
		Current  *job.PurchaseOrder
		Receipts int
	}
	if json.Unmarshal(record.Body.Bytes(), &journal) != nil || journal.Current == nil || journal.Receipts != 0 {
		t.Fatal("resource visit is not a receipt", record.Body)
	}
	if _, err := f.server.Store.RevokeScenarioAssignment(ctx, b.Spec.ID, "edge-01", 1); err != nil {
		t.Fatal(err)
	}
	if w := visit("erp"); w.Code != 404 {
		t.Fatalf("withdrawn deployment exposed purchase data: %d", w.Code)
	}
	assertReady(false)
}

func TestSwarmPurchaseReconciliationAndGuard(t *testing.T) {
	f, _, b, _ := reviewTemplateFixture(t, "purchase-review")
	d := store.WorkflowDeployment{Version: "shop@1", Generation: 2, Definition: *b.Spec.Workflow}
	e := d.Definition.Enterprise
	var at time.Time
	for _, v := range e.Events {
		if v.Kind == "withdrawn" {
			at = v.At
			break
		}
	}
	if at.IsZero() {
		t.Fatal("missing withdrawal")
	}
	observe := func(protocol string, linked, tamper bool, want string) {
		t.Helper()
		v, rev := e.ProjectAt(protocol, at)
		if tamper {
			v.Record.Purchase.Allocated++
		}
		obj := job.Object{ID: e.ObjectID, Generation: d.Generation, Scenario: d.Version, Revision: rev, Business: &v}
		raw, _ := json.Marshal(map[string]any{"object": obj})
		reply := model.Reply{Status: 200, Body: string(raw)}
		read, ok := reviewPurchaseRead(d, uuid.NewString(), protocol, reply, protocol == "mcp", linked)
		if !ok || read.Result != want {
			t.Fatal("projection comparison", protocol, ok, read)
		}
		for _, replacement := range []store.WorkflowDeployment{{Version: d.Version, Generation: 3, Definition: d.Definition}, {Version: "shop@2", Generation: 2, Definition: d.Definition}} {
			if _, retained := reviewPurchaseRead(replacement, "", protocol, reply, protocol == "mcp", linked); retained {
				t.Fatal("carried evidence into replacement")
			}
		}
	}
	observe("http", false, false, "matches")
	observe("ssh", false, false, "snapshot")
	observe("mcp", true, false, "receipt")
	observe("mcp", false, false, "missing_origin")
	observe("mcp", true, true, "diverged")
	input := e.Input
	input.Steps = job.PurchaseSteps()
	input.Steps[0].Except = []int{2}
	input.Steps[1].Outcomes = []string{"ready"}
	custom, err := job.CompileEnterprise(input)
	if err != nil {
		t.Fatal(err)
	}
	live, _ := custom.ProjectAt("http", at)
	if live.Record.Steps[0].Reason != "excluded_revision" || live.Record.Steps[1].Reason != "outcome" {
		t.Fatal(live.Record.Steps)
	}
	input.Steps[1].When = []string{"withdrawn"}
	if _, err := job.CompileEnterprise(input); err == nil || !strings.Contains(err.Error(), "steps[1].allowed_outcomes") {
		t.Fatal("conflict not located", err)
	}
	// A dynamic canary cannot silently pass with legacy static routes.
	v := registeredRuntime(t, f, "http")
	v.SetListening(true)
	cards := []swarmCard{{Node: "edge-01", Generation: 1, RequirePurchase: true, Services: []string{"erp"}}}
	if err := f.server.commitSwarm(t.Context(), swarmChange{Action: "trial", Node: "edge-01", Cards: cards}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := v.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	erp, _ := swarm.Lookup("erp")
	w := httptest.NewRecorder()
	v.Handler().ServeHTTP(w, httptest.NewRequest("GET", erp.Path, nil))
	if w.Code != 503 {
		t.Fatal("unexpected static fallback", w.Code)
	}
	promote := swarmChange{Expected: 1, Action: "promote", Cards: cards, Confirm: true}
	if r := f.request(t, "PUT", "/api/v1/swarm", f.admin, promote); r.Code != 409 {
		t.Fatal("unexpected promotion", r.Code)
	}
}

func TestSwarmPoolEvidenceBinding(t *testing.T) {
	event := uuid.NewString()
	proof := casework.BusinessProof{Site: "lab", Asset: "asset-release", Generation: 1, Revision: 2, ReplyStatus: 200, State: "reapproved", InventorySHA256: strings.Repeat("a", 64), SourceEvent: strings.Repeat("b", 64), PreviousRevision: strings.Repeat("d", 64), EffectiveMS: 1, SnapshotMS: 2}
	b := casework.Bundle{Format: casework.BusinessFormat, Digest: strings.Repeat("c", 64), Snapshot: casework.Snapshot{Facts: []casework.Fact{{ID: event, Protocol: "ssh", Action: job.Preview, Business: &proof}}}}
	request, err := hivm.PrepareCaseReplay(b, "lab", event, 30)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().UTC().Add(-time.Minute)
	v := validationRecord{At: ts.Add(3 * time.Second).Unix(), Event: event, CPUSeconds: 30, Replay: "present", End: "operator_stop", Cleanup: "unit_inactive_and_stage_absent", Outcome: "pass"}
	p := poolEvidence{Before: request.Request.BeforeSHA256, After: strings.Repeat("e", 64), Image: strings.Repeat("f", 64), Result: "matched", Seconds: 30, Effective: 30, Events: []hivm.PoolEvent{
		{State: "preparing", Reason: "reservation_persisted", At: ts}, {State: "running", Reason: "verified_unit_active", At: ts.Add(time.Second)},
		{State: "finalizing", Reason: v.End, At: ts.Add(2 * time.Second)}, {State: "destroyed", Reason: v.Cleanup, At: ts.Add(3 * time.Second)},
	}}
	if !p.matches(v, b, "lab") {
		t.Fatal("case lease rejected")
	}
	for _, mutation := range []func(*poolEvidence){
		func(a *poolEvidence) { a.Before = a.After }, func(a *poolEvidence) { a.After = "" }, func(a *poolEvidence) { a.Effective++ },
		func(a *poolEvidence) { a.Events[1].At = ts.Add(-time.Second) }, func(a *poolEvidence) { a.Events[3].Reason = "destruction_unverified" },
	} {
		a := p
		a.Events = append([]hivm.PoolEvent(nil), p.Events...)
		mutation(&a)
		if a.matches(v, b, "lab") {
			t.Fatal("unbound lease accepted", a)
		}
	}
	b.Digest = strings.Repeat("2", 64)
	if p.matches(v, b, "lab") {
		t.Fatal("case snapshot mismatch accepted")
	}
}

func TestDecoyValueKeepsGenerationsAndEffortSeparate(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	db := f.server.Store
	d, err := db.CreateDecoy(ctx, store.DecoyInput{NodeID: "edge-01", Transport: "agent", Label: "training", MediaType: "text/plain", Body: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	events := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		for i, id := range events {
			at := time.Now().Unix() - 120
			if i == 2 {
				at -= 86400
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_events VALUES (?,'edge-01','a','p','task-1','read','r','s',1,0,'','[]','test-only',?)`, id, at); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO decoy_hits VALUES (?,?,1,'malicious',?)`, id, d.ID, at); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func() decoyValue {
		t.Helper()
		r := f.request(t, "GET", "/api/v1/swarm?view=value&days=1", f.admin, nil)
		var payload struct{ Items []decoyValue }
		if err := json.Unmarshal(r.Body.Bytes(), &payload); err != nil || len(payload.Items) != 1 {
			t.Fatal("missing window", r.Body)
		}
		return payload.Items[0]
	}
	a := read()
	if a.Current.Tasks != 1 || a.Current.Repeats != 1 || a.Current.Evidence != 0 || a.Previous.Evidence != 1 || a.Current.EffortMissing != 2 || a.Previous.Tasks != 1 || a.ObservedHours != 2 || a.Complete || a.Action != "observe" {
		t.Fatal("wrong task window", a)
	}
	effort := swarmChange{Action: "effort", Confirm: true, Effort: &decoyEffort{Event: events[0], Minutes: 19}}
	for _, want := range []int{200, 409} {
		if r := f.request(t, "PUT", "/api/v1/swarm", f.admin, effort); r.Code != want {
			t.Fatal("effort CAS", r.Code, r.Body)
		}
	}
	if a = read(); a.Current.Minutes != 19 || a.Current.EffortMissing != 1 {
		t.Fatal("missing effort", a)
	}
	if err := db.ChangeDecoy(ctx, d.ID, "rotate", 1); err != nil {
		t.Fatal(err)
	}
	if a = read(); a.Current.Hits != 0 || a.Previous.Hits != 0 || a.Current.Minutes != 0 {
		t.Fatal("carried over previous placement", a)
	}
	effort.Expected = 1
	if r := f.request(t, "PUT", "/api/v1/swarm", f.admin, effort); r.Code != 409 {
		t.Fatal("accepted outdated placement effort", r.Code)
	}
}

func TestAuthorizedValidationSeparatesMissingAndDiverged(t *testing.T) {
	f := newControlFixture(t)
	record := validationRecord{Protocol: "ssh", Mode: "protocol", Release: Version, Client: "client-a", Authorization: "training", At: time.Now().Unix(), Proof: strings.Repeat("1", 64), Outcome: "fail", Reason: "missing_exit"}
	submit := func(code int) {
		t.Helper()
		w := f.request(t, "PUT", "/api/v1/swarm", f.admin, swarmChange{Action: "validate", Confirm: true, Record: &record})
		if w.Code != code {
			t.Fatal("acceptance", w.Code, w.Body)
		}
	}
	submit(200)
	submit(409)
	if v := diagnostic(t, f).ProtocolCatalog.Depth["ssh"].Last; v == nil || v.Outcome != "fail" || v.Reason != record.Reason {
		t.Fatal("missing failure", v)
	}
	exit := 0
	record.Mode, record.Replay, record.Residue, record.Task, record.State, record.Exit = "exec", "missing", "clear", "read-dir", strings.Repeat("2", 64), &exit
	record.Outcome, record.Reason = "pass", ""
	submit(422)
	record.Replay = "present"
	submit(200)
	record.Client, record.Proof = "client-b", strings.Repeat("3", 64)
	exit = 1
	submit(200)
	r := f.request(t, "GET", "/api/v1/swarm?view=validation", f.admin, nil)
	var report struct {
		Comparisons []struct {
			Verdict string
			Clients int
		}
	}
	if err := json.Unmarshal(r.Body.Bytes(), &report); err != nil || len(report.Comparisons) != 1 || report.Comparisons[0].Verdict != "diverged" || report.Comparisons[0].Clients != 2 {
		t.Fatal("comparison", r.Body)
	}
	event := insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
	c, err := f.server.Store.OpenCase(t.Context(), event)
	if err != nil {
		t.Fatal(err)
	}
	record = validationRecord{Protocol: "ssh", Mode: "pool", Release: Version, Client: "fixture", Authorization: "training", At: time.Now().Unix(), Proof: strings.Repeat("4", 64), Outcome: "unknown", Reason: "residue_unchecked", Case: c.ID, Event: event, Lease: strings.Repeat("a", 32), End: "interrupted_lifecycle", Cleanup: "unit_inactive_and_stage_absent", CPUSeconds: 90, Replay: "present", Residue: "unknown", Task: "case-" + event}
	submit(200)
	record.Proof = strings.Repeat("5", 64)
	submit(409)
	r = f.request(t, "GET", "/api/v1/swarm?view=validation&case_id="+c.ID, f.admin, nil)
	var evidence struct {
		Records []validationRecord
		ByMode  map[string]struct{ Unknown, Recovered int } `json:"by_mode"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &evidence); err != nil || len(evidence.Records) != 1 || evidence.Records[0].Protocol != "http" || evidence.ByMode["pool"].Recovered != 1 || evidence.ByMode["pool"].Unknown != 1 {
		t.Fatal("missing case evidence", r.Body)
	}
}
