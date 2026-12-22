package evalscore

import (
	"fmt"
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

func TestSplitPolicyScoresBlindTestOnly(t *testing.T) {
	policy := &evalcorpus.SplitPolicy{Method: evalcorpus.SplitMethodV1, Seed: "seed-2026", GroupKeys: []string{"operator_ref", "tool_ref", "scenario"}, Weights: map[string]int{evalcorpus.SplitTrain: 1, evalcorpus.SplitValidation: 1, evalcorpus.SplitBlindTest: 1}}
	splitCounts := map[string]int{evalcorpus.SplitTrain: 5, evalcorpus.SplitBlindTest: 3}
	groupFor := func(want string, index int) (string, string, string) {
		for candidate := 0; candidate < 100000; candidate++ {
			op := fmt.Sprintf("op-%s-%d", want, candidate)
			tool := fmt.Sprintf("tool-%s-%d", want, candidate)
			scenario := fmt.Sprintf("scenario-%s-%d", want, candidate)
			got, err := evalcorpus.DeterministicSplit(*policy, op, tool, scenario)
			if err == nil && got == want && candidate >= index {
				return op, tool, scenario
			}
		}
		t.Fatalf("could not find deterministic group for %s", want)
		return "", "", ""
	}
	makeSample := func(id string, label evalcorpus.Label, split, operator, tool, scenario string) evalcorpus.Sample {
		return evalcorpus.Sample{ID: id, Label: label, Source: evalcorpus.SourceLocalCapture, CapturedAt: "2026-12-20T00:00:00Z", Scenario: scenario, Actions: []string{"observe"}, Split: split, OperatorRef: operator, ToolRef: tool, LabelBasis: evalcorpus.LabelBasisIndependentAdjudication, LabelerRef: "reviewer-01", LabelReviewStatus: evalcorpus.LabelReviewVerified}
	}
	trainHumanOp, trainHumanTool, trainHumanScenario := groupFor(evalcorpus.SplitTrain, 0)
	trainScriptOp, trainScriptTool, trainScriptScenario := groupFor(evalcorpus.SplitTrain, 1)
	trainAgentOp, trainAgentTool, trainAgentScenario := groupFor(evalcorpus.SplitTrain, 2)
	trainSyntheticOp, trainSyntheticTool, trainSyntheticScenario := groupFor(evalcorpus.SplitTrain, 6)
	trainUnknownOp, trainUnknownTool, trainUnknownScenario := groupFor(evalcorpus.SplitTrain, 7)
	blindHumanOp, blindHumanTool, blindHumanScenario := groupFor(evalcorpus.SplitBlindTest, 3)
	blindScriptOp, blindScriptTool, blindScriptScenario := groupFor(evalcorpus.SplitBlindTest, 4)
	blindAgentOp, blindAgentTool, blindAgentScenario := groupFor(evalcorpus.SplitBlindTest, 5)
	samples := []evalcorpus.Sample{
		makeSample("split-train-human", evalcorpus.LabelHuman, evalcorpus.SplitTrain, trainHumanOp, trainHumanTool, trainHumanScenario),
		makeSample("split-train-script", evalcorpus.LabelScript, evalcorpus.SplitTrain, trainScriptOp, trainScriptTool, trainScriptScenario),
		makeSample("split-train-agent", evalcorpus.LabelLLMAgent, evalcorpus.SplitTrain, trainAgentOp, trainAgentTool, trainAgentScenario),
		makeSample("split-blind-human", evalcorpus.LabelHuman, evalcorpus.SplitBlindTest, blindHumanOp, blindHumanTool, blindHumanScenario),
		makeSample("split-blind-script", evalcorpus.LabelScript, evalcorpus.SplitBlindTest, blindScriptOp, blindScriptTool, blindScriptScenario),
		makeSample("split-blind-agent", evalcorpus.LabelLLMAgent, evalcorpus.SplitBlindTest, blindAgentOp, blindAgentTool, blindAgentScenario),
	}
	synthetic := makeSample("split-train-synthetic", evalcorpus.LabelScript, evalcorpus.SplitTrain, trainSyntheticOp, trainSyntheticTool, trainSyntheticScenario)
	synthetic.Source = evalcorpus.SourceSynthetic
	unknown := makeSample("split-train-unknown", evalcorpus.LabelUnknown, evalcorpus.SplitTrain, trainUnknownOp, trainUnknownTool, trainUnknownScenario)
	samples = append(samples, synthetic, unknown)
	hash, err := evalcorpus.Hash(samples)
	if err != nil {
		t.Fatal(err)
	}
	manifest := evalcorpus.Manifest{SchemaVersion: evalcorpus.SchemaVersion, Version: "split-fixture", SamplesSHA256: hash, SplitPolicy: policy, Splits: splitCounts}
	counts := map[evalcorpus.Label]int{}
	for _, sample := range samples {
		counts[sample.Label]++
	}
	manifest.Counts = counts
	predictions := make([]Prediction, 0, len(samples)*len(taskSpecs))
	for _, sample := range samples {
		actor := "human"
		automation := "human"
		presence := "non-agent"
		if sample.Label == evalcorpus.LabelScript {
			actor, automation = "script", "automated"
		}
		if sample.Label == evalcorpus.LabelLLMAgent {
			actor, automation, presence = "llm-agent", "automated", "agent"
		}
		if sample.Split == evalcorpus.SplitTrain {
			actor, automation, presence = "unknown", "unknown", "unknown"
		}
		predictions = append(predictions, Prediction{SampleID: sample.ID, Task: "actor_type", Label: actor}, Prediction{SampleID: sample.ID, Task: "automation", Label: automation}, Prediction{SampleID: sample.ID, Task: "agent_presence", Label: presence})
	}
	report, err := Evaluate(manifest, samples, predictions, Options{MinimumClassSupport: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range report.Tasks {
		if !task.Estimable || task.EligibleSplit != evalcorpus.SplitBlindTest || task.EligibleScoredSamples != 3 || task.AllCorpusScoredSamples != 7 || task.SplitExcludedSamples != 5 || task.ExcludedUnknownGold != 1 || task.IncompleteProvenanceSamples != 0 || task.Accuracy == nil || task.Accuracy.Numerator != 3 {
			t.Fatalf("split leakage or missing blind-test scoring for %s: %+v", task.Task, task)
		}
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
