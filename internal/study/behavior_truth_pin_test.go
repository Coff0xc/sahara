package study

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// The generated data is a synthetic contract fixture throughout this test.
// The declared-consent schema branch is exercised only to test its admission
// requirement; it does not represent a real consented participant cohort.
func declaredBehaviorContractFixture(t *testing.T) (*BehaviorExperiment, []byte, []byte, []byte, *BehaviorPredictions) {
	t.Helper()
	fixture, err := BehaviorExample("family")
	if err != nil {
		t.Fatal(err)
	}
	var plan behaviorPlan
	var data behaviorDataset
	var development, truth behaviorJudgments
	if json.Unmarshal(fixture.Plan, &plan) != nil || json.Unmarshal(fixture.Data, &data) != nil || json.Unmarshal(fixture.Development, &development) != nil || json.Unmarshal(fixture.Truth, &truth) != nil {
		t.Fatal("synthetic contract fixture")
	}
	plan.Source = "consented"
	plan.Independent = false
	experiment, err := FreezeBehavior(behaviorJSON(t, plan))
	if err != nil {
		t.Fatal(err)
	}
	data.Source, development.Source, truth.Source = plan.Source, plan.Source, plan.Source
	data.Plan, development.Plan, truth.Plan = experiment.register.PlanSHA256, experiment.register.PlanSHA256, experiment.register.PlanSHA256
	observations, labels, frozenTruth := behaviorJSON(t, data), behaviorJSON(t, development), behaviorJSON(t, truth)
	predictions, err := experiment.Predict(observations, labels)
	if err != nil {
		t.Fatal(err)
	}
	return experiment, observations, labels, frozenTruth, predictions
}

func TestBehaviorDeclaredStudyRequiresFrozenTruth(t *testing.T) {
	experiment, data, labels, truth, predictions := declaredBehaviorContractFixture(t)
	reads := 0
	report, err := experiment.Score(data, labels, predictions.PredictionsSHA256, func() ([]byte, error) {
		reads++
		return truth, nil
	})
	if !errors.Is(err, ErrBehaviorPin) || reads != 0 || report != nil {
		t.Fatalf("missing independently frozen truth accepted: report_exists=%t truth_reads=%d", report != nil, reads)
	}
	truthPin := behaviorDigest(truth)
	report, err = experiment.ScoreWithTruthPin(data, labels, predictions.PredictionsSHA256, truthPin, func() ([]byte, error) {
		reads++
		return truth, nil
	})
	if err != nil || reads != 1 || report == nil || !report.TruthCommitmentMatched || report.TruthSHA256 != truthPin || report.EfficacyVerified || report.Register.ExternallyVerified {
		t.Fatal("exact synthetic contract truth did not reconcile without claiming external evidence", err)
	}
	checkBehaviorCounts(t, report)
	for _, input := range []struct {
		predictionPin, truthPin string
	}{
		{strings.Repeat("a", 64), truthPin},
		{predictions.PredictionsSHA256, strings.Repeat("0", 64)},
		{predictions.PredictionsSHA256, "invalid"},
	} {
		report, err := experiment.ScoreWithTruthPin(data, labels, input.predictionPin, input.truthPin, func() ([]byte, error) {
			reads++
			return truth, nil
		})
		if !errors.Is(err, ErrBehaviorPin) || report != nil || reads != 1 {
			t.Fatal("unverified frozen input opened test truth", err, reads)
		}
	}
	// Even a byte change preserving the same parsed labels must fail the
	// independent file commitment, without a score or modified denominator.
	changed := append(bytes.Clone(truth), '\n')
	report, err = experiment.ScoreWithTruthPin(data, labels, predictions.PredictionsSHA256, truthPin, func() ([]byte, error) {
		reads++
		return changed, nil
	})
	if !errors.Is(err, ErrBehaviorPin) || report != nil || reads != 2 {
		t.Fatal("changed independently fixed truth produced a score", err, reads)
	}
}

func TestBehaviorFixtureRetainsExplicitUnpinnedCompatibility(t *testing.T) {
	fixture, experiment, predictions := testBehavior(t, "actor")
	loader := func() ([]byte, error) { return fixture.Truth, nil }
	unpinned, err := experiment.Score(fixture.Data, fixture.Development, predictions.PredictionsSHA256, loader)
	if err != nil || unpinned.TruthCommitmentMatched || unpinned.EfficacyVerified {
		t.Fatal("historical unpinned fixture semantics changed", err)
	}
	pinned, err := experiment.ScoreWithTruthPin(fixture.Data, fixture.Development, predictions.PredictionsSHA256, behaviorDigest(fixture.Truth), loader)
	if err != nil || !pinned.TruthCommitmentMatched || pinned.EfficacyVerified || pinned.Register.Source != "fixture" || pinned.TruthSHA256 != unpinned.TruthSHA256 {
		t.Fatal("pinned fixture synthesized external evidence", err)
	}
	pinned.TruthCommitmentMatched = false
	if !bytes.Equal(behaviorJSON(t, pinned), behaviorJSON(t, unpinned)) {
		t.Fatal("truth pin changed known, unknown or excluded fixture denominators")
	}
}
