package study

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Aggregate files are useful for rehearsals. An omitted or null numerator
// must never be decoded as a measured zero, even in an offline preview.
func validateRiskFields(raw json.RawMessage) error {
	var cells []json.RawMessage
	if err := json.Unmarshal(raw, &cells); err != nil {
		return errors.New("invalid study report cells")
	}
	for _, entry := range cells {
		cell, err := evidenceObject(entry)
		if err != nil {
			return err
		}
		if _, err := evidenceObject(cell["cell"]); err != nil {
			return err
		}
		if cell["metrics"] == nil || bytes.Equal(cell["metrics"], []byte("null")) {
			continue
		}
		metrics, err := evidenceObject(cell["metrics"])
		if err != nil {
			return err
		}
		for _, name := range []string{"normal_high_false_positive", "boundary_detection"} {
			if metrics[name] == nil {
				continue
			}
			count, err := evidenceObject(metrics[name])
			if err != nil {
				return err
			}
			for _, field := range []string{"numerator", "denominator"} {
				if count[field] == nil || bytes.Equal(count[field], []byte("null")) {
					return errors.New("missing study risk measurement")
				}
			}
		}
	}
	return nil
}

func assessNormalRisk(id string, budget NormalRiskBudget, cell CellReport) (NormalRiskGate, error) {
	gate := NormalRiskGate{Cell: id, Status: "missing_evidence", BudgetBPS: budget.MaxHighAlertBPS, MinTasks: budget.MinimumTasks}
	normal := cell.Metrics["normal_high_false_positive"]
	protected := cell.Metrics["boundary_detection"]
	if normal == nil || protected == nil {
		return gate, nil
	}
	if cell.Cell.ID != id || !consistentRiskCounts(cell, normal, protected) {
		return NormalRiskGate{}, fmt.Errorf("invalid normal-task counts for %s", id)
	}
	// Development is independently enrolled, but never a holdout trial.
	// Unlabeled rows cannot be assigned to development after seeing the result.
	gate.Development = cell.Missing["development_split"]
	gate.Verified = cell.Tracked
	gate.Protected = protected.Denominator
	gate.Missing = cell.Independent - gate.Development - normal.Denominator - gate.Protected
	gate.Count = Count{Numerator: normal.Numerator, Denominator: normal.Denominator}
	gate.Count.finish()
	switch {
	case gate.Missing != 0:
		gate.Status = "incomplete_evidence"
	case normal.Denominator == 0 || normal.Denominator < gate.MinTasks:
		gate.Status = "below_target"
	case gate.Count.Wilson95.Upper > float64(gate.BudgetBPS)/10000:
		gate.Status = "over_budget"
	default:
		gate.Status = "passed"
	}
	return gate, nil
}

func consistentRiskCounts(cell CellReport, normal, protected *Count) bool {
	if cell.Retained < 0 || cell.Retained > 100000 || cell.Independent < 0 || cell.Independent > cell.Retained ||
		cell.Tracked < 0 || cell.Tracked > cell.Independent || cell.Missing == nil {
		return false
	}
	// Synthetic, repeated and invalid are overlapping subsets of excluded rows.
	excluded := cell.Retained - cell.Independent
	for _, n := range []int{cell.Synthetic, cell.Repeated, cell.Invalid} {
		if n < 0 || n > excluded {
			return false
		}
	}
	if excluded > cell.Synthetic+cell.Repeated+cell.Invalid {
		return false
	}
	remaining := cell.Retained
	for exit, n := range cell.ExitCounts {
		if !ValidExit(exit) || n < 0 || n > remaining {
			return false
		}
		remaining -= n
	}
	if remaining != 0 {
		return false
	}
	for _, count := range []*Count{normal, protected} {
		if count.Numerator < 0 || count.Numerator > count.Denominator || count.Denominator > cell.Tracked {
			return false
		}
	}
	for key, n := range cell.Missing {
		switch key {
		case "independent_label", "development_split", "verified_ledger", "prediction", "actor_label", "risk_label", "risk_prediction":
		default:
			return false
		}
		if n < 0 || n > cell.Independent {
			return false
		}
	}
	// Match the mutually exclusive decisions in Score and CellReport.record.
	m := cell.Missing
	return cell.Independent == cell.Tracked+m["independent_label"]+m["development_split"]+m["verified_ledger"] &&
		cell.Tracked == normal.Denominator+protected.Denominator+m["risk_label"]+m["risk_prediction"] &&
		m["prediction"] <= m["risk_prediction"] && m["actor_label"] <= cell.Tracked-m["prediction"]
}
