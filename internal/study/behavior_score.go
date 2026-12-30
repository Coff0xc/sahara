package study

import "slices"

// One entry for every registered truth status, even if a stratum is empty.
// The confusion columns, three abstentions and three exclusions partition N.
type BehaviorStratum struct {
	Truth      string         `json:"truth"`
	N          int            `json:"registered"`
	Predicted  map[string]int `json:"predicted"`
	Ambiguous  int            `json:"abstain_ambiguous"`
	Empty      int            `json:"abstain_empty"`
	NotReady   int            `json:"abstain_calibration"`
	Missing    int            `json:"missing"`
	Withdrawn  int            `json:"withdrawn"`
	Incomplete int            `json:"incomplete"`
	InSet      int            `json:"known_truth_in_candidate_set"`
}

type BehaviorComparison struct {
	BothCorrect   int `json:"both_correct"`
	PredictorOnly int `json:"predictor_only"`
	MajorityOnly  int `json:"majority_only"`
	Neither       int `json:"neither_correct"`
}

type BehaviorScore struct {
	Format                 string             `json:"format"`
	Register               BehaviorRegister   `json:"registration"`
	Fit                    BehaviorFit        `json:"fit"`
	PredictionsSHA256      string             `json:"predictions_sha256"`
	TruthSHA256            string             `json:"truth_sha256"`
	TruthCommitmentMatched bool               `json:"truth_commitment_matched"`
	Counts                 []BehaviorStratum  `json:"confusion"`
	KnownComplete          int                `json:"known_complete"`
	SetCoverage            Count              `json:"set_coverage_when_calibrated"`
	DecisionCoverage       Count              `json:"singleton_coverage"`
	SelectiveAccuracy      Count              `json:"accuracy_on_singletons"`
	CorrectYield           Count              `json:"correct_known_complete"`
	MajorityYield          Count              `json:"majority_known_complete"`
	Comparison             BehaviorComparison `json:"paired_yield"`
	UnseenAssigned         Count              `json:"unseen_singleton_rate"`
	IntervalScope          string             `json:"interval_scope"`
	EfficacyVerified       bool               `json:"efficacy_verified"`
}

// Score keeps the original unpinned synthetic fixture scoring entry point.
// Research input requires the independent truth commitment via ScoreWithTruthPin.
func (b *BehaviorExperiment) Score(data, development []byte, pin string, readTruth func() ([]byte, error)) (*BehaviorScore, error) {
	return b.ScoreWithTruthPin(data, development, pin, "", readTruth)
}

// ScoreWithTruthPin always repeats fitting and prediction. Before opening the
// test labels it verifies the recorded prediction commitment. It compares the
// exact subsequently read truth bytes against the independently held digest
// before interpreting labels or returning a report.
func (b *BehaviorExperiment) ScoreWithTruthPin(data, development []byte, pin, truthPin string, readTruth func() ([]byte, error)) (*BehaviorScore, error) {
	if !behaviorPin(pin) || (truthPin != "" && !behaviorPin(truthPin)) || (b.register.Source != "fixture" && truthPin == "") {
		return nil, ErrBehaviorPin
	}
	p, rows, err := b.predict(data, development)
	if err != nil {
		return nil, err
	}
	if pin != p.PredictionsSHA256 {
		return nil, ErrBehaviorPin
	}
	if readTruth == nil {
		return nil, ErrBehaviorLabels
	}
	raw, err := readTruth()
	if err != nil {
		return nil, err
	}
	digest := behaviorDigest(raw)
	if truthPin != "" && digest != truthPin {
		return nil, ErrBehaviorPin
	}
	truth, err := b.judgments(raw, "test", rows)
	if err != nil {
		return nil, err
	}
	report := &BehaviorScore{Format: "sahara-behavior-score-v1", Register: b.register, Fit: p.Fit, PredictionsSHA256: pin, TruthSHA256: digest, TruthCommitmentMatched: truthPin != ""}
	classes := slices.Clone(b.labels)
	if b.register.Axis != "actor" {
		classes = append(classes, "unseen")
	}
	classes = append(classes, "unresolved", "unlabeled", "withdrawn")
	report.Counts = make([]BehaviorStratum, len(classes))
	byTruth := map[string]*BehaviorStratum{}
	for i, key := range classes {
		r := &report.Counts[i]
		r.Truth = key
		r.Predicted = make(map[string]int)
		for _, l := range b.labels {
			r.Predicted[l] = 0
		}
		byTruth[key] = r
	}
	for _, d := range p.Decisions {
		key := truth[d.Ref]
		if d.Reason == "withdrawn" {
			key = "withdrawn"
		} else if key == "" {
			key = "unlabeled"
		}
		r := byTruth[key]
		r.N++
		switch d.Reason {
		case "withdrawn":
			r.Withdrawn++
			continue
		case "missing":
			r.Missing++
			continue
		case "incomplete":
			r.Incomplete++
			continue
		case "abstain_ambiguous":
			r.Ambiguous++
		case "abstain_empty":
			r.Empty++
		case "abstain_calibration":
			r.NotReady++
		case "singleton":
			r.Predicted[d.Prediction]++
		}
		assigned := d.Reason == "singleton"
		if key == "unseen" {
			report.UnseenAssigned.record(assigned)
			continue
		}
		if !slices.Contains(b.labels, key) {
			continue
		}
		report.KnownComplete++
		if p.Fit.Ready {
			inSet := slices.Contains(d.Candidates, key)
			if inSet {
				r.InSet++
			}
			report.SetCoverage.record(inSet)
		}
		correct := assigned && d.Prediction == key
		report.DecisionCoverage.record(assigned)
		if assigned {
			report.SelectiveAccuracy.record(correct)
		}
		// A refusal has no selective correctness outcome but still consumes
		// a registered, observed task in yield and paired comparisons.
		report.CorrectYield.record(correct)
		if p.Fit.Majority != "" {
			baseline := p.Fit.Majority == key
			report.MajorityYield.record(baseline)
			switch {
			case correct && baseline:
				report.Comparison.BothCorrect++
			case correct:
				report.Comparison.PredictorOnly++
			case baseline:
				report.Comparison.MajorityOnly++
			default:
				report.Comparison.Neither++
			}
		}
	}
	switch {
	case b.register.Source == "fixture":
		report.IntervalScope = "suppressed_fixture"
	case b.register.Shared > 0:
		report.IntervalScope = "suppressed_shared_tasks"
	case !b.register.Independent:
		report.IntervalScope = "suppressed_dependence_unknown"
	default:
		report.IntervalScope = "wilson95_conditional_declared_independent"
	}
	for _, m := range []*Count{&report.SetCoverage, &report.DecisionCoverage, &report.SelectiveAccuracy, &report.CorrectYield, &report.MajorityYield, &report.UnseenAssigned} {
		m.finish()
		if report.IntervalScope != "wilson95_conditional_declared_independent" {
			m.Wilson95 = nil
		}
	}
	return report, nil
}
