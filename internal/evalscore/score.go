// Package evalscore joins predictions to an immutable, versioned behavior
// corpus and reports descriptive task metrics without inventing labels.
package evalscore

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/evalcorpus"
)

const DefaultMinimumClassSupport = 30

// Prediction is one separately produced prediction for one sample and task.
// Keep predictions separate from corpus samples so predictions cannot silently
// become ground truth.
type Prediction struct {
	SampleID string `json:"sample_id"`
	Task     string `json:"task"`
	Label    string `json:"prediction"`
}

type Options struct {
	MinimumClassSupport int
	GeneratedAt         time.Time
}

type Report struct {
	SchemaVersion       int                     `json:"schema_version"`
	CorpusVersion       string                  `json:"corpus_version"`
	CorpusSHA256        string                  `json:"corpus_sha256"`
	GeneratedAt         string                  `json:"generated_at"`
	MinimumClassSupport int                     `json:"minimum_provenance_complete_samples_per_gold_class"`
	ScopeNote           string                  `json:"scope_note"`
	SplitPolicy         *evalcorpus.SplitPolicy `json:"split_policy,omitempty"`
	Splits              map[string]int          `json:"splits,omitempty"`
	Tasks               []TaskReport            `json:"tasks"`
}

type TaskReport struct {
	Task                        string                  `json:"task"`
	Classes                     []string                `json:"classes"`
	PredictionColumns           []string                `json:"prediction_columns"`
	AllCorpusConfusionMatrix    [][]int                 `json:"all_corpus_confusion_matrix"`
	ConfusionMatrix             [][]int                 `json:"eligible_confusion_matrix"`
	GoldSupport                 map[string]int          `json:"all_corpus_gold_support"`
	NonSyntheticSupport         map[string]int          `json:"non_synthetic_gold_support"`
	ProvenanceEligibleSupport   map[string]int          `json:"eligible_provenance_gold_support"`
	IncompleteProvenanceSamples int                     `json:"non_synthetic_samples_missing_label_or_capture_provenance"`
	SplitExcludedSamples        int                     `json:"samples_excluded_by_split"`
	SourceCounts                map[string]int          `json:"source_counts"`
	SplitCounts                 map[string]int          `json:"split_counts"`
	EligibleSplit               string                  `json:"eligible_split,omitempty"`
	AllCorpusScoredSamples      int                     `json:"all_corpus_scored_samples"`
	EligibleScoredSamples       int                     `json:"eligible_scored_samples"`
	ExcludedUnknownGold         int                     `json:"excluded_unknown_gold"`
	UnknownGoldPredictions      map[string]int          `json:"unknown_gold_predictions"`
	Estimable                   bool                    `json:"estimable"`
	Reasons                     []string                `json:"non_estimable_reasons,omitempty"`
	Accuracy                    *Rate                   `json:"accuracy,omitempty"`
	PerClass                    map[string]ClassMetrics `json:"per_class,omitempty"`
}

type ClassMetrics struct {
	TruePositive  int   `json:"true_positive"`
	FalsePositive int   `json:"false_positive"`
	FalseNegative int   `json:"false_negative"`
	TrueNegative  int   `json:"true_negative"`
	Precision     *Rate `json:"precision,omitempty"`
	Recall        *Rate `json:"recall,omitempty"`
	Specificity   *Rate `json:"specificity,omitempty"`
}

type Rate struct {
	Numerator   int        `json:"numerator"`
	Denominator int        `json:"denominator"`
	Estimate    float64    `json:"estimate"`
	Wilson95    Interval95 `json:"wilson_95"`
}

type Interval95 struct {
	Lower float64 `json:"lower"`
	Upper float64 `json:"upper"`
}

type taskSpec struct {
	name    string
	classes []string
	gold    func(evalcorpus.Label) (string, bool)
}

var taskSpecs = []taskSpec{
	{name: "actor_type", classes: []string{"human", "script", "llm-agent"}, gold: func(label evalcorpus.Label) (string, bool) {
		if label == evalcorpus.LabelUnknown {
			return "", false
		}
		return string(label), true
	}},
	{name: "automation", classes: []string{"human", "automated"}, gold: func(label evalcorpus.Label) (string, bool) {
		switch label {
		case evalcorpus.LabelHuman:
			return "human", true
		case evalcorpus.LabelScript, evalcorpus.LabelLLMAgent:
			return "automated", true
		default:
			return "", false
		}
	}},
	{name: "agent_presence", classes: []string{"non-agent", "agent"}, gold: func(label evalcorpus.Label) (string, bool) {
		switch label {
		case evalcorpus.LabelHuman, evalcorpus.LabelScript:
			return "non-agent", true
		case evalcorpus.LabelLLMAgent:
			return "agent", true
		default:
			return "", false
		}
	}},
}

var taskByName = func() map[string]taskSpec {
	result := make(map[string]taskSpec, len(taskSpecs))
	for _, task := range taskSpecs {
		result[task.name] = task
	}
	return result
}()

// ReadPredictions reads strict newline-delimited JSON. Each nonblank line must
// be one object with exactly sample_id, task and prediction fields.
func ReadPredictions(reader io.Reader) ([]Prediction, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 256<<10)
	var predictions []Prediction
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := canonical.ValidateUniqueJSONKeys(line); err != nil {
			return nil, fmt.Errorf("prediction line %d: invalid JSON: %w", lineNumber, err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(line, &fields); err != nil || fields == nil {
			return nil, fmt.Errorf("prediction line %d: expected one JSON object", lineNumber)
		}
		if len(fields) != 3 || fields["sample_id"] == nil || fields["task"] == nil || fields["prediction"] == nil {
			return nil, fmt.Errorf("prediction line %d: fields must be exactly sample_id, task, prediction", lineNumber)
		}
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		var prediction Prediction
		if err := decoder.Decode(&prediction); err != nil {
			return nil, fmt.Errorf("prediction line %d: %w", lineNumber, err)
		}
		if strings.TrimSpace(prediction.SampleID) == "" || strings.TrimSpace(prediction.Task) == "" || strings.TrimSpace(prediction.Label) == "" {
			return nil, fmt.Errorf("prediction line %d: sample_id, task and prediction must be nonempty strings", lineNumber)
		}
		predictions = append(predictions, prediction)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read predictions: %w", err)
	}
	if len(predictions) == 0 {
		return nil, errors.New("prediction input is empty")
	}
	return predictions, nil
}

// Evaluate validates an exact sample/task join before producing any metrics.
func Evaluate(manifest evalcorpus.Manifest, samples []evalcorpus.Sample, predictions []Prediction, options Options) (Report, error) {
	if options.MinimumClassSupport == 0 {
		options.MinimumClassSupport = DefaultMinimumClassSupport
	}
	if options.MinimumClassSupport < 1 {
		return Report{}, errors.New("minimum class support must be at least one")
	}
	if len(samples) == 0 {
		return Report{}, errors.New("corpus has no samples")
	}
	if manifest.SchemaVersion != evalcorpus.SchemaVersion || strings.TrimSpace(manifest.Version) == "" {
		return Report{}, errors.New("corpus manifest version is missing or unsupported")
	}
	if len(manifest.SamplesSHA256) != 64 {
		return Report{}, errors.New("corpus manifest SHA-256 is missing or invalid")
	}
	if _, err := hex.DecodeString(manifest.SamplesSHA256); err != nil {
		return Report{}, errors.New("corpus manifest SHA-256 is missing or invalid")
	}
	corpusHash, err := evalcorpus.Hash(samples)
	if err != nil {
		return Report{}, fmt.Errorf("hash corpus samples: %w", err)
	}
	if corpusHash != manifest.SamplesSHA256 {
		return Report{}, errors.New("corpus samples do not match manifest SHA-256")
	}

	sampleByID := make(map[string]evalcorpus.Sample, len(samples))
	for _, sample := range samples {
		if err := sample.Validate(); err != nil {
			return Report{}, fmt.Errorf("invalid corpus sample %q: %w", sample.ID, err)
		}
		if _, exists := sampleByID[sample.ID]; exists {
			return Report{}, fmt.Errorf("duplicate corpus sample id %q", sample.ID)
		}
		sampleByID[sample.ID] = sample
	}
	if err := evalcorpus.ValidateSplitMetadata(manifest, samples); err != nil {
		return Report{}, fmt.Errorf("invalid corpus split metadata: %w", err)
	}

	joined := make(map[string]map[string]string, len(samples))
	for _, prediction := range predictions {
		_, exists := sampleByID[prediction.SampleID]
		if !exists {
			return Report{}, fmt.Errorf("prediction references unknown sample id %q", prediction.SampleID)
		}
		task, exists := taskByName[prediction.Task]
		if !exists {
			return Report{}, fmt.Errorf("prediction uses unknown task %q", prediction.Task)
		}
		if !validPredictionLabel(task, prediction.Label) {
			return Report{}, fmt.Errorf("invalid prediction label %q for task %q", prediction.Label, prediction.Task)
		}
		if joined[prediction.SampleID] == nil {
			joined[prediction.SampleID] = make(map[string]string, len(taskSpecs))
		}
		if _, exists := joined[prediction.SampleID][prediction.Task]; exists {
			return Report{}, fmt.Errorf("duplicate prediction for sample %q task %q", prediction.SampleID, prediction.Task)
		}
		joined[prediction.SampleID][prediction.Task] = prediction.Label
	}
	for _, sample := range samples {
		for _, task := range taskSpecs {
			if _, exists := joined[sample.ID][task.name]; !exists {
				return Report{}, fmt.Errorf("missing prediction for sample %q task %q", sample.ID, task.name)
			}
		}
	}

	generatedAt := options.GeneratedAt
	if generatedAt.IsZero() {
		generatedAt = time.Now().UTC()
	}
	report := Report{
		SchemaVersion: 1, CorpusVersion: manifest.Version, CorpusSHA256: manifest.SamplesSHA256,
		GeneratedAt:         generatedAt.UTC().Format(time.RFC3339),
		MinimumClassSupport: options.MinimumClassSupport,
		ScopeNote:           "Metrics are computed only from samples with independently documented, verified ground-truth provenance. They are descriptive for this eligible labeled corpus only and do not establish held-out generalization, causal effect, or public-traffic performance. Synthetic provenance is never sufficient for estimability.",
	}
	if manifest.SplitPolicy != nil {
		policy := *manifest.SplitPolicy
		policy.GroupKeys = append([]string(nil), manifest.SplitPolicy.GroupKeys...)
		policy.Weights = make(map[string]int, len(manifest.SplitPolicy.Weights))
		for split, weight := range manifest.SplitPolicy.Weights {
			policy.Weights[split] = weight
		}
		report.SplitPolicy = &policy
		report.Splits = make(map[string]int, len(manifest.Splits))
		for split, count := range manifest.Splits {
			report.Splits[split] = count
		}
	}
	requiredSplit := ""
	if manifest.SplitPolicy != nil {
		requiredSplit = evalcorpus.SplitBlindTest
		report.ScopeNote += " The manifest split policy is enforced; estimates use blind-test rows only."
	}
	for _, task := range taskSpecs {
		report.Tasks = append(report.Tasks, scoreTask(task, samples, joined, options.MinimumClassSupport, requiredSplit))
	}
	return report, nil
}

func validIndependentLabelProvenance(sample evalcorpus.Sample) bool {
	basisValid := sample.LabelBasis == evalcorpus.LabelBasisIndependentAdjudication ||
		sample.LabelBasis == evalcorpus.LabelBasisControlledManifest
	return basisValid && sample.LabelerRef != "" && sample.LabelReviewStatus == evalcorpus.LabelReviewVerified
}

func validPredictionLabel(task taskSpec, label string) bool {
	if label == "unknown" {
		return true
	}
	for _, class := range task.classes {
		if label == class {
			return true
		}
	}
	return false
}

func scoreTask(task taskSpec, samples []evalcorpus.Sample, predictions map[string]map[string]string, minimum int, requiredSplit string) TaskReport {
	columns := append(append([]string(nil), task.classes...), "unknown")
	columnIndex := make(map[string]int, len(columns))
	for index, label := range columns {
		columnIndex[label] = index
	}
	classIndex := make(map[string]int, len(task.classes))
	for index, label := range task.classes {
		classIndex[label] = index
	}
	result := TaskReport{
		Task: task.name, Classes: append([]string(nil), task.classes...),
		PredictionColumns: columns, AllCorpusConfusionMatrix: make([][]int, len(task.classes)), ConfusionMatrix: make([][]int, len(task.classes)),
		GoldSupport:               make(map[string]int, len(task.classes)),
		NonSyntheticSupport:       make(map[string]int, len(task.classes)),
		ProvenanceEligibleSupport: make(map[string]int, len(task.classes)),
		SourceCounts:              make(map[string]int),
		SplitCounts:               make(map[string]int),
		EligibleSplit:             requiredSplit,
		UnknownGoldPredictions:    make(map[string]int),
	}
	for index := range result.ConfusionMatrix {
		result.ConfusionMatrix[index] = make([]int, len(columns))
		result.AllCorpusConfusionMatrix[index] = make([]int, len(columns))
	}

	for _, sample := range samples {
		result.SourceCounts[string(sample.Source)]++
		if sample.Split != "" {
			result.SplitCounts[sample.Split]++
		}
		eligibleSplit := requiredSplit == "" || sample.Split == requiredSplit
		if !eligibleSplit {
			result.SplitExcludedSamples++
		}
		prediction := predictions[sample.ID][task.name]
		gold, known := task.gold(sample.Label)
		if !known {
			result.ExcludedUnknownGold++
			result.UnknownGoldPredictions[prediction]++
			continue
		}
		result.AllCorpusScoredSamples++
		result.GoldSupport[gold]++
		result.AllCorpusConfusionMatrix[classIndex[gold]][columnIndex[prediction]]++
		if sample.Source != evalcorpus.SourceSynthetic {
			result.NonSyntheticSupport[gold]++
			provenanceComplete := sample.CapturedAt != "" && sample.Scenario != "" && validIndependentLabelProvenance(sample)
			if !provenanceComplete {
				result.IncompleteProvenanceSamples++
			}
			if eligibleSplit && provenanceComplete {
				result.ProvenanceEligibleSupport[gold]++
			}
		}
		if sample.Source != evalcorpus.SourceSynthetic && eligibleSplit && sample.CapturedAt != "" && sample.Scenario != "" && validIndependentLabelProvenance(sample) {
			result.EligibleScoredSamples++
			result.ConfusionMatrix[classIndex[gold]][columnIndex[prediction]]++
		}
	}

	for _, class := range task.classes {
		if result.ProvenanceEligibleSupport[class] < minimum {
			result.Reasons = append(result.Reasons, fmt.Sprintf("independently labeled non-synthetic cohort for %s has %d samples; needs at least %d", class, result.ProvenanceEligibleSupport[class], minimum))
		}
	}
	if result.EligibleScoredSamples == 0 {
		if requiredSplit != "" {
			result.Reasons = append(result.Reasons, fmt.Sprintf("no independently labeled eligible %s samples are available", requiredSplit))
		} else {
			result.Reasons = append(result.Reasons, "no independently labeled eligible samples are available")
		}
	}
	if len(result.Reasons) > 0 {
		sort.Strings(result.Reasons)
		return result
	}

	result.Estimable = true
	correct := 0
	for row, values := range result.ConfusionMatrix {
		correct += values[row]
	}
	result.Accuracy = rate(correct, result.EligibleScoredSamples)
	result.PerClass = make(map[string]ClassMetrics, len(task.classes))
	for classIndex, class := range task.classes {
		metrics := ClassMetrics{}
		for row := range result.ConfusionMatrix {
			for column := range result.ConfusionMatrix[row] {
				count := result.ConfusionMatrix[row][column]
				switch {
				case row == classIndex && column == classIndex:
					metrics.TruePositive += count
				case row != classIndex && column == classIndex:
					metrics.FalsePositive += count
				case row == classIndex && column != classIndex:
					metrics.FalseNegative += count
				default:
					metrics.TrueNegative += count
				}
			}
		}
		metrics.Precision = rateIfDefined(metrics.TruePositive, metrics.TruePositive+metrics.FalsePositive)
		metrics.Recall = rate(metrics.TruePositive, metrics.TruePositive+metrics.FalseNegative)
		metrics.Specificity = rate(metrics.TrueNegative, metrics.TrueNegative+metrics.FalsePositive)
		result.PerClass[class] = metrics
	}
	return result
}

func rateIfDefined(success, total int) *Rate {
	if total == 0 {
		return nil
	}
	return rate(success, total)
}

func rate(success, total int) *Rate {
	if total == 0 {
		return nil
	}
	return &Rate{Numerator: success, Denominator: total, Estimate: float64(success) / float64(total), Wilson95: Wilson95(success, total)}
}

// Wilson95 returns a two-sided 95% Wilson score interval for a binomial rate.
func Wilson95(success, total int) Interval95 {
	if total <= 0 || success < 0 || success > total {
		return Interval95{}
	}
	const z = 1.959963984540054
	n := float64(total)
	p := float64(success) / n
	z2 := z * z
	denominator := 1 + z2/n
	center := (p + z2/(2*n)) / denominator
	half := z * math.Sqrt((p*(1-p)+z2/(4*n))/n)
	half /= denominator
	return Interval95{Lower: max(0, center-half), Upper: min(1, center+half)}
}
