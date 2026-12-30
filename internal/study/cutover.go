package study

import (
	"errors"
	"fmt"

	"github.com/Coff0xc/sahara/internal/evalscore"
)

var recoveryScenarios = []string{"collector_replay", "hub_restore", "version_rollback"}

type CutoverPolicy struct {
	BinarySHA256     string                    `json:"binary_sha256,omitempty"`
	AllocationSHA256 string                    `json:"analyst_allocation_sha256,omitempty"`
	Version          int                       `json:"version"`
	Topology         string                    `json:"topology"`
	StudyPlanDigest  string                    `json:"study_plan_digest,omitempty"`
	NormalRisk       NormalRiskBudget          `json:"normal_risk"`
	AnalystPairs     int                       `json:"analyst_pairs_per_locale"`
	Recovery         map[string]RecoveryBudget `json:"recovery"`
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
	Field            *SiteEvidence      `json:"field_evidence"`
	FieldStatus      string             `json:"field_status"`
	RiskRecomputed   bool               `json:"normal_risk_recomputed"`
	Enrollment       *AnalystEnrollment `json:"analyst_enrollment,omitempty"`
	AllocationFrozen bool               `json:"analyst_allocation_frozen"`
	Version          int                `json:"version"`
	Build            string             `json:"build"`
	Environment      string             `json:"environment"`
	Topology         string             `json:"topology"`
	PlanDigest       string             `json:"plan_digest"`
	PlanFrozen       bool               `json:"plan_frozen"`
	Status           string             `json:"status"`
	NormalRisk       []NormalRiskGate   `json:"normal_risk"`
	Recovery         []RecoveryGate     `json:"recovery"`
	RecoverySource   string             `json:"recovery_source,omitempty"`
	Analysts         []AnalystGate      `json:"analysts"`
}

type NormalRiskGate struct {
	Cell        string `json:"cell"`
	Status      string `json:"status"`
	BudgetBPS   int    `json:"budget_basis_points"`
	MinTasks    int    `json:"minimum_tasks"`
	Count       Count  `json:"normal_high_alerts"`
	Development int    `json:"excluded_development"`
	Verified    int    `json:"verified_holdout"`
	CellBound   int    `json:"signed_cell_holdout"`
	CellUnbound int    `json:"unbound_cell_holdout"`
	Protected   int    `json:"measured_protected"`
	Missing     int    `json:"incomplete_independent"`
}

type RecoveryGate struct {
	Scenario string           `json:"scenario"`
	Status   string           `json:"status"`
	Budget   RecoveryBudget   `json:"budget"`
	Reading  *RecoveryReading `json:"reading"`
}

type AnalystGate struct {
	Locale  string              `json:"locale"`
	Pairs   int                 `json:"pairs"`
	Target  int                 `json:"target"`
	Status  string              `json:"status"`
	Balance *AnalystPairBalance `json:"complete_pair_balance,omitempty"`
}

type CutoverInputs struct {
	Report   *Report
	Recovery *RecoveryEvidence
	Analysts []AnalystResult
	Register *AnalystRegister
	Field    *SiteEvidence
}

// AssessCutover applies a preregistered policy to independently reviewed inputs.
// A passing report still requires the separate operator release decision.
func AssessCutover(plan Plan, policy CutoverPolicy, in CutoverInputs) (CutoverReport, error) {
	report, recovery := in.Report, in.Recovery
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
	var paired AnalystReport
	if in.Register != nil {
		if policy.AllocationSHA256 != "" && in.Register.AllocationSHA256() != policy.AllocationSHA256 {
			return CutoverReport{}, errors.New("analyst allocation does not match the approved register")
		}
		paired, err = ScoreRegisteredAnalysts(in.Analysts, in.Register, plan.Build)
	} else {
		paired, err = ScoreAnalysts(in.Analysts)
	}
	if err != nil {
		return CutoverReport{}, err
	}
	result := CutoverReport{Version: 1, Build: plan.Build, Environment: plan.Environment, Topology: policy.Topology,
		PlanDigest: digest, PlanFrozen: policy.StudyPlanDigest != "", Status: "pilot"}
	result.FieldStatus = "missing_evidence"
	if in.Field != nil {
		if err := in.Field.validate(plan, policy); err != nil {
			return CutoverReport{}, err
		}
		result.Field, result.FieldStatus = in.Field, in.Field.Status
	}
	result.Enrollment = paired.Enrollment
	result.AllocationFrozen = in.Register != nil && policy.AllocationSHA256 != ""
	result.RiskRecomputed = report != nil && report.recomputed
	ready := result.PlanFrozen && result.FieldStatus == "verified" && result.AllocationFrozen && result.RiskRecomputed
	for _, id := range policy.NormalRisk.Cells {
		gate, err := assessNormalRisk(id, policy.NormalRisk, results[id])
		if err != nil {
			return CutoverReport{}, err
		}
		if gate.Status == "passed" && !result.RiskRecomputed {
			gate.Status = "aggregate_only"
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
		if in.Register != nil {
			gate.Balance = paired.Balance[locale]
		}
		if in.Register == nil && gate.Pairs > 0 {
			gate.Status = "unverified_participants"
			gate.Pairs = 0
		} else if gate.Pairs == 0 {
			gate.Status = "no_samples"
		} else if !result.AllocationFrozen {
			gate.Status = "unfrozen_allocation"
		} else if gate.Pairs >= gate.Target {
			gate.Status = "unbalanced_pairs"
			if gate.Balance.Balanced {
				gate.Status = "passed"
			}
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
	if (policy.BinarySHA256 != "" && !sha256Pattern.MatchString(policy.BinarySHA256)) ||
		(policy.AllocationSHA256 != "" && !sha256Pattern.MatchString(policy.AllocationSHA256)) ||
		policy.Version != 1 || (policy.Topology != "single" && policy.Topology != "split") ||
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
