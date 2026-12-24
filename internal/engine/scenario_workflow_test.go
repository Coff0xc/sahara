package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

func TestWorkflowCanaryLoadAndRollbackEndsOldTasks(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("k", 48))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	registry, err := nodes.New(db, 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"pilot", "stable"} {
		if _, err := registry.Create(ctx, nodes.CreateInput{ID: node, Label: node, ControlURL: "http://127.0.0.1:9000"}); err != nil {
			t.Fatal(err)
		}
		_, changed, err := db.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 600}, node)
		if err != nil || !changed {
			t.Fatalf("policy: %v %v", changed, err)
		}
	}
	raw, err := os.ReadFile("../../docs/scenarios/artifact-search.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := scenario.DecodeSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	a, err := db.PublishWorkflow(ctx, spec, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	spec.Revision++
	spec.Workflow.Roles[0].Task = "find archived build"
	b, err := db.PublishWorkflow(ctx, spec, strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	assign := func(release store.WorkflowRelease, expected int, rollback bool) {
		t.Helper()
		info, err := db.AssignScenarioRelease(ctx, release.ScenarioID, "pilot", release.Revision, release.BundleSHA256, expected, rollback)
		if err != nil || info.Applied || info.Version != expected+1 {
			t.Fatalf("assignment: %+v %v", info, err)
		}
	}
	load := func(release store.WorkflowRelease) {
		t.Helper()
		info, err := db.ReportScenarioWorkflowLoaded(ctx, release.ScenarioID, "pilot", release.Revision, release.BundleSHA256, release.WorkflowSHA256)
		if err != nil || !info.Applied || info.Verified {
			t.Fatalf("loaded: %+v %v", info, err)
		}
	}
	interact := func(node, key, bundle, target, ref string, status int, want string) model.Reply {
		t.Helper()
		observation := model.Observation{EventID: uuid.New(), SensorID: node + "-http", Transport: "http",
			SessionKey: strings.Repeat(key, 64), PeerRef: strings.Repeat("f", 24), Target: model.Target(target),
			Method: "GET", Respond: true, WorkflowBundle: bundle}
		if target != job.Open {
			observation.Method = "POST"
			observation.JobProof, _ = job.Proof(target, ref, "")
		}
		e := Engine{Store: db, NodeID: node, MaxEvents: 100}
		reply, err := e.Interact(ctx, observation, "")
		if err != nil || reply.Status != status || !strings.Contains(reply.Body, want) {
			t.Fatalf("reply: %+v %v (want %d %s)", reply, err, status, want)
		}
		return reply
	}
	assign(a, 0, false)
	interact("pilot", "1", a.BundleSHA256, job.Open, "", 409, "scenario_not_loaded")
	if _, err := db.ReportScenarioLoaded(ctx, a.ScenarioID, "pilot", a.Revision, a.BundleSHA256); err != store.ErrScenarioAssignmentConflict {
		t.Fatalf("missing workflow digest: %v", err)
	}
	load(a)
	first := interact("pilot", "2", a.BundleSHA256, job.Open, "", 200, "find build artifact")
	if first.ScenarioVersion != "artifact-search@1" {
		t.Fatal(first)
	}
	var document struct{ Ticket string }
	if err := json.Unmarshal([]byte(first.Body), &document); err != nil || document.Ticket == "" {
		t.Fatal(first)
	}
	interact("stable", "2", "", job.Open, "", 200, "report export")
	assign(b, 1, false)
	interact("pilot", "2", a.BundleSHA256, job.List, document.Ticket, 409, "scenario_changed")
	load(b)
	two := interact("pilot", "3", b.BundleSHA256, job.Open, "", 200, "find archived build")
	if two.ScenarioVersion != "artifact-search@2" {
		t.Fatal(two)
	}
	assign(a, 2, true)
	load(a)
	if _, err := db.ReportScenarioWorkflowLoaded(ctx, b.ScenarioID, "pilot", b.Revision, b.BundleSHA256, b.WorkflowSHA256); err != store.ErrScenarioAssignmentConflict {
		t.Fatalf("delayed newer report after rollback: %v", err)
	}
	interact("pilot", "2", a.BundleSHA256, job.List, document.Ticket, 409, "scenario_changed")
	interact("pilot", "4", a.BundleSHA256, job.Open, "", 200, "find build artifact")
	revoked, err := db.RevokeScenarioAssignment(ctx, a.ScenarioID, "pilot", 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReportScenarioWorkflowLoaded(ctx, a.ScenarioID, "pilot", a.Revision, a.BundleSHA256, a.WorkflowSHA256); err != store.ErrScenarioAssignmentRevoked {
		t.Fatalf("withdrawn workflow accepted delayed report: %v", err)
	}
	interact("pilot", "5", a.BundleSHA256, job.Open, "", 409, "scenario_not_loaded")
	if _, err := db.RequestScenarioCleanup(ctx, a.ScenarioID, "pilot", revoked.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReportScenarioCleanup(ctx, a.ScenarioID, "pilot", a.Revision, true); err != nil {
		t.Fatal(err)
	}
	interact("pilot", "6", "", job.Open, "", 409, "scenario_not_loaded")
	spec.ID = "replacement"
	next, err := db.PublishWorkflow(ctx, spec, strings.Repeat("c", 64))
	if err != nil {
		t.Fatal(err)
	}
	assign(next, 0, false)
	load(next)
	interact("pilot", "7", next.BundleSHA256, job.Open, "", 200, "find archived build")
	if _, err := db.AssignScenarioRelease(ctx, b.ScenarioID, "pilot", b.Revision, b.BundleSHA256, 6, false); err != store.ErrScenarioAssignmentConflict {
		t.Fatalf("superseded workflow replaced an active assignment: %v", err)
	}
}

func TestEnterpriseGrayReleaseKeepsSitesIsolated(t *testing.T) {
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
	for _, nodeID := range []string{"stable", "pilot"} {
		if _, err := registry.Create(ctx, nodes.CreateInput{ID: nodeID, Label: nodeID, ControlURL: "http://127.0.0.1:9000"}); err != nil {
			t.Fatal(err)
		}
		if _, changed, err := db.ChangePolicy(ctx, model.PolicyChange{
			ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 600,
		}, nodeID); err != nil || !changed {
			t.Fatalf("policy: changed=%v err=%v", changed, err)
		}
	}
	stamp := time.Now().UTC().AddDate(0, 0, -1)
	clock := time.Date(stamp.Year(), stamp.Month(), stamp.Day(), 12, 0, 0, 0, time.UTC)
	publish := func(site string, revision int) store.WorkflowRelease {
		t.Helper()
		spec, err := scenario.SynthesizeEnterprise(job.EnterpriseInput{
			Version: job.EnterpriseVersion, Site: site, Organization: "Synthetic Deployment",
			Template: "artifact-search", Industry: "software", Size: "medium", Region: "test", Language: "en",
			Seed: uint64(revision), StartDate: clock.Format(time.DateOnly), TimeZone: "UTC",
			BusinessDays: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}, ScheduleDays: 1,
			SnapshotMins: 6, MaxEvents: 10, PlacementUntil: clock.Add(48 * time.Hour),
		}, revision)
		if err != nil {
			t.Fatal(err)
		}
		bundle, err := scenario.Generate(spec, clock)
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
		return release
	}
	assign := func(nodeID string, release store.WorkflowRelease, expected int, rollback bool) {
		t.Helper()
		assignment, err := db.AssignScenarioRelease(ctx, release.ScenarioID, nodeID, release.Revision, release.BundleSHA256, expected, rollback)
		if err != nil || assignment.Applied || assignment.Version != expected+1 {
			t.Fatalf("assignment: %+v %v", assignment, err)
		}
	}
	load := func(nodeID string, release store.WorkflowRelease) {
		t.Helper()
		assignment, err := db.ReportScenarioWorkflowLoaded(ctx, release.ScenarioID, nodeID, release.Revision, release.BundleSHA256, release.WorkflowSHA256)
		if err != nil || !assignment.Applied || assignment.Verified {
			t.Fatalf("load: %+v %v", assignment, err)
		}
	}
	type opened struct {
		Ticket string
		Object job.Object
	}
	open := func(nodeID, bundle, key string, want int) opened {
		t.Helper()
		engine := Engine{Store: db, NodeID: nodeID, MaxEvents: 200, clock: func() time.Time { return clock }}
		result, err := engine.Interact(ctx, model.Observation{EventID: uuid.New(), SensorID: nodeID + "-http", Transport: "http",
			SessionKey: strings.Repeat(key, 64), PeerRef: strings.Repeat("e", 24), Target: job.Open, Method: "GET",
			Respond: true, WorkflowBundle: bundle}, "synthetic")
		if err != nil || result.Status != want {
			t.Fatalf("%s got %d want %d: %s (%v)", nodeID, result.Status, want, result.Body, err)
		}
		var value opened
		if err := json.Unmarshal([]byte(result.Body), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	stable := publish("stable-site", 1)
	pilot := publish("pilot-site", 1)
	next := publish("pilot-site", 2)
	assign("stable", stable, 0, false)
	load("stable", stable)
	assign("pilot", pilot, 0, false)
	load("pilot", pilot)
	stableBefore := open("stable", stable.BundleSHA256, "a", 200)
	pilotBefore := open("pilot", pilot.BundleSHA256, "a", 200)
	if stableBefore.Object.ID == pilotBefore.Object.ID ||
		stableBefore.Object.Business.ContentSHA256 == pilotBefore.Object.Business.ContentSHA256 {
		t.Fatalf("two site assignments returned the same synthetic identity: %+v %+v", stableBefore, pilotBefore)
	}
	assign("pilot", next, 1, false)
	if leaked := open("pilot", stable.BundleSHA256, "b", 409); leaked.Object.ID != "" || leaked.Ticket != "" {
		t.Fatal("another site's bundle was admitted before the intended release loaded")
	}
	load("pilot", next)
	pilotAfter := open("pilot", next.BundleSHA256, "c", 200)
	if pilotAfter.Object.ID != pilotBefore.Object.ID || pilotAfter.Object.Generation != 2 ||
		pilotAfter.Object.Business.ContentSHA256 == pilotBefore.Object.Business.ContentSHA256 {
		t.Fatalf("pilot release did not change history in its own generation: %+v", pilotAfter)
	}
	if stillStable := open("stable", stable.BundleSHA256, "c", 200); stillStable.Object.Generation != 1 ||
		stillStable.Object.Business.ContentSHA256 != stableBefore.Object.Business.ContentSHA256 {
		t.Fatal("pilot release affected the stable site")
	}
	assign("pilot", pilot, 2, true)
	load("pilot", pilot)
	if rolledBack := open("pilot", pilot.BundleSHA256, "d", 200); rolledBack.Object.Generation != 3 ||
		rolledBack.Object.Business.ContentSHA256 != pilotBefore.Object.Business.ContentSHA256 {
		t.Fatal("rollback did not restore the old frozen facts in a fresh generation")
	}
	if old := open("pilot", pilot.BundleSHA256, "a", 409); old.Ticket != "" {
		t.Fatal("rollback incorrectly reactivated an old task")
	}
}
