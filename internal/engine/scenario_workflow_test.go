package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
}
