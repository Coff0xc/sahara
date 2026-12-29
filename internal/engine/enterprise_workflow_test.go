package engine

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/world"
	"github.com/google/uuid"
)

func TestEnterpriseWorkflowRetainsViewsAcrossProtocols(t *testing.T) {
	for _, template := range []string{"artifact-search", "data-catalog", "purchase-review", "shipment-review", "training-review"} {
		t.Run(template, func(t *testing.T) { testEnterpriseWorkflow(t, template) })
	}
}

func TestDeviceHandoffReadOnlyWorkflow(t *testing.T) {
	testEnterpriseWorkflow(t, job.DeviceHandoff)
}

func testEnterpriseWorkflow(t *testing.T, template string) {
	runEnterpriseWorkflow(t, template, nil)
}

type receiptCheck func(*testing.T, string, string, *Engine, model.Observation, job.Object)

func runEnterpriseWorkflow(t *testing.T, template string, verify receiptCheck) {
	runPreparedWorkflow(t, template, nil, verify)
}

func runPreparedWorkflow(t *testing.T, template string, beforeEvents func(*store.Store), verify receiptCheck) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "control.db")
	db, err := store.Open(ctx, dbPath, strings.Repeat("k", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db != nil {
			_ = db.Close()
		}
	}()
	registry, err := nodes.New(db, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Create(ctx, nodes.CreateInput{ID: "pilot", Label: "pilot", ControlURL: "http://127.0.0.1:9000"}); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := db.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 600}, "pilot"); err != nil || !changed {
		t.Fatalf("policy: %v %v", changed, err)
	}
	zone, language := "America/New_York", "en"
	if template == "data-catalog" {
		zone, language = "Asia/Shanghai", "zh-CN"
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	seedDay := time.Now().In(location).AddDate(0, 0, -21)
	start := time.Date(seedDay.Year(), seedDay.Month(), seedDay.Day(), 9, 0, 0, 0, location)
	// Independent seeds keep all bound inventory reviews at 09:04 local time.
	seeds := map[string]uint64{"artifact-search": 37, "data-catalog": 42, job.DeviceHandoff: 42, "purchase-review": 67, "shipment-review": 97, "training-review": 127}
	seed, known := seeds[template]
	if !known {
		t.Fatal("missing test seed", template)
	}
	extended := template == "purchase-review" || template == "shipment-review" || template == "training-review"
	input := job.EnterpriseInput{
		Version: job.EnterpriseVersion, Site: "parallel-review", Organization: "Synthetic Enterprise",
		Industry: "software", Size: "medium", Region: "test", Language: language,
		Template: template, Seed: seed, StartDate: start.Format(time.DateOnly), TimeZone: zone,
		BusinessDays: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"},
		ScheduleDays: 1, SnapshotMins: 6, MaxEvents: 10, PlacementUntil: start.AddDate(0, 0, 28), Rolling: true,
	}
	if template == "purchase-review" {
		input.Purchase = job.DefaultPurchase()
		input.Steps = job.PurchaseSteps()
	}
	spec, err := scenario.SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	var approvedInventory string
	if template == "artifact-search" || extended {
		path := "../../docs/scenarios/enterprise-inventory-r1.json"
		if extended {
			path = "../../docs/scenarios/enterprise-" + template + "-inventory.json"
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var inventory world.Input
		if err = json.Unmarshal(raw, &inventory); err != nil {
			t.Fatal(err)
		}
		inventory.Site = "parallel-review"
		updated, approval, err := scenario.PrepareInventory(spec, inventory, inventory.Site)
		if err != nil {
			t.Fatal(err)
		}
		spec, approvedInventory = updated, approval.SHA256
	}
	if template == "data-catalog" {
		updated, approval, err := scenario.PrepareInventory(spec, world.Input{
			Version: world.Version, Site: "parallel-review", Revision: 1,
			Assets:      []world.Asset{{ID: "asset-catalog", Alias: "catalog-entry", Kind: "data"}},
			Roles:       []world.Role{{ID: "role-review", Alias: "catalog-review", Permissions: []string{"review_receipt"}}},
			Assignments: []world.Assignment{{Asset: "asset-catalog", Role: "role-review"}},
		}, "parallel-review")
		if err != nil {
			t.Fatal(err)
		}
		spec, approvedInventory = updated, approval.SHA256
	}
	bundle, err := scenario.Generate(spec, start)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := scenario.BundleDigest(bundle)
	if err != nil {
		t.Fatal(err)
	}
	release, err := db.PublishWorkflow(ctx, spec, digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AssignScenarioRelease(ctx, spec.ID, "pilot", spec.Revision, digest, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReportScenarioWorkflowLoaded(ctx, spec.ID, "pilot", spec.Revision, digest, release.WorkflowSHA256); err != nil {
		t.Fatal(err)
	}

	now := start
	if beforeEvents != nil {
		beforeEvents(db)
	}
	engine := Engine{Store: db, NodeID: "pilot", MaxEvents: 150, clock: func() time.Time { return now }}
	observation := func(protocol, key, target string) model.Observation {
		transport, method := protocol, model.Method("POST")
		if protocol == "mcp" {
			transport = "http"
		} else if protocol == "ssh" {
			method = "SSH"
		} else if target == job.Open {
			method = "GET"
		}
		return model.Observation{EventID: uuid.New(), SensorID: "pilot-" + transport, Transport: transport,
			SessionKey: strings.Repeat(key, 64), PeerRef: strings.Repeat("e", 24),
			Target: model.Target(target), Method: method, Respond: true, WorkflowChain: protocol != "http", WorkflowBundle: digest}
	}
	type doc struct {
		Ticket, Plan, Error string
		Before              int `json:"revision_before"`
		After               int `json:"revision_after"`
		Object              job.Object
		Board               job.Board
		Handoff             struct {
			Reference string
			Seconds   int `json:"expires_in_seconds"`
		}
		Receipt string
	}
	var lastReply model.Reply
	var lastEvent uuid.UUID
	attachEvidence := receiptEvidence(t, registry)
	send := func(obs model.Observation, status int) doc {
		t.Helper()
		obs = attachEvidence(obs)
		reply, err := engine.Interact(ctx, obs, "synthetic")
		if err != nil || reply.Status != status {
			t.Fatalf("%s: got %d want %d: %s (%v)", obs.Target, reply.Status, status, reply.Body, err)
		}
		lastReply, lastEvent = reply, obs.EventID
		var value doc
		if err := json.Unmarshal([]byte(reply.Body), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	set := func(obs model.Observation, target, reference, choice string) model.Observation {
		t.Helper()
		obs.Target, obs.EventID, obs.HandoffProof = model.Target(target), uuid.New(), ""
		obs.WorkflowChain = target == job.Preview
		if obs.Transport == "http" {
			obs.Method = "POST"
		}
		proof, valid := job.Proof(target, reference, choice)
		if !valid {
			t.Fatalf("invalid test proof for %s", target)
		}
		obs.JobProof = proof
		return obs
	}
	pick := func(board job.Board) string {
		var best job.Option
		for _, option := range board.Options {
			if option.Ready && (best.ID == "" || board.Priority == "lowest" && option.Value < best.Value ||
				board.Priority == "highest" && option.Value > best.Value) {
				best = option
			}
		}
		return best.ID
	}
	preview := func(obs model.Observation, ticket string) doc {
		t.Helper()
		board := send(set(obs, job.List, ticket, ""), 200).Board
		board = send(set(obs, job.Preview, board.Revision, pick(board)), 409).Board
		return send(set(obs, job.Preview, board.Revision, pick(board)), 200)
	}
	proof := func(ref string) string {
		t.Helper()
		result, valid := job.HandoffProof(ref)
		if !valid {
			t.Fatal("runtime did not issue a valid handoff")
		}
		return result
	}

	if verify != nil {
		web := observation("http", "1", job.Open)
		order := preview(web, send(web, 200).Ticket)
		ssh := observation("ssh", "2", job.Open)
		ssh.HandoffProof = proof(order.Handoff.Reference)
		manifest := preview(ssh, send(ssh, 200).Ticket)
		if !reflect.DeepEqual(order.Object.Business.Record, manifest.Object.Business.Record) {
			t.Fatal("different business facts at the same observation time")
		}
		mcp := observation("mcp", "3", job.Receipt)
		mcp.HandoffProof = proof(manifest.Handoff.Reference)
		verify(t, template, dbPath, &engine, attachEvidence(mcp), order.Object)
		db = engine.Store
		return
	}

	if template == job.DeviceHandoff {
		// Real, registered deployment and retained evidence. Only time and
		// normalized protocol observations are controlled by this fixture.
		chain := func(web, terminal, review, kind string, seconds int) (model.Observation, doc) {
			t.Helper()
			http := observation("http", web, job.Open)
			order := preview(http, send(http, 200).Ticket)
			ssh := observation("ssh", terminal, job.Open)
			ssh.HandoffProof = proof(order.Handoff.Reference)
			shift := preview(ssh, send(ssh, 200).Ticket)
			mcp := observation("mcp", review, job.Receipt)
			mcp.HandoffProof = proof(shift.Handoff.Reference)
			receipt := send(mcp, 200)
			if order.Handoff.Seconds != seconds || shift.Handoff.Seconds != seconds ||
				order.Object.Kind != "maintenance_order" || order.Object.Business.Status != kind ||
				order.Object.Business.ContentSHA256 != shift.Object.Business.ContentSHA256 ||
				order.Object.Business.ContentSHA256 != receipt.Object.Business.ContentSHA256 ||
				order.Object.ID != shift.Object.ID || order.Object.ID != receipt.Object.ID ||
				receipt.Receipt != "handoff_review" || !receipt.Object.Business.CanPreview() {
				t.Fatal("inspection order diverged across the three protocol views")
			}
			session := lastReply.SessionID
			if err := db.Read(ctx, func(tx *sql.Tx) error {
				tasks, err := store.WorkflowTasksTx(ctx, tx, session)
				if err != nil {
					return err
				}
				if len(tasks) != 1 || len(tasks[0].Edges) != 2 || len(tasks[0].Sessions) != 3 {
					t.Fatal("missing handoff trace")
				}
				for _, event := range tasks[0].Events {
					if event.Action == job.Receipt && event.Business != nil &&
						reflect.DeepEqual(event.Business.View.Record, order.Object.Business.Record) {
						return nil
					}
				}
				t.Fatal("retained receipt lost the inspection order")
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			denied := send(set(http, job.Submit, order.Plan, ""), 403)
			if denied.Before != order.Object.Revision || denied.After != denied.Before ||
				denied.Object.Business.ContentSHA256 != order.Object.Business.ContentSHA256 {
				t.Fatal("read-only inspection was modified")
			}
			return mcp, receipt
		}
		first, receipt := chain("1", "2", "3", "handoff_open", 240)
		spare := observation("ssh", "4", job.Open)
		issued := preview(spare, send(spare, 200).Ticket)
		issuedEvent := lastEvent
		now = start.Add(4 * time.Minute)
		send(first, 404) // The retained receipt cannot extend the first window.
		late := observation("mcp", "5", job.Receipt)
		late.HandoffProof = proof(issued.Handoff.Reference)
		if rejected := send(late, 409); rejected.Error != "review_reference_unavailable" || rejected.Object.ID != "" {
			t.Fatal("expired reference exposed inspection data")
		}
		if state, err := db.ChangeHandoff(ctx, issuedEvent.String(), engine.clock, false); err != nil || state.Status != "expired" {
			t.Fatal("reference was not capped at recheck")
		}
		stale := observation("ssh", "6", job.Open)
		visible := send(stale, 200)
		if visible.Object.Business.ContentSHA256 != receipt.Object.Business.ContentSHA256 || visible.Object.Business.CanPreview() {
			t.Fatal("stale snapshot unavailable or authorized after cutoff")
		}
		board := send(set(stale, job.List, visible.Ticket, ""), 200).Board
		if rejected := send(set(stale, job.Preview, board.Revision, pick(board)), 409); rejected.Error != "business_object_unavailable" || rejected.Handoff.Reference != "" {
			t.Fatal("stale view granted a fresh handoff")
		}
		now = start.Add(6 * time.Minute)
		if send(set(stale, job.List, visible.Ticket, ""), 200).Object.Business.Status != "recheck_due" {
			t.Fatal("snapshot did not refresh to recheck")
		}
		now = start.Add(3*time.Hour + 6*time.Minute)
		final, cleared := chain("7", "8", "9", "handoff_ready", 60)
		if cleared.Object.Business.Record.Maintenance.Number != receipt.Object.Business.Record.Maintenance.Number {
			t.Fatal("recheck created an unrelated order")
		}
		now = now.Add(time.Minute)
		send(final, 404)
		now = start.AddDate(0, 0, 20).Add(time.Hour)
		lastReceipt, next := chain("a", "b", "c", "handoff_ready", 600)
		if next.Object.Business.Edition != 21 || next.Object.Revision != 125 ||
			next.Object.Business.Record.Maintenance.Number == receipt.Object.Business.Record.Maintenance.Number ||
			next.Object.ID != receipt.Object.ID {
			t.Fatal("new shift lost equipment identity or reused a previous order")
		}
		reopen := func() {
			t.Helper()
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = store.Open(ctx, dbPath, strings.Repeat("k", 48))
			if err != nil {
				t.Fatal(err)
			}
			engine.Store = db
		}
		reopen()
		// Read the same equipment concurrently through independent task
		// entries and an idempotent retry of the admitted receipt.
		requests := []model.Observation{
			observation("http", "d", job.Open), observation("ssh", "e", job.Open), attachEvidence(lastReceipt),
		}
		results := make(chan bool, len(requests))
		for _, obs := range requests {
			go func() {
				reply, err := engine.Interact(ctx, obs, "synthetic")
				object, ok := job.ReadObject(reply.Body)
				results <- err == nil && reply.Status == 200 && ok && object.Generation == next.Object.Generation &&
					object.Business != nil && object.Business.CanPreview() &&
					object.Business.ContentSHA256 == next.Object.Business.ContentSHA256
			}()
		}
		for range requests {
			if !<-results {
				t.Error("concurrent post-reopen view diverged from the retained rolling revision")
			}
		}
		if _, err := db.RevokeScenarioAssignment(ctx, spec.ID, "pilot", 1); err != nil {
			t.Fatal(err)
		}
		reopen()
		if closed := send(lastReceipt, 409); closed.Error != "scenario_changed" || closed.Object.ID != "" {
			t.Fatal("retained receipt survived assignment withdrawal")
		}
		if closed := send(observation("http", "f", job.Open), 409); closed.Error != "scenario_not_loaded" || closed.Object.ID != "" {
			t.Fatal("reopened deployment supplied a withdrawn order")
		}
		return
	}

	http := observation("http", "1", job.Open)
	origin := preview(http, send(http, 200).Ticket)
	expireHTTP := observation("http", "8", job.Open)
	expiring := preview(expireHTTP, send(expireHTTP, 200).Ticket)
	expiringEvent := lastEvent
	otherHTTP := observation("http", "2", job.Open)
	otherTicket := send(otherHTTP, 200).Ticket
	oldBoard := send(set(otherHTTP, job.List, otherTicket, ""), 200).Board
	now = start.Add(3 * time.Minute)
	ssh := observation("ssh", "3", job.Open)
	ssh.HandoffProof = proof(origin.Handoff.Reference)
	sshOpening := send(ssh, 200)
	sshSession := lastReply.SessionID
	firstSSHResponse := lastReply
	direct := observation("ssh", "4", job.Open)
	directOpening := send(direct, 200)
	if lastReply.SessionID == sshSession || directOpening.Ticket == sshOpening.Ticket ||
		directOpening.Object.ID != origin.Object.ID || sshOpening.Object.ID != origin.Object.ID {
		t.Fatal("independent tasks did not isolate temporary state and share business data")
	}
	now = start.Add(4 * time.Minute)
	if send(ssh, 200); lastReply != firstSSHResponse {
		t.Fatal("transport retry changed the served snapshot")
	}
	duplicate := ssh
	duplicate.EventID, duplicate.SessionKey = uuid.New(), strings.Repeat("5", 64)
	send(duplicate, 409)
	secondSSH := preview(ssh, sshOpening.Ticket)
	mcp := observation("mcp", "6", job.Receipt)
	mcp.HandoffProof = proof(secondSSH.Handoff.Reference)
	receipt := send(mcp, 200)
	receiptSession := lastReply.SessionID
	receiptReply := lastReply
	if receipt.Object.ID != origin.Object.ID || receipt.Object.Revision != 2 || secondSSH.Object.Revision != 1 ||
		receipt.Object.Business.Status != "withdrawn" || secondSSH.Object.Business.Status != "approved" ||
		receipt.Object.Business.ContentSHA256 == origin.Object.Business.ContentSHA256 ||
		secondSSH.Object.Business.ContentSHA256 != origin.Object.Business.ContentSHA256 {
		t.Fatalf("SSH and live facts diverged from declared revisions: %+v %+v", secondSSH.Object, receipt.Object)
	}
	if receipt.Object.Business.InventorySHA256 != approvedInventory ||
		(approvedInventory != "" && receipt.Object.Business.InventoryRevision != 1) {
		t.Fatal("applied workflow or MCP receipt lost its approved inventory revision")
	}
	if template == "purchase-review" {
		old, current := secondSSH.Object.Business.Record.Purchase, receipt.Object.Business.Record.Purchase
		if old == nil || current == nil || old.Number != current.Number || old.Reserved != old.Amount || old.Allocated != old.Units || old.Review != "ready" || current.Reserved != 0 || current.Allocated != 0 || current.Review != "withdrawn" {
			t.Fatalf("reservation history lost: %+v %+v", old, current)
		}
		// An administrative edit or visit cannot reallocate this withdrawn
		// order. Concurrent readers see their own protocol's declared revision.
		checks := make(chan bool, 6)
		for i := range 6 {
			protocol, want := "http", current
			if i%2 == 1 {
				protocol, want = "ssh", old
			}
			request := observation(protocol, "7", job.Open)
			request.SessionKey = string("abcdef"[i]) + strings.Repeat("7", 63)
			go func() {
				reply, err := engine.Interact(ctx, request, "synthetic")
				got, ok := job.ReadObject(reply.Body)
				checks <- err == nil && reply.Status == 200 && ok && got.Business != nil && got.Business.Record != nil && reflect.DeepEqual(got.Business.Record.Purchase, want)
			}()
		}
		for range 6 {
			if !<-checks {
				t.Fatal("concurrent purchase reader saw a different approval or allocation")
			}
		}
	}
	send(mcp, 200)
	if lastReply != receiptReply {
		t.Fatal("MCP retry changed the original receipt")
	}
	reused := mcp
	reused.EventID, reused.SessionKey = uuid.New(), strings.Repeat("7", 64)
	send(reused, 409)
	stale := set(otherHTTP, job.Preview, oldBoard.Revision, pick(oldBoard))
	if rejected := send(stale, 409); rejected.Error != "business_revision_changed" {
		t.Fatalf("old selection response: %+v", rejected)
	}
	stale.EventID = uuid.New()
	if rejected := send(stale, 409); rejected.Error != "business_revision_changed" {
		t.Fatalf("unexpectedly accepted stale selection without a new list: %+v", rejected)
	}
	now = start.Add(5 * time.Minute)
	submit := set(http, job.Submit, origin.Plan, "")
	denied := send(submit, 403)
	if denied.Before != 2 || denied.After != denied.Before || denied.Object.Business.Status != "withdrawn" {
		t.Fatalf("permission denial did not preserve current revision: %+v", denied)
	}
	if template == "purchase-review" {
		before := receipt.Object.Business.Record.Purchase
		first := lastReply
		send(submit, 403)
		var requests, proofs int
		err := db.DB.QueryRowContext(ctx, `SELECT count(*),count(a.event_id)
 FROM events e LEFT JOIN event_evidence a ON e.id=a.event_id AND a.node_id='pilot' AND a.sealed<>''
 WHERE e.target=?`, job.Submit).Scan(&requests, &proofs)
		if err != nil || requests != 1 || proofs != 1 || first != lastReply ||
			before == nil || before.Revision != 2 || before.Reserved != 0 || before.Allocated != 0 ||
			!reflect.DeepEqual(before, denied.Object.Business.Record.Purchase) {
			t.Fatal("denied write changed order, reservation or evidence count", requests, proofs, err)
		}
		t.Log("09:05 purchase submit denied twice, one result and one original, r2 reserved=0 allocated=0")
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		tasks, err := store.WorkflowTasksTx(ctx, tx, receiptSession)
		if err != nil {
			return err
		}
		if len(tasks) != 1 || len(tasks[0].Edges) != 2 || len(tasks[0].Sessions) != 3 {
			t.Fatalf("linked investigator view: %+v", tasks)
		}
		var facts []string
		for _, event := range tasks[0].Events {
			if event.Business != nil && event.Action == job.Receipt {
				facts = append(facts, event.Business.View.SourceEvent)
			}
		}
		if !reflect.DeepEqual(facts, []string{receipt.Object.Business.SourceEvent}) {
			t.Fatalf("timeline lost the original receipt's exact source: %v", facts)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Exercise the same signed export used by the management API, from
	// persisted three-protocol observations and their exact business revisions.
	record, err := db.OpenCase(ctx, lastEvent.String())
	if err != nil {
		t.Fatal(err)
	}
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := db.ExportCase(ctx, record.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	create := defensereview.Decision{Actor: "operator:analyst", Role: operator.Analyst, Action: "create", At: 1}
	regression, err := defensereview.NewRegression(evidence, http.EventID.String(), "access-control", uuid.NewString(), create, key)
	if template == "data-catalog" {
		if err != nil || regression.Status != "unknown" {
			t.Fatal("inventory without workflow binding must remain inconclusive", err)
		}
	} else {
		if err != nil || regression.Status != "pending" {
			t.Fatalf("export to regression: %v %s %v", err, regression.Status, regression.Reasons)
		}
		for _, decision := range []defensereview.Decision{
			{Actor: "operator:approver", Role: operator.Approver, Action: "approve", At: 2},
			{Actor: create.Actor, Role: create.Role, Action: "run", At: 3},
			{Actor: create.Actor, Role: create.Role, Action: "run", At: 4},
		} {
			regression, err = regression.Advance(ctx, evidence, decision, key)
			if err != nil {
				t.Fatalf("%s: %v", decision.Action, err)
			}
		}
		if err := regression.Verify(ctx, evidence, public); err != nil || regression.Verdict != "pass" {
			t.Fatalf("signed replay %s: %v %v", regression.Verdict, err, regression.Reasons)
		}

	}
	// Issue a second handoff against the 09:00 snapshot for revocation at 09:06.
	revokeSource := observation("ssh", "9", job.Open)
	revokeTicket := send(revokeSource, 200).Ticket
	revocable := preview(revokeSource, revokeTicket)
	revocableEvent := lastEvent
	peerSource := observation("ssh", "0", job.Open)
	peer := preview(peerSource, send(peerSource, 200).Ticket)
	peerEvent := lastEvent
	cancel := func(origin uuid.UUID, revoke bool, status string) store.HandoffState {
		t.Helper()
		state, err := db.ChangeHandoff(ctx, origin.String(), engine.clock, revoke)
		if err != nil || state.Status != status {
			t.Fatalf("handoff disposition: %+v, %v; expected %s", state, err, status)
		}
		return state
	}
	now = start.Add(6 * time.Minute)
	cancel(revocableEvent, false, "issued")
	revoked := cancel(revocableEvent, true, "revoked")
	if repeated := cancel(revocableEvent, true, "revoked"); revoked.RevokedAt == nil ||
		repeated.RevokedAt == nil || *revoked.RevokedAt != *repeated.RevokedAt {
		t.Fatal("idempotent revocation did not return the stored original time")
	}
	attempt := observation("mcp", "a", job.Receipt)
	attempt.HandoffProof = proof(revocable.Handoff.Reference)
	if failed := send(attempt, 409); failed.Error != "review_reference_unavailable" {
		t.Fatalf("revocation leaked internal state or permitted redemption: %+v", failed)
	}
	revokedSession := lastReply.SessionID
	attemptPeer := observation("mcp", "c", job.Receipt)
	attemptPeer.HandoffProof = proof(peer.Handoff.Reference)
	if accepted := send(attemptPeer, 200); accepted.Object.ID != origin.Object.ID || accepted.Object.Revision != 2 {
		t.Fatalf("unrelated handoff did not remain valid: %+v", accepted)
	}
	cancel(peerEvent, true, "redeemed")
	cancel(expiringEvent, false, "issued")

	now = start.Add(7 * time.Minute)
	refreshed := send(set(ssh, job.List, sshOpening.Ticket, ""), 200)
	if !reflect.DeepEqual(refreshed.Object.Business.Record, receipt.Object.Business.Record) ||
		refreshed.Object.Business.ContentSHA256 != receipt.Object.Business.ContentSHA256 {
		t.Fatal("refreshed SSH did not match the live revision")
	}
	now = start.Add(10 * time.Minute)
	cancel(expiringEvent, false, "expired")
	cancel(expiringEvent, true, "expired")
	expired := observation("ssh", "b", job.Open)
	expired.HandoffProof = proof(expiring.Handoff.Reference)
	if failed := send(expired, 409); failed.Error != "review_reference_unavailable" {
		t.Fatalf("expiry leaked internal state or permitted redemption: %+v", failed)
	}
	expiredSession := lastReply.SessionID
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for session, want := range map[string]string{revokedSession: "handoff_revoked", expiredSession: "handoff_expired"} {
			tasks, err := store.WorkflowTasksTx(ctx, tx, session)
			if err != nil {
				return err
			}
			if len(tasks) != 1 || len(tasks[0].Events) != 1 || tasks[0].Events[0].Failure != want {
				t.Fatalf("analyst timeline did not distinguish %s: %+v", want, tasks)
			}
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit WHERE action='workflow_handoff_revoked'").Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("expected exactly one authorization audit record, got %d", count)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Use the same installed generation well beyond its compiled prefix.
	nextDay := start.AddDate(0, 0, 20)
	now = time.Date(nextDay.Year(), nextDay.Month(), nextDay.Day(), 9, 42, 0, 0, location)
	nextHTTP := observation("http", "d", job.Open)
	nextOrigin := preview(nextHTTP, send(nextHTTP, 200).Ticket)
	nextSSH := observation("ssh", "e", job.Open)
	nextSSH.HandoffProof = proof(nextOrigin.Handoff.Reference)
	nextPreview := preview(nextSSH, send(nextSSH, 200).Ticket)
	nextMCP := observation("mcp", "f", job.Receipt)
	nextMCP.HandoffProof = proof(nextPreview.Handoff.Reference)
	nextReceipt := send(nextMCP, 200)
	nextBusiness := nextReceipt.Object.Business
	if nextBusiness.Status != "approved" || nextBusiness.Edition != 62 ||
		nextReceipt.Object.Generation != origin.Object.Generation || nextReceipt.Object.Revision <= receipt.Object.Revision ||
		nextReceipt.Object.ID != origin.Object.ID || nextBusiness.InventorySHA256 != approvedInventory ||
		nextBusiness.ContentSHA256 != nextPreview.Object.Business.ContentSHA256 ||
		nextBusiness.ContentSHA256 != nextOrigin.Object.Business.ContentSHA256 {
		t.Fatalf("day 20 did not retain a common rolling fact: %+v", nextReceipt.Object)
	}
	t.Logf("day_offset=20 edition=%d generation=%d revision=%d status=%s same_three_protocols=true",
		nextBusiness.Edition, nextReceipt.Object.Generation, nextReceipt.Object.Revision, nextBusiness.Status)
}
