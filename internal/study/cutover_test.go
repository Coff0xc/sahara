package study

import (
	"fmt"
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
			cell := normalRiskCell(Cell{ID: "test", Target: 30}, fixture.high, fixture.measured)
			cell.Retained += fixture.missing
			cell.ExitCounts["success"] += fixture.missing
			cell.Tracked += fixture.missing
			cell.SignedCellRisk.Holdout += fixture.missing
			cell.Independent += fixture.missing
			cell.Missing["risk_prediction"] = fixture.missing
			gate, err := assessNormalRisk("test", budget, cell)
			if err != nil || gate.Status != fixture.want || (gate.Count.Wilson95 == nil) != (fixture.measured == 0) {
				t.Fatalf("gate=%+v err=%v", gate, err)
			}
		})
	}
}

func TestCutoverSeparatesLabReadingsFromSiteAcceptance(t *testing.T) {
	plan, policy, report, recovery := cutoverFixture(t)
	report.Cells[2] = normalRiskCell(plan.Cells[2], 0, 400)
	report.recomputed = true
	register := analystTestRegister(t, plan.Build)
	policy.AllocationSHA256 = register.AllocationSHA256()
	policy.BinarySHA256 = strings.Repeat("b", 64)
	field := &SiteEvidence{Version: 1, Scope: "site", Site: plan.Environment, Commit: plan.Build, BinarySHA256: policy.BinarySHA256, Schema: 23, Status: "verified", Checks: map[string]FieldCheck{}}
	for i, name := range []string{"independent_storage", "power_loss", "production_wan"} {
		field.Checks[name] = FieldCheck{Status: "verified", ManifestSHA256: new(strings.Repeat(string(rune('a'+i)), 64)), BurstCount: 10500, P99MS: new(500), Queued: 10000, RTOMS: 150000, ActiveMS: 90000}
	}
	var rows []AnalystResult
	for index, locale := range []string{"en", "zh-CN"} {
		for slot := 1; slot <= 2; slot++ {
			participant := fmt.Sprintf("%032x", index*2+slot)
			for order := 1; order <= 2; order++ {
				packet, err := AllocateAnalyst(participant, locale, slot, order)
				if err != nil {
					t.Fatal(err)
				}
				rows = append(rows, AnalystResult{Participant: participant, Locale: locale, CaseID: packet.CaseID,
					Mode: packet.Mode, Slot: slot, Order: order, Consent: true, Source: "human",
					Choice: Choice{"unknown", "missing", "unknown"}, ElapsedMS: 1000})
			}
		}
	}
	in := CutoverInputs{Report: &report, Recovery: &recovery, Analysts: rows, Register: register, Field: field}
	result, err := AssessCutover(plan, policy, in)
	if err != nil || result.Status != "criteria_met" {
		t.Fatalf("site criteria: %+v %v", result, err)
	}
	unbalanced := in
	unbalanced.Analysts = rows[2:]
	if r, e := AssessCutover(plan, policy, unbalanced); e != nil || r.Status != "pilot" ||
		r.Analysts[0].Status != "unbalanced_pairs" || r.Analysts[0].Pairs != 1 ||
		r.Analysts[0].Balance.Balanced || r.Analysts[0].Balance.TimelineFirst != 1 {
		t.Fatalf("unbalanced site criteria: %+v %v", r, e)
	}
	unbound := in
	unbound.Register = nil
	if r, e := AssessCutover(plan, policy, unbound); e != nil || r.Status != "pilot" || r.Analysts[0].Pairs != 0 {
		t.Fatalf("unverified register: %+v %v", r, e)
	}
	unbound = in
	unbound.Field = nil
	if r, e := AssessCutover(plan, policy, unbound); e != nil || r.Status != "pilot" || r.FieldStatus != "missing_evidence" {
		t.Fatalf("absent field data: %+v %v", r, e)
	}
	report.recomputed = false
	if r, e := AssessCutover(plan, policy, in); e != nil || r.Status != "pilot" || r.NormalRisk[0].Status != "aggregate_only" {
		t.Fatalf("unverified report: %+v %v", r, e)
	}
	report.recomputed = true
	changed := policy
	changed.AllocationSHA256 = strings.Repeat("f", 64)
	if _, e := AssessCutover(plan, changed, in); e == nil {
		t.Fatal("accepted substituted allocation")
	}
	field.Commit = strings.Repeat("0", 40)
	if _, e := AssessCutover(plan, policy, in); e == nil {
		t.Fatal("accepted different site build")
	}
	field.Commit = plan.Build
	power := field.Checks["power_loss"]
	bad := power
	bad.P99MS = new(501)
	field.Checks["power_loss"] = bad
	if _, e := AssessCutover(plan, policy, in); e == nil {
		t.Fatal("accepted a contradictory P99 measurement")
	}
	bad = power
	bad.ActiveMS++
	field.Checks["power_loss"] = bad
	if _, e := AssessCutover(plan, policy, in); e == nil {
		t.Fatal("accepted too short an outage")
	}
	field.Checks["power_loss"] = FieldCheck{Status: "failed"}
	field.Status = "failed"
	if r, e := AssessCutover(plan, policy, in); e != nil || r.Status != "pilot" {
		t.Fatalf("failed power check: %+v %v", r, e)
	}
	field.Checks["power_loss"] = power
	field.Status = "verified"
	recovery.Source = "lab"
	result, err = AssessCutover(plan, policy, in)
	if err != nil || result.Status != "pilot" || result.Recovery[0].Status != "passed" {
		t.Fatalf("lab criteria: %+v %v", result, err)
	}
	rollback := recovery.Runs["version_rollback"]
	*rollback.LostAcknowledged = 2
	result, err = AssessCutover(plan, policy, CutoverInputs{Recovery: &recovery})
	if err != nil || result.Status != "pilot" || result.NormalRisk[0].Status != "missing_evidence" ||
		result.Analysts[0].Status != "no_samples" || result.Recovery[2].Status != "over_budget" {
		t.Fatalf("incomplete criteria: %+v %v", result, err)
	}
	recovery.Build = strings.Repeat("c", 40)
	if _, err := AssessCutover(plan, policy, CutoverInputs{Recovery: &recovery}); err == nil {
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
