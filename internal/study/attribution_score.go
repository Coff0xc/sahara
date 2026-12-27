package study

import (
	"io"
	"slices"
)

// Confusion rows retain the registered slots, including slots absent in
// training. Columns contain only the trained vocabulary and three explicit
// dispositions. Missing is assigned by the scorer, never a submitted label.
type AttributionAxis struct {
	Units                int                       `json:"units"`
	UnseenTruth          int                       `json:"unseen_truth"`
	KnownClassesDecided  int                       `json:"distinct_known_truths_with_decisions"`
	Confusion            map[string]map[string]int `json:"confusion"`
	Decisions            Count                     `json:"decision_coverage"`
	Named                Count                     `json:"named_coverage"`
	Abstain              Count                     `json:"abstention"`
	Missing              Count                     `json:"missing"`
	WrongName            Count                     `json:"wrong_name_given_named"`
	KnownAsUnseen        Count                     `json:"known_as_unseen_given_decision"`
	UnseenAsKnown        Count                     `json:"unseen_as_known_given_decision"`
	UnseenRecognized     Count                     `json:"confirmed_unseen_over_registered_unseen"`
	KnownAccuracy        Count                     `json:"known_accuracy_given_decision"`
	KnownAccuracyBlocked string                    `json:"known_accuracy_blocked,omitempty"`
}

type AttributionGroup struct {
	Units     int             `json:"units"`
	Family    AttributionAxis `json:"family"`
	Framework AttributionAxis `json:"framework"`
}

type AttributionFramework struct {
	Framework  string          `json:"framework"`
	InTraining bool            `json:"framework_in_training"`
	Family     AttributionAxis `json:"family_among_registered_known_families"`
}

type AttributionReport struct {
	Version             int                          `json:"version"`
	Source              string                       `json:"source"`
	PlanDigest          string                       `json:"plan_digest"`
	FrameSHA256         string                       `json:"frame_sha256"`
	Bindings            string                       `json:"bindings_sha256"`
	Predictor           string                       `json:"predictor_sha256"`
	Enrollment          AttributionEnrollment        `json:"enrollment"`
	TrainingFamilies    []string                     `json:"training_family_slots"`
	TrainingFrameworks  []string                     `json:"training_framework_slots"`
	Submitted           int                          `json:"submitted_rows"`
	MissingRows         int                          `json:"missing_rows"`
	NotBlind            int                          `json:"blinding_unconfirmed_rows"`
	IndependentDeclared bool                         `json:"independent_units_declared"`
	ExternallyVerified  bool                         `json:"external_ground_truth_verified_by_tool"`
	IntervalsBlocked    []string                     `json:"intervals_blocked_by"`
	Groups              map[string]*AttributionGroup `json:"test_groups"`
	Frameworks          []AttributionFramework       `json:"by_framework"`
	CommonFamilies      []string                     `json:"known_families_with_decisions_on_both_frameworks"`
	Scope               string                       `json:"scope"`
}

func attributionAxis(rows, known []string) AttributionAxis {
	a := AttributionAxis{Confusion: map[string]map[string]int{}}
	for _, row := range rows {
		columns := map[string]int{"unseen": 0, "abstain": 0, "missing": 0}
		for _, slot := range known {
			columns[slot] = 0
		}
		a.Confusion[row] = columns
	}
	return a
}

func (a *AttributionAxis) add(truth string, known []string, prediction *string) {
	result := "missing"
	if prediction != nil {
		result = *prediction
	}
	a.Units++
	a.Confusion[truth][result]++
	seen := slices.Contains(known, truth)
	named := slices.Contains(known, result)
	decided := named || result == "unseen"
	a.Decisions.record(decided)
	a.Named.record(named)
	a.Abstain.record(result == "abstain")
	a.Missing.record(result == "missing")
	if named {
		a.WrongName.record(result != truth)
	}
	if seen {
		if decided {
			a.KnownAccuracy.record(result == truth)
			a.KnownAsUnseen.record(result == "unseen")
		}
	} else {
		a.UnseenTruth++
		a.UnseenRecognized.record(result == "unseen")
		if decided {
			a.UnseenAsKnown.record(named)
		}
	}
}

func (a *AttributionAxis) hasDecision(row string, known []string) bool {
	cells := a.Confusion[row]
	if cells["unseen"] > 0 {
		return true
	}
	for _, slot := range known {
		if cells[slot] > 0 {
			return true
		}
	}
	return false
}

func (a *AttributionAxis) finish(known []string, intervals bool) {
	for _, k := range known {
		if a.hasDecision(k, known) {
			a.KnownClassesDecided++
		}
	}
	for _, rate := range []*Count{&a.Decisions, &a.Named, &a.Abstain, &a.Missing, &a.WrongName, &a.KnownAsUnseen, &a.UnseenAsKnown, &a.UnseenRecognized, &a.KnownAccuracy} {
		rate.finish()
		if !intervals {
			rate.Wilson95 = nil
		}
	}
	// Always retain cell counts. One trained framework (or one represented
	// test class) cannot establish closed-set discrimination.
	switch {
	case len(known) < 2:
		a.KnownAccuracyBlocked = "single_training_slot"
	case a.KnownClassesDecided < 2:
		a.KnownAccuracyBlocked = "insufficient_decided_classes"
	}
	if a.KnownAccuracyBlocked != "" {
		a.KnownAccuracy.Estimate = nil
		a.KnownAccuracy.Wilson95 = nil
	}
}

func (a *FrozenAttribution) group(t attributionSlots) string {
	family, framework := slices.Contains(a.knownFamilies, t.family), slices.Contains(a.knownFrameworks, t.framework)
	switch {
	case !family && !framework:
		return "unseen_both"
	case !family:
		return "unseen_family"
	case !framework:
		return "unseen_framework"
	case !a.trained[t]:
		return "unseen_pair"
	default:
		return "known_pair"
	}
}

// ScoreAttribution never fits a model, accepts a source address or infers
// an actor. The privately declared labels remain external assumptions.
func (a *FrozenAttribution) ScoreAttribution(expected string, input io.Reader) (AttributionReport, error) {
	decisions, err := a.predictions(expected, input)
	if err != nil {
		return AttributionReport{}, err
	}
	r := AttributionReport{
		Version: 1, Source: a.frame.Source, PlanDigest: a.frame.PlanDigest, FrameSHA256: a.digest, Bindings: a.frame.Bindings, Predictor: a.frame.Predictor,
		Enrollment: a.enrollment, TrainingFamilies: slices.Clone(a.knownFamilies), TrainingFrameworks: slices.Clone(a.knownFrameworks),
		Submitted: len(decisions), MissingRows: len(a.items) - len(decisions), IndependentDeclared: a.frame.Independent,
		IntervalsBlocked: []string{}, Groups: map[string]*AttributionGroup{}, CommonFamilies: []string{},
		Scope: "Descriptive slot agreement for owned synthetic tasks only. Consent, ground truth, training provenance, blinding and independence are organizer declarations. Wilson intervals, if present, are conditional on these declarations. No cross-framework generalization or model identification is established.",
	}
	familyAxis := func() AttributionAxis { return attributionAxis([]string{"a", "b", "c"}, a.knownFamilies) }
	for _, name := range []string{"known_pair", "unseen_pair", "unseen_family", "unseen_framework", "unseen_both"} {
		r.Groups[name] = &AttributionGroup{Family: familyAxis(), Framework: attributionAxis([]string{"1", "2"}, a.knownFrameworks)}
	}
	for _, id := range []string{"1", "2"} {
		r.Frameworks = append(r.Frameworks, AttributionFramework{Framework: id, InTraining: slices.Contains(a.knownFrameworks, id), Family: familyAxis()})
	}
	for _, id := range a.items {
		t := a.test[id]
		p, submitted := decisions[id]
		if submitted && !p.Blind {
			r.NotBlind++
		}
		group := r.Groups[a.group(t)]
		group.Units++
		group.Family.add(t.family, a.knownFamilies, p.Family)
		group.Framework.add(t.framework, a.knownFrameworks, p.Framework)
		if slices.Contains(a.knownFamilies, t.family) {
			for i := range r.Frameworks {
				f := &r.Frameworks[i]
				if f.Framework == t.framework {
					f.Family.add(t.family, a.knownFamilies, p.Family)
				}
			}
		}
	}
	if r.Source != "consented_synthetic" {
		r.IntervalsBlocked = append(r.IntervalsBlocked, "fixture")
	}
	if !r.IndependentDeclared {
		r.IntervalsBlocked = append(r.IntervalsBlocked, "independence_not_declared")
	}
	if r.NotBlind > 0 || r.Submitted == 0 {
		r.IntervalsBlocked = append(r.IntervalsBlocked, "blinding_unconfirmed")
	}
	if r.Enrollment.SharedTasks > 0 {
		r.IntervalsBlocked = append(r.IntervalsBlocked, "shared_test_task_groups")
	}
	intervals := len(r.IntervalsBlocked) == 0
	for _, g := range r.Groups {
		g.Family.finish(a.knownFamilies, intervals)
		g.Framework.finish(a.knownFrameworks, intervals)
	}
	for i := range r.Frameworks {
		r.Frameworks[i].Family.finish(a.knownFamilies, intervals)
	}
	for _, name := range a.knownFamilies {
		if r.Frameworks[0].Family.hasDecision(name, a.knownFamilies) && r.Frameworks[1].Family.hasDecision(name, a.knownFamilies) {
			r.CommonFamilies = append(r.CommonFamilies, name)
		}
	}
	return r, nil
}
