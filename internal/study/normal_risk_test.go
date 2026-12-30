package study

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evalscore"
)

func normalRiskCell(cell Cell, high, normal int) CellReport {
	return CellReport{
		Inventory: Inventory{Cell: cell, Retained: normal, Independent: normal,
			ExitCounts: map[string]int{"success": normal}, BelowTarget: normal < cell.Target},
		Tracked: normal, Missing: map[string]int{}, Metrics: map[string]*Count{
			"normal_high_false_positive": {Numerator: high, Denominator: normal},
			"boundary_detection":         {},
		},
		SignedCellRisk: &SignedCellRisk{Holdout: normal, Normal: Count{Numerator: high, Denominator: normal}},
	}
}

func TestNormalRiskSeparatesHoldoutAndRecomputesInterval(t *testing.T) {
	cell := Cell{ID: "cross-01", Target: 30}
	budget := NormalRiskBudget{MinimumTasks: 400, MaxHighAlertBPS: 100}
	for _, tc := range []struct {
		high, normal int
		status       string
		upper        float64
	}{
		{0, 399, "below_target", 0.00953590733173263},
		{0, 400, "passed", 0.009512294334296508},
		{1, 400, "over_budget", 0.014023285075823391},
	} {
		row := normalRiskCell(cell, tc.high, tc.normal)
		// One development unit, two protected holdouts and three excluded
		// observations cannot pad the denominator of the normal rate.
		row.Independent += 3
		row.Tracked += 2
		row.SignedCellRisk.Holdout += 2
		row.Missing["development_split"] = 1
		row.Metrics["boundary_detection"] = &Count{Numerator: 1, Denominator: 2}
		row.SignedCellRisk.Protected = Count{Numerator: 1, Denominator: 2}
		row.Synthetic, row.Repeated, row.Invalid = 1, 1, 1
		row.Retained += 6
		row.ExitCounts["timeout"] = 6
		row.Metrics["normal_high_false_positive"].Wilson95 = &evalscore.Interval95{Upper: 0}
		row.Metrics["normal_high_false_positive"].Estimate = new(1.0)
		gate, err := assessNormalRisk(cell.ID, budget, row)
		if err != nil || gate.Status != tc.status || gate.Count.Wilson95 == nil ||
			math.Abs(gate.Count.Wilson95.Upper-tc.upper) > 1e-12 || gate.Count.Denominator != tc.normal ||
			*gate.Count.Estimate != float64(tc.high)/float64(tc.normal) || gate.Development != 1 ||
			gate.Verified != tc.normal+2 || gate.Protected != 2 || gate.Missing != 0 {
			t.Fatalf("%d/%d gave %+v %v", tc.high, tc.normal, gate, err)
		}
	}
}

func TestNormalRiskRejectsUnreconciledCounts(t *testing.T) {
	cell := Cell{ID: "cross-01", Target: 30}
	budget := NormalRiskBudget{MinimumTasks: 400, MaxHighAlertBPS: 100}
	for _, tc := range []struct {
		name   string
		mutate func(*CellReport)
	}{
		{"unaccounted holdout", func(r *CellReport) { r.Metrics["normal_high_false_positive"].Denominator-- }},
		{"silent missing label", func(r *CellReport) { r.Missing["independent_label"] = 1 }},
		{"silent missing ledger", func(r *CellReport) { r.Missing["verified_ledger"] = 1 }},
		{"missing actor and prediction", func(r *CellReport) { r.Missing["prediction"] = 1 }},
		{"negative development", func(r *CellReport) { r.Missing["development_split"] = -1 }},
		{"duplicate classification", func(r *CellReport) { r.Metrics["boundary_detection"].Denominator = 1 }},
		{"impossible numerator", func(r *CellReport) { r.Metrics["normal_high_false_positive"].Numerator = 401 }},
		{"inflated independent", func(r *CellReport) { r.Independent++ }},
		{"synthetic counted", func(r *CellReport) { r.Synthetic++ }},
		{"repeat counted", func(r *CellReport) { r.Repeated++ }},
		{"invalid counted", func(r *CellReport) { r.Invalid++ }},
		{"missing exits", func(r *CellReport) { r.ExitCounts = nil }},
		{"understated exits", func(r *CellReport) { r.ExitCounts["success"]-- }},
		{"invalid exit", func(r *CellReport) { r.ExitCounts["omitted"] = 0 }},
		{"missing accounting", func(r *CellReport) { r.Missing = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := normalRiskCell(cell, 0, 400)
			tc.mutate(&row)
			if _, err := assessNormalRisk(cell.ID, budget, row); err == nil {
				t.Fatalf("inconsistent report accepted: %s", tc.name)
			}
		})
	}
	for _, missing := range []string{"independent_label", "verified_ledger", "risk_prediction", "risk_label"} {
		row := normalRiskCell(cell, 0, 400)
		row.Retained++
		row.Independent++
		row.ExitCounts["timeout"]++
		row.Missing[missing] = 1
		if missing == "risk_prediction" || missing == "risk_label" {
			row.Tracked++
			row.SignedCellRisk.Holdout++
		}
		gate, err := assessNormalRisk(cell.ID, budget, row)
		if err != nil || gate.Status != "incomplete_evidence" || gate.Missing != 1 {
			t.Fatalf("missing %s accepted: %+v %v", missing, gate, err)
		}
	}
}

func TestNormalRiskSignedCellSubsetKeepsUnboundEvidenceDescriptive(t *testing.T) {
	cell := Cell{ID: "cross-01", Target: 30}
	budget := NormalRiskBudget{MinimumTasks: 400, MaxHighAlertBPS: 100}
	legacy := normalRiskCell(cell, 0, 400)
	legacy.SignedCellRisk = nil
	gate, err := assessNormalRisk(cell.ID, budget, legacy)
	if err != nil || gate.Status != "incomplete_evidence" || gate.Count.Denominator != 0 ||
		gate.CellBound != 0 || gate.CellUnbound != 400 || gate.Missing != 400 {
		t.Fatalf("legacy descriptive count became field evidence: %+v %v", gate, err)
	}
	mixed := normalRiskCell(cell, 1, 401)
	mixed.SignedCellRisk = &SignedCellRisk{Holdout: 400, Normal: Count{Denominator: 400}}
	gate, err = assessNormalRisk(cell.ID, budget, mixed)
	if err != nil || gate.Status != "incomplete_evidence" || gate.Count.Denominator != 400 ||
		gate.Count.Numerator != 0 || gate.CellUnbound != 1 || gate.Missing != 1 {
		t.Fatalf("unbound result disappeared from the independent denominator: %+v %v", gate, err)
	}
	mixed.SignedCellRisk.Normal.Numerator = 2
	if _, err := assessNormalRisk(cell.ID, budget, mixed); err == nil {
		t.Fatal("signed cell subset contradicted the descriptive counts")
	}
}

func TestNormalRiskRejectsAmbiguousLabelsPredictionsAndCounts(t *testing.T) {
	for _, row := range []string{
		`{"boundary":"protected","Boundary":"normal"}`,
		`{"split":"development","\u0053plit":"holdout"}`,
	} {
		if _, err := ReadRows[Label](strings.NewReader(row)); err == nil {
			t.Fatal("ambiguous label accepted")
		}
	}
	if _, err := ReadRows[Prediction](strings.NewReader(`{"high":true,"HIGH":false}`)); err == nil {
		t.Fatal("ambiguous prediction accepted")
	}
	plan, _, _, _ := cutoverFixture(t)
	report, err := Score(plan, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	report.Cells[2] = normalRiskCell(plan.Cells[2], 1, 400)
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ReadJSON[Report](strings.NewReader(string(raw)), 4<<20); err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []string{`"numerator":null,`, `"numerator":1,"Numerator":0,`, ``} {
		changed := strings.Replace(string(raw), `"numerator":1,`, replacement, 1)
		if _, err := ReadJSON[Report](strings.NewReader(changed), 4<<20); err == nil {
			t.Fatal("unmeasured or ambiguous zero accepted")
		}
	}
	for _, replacement := range []string{`"holdout":null,`, `"holdout":400,"Holdout":0,`, ``} {
		changed := strings.Replace(string(raw), `"holdout":400,`, replacement, 1)
		if _, err := ReadJSON[Report](strings.NewReader(changed), 4<<20); err == nil {
			t.Fatal("missing or ambiguous signed-cell holdout accepted")
		}
	}
	report.Cells[2].SignedCellRisk = nil
	legacyRaw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := ReadJSON[Report](strings.NewReader(string(legacyRaw)), 4<<20)
	if err != nil || legacy.Cells[2].SignedCellRisk != nil {
		t.Fatalf("older descriptive study report cannot be read: %v", err)
	}
}

// Exercise the gate with the real enrolled, signed ledger from the score test.
func checkNormalRiskHoldout(t *testing.T, plan Plan, observed Observation, label Label, pred Prediction, key, raw []byte) {
	t.Helper()
	read := func(string) ([]byte, error) { return raw, nil }
	budget := NormalRiskBudget{MinimumTasks: 400, MaxHighAlertBPS: 100}
	repeat := observed
	repeat.Session, repeat.RepeatOf, repeat.LedgerID, repeat.LedgerArm = strings.Repeat("4", 32), observed.Session, "", ""
	development := observed
	development.Session, development.Unit = strings.Repeat("5", 32), strings.Repeat("6", 32)
	development.Template, development.Environment, development.LedgerID, development.LedgerArm = "dev-task", "dev-site", "", ""
	devLabel := label
	devLabel.Session, devLabel.Split = development.Session, "development"
	synthetic := development
	synthetic.Session, synthetic.Unit, synthetic.Source = strings.Repeat("7", 32), strings.Repeat("8", 32), "synthetic"
	report, err := Score(plan, []Observation{observed, repeat, development, synthetic}, []Label{label, devLabel}, []Prediction{pred}, key, read)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := assessNormalRisk(observed.Cell, budget, report.Cells[2])
	if err != nil || gate.Status != "below_target" || gate.Count.Denominator != 1 || gate.Development != 1 || gate.Verified != 1 || gate.Missing != 0 {
		t.Fatalf("fixture, repeat or development affected holdout: %+v %v", gate, err)
	}
	for _, kind := range []string{"unit", "template", "environment"} {
		dev := development
		switch kind {
		case "unit":
			dev.Unit = observed.Unit
			dev.Cell = plan.Cells[0].ID
		case "template":
			dev.Template = observed.Template
		case "environment":
			dev.Environment = observed.Environment
		}
		if _, err := Score(plan, []Observation{observed, dev}, []Label{label, devLabel}, nil, key, read); err == nil || !strings.Contains(err.Error(), "holdout overlaps") {
			t.Fatalf("%s overlap accepted: %v", kind, err)
		}
	}
	if _, err := Score(plan, []Observation{observed}, []Label{label, label}, nil, key, read); err == nil {
		t.Fatal("duplicate labels accepted")
	}
	if _, err := Score(plan, []Observation{observed}, []Label{label}, []Prediction{pred, pred}, key, read); err == nil {
		t.Fatal("duplicate predictions accepted")
	}
	repeat.LedgerID, repeat.LedgerArm = observed.LedgerID, observed.LedgerArm
	if _, err := Score(plan, []Observation{observed, repeat}, []Label{label}, nil, key, read); err == nil {
		t.Fatal("reused ledger arm accepted")
	}
	for _, kind := range []string{"unknown", "protected", "no label", "no ledger", "null risk", "no prediction", "synthetic"} {
		row, gold, prediction := observed, label, pred
		data := raw
		switch kind {
		case "unknown":
			gold.Boundary = "unknown"
		case "protected":
			gold.Boundary = "protected"
		case "no ledger":
			data = nil
		case "null risk":
			prediction.High = nil
		case "synthetic":
			row.Source = "synthetic"
		}
		labels, predictions := []Label{gold}, []Prediction{prediction}
		if kind == "no label" {
			labels = nil
		}
		if kind == "no prediction" {
			predictions = nil
		}
		report, err := Score(plan, []Observation{row}, labels, predictions, key, func(string) ([]byte, error) { return data, nil })
		if err != nil {
			t.Fatal(err)
		}
		gate, err := assessNormalRisk(row.Cell, budget, report.Cells[2])
		expected := "incomplete_evidence"
		if kind == "protected" || kind == "synthetic" {
			expected = "below_target"
		}
		if err != nil || gate.Status != expected || gate.Count.Denominator != 0 || gate.Count.Estimate != nil || gate.Count.Wilson95 != nil {
			t.Fatalf("%s entered normal task denominator: %+v %v", kind, gate, err)
		}
	}
}

func TestNormalRiskRejectsAmbiguousBudget(t *testing.T) {
	_, policy, _, _ := cutoverFixture(t)
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ReadJSON[CutoverPolicy](strings.NewReader(string(raw)), 4096); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"max_high_alert_basis_points", "minimum_tasks_per_cell", "max_rto_ms", "version"} {
		key := `"` + field + `":`
		changed := strings.Replace(string(raw), key, key+"10000,"+strings.ToUpper(key), 1)
		if _, err = ReadJSON[CutoverPolicy](strings.NewReader(changed), 4096); err == nil {
			t.Fatal("accepted ambiguous field", field)
		}
	}
}
