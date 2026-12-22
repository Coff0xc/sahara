package evalcorpus

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundledCorpusLoads(t *testing.T) {
	manifest, samples, err := Load(filepath.Join("..", "..", "eval", "corpus", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != "v1" || len(samples) != 8 {
		t.Fatalf("manifest=%+v samples=%d", manifest, len(samples))
	}
	if manifest.Counts[LabelScript] != 8 || manifest.Counts[LabelLLMAgent] != 0 || manifest.Counts[LabelHuman] != 0 {
		t.Fatalf("counts=%v", manifest.Counts)
	}
	for _, sample := range samples {
		if sample.Label != LabelScript || sample.Source != SourceSynthetic {
			t.Fatalf("seed sample mislabeled: %+v", sample)
		}
	}
}

func TestCorpusRejectsBadLabelsAndDuplicates(t *testing.T) {
	base := Sample{ID: "v1-x-001", Label: LabelScript, Source: SourceLocalCapture,
		Actions: []string{"nmap -sV 10.0.0.1"}}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	badLabel := base
	badLabel.Label = "robot"
	if err := badLabel.Validate(); err != ErrInvalidLabel {
		t.Fatalf("bad label: %v", err)
	}
	badSource := base
	badSource.Source = "friend"
	if err := badSource.Validate(); err != ErrInvalidSource {
		t.Fatalf("bad source: %v", err)
	}
	empty := base
	empty.Actions = nil
	if err := empty.Validate(); err != ErrInvalidSample {
		t.Fatalf("empty actions: %v", err)
	}
	if ValidLabel("human") != true || ValidSource("public-capture") != true {
		t.Fatal("valid values rejected")
	}
}

func TestLabelProvenanceMustBeCompleteAndExplicitlyReviewed(t *testing.T) {
	base := Sample{ID: "capture-001", Label: LabelHuman, Source: SourceLocalCapture,
		CapturedAt: "2026-12-20T00:00:00Z", Scenario: "scenario-a", Actions: []string{"read"}}
	if err := base.Validate(); err != nil {
		t.Fatalf("legacy/unannotated sample should load but remain ineligible for scoring: %v", err)
	}
	partial := base
	partial.LabelBasis = LabelBasisIndependentAdjudication
	if err := partial.Validate(); err != ErrInvalidLabelProvenance {
		t.Fatalf("partial provenance accepted: %v", err)
	}
	complete := base
	complete.LabelBasis = LabelBasisIndependentAdjudication
	complete.LabelerRef = "reviewer-01"
	complete.LabelReviewStatus = LabelReviewVerified
	if err := complete.Validate(); err != nil {
		t.Fatalf("complete verified provenance rejected: %v", err)
	}
	complete.LabelReviewStatus = LabelReviewPending
	if err := complete.Validate(); err != nil {
		t.Fatalf("pending but explicit label provenance should parse: %v", err)
	}
}

func TestHashIsStable(t *testing.T) {
	first, err := Hash([]Sample{{ID: "a-001", Label: LabelHuman, Source: SourcePublic, Actions: []string{"pwd"}}})
	if err != nil {
		t.Fatal(err)
	}
	second, _ := Hash([]Sample{{ID: "a-001", Label: LabelHuman, Source: SourcePublic, Actions: []string{"pwd"}}})
	if first != second || len(first) != 64 {
		t.Fatalf("hash drift: %s vs %s", first, second)
	}
}

func TestSplitMetadataRequiresDisjointGroupsAndManifestCounts(t *testing.T) {
	policy := &SplitPolicy{Method: SplitMethodV1, Seed: "seed-2026", GroupKeys: []string{"operator_ref", "tool_ref", "scenario"}, Weights: map[string]int{SplitTrain: 1, SplitValidation: 1, SplitBlindTest: 1}}
	splits := map[string]int{SplitTrain: 1, SplitValidation: 1, SplitBlindTest: 1}
	groupFor := func(want string, index int) (string, string, string) {
		for candidate := 0; candidate < 100000; candidate++ {
			op := fmt.Sprintf("operator-%s-%d", want, candidate)
			tool := fmt.Sprintf("tool-%s-%d", want, candidate)
			scenario := fmt.Sprintf("scenario-%s-%d", want, candidate)
			got, err := DeterministicSplit(*policy, op, tool, scenario)
			if err == nil && got == want && candidate >= index {
				return op, tool, scenario
			}
		}
		t.Fatalf("could not find deterministic group for %s", want)
		return "", "", ""
	}
	trainOp, trainTool, trainScenario := groupFor(SplitTrain, 0)
	validationOp, validationTool, validationScenario := groupFor(SplitValidation, 1)
	blindOp, blindTool, blindScenario := groupFor(SplitBlindTest, 2)
	samples := []Sample{
		{ID: "split-train-001", Label: LabelScript, Source: SourceLocalCapture, Actions: []string{"scan"}, Split: SplitTrain, OperatorRef: trainOp, ToolRef: trainTool, Scenario: trainScenario},
		{ID: "split-validation-001", Label: LabelScript, Source: SourceLocalCapture, Actions: []string{"scan"}, Split: SplitValidation, OperatorRef: validationOp, ToolRef: validationTool, Scenario: validationScenario},
		{ID: "split-blind-001", Label: LabelScript, Source: SourceLocalCapture, Actions: []string{"scan"}, Split: SplitBlindTest, OperatorRef: blindOp, ToolRef: blindTool, Scenario: blindScenario},
	}
	manifest := Manifest{SplitPolicy: policy, Splits: splits}
	if err := ValidateSplitMetadata(manifest, samples); err != nil {
		t.Fatal(err)
	}
	leaked := append([]Sample(nil), samples...)
	leaked[2].OperatorRef = leaked[0].OperatorRef
	if err := ValidateSplitMetadata(manifest, leaked); err == nil || !strings.Contains(err.Error(), "connected-group") {
		t.Fatalf("operator shared across splits was accepted: %v", err)
	}
	withoutPolicy := samples[:1]
	if err := ValidateSplitMetadata(Manifest{}, withoutPolicy); err == nil || !strings.Contains(err.Error(), "requires split policy") {
		t.Fatalf("unbound split was accepted: %v", err)
	}
}

func TestAssignSplitsKeepsTransitiveGroupsTogetherAndRejectsNUL(t *testing.T) {
	policy := SplitPolicy{Method: SplitMethodV1, Seed: "seed-2026", GroupKeys: []string{"operator_ref", "tool_ref", "scenario"}, Weights: map[string]int{SplitTrain: 1, SplitValidation: 1, SplitBlindTest: 1}}
	samples := []Sample{
		{ID: "group-sample-001", OperatorRef: "operator-a", ToolRef: "tool-a", Scenario: "scenario-a"},
		{ID: "group-sample-002", OperatorRef: "operator-a", ToolRef: "tool-b", Scenario: "scenario-b"},
		{ID: "group-sample-003", OperatorRef: "operator-c", ToolRef: "tool-b", Scenario: "scenario-c"},
	}
	assignments, err := AssignSplits(policy, samples)
	if err != nil {
		t.Fatal(err)
	}
	if assignments[samples[0].ID] != assignments[samples[1].ID] || assignments[samples[1].ID] != assignments[samples[2].ID] {
		t.Fatalf("transitively linked groups split apart: %v", assignments)
	}
	reversed := []Sample{samples[2], samples[1], samples[0]}
	reversedAssignments, err := AssignSplits(policy, reversed)
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range samples {
		if assignments[sample.ID] != reversedAssignments[sample.ID] {
			t.Fatalf("sample order changed split assignment for %s", sample.ID)
		}
	}
	for _, values := range [][3]string{{"operator\x00bad", "tool-a", "scenario-a"}, {"operator-a", "tool\x00bad", "scenario-a"}, {"operator-a", "tool-a", "scenario\x00bad"}} {
		if _, err := DeterministicSplit(policy, values[0], values[1], values[2]); err == nil {
			t.Fatalf("NUL in split group was accepted: %q", values)
		}
	}
}
