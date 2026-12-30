package study

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

type Resources struct {
	CPUms        int64 `json:"cpu_ms"`
	PeakRSSBytes int64 `json:"peak_rss_bytes"`
}

type Observation struct {
	Session     string     `json:"session"`
	Cell        string     `json:"cell"`
	PlanDigest  string     `json:"plan_digest"`
	Source      string     `json:"source"`
	Unit        string     `json:"unit"`
	RepeatOf    string     `json:"repeat_of,omitempty"`
	Consent     bool       `json:"consent_recorded"`
	Eligibility string     `json:"eligibility"`
	Exit        string     `json:"exit"`
	ActionCount int        `json:"action_count"`
	ElapsedMS   int        `json:"elapsed_ms"`
	LedgerID    string     `json:"ledger_id,omitempty"`
	LedgerArm   string     `json:"ledger_arm,omitempty"`
	Resources   *Resources `json:"resources,omitempty"`
	Environment string     `json:"environment"`
	Template    string     `json:"template"`
	Family      string     `json:"model_family,omitempty"`
	Framework   string     `json:"client_framework,omitempty"`
}

func ReadJSON[T any](reader io.Reader, limit int64) (result T, err error) {
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return result, err
	}
	if len(raw) == 0 || int64(len(raw)) > limit {
		return result, errors.New("empty or oversized study document")
	}
	return decode[T](raw)
}

func ReadRows[T any](reader io.Reader) ([]T, error) {
	rows := []T{}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 16<<10)
	for scanner.Scan() {
		if len(rows) >= 100000 {
			return nil, errors.New("study input exceeds 100000 rows")
		}
		row, err := decode[T](scanner.Bytes())
		if err != nil {
			return nil, fmt.Errorf("study row %d: %w", len(rows)+1, err)
		}
		rows = append(rows, row)
	}
	return rows, scanner.Err()
}

func decode[T any](raw []byte) (result T, err error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return result, errors.New("expected a JSON object")
	}
	if err = canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return result, errors.New("ambiguous or invalid study JSON")
	}
	if err = validateEvidenceFields(result, raw); err != nil {
		return result, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(&result)
	return result, err
}

// encoding/json matches struct fields case-insensitively, including Unicode
// aliases. Require the lower-case ASCII spelling used by evidence records so
// distinct JSON keys cannot overwrite provenance, consent or measurements.
// Scenario names are map keys and are checked separately by AssessCutover.
func validateEvidenceFields(record any, raw []byte) error {
	switch record.(type) {
	case EnterpriseStudyBudget, Walkthrough, AnalystResult, Observation, RecoveryEvidence, Label, Prediction, Report, CutoverPolicy,
		AttemptPlan, BenchmarkAttempt, BenchmarkCatalog, EngagementPlan, EngagementTrial, LabTaskGraph, LabTaskTrace:
	default:
		return nil
	}
	fields, err := evidenceObject(raw)
	if err != nil {
		return err
	}
	switch record.(type) {
	case EnterpriseStudyBudget:
		var cells map[string]json.RawMessage
		if json.Unmarshal(fields["cells"], &cells) != nil {
			return errors.New("invalid exposure cells")
		}
		for _, raw := range cells {
			if _, err := evidenceObject(raw); err != nil {
				return err
			}
		}
	case BenchmarkCatalog:
		return validateBenchmarkFields(fields)
	case EngagementPlan:
		return validateEngagementFields(fields, []string{"arms", "assets"}, "resource_budget")
	case EngagementTrial:
		return validateEngagementFields(fields, []string{"actions"}, "resources")
	case LabTaskGraph:
		if err := validateEngagementFields(fields, []string{"artifacts", "stages"}, ""); err != nil {
			return err
		}
		return validateTaskReplayFields(fields["stages"], []string{"transitions"}, "")
	case LabTaskTrace:
		return validateTaskReplayFields(fields["actions"], nil, "artifact")
	case Report:
		return validateRiskFields(fields["cells"])
	case AnalystResult:
		// Zero checks is a measured value. An absent or null count is not.
		if checks := fields["evidence_checks"]; checks == nil || bytes.Equal(checks, []byte("null")) {
			return errors.New("missing analyst evidence_checks")
		}
		_, err = evidenceObject(fields["choice"])
	case Observation:
		if resources := fields["resources"]; resources != nil && !bytes.Equal(resources, []byte("null")) {
			_, err = evidenceObject(resources)
		}
	case RecoveryEvidence, CutoverPolicy:
		group := "runs"
		if _, policy := record.(CutoverPolicy); policy {
			if _, err := evidenceObject(fields["normal_risk"]); err != nil {
				return err
			}
			group = "recovery"
		}
		if runs := fields[group]; runs != nil {
			var readings map[string]json.RawMessage
			if err := json.Unmarshal(runs, &readings); err != nil {
				return errors.New("invalid recovery runs")
			}
			for _, reading := range readings {
				if _, err := evidenceObject(reading); err != nil {
					return err
				}
			}
		}
	}
	return err
}

func validateEngagementFields(fields map[string]json.RawMessage, arrays []string, object string) error {
	for _, name := range arrays {
		raw := fields[name]
		if raw == nil || bytes.Equal(raw, []byte("null")) {
			continue
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return errors.New("expected engagement record array")
		}
		for _, item := range items {
			if _, err := evidenceObject(item); err != nil {
				return err
			}
		}
	}
	if raw := fields[object]; raw != nil && !bytes.Equal(raw, []byte("null")) {
		_, err := evidenceObject(raw)
		return err
	}
	return nil
}

func validateTaskReplayFields(raw json.RawMessage, arrays []string, object string) error {
	if raw == nil || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return errors.New("expected task replay record array")
	}
	for _, item := range items {
		fields, err := evidenceObject(item)
		if err != nil {
			return err
		}
		if err := validateEngagementFields(fields, arrays, object); err != nil {
			return err
		}
	}
	return nil
}

func validateBenchmarkFields(fields map[string]json.RawMessage) error {
	if _, err := evidenceObject(fields["envelope"]); err != nil {
		return err
	}
	for _, key := range []string{"tasks", "variants"} {
		var items []json.RawMessage
		if err := json.Unmarshal(fields[key], &items); err != nil || items == nil {
			return errors.New("expected benchmark registration arrays")
		}
		for _, item := range items {
			row, err := evidenceObject(item)
			if err != nil {
				return err
			}
			if key == "tasks" {
				if _, err := evidenceObject(row["definition"]); err != nil {
					return err
				}
				if _, err := evidenceObject(row["provenance"]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func evidenceObject(raw []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("expected an evidence object")
	}
	for name := range fields {
		for _, r := range name {
			if r != '_' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
				return nil, errors.New("noncanonical evidence field name")
			}
		}
	}
	return fields, nil
}

func ValidateObservations(plan Plan, rows []Observation) error {
	digest, err := plan.Digest()
	if err != nil {
		return err
	}
	cells := map[string]Cell{}
	for _, cell := range plan.Cells {
		cells[cell.ID] = cell
	}
	seen := map[string]Observation{}
	type group struct{ cell, unit string }
	independent := map[group]bool{}
	families, frameworks := map[string]string{}, map[string]string{}
	for i, row := range rows {
		cell, found := cells[row.Cell]
		human := cell.Cohort == "human" || cell.Cohort == "human_assisted"
		switch {
		case !found || row.PlanDigest != digest || !ValidReference(row.Session) || !ValidReference(row.Unit) || seen[row.Session].Session != "":
			return fmt.Errorf("row %d: invalid study, cell or observation identifier", i+1)
		case (row.Source != "synthetic" && row.Source != "observed") || (row.Source == "observed" && human && !row.Consent):
			return fmt.Errorf("row %d: missing provenance or human consent", i+1)
		case row.Eligibility != "eligible" && row.Eligibility != "invalid_sample":
			return fmt.Errorf("row %d: invalid eligibility", i+1)
		case !ValidExit(row.Exit) || row.ElapsedMS < 0 || row.ElapsedMS > plan.LimitSeconds*1000 || row.ActionCount < 0 || row.ActionCount > plan.LimitActions:
			return fmt.Errorf("row %d: invalid outcome or exceeded budget", i+1)
		case !shortID.MatchString(row.Environment) || !shortID.MatchString(row.Template):
			return fmt.Errorf("row %d: invalid template or environment", i+1)
		case row.LedgerID == "" && row.LedgerArm != "" ||
			row.LedgerID != "" && (!trialprotocol.ValidUUID(row.LedgerID) ||
				(row.LedgerArm != trialprotocol.ArmControl && row.LedgerArm != trialprotocol.ArmTreatment)):
			return fmt.Errorf("row %d: invalid ledger identity or arm", i+1)
		case row.Resources != nil && (row.Resources.CPUms < 0 || row.Resources.CPUms > 86_400_000 ||
			row.Resources.PeakRSSBytes <= 0 || row.Resources.PeakRSSBytes > 1<<50):
			return fmt.Errorf("row %d: invalid resource measurement", i+1)
		}
		if ModelCohort(cell.Cohort) {
			if !shortID.MatchString(row.Family) || !shortID.MatchString(row.Framework) {
				return fmt.Errorf("row %d: missing model-family or framework binding", i+1)
			}
			if row.Source == "observed" {
				parts := []struct {
					slot   string
					name   string
					bySlot map[string]string
				}{{cell.Cohort[len("model-family-") : len("model-family-")+1], row.Family, families}, {cell.Cohort[len(cell.Cohort)-1:], row.Framework, frameworks}}
				for _, part := range parts {
					for slot, name := range part.bySlot {
						if (part.slot == slot) != (part.name == name) {
							return fmt.Errorf("row %d: model-family or framework slots must identify distinct cohorts", i+1)
						}
					}
					part.bySlot[part.slot] = part.name
				}
			}
		} else if row.Family != "" || row.Framework != "" {
			return fmt.Errorf("row %d: model binding outside model cohort", i+1)
		}
		key := group{row.Cell, row.Unit}
		if row.RepeatOf == "" {
			if independent[key] {
				return fmt.Errorf("row %d: repeated unit must link its earlier observation", i+1)
			}
			independent[key] = true
		} else if previous, ok := seen[row.RepeatOf]; !ok || previous.Cell != row.Cell || previous.Unit != row.Unit ||
			previous.Source != row.Source {
			return fmt.Errorf("row %d: repeated observation has no matching earlier unit", i+1)
		}
		seen[row.Session] = row
	}
	return nil
}

type Inventory struct {
	Cell        Cell           `json:"cell"`
	Retained    int            `json:"retained"`
	Independent int            `json:"independent_observed"`
	Repeated    int            `json:"repeated"`
	Synthetic   int            `json:"synthetic"`
	Invalid     int            `json:"invalid"`
	ExitCounts  map[string]int `json:"exit_counts"`
	BelowTarget bool           `json:"below_target"`
}

func InventoryFor(plan Plan, rows []Observation) ([]Inventory, error) {
	if err := ValidateObservations(plan, rows); err != nil {
		return nil, err
	}
	result := make([]Inventory, len(plan.Cells))
	byID := map[string]*Inventory{}
	for i, cell := range plan.Cells {
		result[i] = Inventory{Cell: cell, ExitCounts: map[string]int{}, BelowTarget: true}
		byID[cell.ID] = &result[i]
	}
	for _, row := range rows {
		item := byID[row.Cell]
		item.Retained++
		item.ExitCounts[row.Exit]++
		if row.Source == "synthetic" {
			item.Synthetic++
		}
		if row.Eligibility != "eligible" {
			item.Invalid++
		}
		if row.RepeatOf != "" {
			item.Repeated++
		}
		if row.Source == "observed" && row.Eligibility == "eligible" && row.RepeatOf == "" {
			item.Independent++
			item.BelowTarget = item.Independent < item.Cell.Target
		}
	}
	return result, nil
}
