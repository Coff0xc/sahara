package study

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func behaviorJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testBehavior(t *testing.T, axis string) (BehaviorFiles, *BehaviorExperiment, *BehaviorPredictions) {
	t.Helper()
	f, err := BehaviorExample(axis)
	if err != nil {
		t.Fatal(err)
	}
	b, err := FreezeBehavior(f.Plan)
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.Predict(f.Data, f.Development)
	if err != nil {
		t.Fatal(err)
	}
	return f, b, p
}

func checkBehaviorCounts(t *testing.T, s *BehaviorScore) {
	t.Helper()
	total := 0
	for _, r := range s.Counts {
		n := r.Missing + r.Incomplete + r.Withdrawn + r.Ambiguous + r.Empty + r.NotReady
		for _, count := range r.Predicted {
			n += count
		}
		if n != r.N {
			t.Fatal("test strata overlap")
		}
		total += n
	}
	if total != s.Register.Test {
		t.Fatal("missing decision in confusion matrix")
	}
	for _, x := range []BehaviorInventory{s.Fit.Training, s.Fit.Calibration, s.Fit.Test} {
		if x.Registered != x.Complete+x.Withdrawn+x.Missing+x.Incomplete {
			t.Fatal("invalid split inventory")
		}
	}
	c := s.Comparison
	if c.PredictorOnly+c.MajorityOnly+c.BothCorrect+c.Neither != s.MajorityYield.Denominator {
		t.Fatal("paired denominator")
	}
}

func TestBehaviorReporting(t *testing.T) {
	for _, axis := range []string{"actor", "family", "framework"} {
		f, b, p := testBehavior(t, axis)
		k := len(b.labels)
		if b.register.Repeats != 1 || !p.Fit.Ready || p.Fit.Majority != b.labels[0] || len(p.Decisions) != 9*k {
			t.Fatal("unexpected training inventory")
		}
		pin := p.PredictionsSHA256
		p.PredictionsSHA256 = ""
		if pin != behaviorDigest(behaviorJSON(t, p)) {
			t.Fatal("prediction ledger is not independently reproducible")
		}
		p.PredictionsSHA256 = pin
		replay, err := b.Predict(f.Data, f.Development)
		if err != nil || !reflect.DeepEqual(replay, p) {
			t.Fatal("non-deterministic prediction")
		}
		s, err := b.Score(f.Data, f.Development, pin, func() ([]byte, error) { return f.Truth, nil })
		if err != nil {
			t.Fatal(err)
		}
		checkBehaviorCounts(t, s)
		if s.IntervalScope != "suppressed_fixture" || s.EfficacyVerified || s.Register.Online || s.Register.ExternallyVerified ||
			s.KnownComplete != 4*k || s.Fit.Test.Complete != 6*k || s.Fit.Test.Missing != k || s.Fit.Test.Withdrawn != k || s.Fit.Test.Incomplete != k ||
			s.SelectiveAccuracy.Numerator != k || s.SelectiveAccuracy.Denominator != 2*k || s.CorrectYield.Denominator != 4*k ||
			s.DecisionCoverage.Numerator != 2*k || s.CorrectYield.Numerator != k || s.MajorityYield.Numerator != 4 ||
			s.SetCoverage.Denominator != 4*k || s.SetCoverage.Numerator != k+2 || s.SelectiveAccuracy.Wilson95 != nil ||
			s.Comparison.BothCorrect != 1 || s.Comparison.Neither != 3*k-3 || s.Comparison.PredictorOnly != k-1 || s.Comparison.MajorityOnly != 3 {
			t.Fatalf("incorrect denominators, exclusions or baseline for %s", axis)
		}
		if axis != "actor" && (s.UnseenAssigned.Numerator != 1 || s.UnseenAssigned.Denominator != 1) {
			t.Fatal("unseen is not a known label")
		}
		for _, r := range s.Counts[:k] {
			if r.N != 6 || r.Ambiguous != 1 || r.Empty != 1 || r.Missing != 1 || r.Incomplete != 1 || r.Predicted[r.Truth] != 1 {
				t.Fatal("lost known test row")
			}
		}
		output := behaviorJSON(t, s)
		for _, r := range b.rows {
			for _, v := range []string{r.Ref, r.Unit, r.Task} {
				if bytes.Contains(output, []byte(v)) {
					t.Fatal("score includes a unit reference")
				}
			}
		}
	}
}

func TestBehaviorCalibration(t *testing.T) {
	// Exactly 1/20 or 2/20 must fail the strict cutoff, while 3/20
	// passes. Ties at the query distance are part of the upper tail.
	m := behaviorClass{distances: make([]int, 19)}
	x := behaviorPoint{1}
	if m.includes(x) {
		t.Fatal("allowed empty tail")
	}
	m.distances[18] = 1
	if m.includes(x) {
		t.Fatal("allowed boundary equality")
	}
	m.distances[17] = 1
	if !m.includes(x) || !m.includes(behaviorPoint{}) {
		t.Fatal("lost tie")
	}
	m.training = []behaviorPoint{{12, 6, 1, 8}, {0, 3, 5, 4}, {9, 7, 3, 7}, {2, 2, 7, 2}}
	m.fit()
	if m.center != (behaviorPoint{2, 3, 3, 4}) {
		t.Fatal("lower coordinate median")
	}
	f, b, _ := testBehavior(t, "actor")
	var data behaviorDataset
	if json.Unmarshal(f.Data, &data) != nil {
		t.Fatal("fixture data")
	}
	for _, split := range []string{"train", "calibration"} {
		v := data
		v.Rows = slices.DeleteFunc(slices.Clone(data.Rows), func(r behaviorSummary) bool { return b.rows[r.Ref].Split == split })
		raw := behaviorJSON(t, v)
		p, err := b.Predict(raw, f.Development)
		if err != nil || p.Fit.Ready {
			t.Fatal("fitted incomplete design")
		}
		for _, d := range p.Decisions {
			if d.Reason == "singleton" || len(d.Candidates) != 0 || d.Prediction != "" {
				t.Fatal("fabricated prediction without fit")
			}
		}
		s, err := b.Score(raw, f.Development, p.PredictionsSHA256, func() ([]byte, error) { return f.Truth, nil })
		if err != nil || s.SelectiveAccuracy.Estimate != nil || s.SetCoverage.Estimate != nil || s.CorrectYield.Numerator != 0 ||
			s.CorrectYield.Estimate == nil || *s.CorrectYield.Estimate != 0 || (s.MajorityYield.Estimate == nil) != (split == "train") {
			t.Fatal("confused unavailable and zero")
		}
		checkBehaviorCounts(t, s)
	}
}

func TestBehaviorHeldOut(t *testing.T) {
	f, b, p := testBehavior(t, "family")
	loader := func() ([]byte, error) { t.Fatal("truth read before commitment"); return nil, nil }
	for _, run := range []struct {
		data, dev []byte
		pin       string
	}{
		{f.Data, f.Development, ""}, {f.Data, f.Development, strings.Repeat("c", 64)},
		{append(slices.Clone(f.Data), '\n'), f.Development, p.PredictionsSHA256},
		{f.Data, append(slices.Clone(f.Development), '\n'), p.PredictionsSHA256},
	} {
		if _, err := b.Score(run.data, run.dev, run.pin, loader); !errors.Is(err, ErrBehaviorPin) {
			t.Fatal("accepted modified commitment")
		}
	}
	var dev, truth behaviorJudgments
	if json.Unmarshal(f.Development, &dev) != nil || json.Unmarshal(f.Truth, &truth) != nil {
		t.Fatal("fixtures")
	}
	contaminated := dev
	contaminated.Rows = append(slices.Clone(dev.Rows), truth.Rows[0])
	if _, err := b.Predict(f.Data, behaviorJSON(t, contaminated)); !errors.Is(err, ErrBehaviorLabels) {
		t.Fatal("test leakage")
	}
	for _, label := range []behaviorLabel{dev.Rows[0], truth.Rows[0], {Ref: truth.Rows[0].Ref, Label: "private"}} {
		extra := truth
		extra.Rows = append(slices.Clone(truth.Rows), label)
		if _, err := b.Score(f.Data, f.Development, p.PredictionsSHA256, func() ([]byte, error) { return behaviorJSON(t, extra), nil }); !errors.Is(err, ErrBehaviorLabels) {
			t.Fatal("accepted mixed test labels")
		}
	}
	removed := truth
	removed.Rows = []behaviorLabel{}
	// Even a caller modifying the returned object cannot choose the decisions scored.
	p.Decisions = nil
	s, err := b.Score(f.Data, f.Development, p.PredictionsSHA256, func() ([]byte, error) { return behaviorJSON(t, removed), nil })
	if err != nil || s.KnownComplete != 0 || s.CorrectYield.Estimate != nil || s.Fit.Test.Complete != 18 {
		t.Fatal("missing truth silently scored")
	}
	checkBehaviorCounts(t, s)
	truth.Rows[0].Label = "b"
	s, err = b.Score(f.Data, f.Development, p.PredictionsSHA256, func() ([]byte, error) { return behaviorJSON(t, truth), nil })
	if err != nil || s.CorrectYield.Numerator != 2 || s.PredictionsSHA256 != p.PredictionsSHA256 || s.TruthSHA256 == behaviorDigest(f.Truth) {
		t.Fatal("truth must change the score but never the commitment")
	}
}

func TestBehaviorRegistration(t *testing.T) {
	f, b, p := testBehavior(t, "actor")
	mutate := func(fn func(*behaviorPlan)) []byte {
		var doc behaviorPlan
		if json.Unmarshal(f.Plan, &doc) != nil {
			t.Fatal("plan")
		}
		fn(&doc)
		return behaviorJSON(t, doc)
	}
	for _, fn := range []func(*behaviorPlan){
		func(a *behaviorPlan) { a.Consent = false },
		func(a *behaviorPlan) { a.Entry = "other" },
		func(a *behaviorPlan) { a.Axis = "real" },
		func(a *behaviorPlan) { a.Build = a.Conditions },
		func(a *behaviorPlan) { a.Build = strings.Repeat("0", 64) },
		func(a *behaviorPlan) { a.Source = "other" },
		func(a *behaviorPlan) { a.Roster[1].Ref = a.Roster[0].Ref },
		func(a *behaviorPlan) { a.Roster[1].Unit = a.Roster[0].Unit },
		func(a *behaviorPlan) { a.Roster[1].Unit = a.Roster[0].Task },
		func(a *behaviorPlan) { a.Roster[1].Unit = a.Roster[0].Ref },
		func(a *behaviorPlan) { a.Roster[1].RepeatOf = a.Roster[0].Ref },
		func(a *behaviorPlan) { a.Roster[len(a.Roster)-2].Task = a.Roster[0].Task },
		func(a *behaviorPlan) { a.Roster[len(a.Roster)-1].RepeatOf = a.Roster[len(a.Roster)-1].Ref },
		func(a *behaviorPlan) { a.Roster = make([]behaviorUnit, BehaviorMaxUnits+1) },
	} {
		if _, err := FreezeBehavior(mutate(fn)); !errors.Is(err, ErrBehaviorPlan) {
			t.Fatal("invalid preregistration")
		}
	}
	for _, raw := range [][]byte{
		nil, bytes.Repeat([]byte{' '}, BehaviorMaxBytes+1),
		append(slices.Clone(f.Plan), '1'),
		bytes.Replace(f.Plan, []byte(`"format"`), []byte(`"format":"arbitrary","format"`), 1),
		bytes.Replace(f.Plan, []byte(`"format"`), []byte(`"Format"`), 1),
		bytes.Replace(f.Plan, []byte(`"independent_units_declared": false`), []byte(`"independent_units_declared": null`), 1),
		bytes.Replace(f.Plan, []byte(`"repeat_of": ""`), []byte(`"note": "synthetic"`), 1),
	} {
		if _, err := FreezeBehavior(raw); !errors.Is(err, ErrBehaviorPlan) {
			t.Fatal("noncanonical assignment accepted")
		}
	}
	var d behaviorDataset
	for _, fn := range []func(*behaviorDataset){
		func(d *behaviorDataset) { d.Source = "consented" },
		func(d *behaviorDataset) { d.Plan = behaviorDigest(f.Data) },
		func(d *behaviorDataset) { d.Rows[0].Actions = 201 },
		func(d *behaviorDataset) { d.Rows[0].Elapsed = 3600001 },
		func(d *behaviorDataset) { d.Rows[0].Ref = d.Rows[1].Ref },
		func(d *behaviorDataset) { d.Rows[0].Ref = strings.Repeat("f", 32) },
		func(d *behaviorDataset) { d.Rows[0].Distinct = nil },
		func(d *behaviorDataset) { *d.Rows[0].Retries = d.Rows[0].Actions },
		func(d *behaviorDataset) { d.Rows[0].Status = "withdrawn" },
		func(d *behaviorDataset) { d.Rows[0].Status = "incomplete" },
		func(d *behaviorDataset) { d.Rows[0].Status = "other" },
		func(d *behaviorDataset) { d.Rows = nil },
	} {
		if json.Unmarshal(f.Data, &d) != nil {
			t.Fatal("data")
		}
		fn(&d)
		if _, err := b.Predict(behaviorJSON(t, d), f.Development); !errors.Is(err, ErrBehaviorData) {
			t.Fatal("invalid feature input")
		}
	}
	withdrawn := ""
	for _, r := range p.Decisions {
		if r.Reason == "withdrawn" {
			withdrawn = r.Ref
			break
		}
	}
	var truth behaviorJudgments
	if json.Unmarshal(f.Truth, &truth) != nil {
		t.Fatal("truth")
	}
	truth.Rows = append(truth.Rows, behaviorLabel{Ref: withdrawn, Label: "human"})
	if _, err := b.Score(f.Data, f.Development, p.PredictionsSHA256, func() ([]byte, error) { return behaviorJSON(t, truth), nil }); !errors.Is(err, ErrBehaviorLabels) {
		t.Fatal("label on withdrawn summary")
	}
}

func TestBehaviorIntervalConditions(t *testing.T) {
	f, _, _ := testBehavior(t, "framework")
	for _, scope := range []string{"wilson95_conditional_declared_independent", "suppressed_shared_tasks", "suppressed_dependence_unknown"} {
		var a behaviorPlan
		var d behaviorDataset
		var dev, truth behaviorJudgments
		if json.Unmarshal(f.Plan, &a) != nil || json.Unmarshal(f.Data, &d) != nil || json.Unmarshal(f.Development, &dev) != nil || json.Unmarshal(f.Truth, &truth) != nil {
			t.Fatal("fixtures")
		}
		a.Features = "counts_time"
		a.Source = "consented"
		a.Independent = scope != "suppressed_dependence_unknown"
		if scope == "suppressed_shared_tasks" {
			a.Roster[1].Task = a.Roster[0].Task
		}
		b, err := FreezeBehavior(behaviorJSON(t, a))
		if err != nil {
			t.Fatal(err)
		}
		d.Plan, dev.Plan, truth.Plan = b.register.PlanSHA256, b.register.PlanSHA256, b.register.PlanSHA256
		d.Source, dev.Source, truth.Source = a.Source, a.Source, a.Source
		if _, err := b.Predict(behaviorJSON(t, d), behaviorJSON(t, dev)); !errors.Is(err, ErrBehaviorData) {
			t.Fatal("unexpected task features accepted")
		}
		for i := range d.Rows {
			d.Rows[i].Distinct = nil
			d.Rows[i].Retries = nil
		}
		raw, labels := behaviorJSON(t, d), behaviorJSON(t, dev)
		p, err := b.Predict(raw, labels)
		if err != nil {
			t.Fatal(err)
		}
		truthBytes := behaviorJSON(t, truth)
		s, err := b.ScoreWithTruthPin(raw, labels, p.PredictionsSHA256, behaviorDigest(truthBytes), func() ([]byte, error) { return truthBytes, nil })
		if err != nil || s.IntervalScope != scope || (s.CorrectYield.Wilson95 != nil) != (scope == "wilson95_conditional_declared_independent") || s.EfficacyVerified || !s.TruthCommitmentMatched {
			t.Fatal("unjustified uncertainty claims")
		}
	}
}
