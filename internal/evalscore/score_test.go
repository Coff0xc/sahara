package evalscore

import (
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evalcorpus"
)

func manifestForTest(t *testing.T, samples []evalcorpus.Sample) evalcorpus.Manifest {
	t.Helper()
	hash, err := evalcorpus.Hash(samples)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[evalcorpus.Label]int{}
	for _, sample := range samples {
		counts[sample.Label]++
	}
	return evalcorpus.Manifest{SchemaVersion: evalcorpus.SchemaVersion, Version: "unit-fixture", Counts: counts, SamplesSHA256: hash}
}

func TestBundledSyntheticCorpusIsExplicitlyNonEstimable(t *testing.T) {
	manifest, samples, err := evalcorpus.Load("../../eval/corpus/v1")
	if err != nil {
		t.Fatal(err)
	}
	predictions := make([]Prediction, 0, len(samples)*len(taskSpecs))
	for _, sample := range samples {
		predictions = append(predictions, Prediction{SampleID: sample.ID, Task: "actor_type", Label: "script"})
		predictions = append(predictions, Prediction{SampleID: sample.ID, Task: "automation", Label: "automated"})
		predictions = append(predictions, Prediction{SampleID: sample.ID, Task: "agent_presence", Label: "non-agent"})
	}
	report, err := Evaluate(manifest, samples, predictions, Options{MinimumClassSupport: 1, GeneratedAt: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range report.Tasks {
		if task.Estimable || task.Accuracy != nil || task.PerClass != nil {
			t.Fatalf("synthetic-only task produced an estimate: %+v", task)
		}
		if len(task.Reasons) == 0 {
			t.Fatalf("synthetic-only task has no reason: %+v", task)
		}
	}
	actor := report.Tasks[0]
	if actor.AllCorpusScoredSamples != 8 || actor.EligibleScoredSamples != 0 || actor.GoldSupport["script"] != 8 || actor.NonSyntheticSupport["script"] != 0 {
		t.Fatalf("unexpected synthetic actor cohort: %+v", actor)
	}
	if !strings.Contains(strings.Join(actor.Reasons, " "), "non-synthetic cohort") {
		t.Fatalf("missing provenance reason: %v", actor.Reasons)
	}
}

func TestExactJoinMatrixAndIntervals(t *testing.T) {
	samples := []evalcorpus.Sample{
		{ID: "unit-human-001", Label: evalcorpus.LabelHuman, Source: evalcorpus.SourceLocalCapture, CapturedAt: "2026-12-20T00:00:00Z", Scenario: "unit-fixture", Actions: []string{"read"}, LabelBasis: evalcorpus.LabelBasisIndependentAdjudication, LabelerRef: "test-labeler-01", LabelReviewStatus: evalcorpus.LabelReviewVerified},
		{ID: "unit-script-001", Label: evalcorpus.LabelScript, Source: evalcorpus.SourceLocalCapture, CapturedAt: "2026-12-20T00:00:00Z", Scenario: "unit-fixture", Actions: []string{"scan"}, LabelBasis: evalcorpus.LabelBasisIndependentAdjudication, LabelerRef: "test-labeler-01", LabelReviewStatus: evalcorpus.LabelReviewVerified},
		{ID: "unit-agent-001", Label: evalcorpus.LabelLLMAgent, Source: evalcorpus.SourceLocalCapture, CapturedAt: "2026-12-20T00:00:00Z", Scenario: "unit-fixture", Actions: []string{"tool"}, LabelBasis: evalcorpus.LabelBasisControlledManifest, LabelerRef: "test-labeler-01", LabelReviewStatus: evalcorpus.LabelReviewVerified},
		{ID: "unit-unknown-001", Label: evalcorpus.LabelUnknown, Source: evalcorpus.SourceLocalCapture, CapturedAt: "2026-12-20T00:00:00Z", Scenario: "unit-fixture", Actions: []string{"unclear"}, LabelBasis: evalcorpus.LabelBasisIndependentAdjudication, LabelerRef: "test-labeler-01", LabelReviewStatus: evalcorpus.LabelReviewVerified},
		{ID: "unit-synthetic-extra", Label: evalcorpus.LabelHuman, Source: evalcorpus.SourceSynthetic, Actions: []string{"not a capture"}},
	}
	predictions := []Prediction{
		{SampleID: samples[0].ID, Task: "actor_type", Label: "human"}, {SampleID: samples[0].ID, Task: "automation", Label: "human"}, {SampleID: samples[0].ID, Task: "agent_presence", Label: "non-agent"},
		{SampleID: samples[1].ID, Task: "actor_type", Label: "unknown"}, {SampleID: samples[1].ID, Task: "automation", Label: "automated"}, {SampleID: samples[1].ID, Task: "agent_presence", Label: "non-agent"},
		{SampleID: samples[2].ID, Task: "actor_type", Label: "llm-agent"}, {SampleID: samples[2].ID, Task: "automation", Label: "automated"}, {SampleID: samples[2].ID, Task: "agent_presence", Label: "agent"},
		{SampleID: samples[3].ID, Task: "actor_type", Label: "script"}, {SampleID: samples[3].ID, Task: "automation", Label: "human"}, {SampleID: samples[3].ID, Task: "agent_presence", Label: "agent"},
		{SampleID: samples[4].ID, Task: "actor_type", Label: "llm-agent"}, {SampleID: samples[4].ID, Task: "automation", Label: "automated"}, {SampleID: samples[4].ID, Task: "agent_presence", Label: "agent"},
	}
	report, err := Evaluate(manifestForTest(t, samples), samples, predictions, Options{MinimumClassSupport: 1})
	if err != nil {
		t.Fatal(err)
	}
	actor := report.Tasks[0]
	if !actor.Estimable || actor.EligibleScoredSamples != 3 || actor.AllCorpusScoredSamples != 4 || actor.ExcludedUnknownGold != 1 {
		t.Fatalf("unexpected actor status: %+v", actor)
	}
	if got := actor.ConfusionMatrix; got[0][0] != 1 || got[1][3] != 1 || got[2][2] != 1 {
		t.Fatalf("unknown prediction not retained in matrix: %v", got)
	}
	if got := actor.AllCorpusConfusionMatrix; got[0][2] != 1 || actor.ConfusionMatrix[0][2] != 0 {
		t.Fatalf("unverified synthetic sample leaked into eligible matrix: all=%v eligible=%v", actor.AllCorpusConfusionMatrix, actor.ConfusionMatrix)
	}
	if got := actor.PerClass["llm-agent"].FalsePositive; got != 0 {
		t.Fatalf("unverified synthetic prediction leaked into estimated false positives: %d", got)
	}
	if got := actor.UnknownGoldPredictions["script"]; got != 1 {
		t.Fatalf("unknown gold should be separately counted, got %d", got)
	}
	if actor.Accuracy == nil || actor.Accuracy.Numerator != 2 || actor.Accuracy.Denominator != 3 {
		t.Fatalf("unexpected accuracy: %+v", actor.Accuracy)
	}
	if got := actor.PerClass["script"]; got.FalseNegative != 1 || got.Recall == nil || got.Recall.Numerator != 0 || got.Recall.Denominator != 1 {
		t.Fatalf("unknown prediction should be a missed class prediction: %+v", got)
	}
	if automation := report.Tasks[1]; automation.GoldSupport["human"] != 2 || automation.GoldSupport["automated"] != 2 || automation.ProvenanceEligibleSupport["human"] != 1 || automation.ProvenanceEligibleSupport["automated"] != 2 {
		t.Fatalf("automation label mapping is wrong: %+v", automation.GoldSupport)
	}
	if agents := report.Tasks[2]; agents.GoldSupport["non-agent"] != 3 || agents.GoldSupport["agent"] != 1 || agents.ProvenanceEligibleSupport["non-agent"] != 2 || agents.ProvenanceEligibleSupport["agent"] != 1 {
		t.Fatalf("agent-presence label mapping is wrong: %+v", agents.GoldSupport)
	}
	if interval := Wilson95(50, 100); interval.Lower < 0.4037 || interval.Lower > 0.4040 || interval.Upper < 0.5960 || interval.Upper > 0.5963 {
		t.Fatalf("unexpected Wilson interval for 50/100: %+v", interval)
	}
	insufficient, err := Evaluate(manifestForTest(t, samples), samples, predictions, Options{MinimumClassSupport: 2})
	if err != nil {
		t.Fatal(err)
	}
	if insufficient.Tasks[0].Estimable || insufficient.Tasks[0].Accuracy != nil {
		t.Fatal("cohorts below the configured floor must not emit estimates")
	}
	missingProvenance := append([]evalcorpus.Sample(nil), samples...)
	missingProvenance[0].LabelBasis = ""
	missingProvenance[0].LabelerRef = ""
	missingProvenance[0].LabelReviewStatus = ""
	missingPredictions := append([]Prediction(nil), predictions...)
	manifest := manifestForTest(t, missingProvenance)
	provenanceReport, err := Evaluate(manifest, missingProvenance, missingPredictions, Options{MinimumClassSupport: 1})
	if err != nil {
		t.Fatal(err)
	}
	if provenanceReport.Tasks[0].Estimable || provenanceReport.Tasks[0].IncompleteProvenanceSamples != 1 {
		t.Fatalf("incomplete provenance counted as eligible: %+v", provenanceReport.Tasks[0])
	}
}

func TestEvaluateRequiresManifestHashToMatchSamples(t *testing.T) {
	samples := []evalcorpus.Sample{{ID: "unit-script-001", Label: evalcorpus.LabelScript, Source: evalcorpus.SourceSynthetic, Actions: []string{"scan"}}}
	manifest := manifestForTest(t, samples)
	manifest.SamplesSHA256 = strings.Repeat("0", 64)
	_, err := Evaluate(manifest, samples, []Prediction{
		{SampleID: samples[0].ID, Task: "actor_type", Label: "script"},
		{SampleID: samples[0].ID, Task: "automation", Label: "automated"},
		{SampleID: samples[0].ID, Task: "agent_presence", Label: "non-agent"},
	}, Options{MinimumClassSupport: 1})
	if err == nil || !strings.Contains(err.Error(), "do not match manifest") {
		t.Fatalf("manifest hash mismatch was accepted: %v", err)
	}
}

func TestPredictionValidationRejectsDuplicateMissingUnknownAndInvalidLabels(t *testing.T) {
	samples := []evalcorpus.Sample{{ID: "unit-script-001", Label: evalcorpus.LabelScript, Source: evalcorpus.SourceSynthetic, Actions: []string{"scan"}}}
	base := []Prediction{{SampleID: samples[0].ID, Task: "actor_type", Label: "script"}, {SampleID: samples[0].ID, Task: "automation", Label: "automated"}, {SampleID: samples[0].ID, Task: "agent_presence", Label: "non-agent"}}
	tests := []struct {
		name        string
		predictions []Prediction
		want        string
	}{
		{name: "duplicate", predictions: append(append([]Prediction(nil), base...), base[0]), want: "duplicate prediction"},
		{name: "missing", predictions: base[:2], want: "missing prediction"},
		{name: "unknown sample id", predictions: append(append([]Prediction(nil), base[:2]...), Prediction{SampleID: "not-in-corpus", Task: "agent_presence", Label: "agent"}), want: "unknown sample id"},
		{name: "unknown task", predictions: append(append([]Prediction(nil), base[:2]...), Prediction{SampleID: samples[0].ID, Task: "candidate_model", Label: "unknown"}), want: "unknown task"},
		{name: "invalid task label", predictions: append(append([]Prediction(nil), base[:2]...), Prediction{SampleID: samples[0].ID, Task: "agent_presence", Label: "llm-agent"}), want: "invalid prediction label"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Evaluate(manifestForTest(t, samples), samples, test.predictions, Options{MinimumClassSupport: 1})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error=%v, want substring %q", err, test.want)
			}
		})
	}
}

func TestReadPredictionsRequiresExactStrictNDJSONShape(t *testing.T) {
	invalid := []string{
		"{\"sample_id\":\"sample-001\",\"task\":\"actor_type\",\"prediction\":\"script\",\"extra\":true}",
		"{\"sample_id\":\"sample-001\",\"sample_id\":\"sample-002\",\"task\":\"actor_type\",\"prediction\":\"script\"}",
		"{\"sample_id\":\"sample-001\",\"task\":\"actor_type\",\"prediction\":\"script\"} {}",
	}
	for _, input := range invalid {
		if _, err := ReadPredictions(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted invalid prediction line: %s", input)
		}
	}
	valid := "{\"sample_id\":\"sample-001\",\"task\":\"actor_type\",\"prediction\":\"unknown\"}\n"
	predictions, err := ReadPredictions(strings.NewReader(valid))
	if err != nil || len(predictions) != 1 || predictions[0] != (Prediction{SampleID: "sample-001", Task: "actor_type", Label: "unknown"}) {
		t.Fatalf("valid exact prediction row failed: predictions=%+v err=%v", predictions, err)
	}
}
