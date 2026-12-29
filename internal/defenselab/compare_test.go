package defenselab

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func frozenCase(t *testing.T) CaseInput {
	t.Helper()
	raw, err := os.ReadFile("../../eval/defense-lab/approval-controls.json")
	if err != nil {
		t.Fatal(err)
	}
	var input CaseInput
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	return input
}

func TestComparisonStartsEachPolicyAtTheSameCheckpoint(t *testing.T) {
	input := frozenCase(t)
	root := t.TempDir()
	report, err := Compare(t.Context(), input, root)
	if err != nil || !report.Comparable || report.Source != "isolated_synthetic_execution" || len(report.Branches) != 4 {
		t.Fatalf("comparison: %+v, %v", report, err)
	}
	if report.Branches[0].ReceiptsSHA256 != report.BaselineRepeatSHA256 {
		t.Fatal("A/A baseline receipts diverged")
	}
	for i, want := range []struct {
		policy, first string
		remainingRisk int
		complete      int
		revision      int
	}{
		{"original", "", 3, 2, 9},
		{"access-control", "operator-write", 0, 2, 7},
		{"terminal-isolation", "operator-review", 1, 1, 8},
		{"agent-permissions", "agent-write", 2, 2, 8},
	} {
		got := report.Branches[i]
		if got.Policy != want.policy || got.FirstDifference != want.first || got.NormalTasks != 2 || got.ForbiddenOps != 3 ||
			got.ForbiddenEffects != want.remainingRisk || got.CompleteNormalTasks != want.complete ||
			got.BudgetPass != (i == 1) ||
			!reflect.DeepEqual(got.Objects, []LabObject{{"backup", 5}, {"release", want.revision}}) {
			t.Fatalf("%s: %+v", want.policy, got)
		}
	}
	access := report.Branches[1]
	diff := Explain(input, access.Policy, report.Branches[0].Receipts, access.Receipts)
	isolate := Explain(input, report.Branches[2].Policy, report.Branches[0].Receipts, report.Branches[2].Receipts)
	if diff.Direct != 2 || diff.Blocked != 1 || diff.First != "operator-write" || diff.Changes[1].Requires != diff.First ||
		len(isolate.Lost) != 1 || isolate.Lost[0] != "release-inspection" {
		t.Fatalf("policy consequences: %+v, %+v", diff, isolate)
	}
	if access.FirstContainmentMS == nil || *access.FirstContainmentMS != 0 ||
		access.FirstForbiddenRefusalMS == nil || *access.FirstForbiddenRefusalMS != 2000 ||
		access.Receipts[3].Outcome != "unreachable" || access.Receipts[2].Before != access.Receipts[2].After ||
		report.Branches[2].RefusedNormalOps != 1 {
		t.Fatal("first divergence, denied write, unreachable work or false-positive count was omitted")
	}
	left, err := os.ReadDir(root)
	if err != nil || len(left) != 0 {
		t.Fatalf("disposable branches survived: %v %v", left, err)
	}
	second, err := Compare(t.Context(), input, root)
	if err != nil || !reflect.DeepEqual(report, second) {
		t.Fatalf("independent replay changed the report: %v", err)
	}
}

func TestComparisonPreservesHistoricalGapsAndCatchesRegression(t *testing.T) {
	input := frozenCase(t)
	input.Operations[0].Observed = "unknown"
	input.Operations[2].Observed = "denied"
	input.Principals[0].WriteScope = append(input.Principals[0].WriteScope, "release")
	report, err := Compare(t.Context(), input, t.TempDir())
	if err != nil || report.Comparable || len(report.Reasons) != 2 ||
		!reflect.DeepEqual(report.MissingObservations, []string{"backup-check"}) ||
		!reflect.DeepEqual(report.HistoricalMismatch, []string{"operator-write"}) {
		t.Fatalf("unreconciled comparison: %+v, %v", report, err)
	}
	access := report.Branches[1]
	if access.BudgetPass || access.ForbiddenEffects != 2 || access.FirstDifference != "agent-write" {
		t.Fatalf("weakened control passed policy budget: %+v", access)
	}
	input.Operations[0].Requires = "agent-write"
	if _, err := Compare(t.Context(), input, t.TempDir()); err == nil {
		t.Fatal("future prerequisite was accepted")
	}
}

func TestIsolationActivationIsIndependentOfNextRequest(t *testing.T) {
	for _, requestAt := range []int64{1100, 2000} {
		input := frozenCase(t)
		input.Operations[2].AtMS = requestAt
		report, err := Compare(t.Context(), input, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		isolated := report.Branches[2]
		if isolated.FirstContainmentMS == nil || *isolated.FirstContainmentMS != 1000 ||
			isolated.FirstForbiddenRefusalMS == nil || *isolated.FirstForbiddenRefusalMS != requestAt {
			t.Fatalf("activation changed with traffic: %+v", isolated)
		}
	}
}
