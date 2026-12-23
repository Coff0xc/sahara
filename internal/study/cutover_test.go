package study

import (
	"strings"
	"testing"
)

func cutoverFixture(t *testing.T) (Plan, CutoverPolicy, Report, RecoveryEvidence) {
	t.Helper()
	plan, err := NewPlan(strings.Repeat("a", 40), "normal-traffic", "test-site", 1)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	policy := CutoverPolicy{Version: 1, Topology: "split", StudyPlanDigest: digest,
		NormalRisk: NormalRiskBudget{Cells: []string{"cross-01"}, MinimumTasks: 400, MaxHighAlertBPS: 100}, AnalystPairs: 1,
		Recovery: map[string]RecoveryBudget{
			"collector_replay": {RTOms: 60000},
			"hub_restore":      {RTOms: 900000, CheckpointAgeMS: new(int64(300000))},
			"version_rollback": {RTOms: 900000, CheckpointAgeMS: new(int64(300000))},
		},
	}
	report := Report{Version: 1, PlanDigest: digest}
	for _, cell := range plan.Cells {
		report.Cells = append(report.Cells, CellReport{Inventory: Inventory{Cell: cell}})
	}
	recovery := RecoveryEvidence{Version: 1, Build: plan.Build, Environment: plan.Environment,
		Topology: policy.Topology, Source: "site", Runs: map[string]RecoveryReading{}}
	for _, scenario := range recoveryScenarios {
		reading := RecoveryReading{RTOms: new(int64(500)), LostAcknowledged: new(int), LostDurable: new(int),
			DuplicateRows: new(int), Verified: new(true)}
		if scenario != "collector_replay" {
			reading.CheckpointAgeMS = new(int64(250))
		}
		recovery.Runs[scenario] = reading
	}
	return plan, policy, report, recovery
}

func TestCutoverChecksWilsonUpperAndMissingEvidence(t *testing.T) {
	budget := NormalRiskBudget{MinimumTasks: 400, MaxHighAlertBPS: 100}
	for _, fixture := range []struct {
		name, want              string
		high, measured, missing int
	}{
		{"empty", "below_target", 0, 0, 0},
		{"insufficient", "below_target", 0, 399, 0},
		{"sufficient", "passed", 0, 400, 0},
		{"upper bound exceeds budget at 1/400", "over_budget", 1, 400, 0},
		{"missing risk labels or predictions", "incomplete_evidence", 0, 400, 1},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			cell := CellReport{Inventory: Inventory{Independent: fixture.measured + fixture.missing},
				Tracked: fixture.measured + fixture.missing, Missing: map[string]int{"risk_prediction": fixture.missing},
				Metrics: map[string]*Count{"normal_high_false_positive": {Numerator: fixture.high, Denominator: fixture.measured}},
			}
			gate, err := assessNormalRisk("test", budget, cell)
			if err != nil || gate.Status != fixture.want || (gate.Count.Wilson95 == nil) != (fixture.measured == 0) {
				t.Fatalf("gate=%+v err=%v", gate, err)
			}
		})
	}
}

func TestCutoverSeparatesLabReadingsFromSiteAcceptance(t *testing.T) {
	plan, policy, report, recovery := cutoverFixture(t)
	cell := &report.Cells[2]
	cell.Independent, cell.Tracked = 400, 400
	cell.Metrics = map[string]*Count{"normal_high_false_positive": {Denominator: 400}}
	var rows []AnalystResult
	for _, locale := range []string{"en", "zh-CN"} {
		participant := strings.Repeat("d", 32)
		if locale == "zh-CN" {
			participant = strings.Repeat("e", 32)
		}
		for order := 1; order <= 2; order++ {
			packet, err := AllocateAnalyst(participant, locale, 1, order)
			if err != nil {
				t.Fatal(err)
			}
			rows = append(rows, AnalystResult{Participant: participant, Locale: locale, CaseID: packet.CaseID,
				Mode: packet.Mode, Slot: 1, Order: order, Consent: true, Source: "human",
				Choice: Choice{"unknown", "missing", "unknown"}, ElapsedMS: 1000})
		}
	}
	result, err := AssessCutover(plan, policy, &report, &recovery, rows)
	if err != nil || result.Status != "criteria_met" {
		t.Fatalf("site criteria: %+v %v", result, err)
	}
	recovery.Source = "lab"
	result, err = AssessCutover(plan, policy, &report, &recovery, rows)
	if err != nil || result.Status != "pilot" || result.Recovery[0].Status != "passed" {
		t.Fatalf("lab criteria: %+v %v", result, err)
	}
	rollback := recovery.Runs["version_rollback"]
	*rollback.LostAcknowledged = 2
	result, err = AssessCutover(plan, policy, nil, &recovery, nil)
	if err != nil || result.Status != "pilot" || result.NormalRisk[0].Status != "missing_evidence" ||
		result.Analysts[0].Status != "no_samples" || result.Recovery[2].Status != "over_budget" {
		t.Fatalf("incomplete criteria: %+v %v", result, err)
	}
	recovery.Build = strings.Repeat("c", 40)
	if _, err := AssessCutover(plan, policy, nil, &recovery, nil); err == nil {
		t.Fatal("accepted recovery evidence from another build")
	}
}

func TestCutoverRecoveryNeedsTimeAndLossEvidence(t *testing.T) {
	_, policy, _, recovery := cutoverFixture(t)
	reading := recovery.Runs["hub_restore"]
	goal := policy.Recovery["hub_restore"]
	*reading.CheckpointAgeMS = *goal.CheckpointAgeMS + 1
	if status := assessRecovery("hub_restore", goal, reading); status != "over_budget" {
		t.Fatal(status)
	}
	*reading.CheckpointAgeMS = *goal.CheckpointAgeMS
	*reading.RTOms = goal.RTOms + 1
	if status := assessRecovery("hub_restore", goal, reading); status != "over_budget" {
		t.Fatal(status)
	}
	reading.LostDurable = nil
	if status := assessRecovery("hub_restore", goal, reading); status != "incomplete_evidence" {
		t.Fatal(status)
	}
}
