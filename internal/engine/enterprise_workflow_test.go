package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestEnterpriseWorkflowRetainsViewsAcrossProtocols(t *testing.T) {
	for _, template := range []string{"artifact-search", "data-catalog"} {
		t.Run(template, func(t *testing.T) { testEnterpriseWorkflow(t, template) })
	}
}

func testEnterpriseWorkflow(t *testing.T, template string) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("k", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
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
	previousDay := time.Now().In(location).AddDate(0, 0, -1)
	start := time.Date(previousDay.Year(), previousDay.Month(), previousDay.Day(), 9, 0, 0, 0, location)
	spec, err := scenario.SynthesizeEnterprise(job.EnterpriseInput{
		Version: job.EnterpriseVersion, Site: "parallel-review", Organization: "Synthetic Enterprise",
		Industry: "software", Size: "medium", Region: "test", Language: language,
		Template: template, Seed: 42, StartDate: start.Format(time.DateOnly), TimeZone: zone,
		BusinessDays: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"},
		ScheduleDays: 1, SnapshotMins: 6, MaxEvents: 10, PlacementUntil: start.Add(72 * time.Hour),
	}, 1)
	if err != nil {
		t.Fatal(err)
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
		Handoff             struct{ Reference string }
	}
	var lastReply model.Reply
	send := func(obs model.Observation, status int) doc {
		t.Helper()
		reply, err := engine.Interact(ctx, obs, "synthetic")
		if err != nil || reply.Status != status {
			t.Fatalf("%s: got %d want %d: %s (%v)", obs.Target, reply.Status, status, reply.Body, err)
		}
		lastReply = reply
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

	http := observation("http", "1", job.Open)
	origin := preview(http, send(http, 200).Ticket)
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
	denied := send(set(http, job.Submit, origin.Plan, ""), 403)
	if denied.Before != 2 || denied.After != denied.Before || denied.Object.Business.Status != "withdrawn" {
		t.Fatalf("permission denial did not preserve current revision: %+v", denied)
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

	now = start.Add(7 * time.Minute)
	refreshed := send(set(ssh, job.List, sshOpening.Ticket, ""), 200)
	if !reflect.DeepEqual(refreshed.Object.Business.Record, receipt.Object.Business.Record) ||
		refreshed.Object.Business.ContentSHA256 != receipt.Object.Business.ContentSHA256 {
		t.Fatal("refreshed SSH did not match the live revision")
	}
}
