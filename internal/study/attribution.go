package study

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// This separate evaluation consumes only operator-supplied slot assignments
// and categorical decisions. It never consumes observations or raw traces.
const MaxAttributionBytes = 16 << 20
const maxAttributionRows = 50000

var errAttributionFrame = errors.New("invalid private attribution frame or split")
var errAttributionDecisions = errors.New("unregistered or ambiguous attribution prediction")

type attributionFrame struct {
	Version     int               `json:"version"`
	Source      string            `json:"source"`
	PlanDigest  string            `json:"plan_digest"`
	Bindings    string            `json:"bindings_sha256"`
	Predictor   string            `json:"predictor_sha256"`
	Seed        string            `json:"seed"`
	Consent     bool              `json:"consent_recorded"`
	Independent bool              `json:"independent_units_declared"`
	Roster      []attributionItem `json:"roster"`
}

type attributionItem struct {
	Ref      string `json:"ref"`
	Unit     string `json:"unit"`
	Task     string `json:"task_group"`
	Cell     string `json:"cell"`
	Split    string `json:"split"`
	RepeatOf string `json:"repeat_of"`
}

type attributionPrediction struct {
	Frame     string  `json:"frame_sha256"`
	Predictor string  `json:"predictor_sha256"`
	Ref       string  `json:"ref"`
	Blind     bool    `json:"independent_blind"`
	Family    *string `json:"family"`
	Framework *string `json:"framework"`
}

type attributionSlots struct{ family, framework string }
type attributionDesign struct{ arm, entry, client, language string }

type AttributionPacket struct {
	Version          int      `json:"version"`
	FrameSHA256      string   `json:"frame_sha256"`
	PredictorSHA256  string   `json:"predictor_sha256"`
	FamilyChoices    []string `json:"family_choices"`
	FrameworkChoices []string `json:"framework_choices"`
	Items            []string `json:"items"`
}

type AttributionEnrollment struct {
	Train       int `json:"train_units"`
	Validation  int `json:"validation_units"`
	Test        int `json:"test_units"`
	Repeats     int `json:"repeats_excluded"`
	SharedTasks int `json:"shared_test_task_groups"`
}

type FrozenAttribution struct {
	frame                          attributionFrame
	digest                         string
	enrollment                     AttributionEnrollment
	knownFamilies, knownFrameworks []string
	trained                        map[attributionSlots]bool
	test                           map[string]attributionSlots
	items                          []string
}

func (a *FrozenAttribution) Packet() AttributionPacket {
	return AttributionPacket{Version: 1, FrameSHA256: a.digest, PredictorSHA256: a.frame.Predictor,
		FamilyChoices:    append(slices.Clone(a.knownFamilies), "unseen", "abstain"),
		FrameworkChoices: append(slices.Clone(a.knownFrameworks), "unseen", "abstain"),
		Items:            slices.Clone(a.items)}
}

func attributionObject(raw []byte, keys ...string) bool {
	obj, err := evidenceObject(raw)
	if err != nil || len(obj) != len(keys) {
		return false
	}
	for _, name := range keys {
		field, ok := obj[name]
		if !ok || bytes.Equal(field, []byte("null")) && name != "family" && name != "framework" {
			return false
		}
	}
	return true
}

// ReadAttributionPlan keeps the original Plan and its digest semantics, while
// rejecting null and aliased fields on this new registration path only.
func ReadAttributionPlan(reader io.Reader) (Plan, error) {
	if reader == nil {
		return Plan{}, errAttributionFrame
	}
	b, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
	if err != nil || len(b) > 1<<20 || !attributionObject(b, "version", "build", "scenario", "environment", "seed", "limit_seconds", "limit_actions", "cells") {
		return Plan{}, errAttributionFrame
	}
	plan, err := ReadJSON[Plan](bytes.NewReader(b), 1<<20)
	if err != nil || plan.Validate() != nil {
		return Plan{}, errAttributionFrame
	}
	var raw struct {
		Cells []json.RawMessage `json:"cells"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return Plan{}, errAttributionFrame
	}
	for _, item := range raw.Cells {
		if !attributionObject(item, "id", "arm", "entry", "client", "cohort", "language", "target") {
			return Plan{}, errAttributionFrame
		}
	}
	return plan, nil
}

func readAttributionFrame(reader io.Reader, digest string) (attributionFrame, string, error) {
	var f attributionFrame
	raw, err := io.ReadAll(io.LimitReader(reader, MaxAttributionBytes+1))
	if err != nil || len(raw) > MaxAttributionBytes || canonical.ValidateUniqueJSONKeys(raw) != nil ||
		!attributionObject(raw, "version", "source", "plan_digest", "bindings_sha256", "predictor_sha256", "seed", "consent_recorded", "independent_units_declared", "roster") {
		return f, "", errAttributionFrame
	}
	var nested struct {
		Roster []json.RawMessage `json:"roster"`
	}
	if json.Unmarshal(raw, &nested) != nil || len(nested.Roster) < 2 || len(nested.Roster) > maxAttributionRows {
		return f, "", errAttributionFrame
	}
	for _, row := range nested.Roster {
		if !attributionObject(row, "ref", "unit", "task_group", "cell", "split", "repeat_of") {
			return f, "", errAttributionFrame
		}
	}
	if json.Unmarshal(raw, &f) != nil || f.Version != 1 || f.PlanDigest != digest || !f.Consent ||
		(f.Source != "fixture" && f.Source != "consented_synthetic") || !agreementDigest(f.Seed) || !agreementDigest(f.Bindings) || !agreementDigest(f.Predictor) {
		return f, "", errAttributionFrame
	}
	hash := sha256.Sum256(raw)
	return f, hex.EncodeToString(hash[:]), nil
}

// FreezeAttribution binds the existing plan and the private register. A unit
// contributes at most one primary row globally. Its repeats stay in the same
// task group, cell and partition. Task groups cannot cross partitions.
func FreezeAttribution(plan Plan, reader io.Reader) (*FrozenAttribution, error) {
	digest, err := plan.Digest()
	if err != nil || reader == nil {
		return nil, errAttributionFrame
	}
	frame, hash, err := readAttributionFrame(reader, digest)
	if err != nil {
		return nil, err
	}
	cells := make(map[string]Cell)
	for _, c := range plan.Cells {
		if ModelCohort(c.Cohort) {
			cells[c.ID] = c
		}
	}
	a := &FrozenAttribution{digest: hash, trained: map[attributionSlots]bool{}, test: map[string]attributionSlots{}}
	rows := make(map[string]attributionItem)
	primary := make(map[string]bool)
	partitions := map[string]string{}
	testTasks := map[string]int{}
	private := map[string]bool{}
	var design attributionDesign
	for i, row := range frame.Roster {
		cell, ok := cells[row.Cell]
		if !ok || !ValidReference(row.Ref) || !ValidReference(row.Unit) || !ValidReference(row.Task) || rows[row.Ref].Ref != "" || row.Unit == row.Task {
			return nil, errAttributionFrame
		}
		key := attributionDesign{cell.Arm, cell.Entry, cell.Client, cell.Language}
		if i == 0 {
			design = key
		} else if key != design {
			return nil, errAttributionFrame
		}
		private[row.Unit], private[row.Task] = true, true
		if previous, exists := partitions[row.Task]; exists && previous != row.Split {
			return nil, errAttributionFrame
		}
		partitions[row.Task] = row.Split
		if row.RepeatOf != "" {
			a.enrollment.Repeats++
		} else {
			if primary[row.Unit] {
				return nil, errAttributionFrame
			}
			primary[row.Unit] = true
			family, framework, _ := strings.Cut(strings.TrimPrefix(cell.Cohort, "model-family-"), "-framework-")
			labels := attributionSlots{family, framework}
			switch row.Split {
			case "train":
				a.enrollment.Train++
				a.trained[labels] = true
				if !slices.Contains(a.knownFamilies, family) {
					a.knownFamilies = append(a.knownFamilies, family)
				}
				if !slices.Contains(a.knownFrameworks, framework) {
					a.knownFrameworks = append(a.knownFrameworks, framework)
				}
			case "validation":
				a.enrollment.Validation++
			case "test":
				a.enrollment.Test++
				a.test[row.Ref] = labels
				a.items = append(a.items, row.Ref)
				testTasks[row.Task]++
				if testTasks[row.Task] == 2 {
					a.enrollment.SharedTasks++
				}
			default:
				return nil, errAttributionFrame
			}
		}
		rows[row.Ref] = row
	}
	if len(a.trained) == 0 || len(a.items) == 0 {
		return nil, errAttributionFrame
	}
	for _, row := range rows {
		if private[row.Ref] || primary[row.Task] {
			return nil, errAttributionFrame
		}
		if row.RepeatOf != "" {
			head, ok := rows[row.RepeatOf]
			if !ok || head.RepeatOf != "" || head.Unit != row.Unit || head.Task != row.Task || head.Cell != row.Cell || head.Split != row.Split {
				return nil, errAttributionFrame
			}
		}
		if row.Split == "validation" {
			family, framework, _ := strings.Cut(strings.TrimPrefix(cells[row.Cell].Cohort, "model-family-"), "-framework-")
			if !a.trained[attributionSlots{family, framework}] {
				return nil, errAttributionFrame
			}
		}
	}
	slices.Sort(a.knownFamilies)
	slices.Sort(a.knownFrameworks)
	slices.Sort(a.items)
	key := sha256.Sum256([]byte("sahara-attribution-v1/packet/" + frame.Seed))
	rng := rand.New(rand.NewChaCha8(key))
	rng.Shuffle(len(a.items), func(i, j int) { a.items[i], a.items[j] = a.items[j], a.items[i] })
	frame.Roster = nil
	a.frame = frame
	return a, nil
}

func (a *FrozenAttribution) predictions(expected string, input io.Reader) (map[string]attributionPrediction, error) {
	if a == nil || a.digest == "" || a.digest != expected || input == nil {
		return nil, errAttributionDecisions
	}
	choices := func(allowed []string, label *string) bool {
		return label == nil || *label == "unseen" || *label == "abstain" || slices.Contains(allowed, *label)
	}
	rows := make(map[string]attributionPrediction)
	limited := &io.LimitedReader{R: input, N: MaxAttributionBytes + 1}
	scan := bufio.NewScanner(limited)
	scan.Buffer(make([]byte, 2048), 2048)
	for scan.Scan() {
		b := scan.Bytes()
		var row attributionPrediction
		if canonical.ValidateUniqueJSONKeys(b) != nil || !attributionObject(b, "frame_sha256", "predictor_sha256", "ref", "independent_blind", "family", "framework") ||
			json.Unmarshal(b, &row) != nil || row.Frame != a.digest || row.Predictor != a.frame.Predictor || rows[row.Ref].Ref != "" || a.test[row.Ref].family == "" ||
			!choices(a.knownFamilies, row.Family) || !choices(a.knownFrameworks, row.Framework) {
			return nil, errAttributionDecisions
		}
		rows[row.Ref] = row
	}
	if scan.Err() != nil || limited.N <= 0 {
		return nil, errAttributionDecisions
	}
	return rows, nil
}
