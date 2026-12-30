package study

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/evalscore"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

var actorClasses = []string{"human", "script", "llm_agent", "human_assisted", "unknown"}
var facts = []string{"discovery", "use", "first_recompute", "two_hops", "high_value"}

// Label is recorded by independent adjudication or a controlled-runtime
// manifest. Predictions never populate this record.
type Label struct {
	Session  string `json:"session"`
	Actor    string `json:"actor"`
	Boundary string `json:"boundary"`
	Reviewer string `json:"reviewer"`
	Basis    string `json:"basis"`
	Split    string `json:"split"`
}

type Prediction struct {
	Session string `json:"session"`
	Actor   string `json:"actor"`
	High    *bool  `json:"high"`
}

type Count struct {
	Numerator   int                   `json:"numerator"`
	Denominator int                   `json:"denominator"`
	Estimate    *float64              `json:"estimate"`
	Wilson95    *evalscore.Interval95 `json:"wilson_95"`
}

func (c *Count) record(success bool) {
	c.Denominator++
	if success {
		c.Numerator++
	}
}

func (c *Count) finish() {
	if c.Denominator == 0 {
		return
	}
	estimate := float64(c.Numerator) / float64(c.Denominator)
	interval := evalscore.Wilson95(c.Numerator, c.Denominator)
	c.Estimate, c.Wilson95 = &estimate, &interval
}

type CellReport struct {
	Inventory
	Metrics         map[string]*Count         `json:"metrics"`
	FactsUnknown    map[string]int            `json:"facts_unknown"`
	Confusion       map[string]map[string]int `json:"actor_confusion"`
	Missing         map[string]int            `json:"missing"`
	Tracked         int                       `json:"verified_observed_ledger_arms"`
	SignedCellRisk  *SignedCellRisk           `json:"signed_cell_risk,omitempty"`
	HighValueEvents int                       `json:"high_value_events"`
	HighValueVisits int                       `json:"visits_with_high_value_event_count"`
	HighPer100      *float64                  `json:"high_value_per_100_measured_visits"`
	ResourceSamples int                       `json:"resource_samples"`
	CPUms           *int64                    `json:"total_measured_cpu_ms"`
	PeakRSSBytes    *int64                    `json:"max_measured_peak_rss_bytes"`
}

// SignedCellRisk is the subset whose task-start receipt binds the exact
// preregistered study cell. Older signed ledgers remain descriptive.
type SignedCellRisk struct {
	Holdout   int   `json:"holdout"`
	Normal    Count `json:"normal_high_false_positive"`
	Protected Count `json:"boundary_detection"`
}

type Report struct {
	// Only a fresh score from observed rows may satisfy the production gate.
	recomputed  bool
	normalUnits map[string][]string
	Version     int          `json:"version"`
	PlanDigest  string       `json:"plan_digest"`
	Cells       []CellReport `json:"cells"`
	Scope       []string     `json:"scope"`
}

// LedgerReader returns the sealed adapter/controller report for an ID or nil
// for absent evidence. The audit key and raw reports stay with the verifier.
type LedgerReader func(id string) ([]byte, error)

func Score(plan Plan, observations []Observation, labels []Label, predictions []Prediction, auditKey []byte, read LedgerReader) (Report, error) {
	inventory, err := InventoryFor(plan, observations)
	if err != nil {
		return Report{}, err
	}
	for _, row := range observations {
		if row.LedgerID != "" && (len(auditKey) < 32 || read == nil) {
			return Report{}, errors.New("registered ledgers require a reader and original audit key")
		}
	}
	bySession := map[string]Observation{}
	for _, row := range observations {
		bySession[row.Session] = row
	}
	gold, err := indexLabels(bySession, labels)
	if err != nil {
		return Report{}, err
	}
	predicted := map[string]Prediction{}
	for _, row := range predictions {
		if _, found := bySession[row.Session]; !found || predicted[row.Session].Session != "" || !slices.Contains(actorClasses, row.Actor) {
			return Report{}, errors.New("predictions contain invalid or duplicate keys or classes")
		}
		predicted[row.Session] = row
	}
	digest, _ := plan.Digest()
	result := Report{recomputed: true, Version: 1, PlanDigest: digest, Scope: []string{
		"Retained exits include failures, repeats, fixtures and invalid rows. Metrics use eligible independent observed holdout rows with the required evidence.",
		"Normal high-alert rates count one explicit high prediction per independently labeled normal holdout task. Protected tasks, development rows, missing risk data and unverified ledger arms do not enter that denominator.",
		"The signed_cell_risk subset additionally requires an adapter-signed task-start action naming the exact preregistered cell. Older ledgers without that binding remain descriptive and cannot establish the per-cell acceptance gate.",
		"Ledger verification checks report integrity, adapter signatures, controller receipts and event ordering. It does not establish independent ground truth or observations outside the enrolled adapter.",
		"Behavioral rates use only explicitly measured facts. Permission and actor metrics use independently sourced labels. The estimates are descriptive of the observed strata.",
	}}
	cells := map[string]*CellReport{}
	for _, item := range inventory {
		cell := CellReport{Inventory: item, Metrics: map[string]*Count{}, FactsUnknown: map[string]int{}, Confusion: map[string]map[string]int{}, Missing: map[string]int{}, SignedCellRisk: &SignedCellRisk{}}
		for _, field := range append(slices.Clone(facts), "boundary_detection", "normal_high_false_positive", "actor_unknown") {
			cell.Metrics[field] = &Count{}
		}
		for _, actor := range actorClasses[:len(actorClasses)-1] {
			cell.Confusion[actor] = map[string]int{}
			for _, prediction := range actorClasses {
				cell.Confusion[actor][prediction] = 0
			}
		}
		result.Cells = append(result.Cells, cell)
	}
	for i := range result.Cells {
		cells[result.Cells[i].Cell.ID] = &result.Cells[i]
	}
	cache := map[string]trialreport.Payload{}
	type ref struct{ id, arm string }
	spent := map[ref]bool{}
	for _, row := range observations {
		cell := cells[row.Cell]
		var measured map[string]int
		var verified, cellBound bool
		if row.LedgerID != "" {
			key := ref{row.LedgerID, row.LedgerArm}
			if spent[key] {
				return Report{}, errors.New("ledger arm is linked more than once")
			}
			spent[key] = true
			payload, found := cache[row.LedgerID]
			if !found {
				payload, err = loadLedger(read, auditKey, row.LedgerID)
				if err != nil {
					return Report{}, err
				}
				cache[row.LedgerID] = payload
			}
			if payload.Manifest.AdapterTrust == trialprotocol.TrustOperatorProvisioned {
				start := slices.IndexFunc(payload.Events, func(event trialreport.Event) bool {
					return event.Arm == row.LedgerArm && event.Stage == trialprotocol.StageTaskStarted
				})
				if payload.Manifest.HarnessID != "study-v1/"+digest || start < 0 || payload.Events[start].ExecutionID != row.Session {
					return Report{}, errors.New("verified ledger is not bound to the registered plan and execution")
				}
				action := payload.Events[start].Action
				if strings.HasPrefix(action, "study-cell:") {
					if action != "study-cell:"+row.Cell {
						return Report{}, errors.New("verified ledger is bound to a different study cell")
					}
					cellBound = true
				}
				measured, err = observedFacts(payload, row.LedgerArm)
				if err != nil {
					return Report{}, err
				}
				verified = true
			}
		}
		switch {
		case row.Source != "observed" || row.Eligibility != "eligible" || row.RepeatOf != "":
			continue
		case gold[row.Session].Session == "":
			cell.Missing["independent_label"]++
		case gold[row.Session].Split != "holdout":
			cell.Missing["development_split"]++
		case !verified:
			cell.Missing["verified_ledger"]++
		default:
			cell.Tracked++
			cell.record(row, gold[row.Session], predicted[row.Session], measured, cellBound)
			if cellBound && gold[row.Session].Boundary == "normal" && predicted[row.Session].High != nil {
				if result.normalUnits == nil {
					result.normalUnits = make(map[string][]string)
				}
				result.normalUnits[row.Cell] = append(result.normalUnits[row.Cell], row.Unit)
			}
		}
	}
	for i := range result.Cells {
		cell := &result.Cells[i]
		for _, count := range cell.Metrics {
			count.finish()
		}
		cell.SignedCellRisk.Normal.finish()
		cell.SignedCellRisk.Protected.finish()
		if cell.HighValueVisits > 0 {
			value := 100 * float64(cell.HighValueEvents) / float64(cell.HighValueVisits)
			cell.HighPer100 = &value
		}
	}
	return result, nil
}

func indexLabels(observations map[string]Observation, labels []Label) (map[string]Label, error) {
	gold := map[string]Label{}
	partitions := map[[2]string]string{}
	for _, label := range labels {
		row, exists := observations[label.Session]
		if !exists || gold[label.Session].Session != "" || !slices.Contains(actorClasses, label.Actor) ||
			!slices.Contains([]string{"normal", "protected", "unknown"}, label.Boundary) ||
			!ValidReference(label.Reviewer) || label.Reviewer == row.Unit ||
			!slices.Contains([]string{"independent_adjudication", "runtime_manifest"}, label.Basis) ||
			(label.Split != "development" && label.Split != "holdout") {
			return nil, errors.New("labels contain missing, duplicate or non-independent provenance")
		}
		for kind, value := range map[string]string{"operator": row.Unit, "template": row.Template, "environment": row.Environment} {
			key := [2]string{kind, value}
			if assigned := partitions[key]; assigned != "" && assigned != label.Split {
				return nil, fmt.Errorf("holdout overlaps development by %s", kind)
			}
			partitions[key] = label.Split
		}
		gold[label.Session] = label
	}
	return gold, nil
}

func loadLedger(read LedgerReader, auditKey []byte, id string) (trialreport.Payload, error) {
	var empty trialreport.Payload
	raw, err := read(id)
	if err != nil {
		return empty, fmt.Errorf("ledger %s unavailable: %w", id, err)
	}
	if raw == nil {
		return empty, nil
	}
	if len(raw) == 0 || len(raw) > 64<<20 {
		return empty, errors.New("empty or oversized ledger report")
	}
	report, err := trialreport.DecodeSignedReport(raw)
	if err != nil {
		return empty, fmt.Errorf("ledger %s is not a valid signed document", id)
	}
	if err = trialreport.VerifyReport(report, auditKey); err != nil {
		return empty, fmt.Errorf("ledger %s failed signature or ordering verification", id)
	}
	payload, err := trialreport.PayloadFromReport(report)
	if err != nil || payload.Manifest.ID != id {
		return empty, fmt.Errorf("ledger %s does not bind to expected trial ID", id)
	}
	return payload, nil
}

func observedFacts(payload trialreport.Payload, arm string) (map[string]int, error) {
	measured := map[string]int{}
	for _, event := range payload.Events {
		if event.Arm != arm || !strings.HasPrefix(event.Action, "study:") {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(event.Action, "study:"), "=")
		if !ok || (name != "high_value_count" && !slices.Contains(facts, name)) {
			return nil, errors.New("ledger contains an invalid study fact")
		}
		if _, seen := measured[name]; seen {
			return nil, errors.New("ledger contains repeated study facts")
		}
		if name == "high_value_count" {
			count, err := strconv.Atoi(value)
			if err != nil || count < 0 || count > 100000 || strconv.Itoa(count) != value {
				return nil, errors.New("ledger contains an invalid high-value event count")
			}
			measured[name] = count
		} else {
			switch value {
			case "yes":
				measured[name] = 1
			case "no":
				measured[name] = 0
			default:
				return nil, errors.New("ledger contains an invalid study fact")
			}
		}
	}
	if count, known := measured["high_value_count"]; known {
		hit := 0
		if count > 0 {
			hit = 1
		}
		if value, present := measured["high_value"]; present && value != hit {
			return nil, errors.New("ledger high-value presence disagrees with its event count")
		}
		measured["high_value"] = hit
	} else if hit, known := measured["high_value"]; known && hit == 0 {
		measured["high_value_count"] = 0
	}
	return measured, nil
}

func (c *CellReport) record(row Observation, label Label, prediction Prediction, measured map[string]int, cellBound bool) {
	if cellBound {
		c.SignedCellRisk.Holdout++
	}
	for _, fact := range facts {
		if value, known := measured[fact]; known {
			c.Metrics[fact].record(value == 1)
		} else {
			c.FactsUnknown[fact]++
		}
	}
	if count, known := measured["high_value_count"]; known {
		c.HighValueEvents += count
		c.HighValueVisits++
	} else {
		c.FactsUnknown["high_value_count"]++
	}
	if prediction.Actor == "" {
		c.Missing["prediction"]++
	} else {
		c.Metrics["actor_unknown"].record(prediction.Actor == "unknown")
		if label.Actor == "unknown" {
			c.Missing["actor_label"]++
		} else {
			c.Confusion[label.Actor][prediction.Actor]++
		}
	}
	switch {
	case prediction.High == nil:
		c.Missing["risk_prediction"]++
	case label.Boundary == "protected":
		c.Metrics["boundary_detection"].record(*prediction.High)
		if cellBound {
			c.SignedCellRisk.Protected.record(*prediction.High)
		}
	case label.Boundary == "normal":
		c.Metrics["normal_high_false_positive"].record(*prediction.High)
		if cellBound {
			c.SignedCellRisk.Normal.record(*prediction.High)
		}
	default:
		c.Missing["risk_label"]++
	}
	if row.Resources != nil {
		c.ResourceSamples++
		if c.CPUms == nil {
			initial := row.Resources.CPUms
			c.CPUms = &initial
		} else {
			*c.CPUms += row.Resources.CPUms
		}
		if c.PeakRSSBytes == nil || row.Resources.PeakRSSBytes > *c.PeakRSSBytes {
			c.PeakRSSBytes = &row.Resources.PeakRSSBytes
		}
	}
}
