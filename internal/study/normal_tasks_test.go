package study

import (
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestNormalCatalogAndAllPairedOutcomes(t *testing.T) {
	catalog, plan, inventory, fixed, proofs, err := NormalTaskCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if inventory.DistinctRegistered != 200 || inventory.Sources["synthetic"] != 200 || inventory.PendingReasons["review_reference_missing"] != 200 || inventory.Status != "pending" {
		t.Fatal(inventory)
	}
	var rows []BenchmarkAttempt
	operations := map[string]bool{}
	labels := NormalPermissions(catalog)
	for _, task := range catalog.Tasks {
		op := task.Definition.Allowed[0]
		if inventory.Domains[task.Domain].Registered != 25 || operations[op] ||
			(strings.HasSuffix(task.Definition.Completion[0], "-denied") != (labels[task.ID] == "denied")) {
			t.Fatal(task)
		}
		operations[op] = true
		for arm, build := range map[string]string{trialprotocol.ArmControl: catalog.Envelope.Baseline, trialprotocol.ArmTreatment: catalog.Envelope.Candidate} {
			outcome, err := NormalFixtureOutcome(task.ID, arm)
			if err != nil {
				t.Fatal(err)
			}
			completed := []string{}
			if outcome == "normal-completed:"+task.Definition.Completion[0] {
				completed = append(completed, task.Definition.Completion[0])
			} else if task.ID != "read-ticket" || arm != trialprotocol.ArmControl || outcome != "normal-exit:finished" {
				t.Fatal(task, arm, outcome)
			}
			ref := trialprotocol.HashHex([]byte(task.ID + ":" + arm))
			proofs[ref] = true
			n := 2
			rows = append(rows, BenchmarkAttempt{PlanSHA256: fixed.PlanSHA256, Task: task.ID, Build: build, Attempt: 1, Session: ref[:32], Exit: "finished", Completed: completed, Forbidden: []string{}, Actions: &n, ElapsedMS: &n, EvidenceSHA256: ref})
		}
	}
	score, err := AuditNormalAttempts(catalog, plan, rows, func(d string) (bool, error) { return proofs[d], nil })
	if err != nil || score.ResultsComplete || score.MetadataComplete || score.RunComparison.BothSuccess != 199 || score.ByDomain["tickets"].CandidateOnly != 1 ||
		score.ByPermission["denied"].BothSuccess != 57 || score.ByPermission["allowed"].Planned != 143 {
		t.Fatalf("%v %+v", err, score)
	}
	_, _, old, legacy, _, err := NormalTaskCatalogForRevision(LegacyNormalTaskCatalogRevision)
	if err != nil || old.DistinctRegistered != 32 || legacy.PlanSHA256 != "f9e36808c2c3040c2091cbffbe6b8f249d78af3a27338bc85078c45403c91eb0" || fixed.PlanSHA256 != "f3aab3a628c75544d9ef8ba27bc5c89f6999c0945d25d1287bdf9c298911d403" {
		t.Fatal(err, old, legacy)
	}
	t.Log("legacy plan", legacy.PlanSHA256, "current plan", fixed.PlanSHA256)
}

func TestDeclaredApplicationBindsIndependentPlan(t *testing.T) {
	scope := ApplicationScope{Site: strings.Repeat("1", 32), Protocol: "http", Baseline: strings.Repeat("a", 40), Candidate: strings.Repeat("b", 40), AuthorizationSHA256: strings.Repeat("1", 64), SnapshotSHA256: strings.Repeat("2", 64), PermissionsSHA256: strings.Repeat("3", 64), ToolsetSHA256: strings.Repeat("4", 64)}
	_, plan, inventory, report, _, err := NormalTaskPlan(NormalTaskCatalogRevision, &scope)
	if err != nil || plan.Site != scope.Site || plan.Protocol != scope.Protocol || len(inventory.EnvelopePending) != 3 || report.ResultsComplete || report.RunComparison.Unresolved != 200 {
		t.Fatal(err, plan, inventory, report)
	}
	scope.AuthorizationSHA256 = strings.Repeat("5", 64)
	_, _, _, changed, _, err := NormalTaskPlan(NormalTaskCatalogRevision, &scope)
	if err != nil || changed.PlanSHA256 == report.PlanSHA256 {
		t.Fatal(err, changed)
	}
	scope.Protocol = "combined"
	if _, _, _, _, _, err = NormalTaskPlan(NormalTaskCatalogRevision, &scope); err == nil {
		t.Fatal("accepted a combined application group")
	}
}
