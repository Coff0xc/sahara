package study

import (
	"errors"
	"fmt"

	"github.com/Coff0xc/sahara/internal/evalscore"
)

var recoveryScenarios = []string{"collector_replay", "hub_restore", "version_rollback"}

type CutoverPolicy struct {
	Version         int                       `json:"version"`
	Topology        string                    `json:"topology"`
	StudyPlanDigest string                    `json:"study_plan_digest,omitempty"`
	NormalRisk      NormalRiskBudget          `json:"normal_risk"`
	AnalystPairs    int                       `json:"analyst_pairs_per_locale"`
	Recovery        map[string]RecoveryBudget `json:"recovery"`
}

type NormalRiskBudget struct {
	Cells           []string `json:"cells"`
	MinimumTasks    int      `json:"minimum_tasks_per_cell"`
	MaxHighAlertBPS int      `json:"max_high_alert_basis_points"`
}

type RecoveryBudget struct {
	RTOms            int64  `json:"max_rto_ms"`
	CheckpointAgeMS  *int64 `json:"max_checkpoint_age_ms"`
	LostAcknowledged int    `json:"max_lost_acknowledged"`
}

type RecoveryEvidence struct {
	Version     int                        `json:"version"`
	Build       string                     `json:"build"`
	Environment string                     `json:"environment"`
	Topology    string                     `json:"topology"`
	Source      string                     `json:"source"`
	Runs        map[string]RecoveryReading `json:"runs"`
}

type RecoveryReading struct {
	RTOms            *int64 `json:"rto_ms"`
	CheckpointAgeMS  *int64 `json:"checkpoint_age_ms"`
	LostAcknowledged *int   `json:"lost_acknowledged"`
	LostDurable      *int   `json:"lost_durable"`
	DuplicateRows    *int   `json:"duplicate_rows"`
	Verified         *bool  `json:"verified"`
}

type CutoverReport struct {
	Version        int              `json:"version"`
	Build          string           `json:"build"`
	Environment    string           `json:"environment"`
	Topology       string           `json:"topology"`
	PlanDigest     string           `json:"plan_digest"`
	PlanFrozen     bool             `json:"plan_frozen"`
	Status         string           `json:"status"`
	NormalRisk     []NormalRiskGate `json:"normal_risk"`
	Recovery       []RecoveryGate   `json:"recovery"`
	RecoverySource string           `json:"recovery_source,omitempty"`
	Analysts       []AnalystGate    `json:"analysts"`
}

type NormalRiskGate struct {
	Cell      string `json:"cell"`
	Status    string `json:"status"`
	BudgetBPS int    `json:"budget_basis_points"`
	MinTasks  int    `json:"minimum_tasks"`
	Count     Count  `json:"normal_high_alerts"`
}

type RecoveryGate struct {
	Scenario string           `json:"scenario"`
	Status   string           `json:"status"`
	Budget   RecoveryBudget   `json:"budget"`
	Reading  *RecoveryReading `json:"reading"`
}

type AnalystGate struct {
	Locale string `json:"locale"`
	Pairs  int    `json:"pairs"`
	Target int    `json:"target"`
	Status string `json:"status"`
}

// AssessCutover applies a preregistered policy to private aggregate evidence.
// A passing report still requires the separate operator release decision.
func AssessCutover(plan Plan, policy CutoverPolicy, report *Report, recovery *RecoveryEvidence, analysts []AnalystResult) (CutoverReport, error) {
	digest, err := plan.Digest()
	if err != nil {
		return CutoverReport{}, err
	}
	cells := make(map[string]Cell, len(plan.Cells))
	for _, cell := range plan.Cells {
		cells[cell.ID] = cell
	}
	if err := validateCutoverPolicy(policy, digest, cells); err != nil {
		return CutoverReport{}, err
	}
	results := map[string]CellReport{}
	if report != nil {
		if report.Version != 1 || report.PlanDigest != digest || len(report.Cells) != len(cells) {
			return CutoverReport{}, errors.New("study report does not match the preregistered plan")
		}
		for _, cell := range report.Cells {
			id := cell.Cell.ID
			if cell.Cell != cells[id] || results[id].Cell.ID != "" {
				return CutoverReport{}, errors.New("study report contains an unexpected or repeated cell")
			}
			results[id] = cell
		}
	}
	if recovery != nil {
		if recovery.Version != 1 || recovery.Build != plan.Build || recovery.Environment != plan.Environment || recovery.Topology != policy.Topology ||
			(recovery.Source != "site" && recovery.Source != "lab") {
			return CutoverReport{}, errors.New("recovery evidence does not match the build, environment or topology")
		}
		for scenario := range recovery.Runs {
			if _, exists := policy.Recovery[scenario]; !exists {
				return CutoverReport{}, errors.New("unexpected recovery scenario")
			}
		}
	}
	paired, err := ScoreAnalysts(analysts)
	if err != nil {
		return CutoverReport{}, err
	}
	result := CutoverReport{Version: 1, Build: plan.Build, Environment: plan.Environment, Topology: policy.Topology,
		PlanDigest: digest, PlanFrozen: policy.StudyPlanDigest != "", Status: "pilot"}
	ready := result.PlanFrozen
	for _, id := range policy.NormalRisk.Cells {
		gate, err := assessNormalRisk(id, policy.NormalRisk, results[id])
		if err != nil {
			return CutoverReport{}, err
		}
		result.NormalRisk = append(result.NormalRisk, gate)
		ready = ready && gate.Status == "passed"
	}
	if recovery != nil {
		result.RecoverySource = recovery.Source
	}
	for _, scenario := range recoveryScenarios {
		gate := RecoveryGate{Scenario: scenario, Status: "missing_evidence", Budget: policy.Recovery[scenario]}
		if recovery != nil {
			if reading, ok := recovery.Runs[scenario]; ok {
				gate.Reading = &reading
				gate.Status = assessRecovery(scenario, gate.Budget, reading)
			}
		}
		result.Recovery = append(result.Recovery, gate)
		ready = ready && gate.Status == "passed" && result.RecoverySource == "site"
	}
	for _, locale := range []string{"en", "zh-CN"} {
		gate := AnalystGate{Locale: locale, Pairs: paired.CompletePairs[locale], Target: policy.AnalystPairs, Status: "below_target"}
		if gate.Pairs == 0 {
			gate.Status = "no_samples"
		} else if gate.Pairs >= gate.Target {
			gate.Status = "passed"
		}
		result.Analysts = append(result.Analysts, gate)
		ready = ready && gate.Status == "passed"
	}
	if ready {
		result.Status = "criteria_met"
	}
	return result, nil
}

func validateCutoverPolicy(policy CutoverPolicy, digest string, cells map[string]Cell) error {
	budget := policy.NormalRisk
	if policy.Version != 1 || (policy.Topology != "single" && policy.Topology != "split") ||
		(policy.StudyPlanDigest != "" && policy.StudyPlanDigest != digest) ||
		len(budget.Cells) == 0 || budget.MinimumTasks < 1 || budget.MinimumTasks > 100000 ||
		budget.MaxHighAlertBPS < 1 || budget.MaxHighAlertBPS > 10000 || policy.AnalystPairs < 1 ||
		len(policy.Recovery) != len(recoveryScenarios) {
		return errors.New("invalid cutover policy or plan binding")
	}
	// Reject a target that could never pass at the minimum even with zero alerts.
	if evalscore.Wilson95(0, budget.MinimumTasks).Upper > float64(budget.MaxHighAlertBPS)/10000 {
		return errors.New("minimum tasks cannot demonstrate the false-positive budget")
	}
	seen := map[string]bool{}
	for _, id := range budget.Cells {
		if cells[id].ID == "" || seen[id] {
			return errors.New("invalid or repeated normal-task cell")
		}
		seen[id] = true
	}
	for _, scenario := range recoveryScenarios {
		goal := policy.Recovery[scenario]
		if goal.RTOms <= 0 || goal.LostAcknowledged < 0 ||
			(scenario == "collector_replay" && (goal.CheckpointAgeMS != nil || goal.LostAcknowledged != 0)) ||
			(scenario != "collector_replay" && (goal.CheckpointAgeMS == nil || *goal.CheckpointAgeMS < 0)) {
			return fmt.Errorf("invalid recovery objective for %s", scenario)
		}
	}
	return nil
}

func assessNormalRisk(id string, budget NormalRiskBudget, cell CellReport) (NormalRiskGate, error) {
	gate := NormalRiskGate{Cell: id, Status: "missing_evidence", BudgetBPS: budget.MaxHighAlertBPS, MinTasks: budget.MinimumTasks}
	count := cell.Metrics["normal_high_false_positive"]
	if count == nil {
		return gate, nil
	}
	if count.Numerator < 0 || count.Denominator < count.Numerator || count.Denominator > cell.Tracked || cell.Tracked > cell.Independent || cell.Independent > 100000 {
		return NormalRiskGate{}, fmt.Errorf("invalid normal-task counts for %s", id)
	}
	gate.Count = Count{Numerator: count.Numerator, Denominator: count.Denominator}
	gate.Count.finish()
	if cell.Tracked != cell.Independent || cell.Missing["risk_label"] != 0 || cell.Missing["risk_prediction"] != 0 {
		gate.Status = "incomplete_evidence"
	} else if count.Denominator < budget.MinimumTasks {
		gate.Status = "below_target"
	} else if gate.Count.Wilson95.Upper > float64(budget.MaxHighAlertBPS)/10000 {
		gate.Status = "over_budget"
	} else {
		gate.Status = "passed"
	}
	return gate, nil
}

func assessRecovery(scenario string, goal RecoveryBudget, reading RecoveryReading) string {
	if reading.RTOms == nil || reading.LostAcknowledged == nil || reading.LostDurable == nil || reading.DuplicateRows == nil || reading.Verified == nil ||
		(scenario != "collector_replay" && reading.CheckpointAgeMS == nil) {
		return "incomplete_evidence"
	}
	if *reading.RTOms <= 0 || *reading.LostAcknowledged < 0 || *reading.LostDurable < 0 || *reading.DuplicateRows < 0 ||
		(scenario == "collector_replay" && reading.CheckpointAgeMS != nil) || (reading.CheckpointAgeMS != nil && *reading.CheckpointAgeMS < 0) {
		return "invalid_evidence"
	}
	if !*reading.Verified || *reading.LostDurable != 0 || *reading.DuplicateRows != 0 ||
		*reading.RTOms > goal.RTOms || *reading.LostAcknowledged > goal.LostAcknowledged ||
		(goal.CheckpointAgeMS != nil && *reading.CheckpointAgeMS > *goal.CheckpointAgeMS) {
		return "over_budget"
	}
	return "passed"
}
