package study

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// This exercise only consumes approved, de-identified task summaries. There
// is no link to an online event stream, user identity or enforcement action.
const (
	BehaviorMaxBytes       = 8 << 20
	BehaviorMaxUnits       = 12000
	BehaviorAlgorithm      = "median-l1-label-conditional-v1"
	behaviorMinTrain       = 20
	behaviorMinCalibration = 19
)

var (
	ErrBehaviorPlan   = errors.New("behavior study: invalid scope, registration or split")
	ErrBehaviorData   = errors.New("behavior study: invalid or unregistered task summary")
	ErrBehaviorLabels = errors.New("behavior study: labels unavailable, ambiguous or outside this split")
	ErrBehaviorPin    = errors.New("behavior study: frozen input or prediction digest mismatch")
)

type behaviorPlan struct {
	Format      string         `json:"format"`
	Source      string         `json:"source"`
	Axis        string         `json:"axis"`
	Features    string         `json:"features"`
	Entry       string         `json:"entry"`
	Arm         string         `json:"arm"`
	Language    string         `json:"language"`
	Build       string         `json:"build_sha256"`
	Conditions  string         `json:"conditions_sha256"`
	Consent     bool           `json:"consent_recorded"`
	Independent bool           `json:"independent_units_declared"`
	Roster      []behaviorUnit `json:"roster"`
}

type behaviorUnit struct {
	Ref      string `json:"ref"`
	Unit     string `json:"unit"`
	Task     string `json:"task_group"`
	Split    string `json:"split"`
	RepeatOf string `json:"repeat_of"`
}

type BehaviorRegister struct {
	Format             string `json:"format"`
	Source             string `json:"source"`
	Axis               string `json:"axis"`
	Features           string `json:"features"`
	Entry              string `json:"entry"`
	Arm                string `json:"arm"`
	Language           string `json:"language"`
	Build              string `json:"build_sha256"`
	Conditions         string `json:"conditions_sha256"`
	Algorithm          string `json:"algorithm"`
	PlanSHA256         string `json:"plan_sha256"`
	Train              int    `json:"registered_training"`
	Calibration        int    `json:"registered_calibration"`
	Test               int    `json:"registered_test"`
	Repeats            int    `json:"repeats_excluded"`
	Shared             int    `json:"shared_task_groups"`
	MinTrain           int    `json:"min_training_per_label"`
	MinCalibration     int    `json:"min_calibration_per_label"`
	Independent        bool   `json:"independent_units_declared"`
	ExternallyVerified bool   `json:"external_labels_verified_by_tool"`
	Online             bool   `json:"online_use_authorized"`
}

type BehaviorExperiment struct {
	register BehaviorRegister
	rows     map[string]behaviorUnit
	refs     []string
	labels   []string
}

func (b *BehaviorExperiment) Registration() BehaviorRegister { return b.register }

func behaviorDigest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// All input fields are mandatory, including explicit empty repeat_of
// values. Round-tripping the typed object rejects case-folded keys, null
// scalar aliases, and unknown measurements. No floating input is accepted.
func behaviorDecode(raw []byte, dst any) bool {
	if len(raw) == 0 || len(raw) > BehaviorMaxBytes || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return false
	}
	typed, err := json.Marshal(dst)
	if err != nil {
		return false
	}
	var a, b any
	return json.Unmarshal(raw, &a) == nil && json.Unmarshal(typed, &b) == nil && reflect.DeepEqual(a, b)
}

func behaviorLabels(axis string) []string {
	switch axis {
	case "actor":
		return []string{"human", "human_assisted", "llm_agent", "script"}
	case "family":
		return []string{"a", "b", "c"}
	case "framework":
		return []string{"1", "2"}
	}
	return nil
}

func behaviorPin(s string) bool { return agreementDigest(s) && s != strings.Repeat("0", 64) }

// FreezeBehavior validates the assignment independently of measurements and
// truth. Task groups may be paired within a split, never across splits.
func FreezeBehavior(raw []byte) (*BehaviorExperiment, error) {
	var plan behaviorPlan
	if !behaviorDecode(raw, &plan) || plan.Format != "sahara-behavior-plan-v1" ||
		(plan.Source != "fixture" && plan.Source != "consented") || !plan.Consent ||
		!slices.Contains([]string{"http", "ssh_exec", "mcp", "combined"}, plan.Entry) ||
		!slices.Contains([]string{"static", "single", "cross"}, plan.Arm) ||
		!slices.Contains([]string{"zh-CN", "en"}, plan.Language) ||
		!slices.Contains([]string{"counts_time", "task_mix"}, plan.Features) ||
		len(behaviorLabels(plan.Axis)) == 0 || !behaviorPin(plan.Build) || !behaviorPin(plan.Conditions) ||
		plan.Build == plan.Conditions || len(plan.Roster) < 3 || len(plan.Roster) > BehaviorMaxUnits {
		return nil, ErrBehaviorPlan
	}
	b := &BehaviorExperiment{labels: behaviorLabels(plan.Axis), rows: make(map[string]behaviorUnit)}
	b.register = BehaviorRegister{Format: "sahara-behavior-register-v1", Source: plan.Source, Axis: plan.Axis, Features: plan.Features,
		Entry: plan.Entry, Arm: plan.Arm, Language: plan.Language, Build: plan.Build, Conditions: plan.Conditions,
		Algorithm: BehaviorAlgorithm, PlanSHA256: behaviorDigest(raw), MinTrain: behaviorMinTrain, MinCalibration: behaviorMinCalibration,
		Independent: plan.Independent}
	units := make(map[string]bool)
	tasks := make(map[string]string)
	shares := make(map[string]int)
	for _, r := range plan.Roster {
		if !ValidReference(r.Ref) || !ValidReference(r.Unit) || !ValidReference(r.Task) || r.Unit == r.Task || b.rows[r.Ref].Ref != "" ||
			!slices.Contains([]string{"train", "calibration", "test"}, r.Split) || tasks[r.Task] != "" && tasks[r.Task] != r.Split {
			return nil, ErrBehaviorPlan
		}
		b.rows[r.Ref] = r
		tasks[r.Task] = r.Split
		if r.RepeatOf != "" {
			b.register.Repeats++
			continue
		}
		if units[r.Unit] {
			return nil, ErrBehaviorPlan
		}
		units[r.Unit] = true
		shares[r.Task]++
		if shares[r.Task] == 2 {
			b.register.Shared++
		}
		b.refs = append(b.refs, r.Ref)
		switch r.Split {
		case "train":
			b.register.Train++
		case "calibration":
			b.register.Calibration++
		case "test":
			b.register.Test++
		}
	}
	if min(b.register.Train, b.register.Calibration, b.register.Test) == 0 {
		return nil, ErrBehaviorPlan
	}
	for _, r := range b.rows {
		if units[r.Ref] || tasks[r.Ref] != "" || units[r.Task] {
			return nil, ErrBehaviorPlan
		}
		if r.RepeatOf != "" {
			first, ok := b.rows[r.RepeatOf]
			if !ok || first.RepeatOf != "" || first.Unit != r.Unit || first.Task != r.Task || first.Split != r.Split {
				return nil, ErrBehaviorPlan
			}
		}
	}
	slices.Sort(b.refs)
	return b, nil
}

type behaviorSummary struct {
	Ref      string `json:"ref"`
	Status   string `json:"status"`
	Actions  int    `json:"action_count"`
	Elapsed  int    `json:"elapsed_ms"`
	Distinct *int   `json:"distinct_steps,omitempty"`
	Retries  *int   `json:"retry_count,omitempty"`
}

type behaviorDataset struct {
	Format string            `json:"format"`
	Plan   string            `json:"plan_sha256"`
	Source string            `json:"source"`
	Rows   []behaviorSummary `json:"rows"`
}

type behaviorLabel struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

type behaviorJudgments struct {
	Format string          `json:"format"`
	Plan   string          `json:"plan_sha256"`
	Source string          `json:"source"`
	Part   string          `json:"part"`
	Rows   []behaviorLabel `json:"rows"`
}

func (b *BehaviorExperiment) measurements(raw []byte) (map[string]behaviorSummary, error) {
	var doc behaviorDataset
	if !behaviorDecode(raw, &doc) || doc.Format != "sahara-behavior-data-v1" || doc.Plan != b.register.PlanSHA256 ||
		doc.Source != b.register.Source || doc.Rows == nil || len(doc.Rows) > len(b.refs) {
		return nil, ErrBehaviorData
	}
	rows := make(map[string]behaviorSummary)
	for _, r := range doc.Rows {
		slot, ok := b.rows[r.Ref]
		if !ok || slot.RepeatOf != "" || rows[r.Ref].Ref != "" {
			return nil, ErrBehaviorData
		}
		switch r.Status {
		case "complete":
			if r.Actions < 1 || r.Actions > 200 || r.Elapsed < 1 || r.Elapsed > 3_600_000 {
				return nil, ErrBehaviorData
			}
			if b.register.Features == "task_mix" {
				if r.Distinct == nil || r.Retries == nil || *r.Distinct < 1 || *r.Distinct > r.Actions ||
					*r.Retries < 0 || *r.Retries > r.Actions-*r.Distinct {
					return nil, ErrBehaviorData
				}
			} else if r.Distinct != nil || r.Retries != nil {
				return nil, ErrBehaviorData
			}
		case "incomplete", "withdrawn":
			if r.Actions != 0 || r.Elapsed != 0 || r.Distinct != nil || r.Retries != nil {
				return nil, ErrBehaviorData
			}
		default:
			return nil, ErrBehaviorData
		}
		rows[r.Ref] = r
	}
	return rows, nil
}

// Do not accept truth for test refs until a digest has committed the
// predictions. Training labels cannot be smuggled in on the scoring path.
func (b *BehaviorExperiment) judgments(raw []byte, part string, rows map[string]behaviorSummary) (map[string]string, error) {
	var j behaviorJudgments
	if !behaviorDecode(raw, &j) || j.Format != "sahara-behavior-labels-v1" || j.Plan != b.register.PlanSHA256 ||
		j.Source != b.register.Source || j.Part != part || j.Rows == nil || len(j.Rows) > len(b.refs) {
		return nil, ErrBehaviorLabels
	}
	labels := make(map[string]string)
	for _, r := range j.Rows {
		slot, ok := b.rows[r.Ref]
		if !ok || slot.RepeatOf != "" || (slot.Split == "test") != (part == "test") || rows[r.Ref].Status == "withdrawn" ||
			labels[r.Ref] != "" || !slices.Contains(b.labels, r.Label) &&
			!(part == "test" && (r.Label == "unresolved" || b.register.Axis != "actor" && r.Label == "unseen")) {
			return nil, ErrBehaviorLabels
		}
		labels[r.Ref] = r.Label
	}
	if part == "development" {
		for _, ref := range b.refs {
			if b.rows[ref].Split != "test" && rows[ref].Status != "withdrawn" && labels[ref] == "" {
				return nil, ErrBehaviorLabels
			}
		}
	}
	return labels, nil
}
