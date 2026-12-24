// Package evalcorpus defines the versioned behaviour corpus used to judge AI
// classification later. It stores observations, never labels inferred by the
// system under test.
package evalcorpus

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const SchemaVersion = 1

type Label string

const (
	LabelHuman    Label = "human"
	LabelScript   Label = "script"
	LabelLLMAgent Label = "llm-agent"
	LabelUnknown  Label = "unknown"
)

type Source string

const (
	SourceSynthetic    Source = "synthetic"
	SourceLocalCapture Source = "local-capture"
	SourcePublic       Source = "public-capture"
)

const (
	LabelBasisIndependentAdjudication = "independent-adjudication"
	LabelBasisControlledManifest      = "controlled-runtime-manifest"
	LabelReviewVerified               = "verified"
	LabelReviewPending                = "pending"
	LabelReviewDisputed               = "disputed"
)

const (
	SplitTrain      = "train"
	SplitValidation = "validation"
	SplitBlindTest  = "blind-test"
	SplitSmoke      = "smoke"
	SplitMethodV1   = "deterministic-hash-v1"
)

// Sample is one observed behaviour sequence. Actions are normalised commands or
// request lines, already stripped of credentials; the corpus never stores raw
// passwords or tokens.
type Sample struct {
	ID                string   `json:"id"`
	Label             Label    `json:"label"`
	Source            Source   `json:"source"`
	CapturedAt        string   `json:"captured_at"`
	Scenario          string   `json:"scenario"`
	Protocol          string   `json:"protocol"`
	Actions           []string `json:"actions"`
	Note              string   `json:"note,omitempty"`
	Split             string   `json:"split,omitempty"`
	OperatorRef       string   `json:"operator_ref,omitempty"`
	ToolRef           string   `json:"tool_ref,omitempty"`
	LabelBasis        string   `json:"label_basis,omitempty"`
	LabelerRef        string   `json:"labeler_ref,omitempty"`
	LabelReviewStatus string   `json:"label_review_status,omitempty"`
}

type Manifest struct {
	SchemaVersion int            `json:"schema_version"`
	Version       string         `json:"version"`
	Created       string         `json:"created"`
	Counts        map[Label]int  `json:"counts"`
	Provenance    []string       `json:"provenance"`
	SamplesSHA256 string         `json:"samples_sha256"`
	SplitPolicy   *SplitPolicy   `json:"split_policy,omitempty"`
	Splits        map[string]int `json:"splits,omitempty"`
}

// SplitPolicy records a deterministic, group-disjoint partition for a
// controlled evaluation. Group keys are metadata dimensions, never classifier
// output; keeping them in the manifest makes leakage checks reproducible.
type SplitPolicy struct {
	Method    string         `json:"method"`
	Seed      string         `json:"seed"`
	GroupKeys []string       `json:"group_keys"`
	Weights   map[string]int `json:"weights"`
}

var (
	ErrInvalidLabel           = errors.New("invalid corpus label")
	ErrInvalidSource          = errors.New("invalid corpus source")
	ErrDuplicateID            = errors.New("duplicate corpus sample id")
	ErrInvalidSample          = errors.New("invalid corpus sample")
	ErrInvalidLabelProvenance = errors.New("invalid corpus label provenance")
)

func ValidLabel(value Label) bool {
	switch value {
	case LabelHuman, LabelScript, LabelLLMAgent, LabelUnknown:
		return true
	default:
		return false
	}
}

func ValidSource(value Source) bool {
	switch value {
	case SourceSynthetic, SourceLocalCapture, SourcePublic:
		return true
	default:
		return false
	}
}

func validSplit(value string) bool {
	switch value {
	case SplitTrain, SplitValidation, SplitBlindTest, SplitSmoke:
		return true
	default:
		return false
	}
}

func validOpaqueRef(value string) bool {
	if len(value) < 3 || len(value) > 128 || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) || unicode.IsSpace(character) || character == '/' || character == '\\' {
			return false
		}
	}
	return true
}

func validSplitPolicy(policy SplitPolicy) bool {
	if policy.Method != SplitMethodV1 || !validOpaqueRef(policy.Seed) ||
		len(policy.GroupKeys) != 3 || policy.GroupKeys[0] != "operator_ref" || policy.GroupKeys[1] != "tool_ref" || policy.GroupKeys[2] != "scenario" || len(policy.Weights) != 3 {
		return false
	}
	ordered := []string{SplitTrain, SplitValidation, SplitBlindTest}
	total := 0
	for _, split := range ordered {
		weight := policy.Weights[split]
		if weight < 1 || total > 1_000_000_000-weight {
			return false
		}
		total += weight
	}
	return true
}

func splitForGroups(policy SplitPolicy, groups [3][]string) (string, error) {
	if !validSplitPolicy(policy) {
		return "", errors.New("unsupported or incomplete split policy")
	}
	input := make([]byte, 0, 256)
	appendString := func(value string) {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(value)))
		input = append(input, size[:]...)
		input = append(input, value...)
	}
	appendString(policy.Seed)
	for index, values := range groups {
		appendString(policy.GroupKeys[index])
		var count [4]byte
		binary.BigEndian.PutUint32(count[:], uint32(len(values)))
		input = append(input, count[:]...)
		for _, value := range values {
			appendString(value)
		}
	}
	hash := sha256.Sum256(input)
	total := policy.Weights[SplitTrain] + policy.Weights[SplitValidation] + policy.Weights[SplitBlindTest]
	bucket := binary.BigEndian.Uint64(hash[:8]) % uint64(total)
	start := 0
	for _, split := range []string{SplitTrain, SplitValidation, SplitBlindTest} {
		end := start + policy.Weights[split]
		if int(bucket) >= start && int(bucket) < end {
			return split, nil
		}
		start = end
	}
	return "", errors.New("split assignment failed")
}

// DeterministicSplit assigns an isolated operator/tool/scenario triple. For a
// corpus, use AssignSplits so any linked groups stay in one partition.
func DeterministicSplit(policy SplitPolicy, operatorRef, toolRef, scenario string) (string, error) {
	if !validOpaqueRef(operatorRef) || !validOpaqueRef(toolRef) || !validOpaqueRef(scenario) {
		return "", errors.New("split group metadata is incomplete or invalid")
	}
	return splitForGroups(policy, [3][]string{{operatorRef}, {toolRef}, {scenario}})
}

type splitDimensionValue struct {
	dimension string
	value     string
}

// AssignSplits returns a deterministic partition for each sample while keeping
// every connected operator, tool, or scenario group in one split. A shared
// value in any configured grouping dimension joins the samples transitively.
func AssignSplits(policy SplitPolicy, samples []Sample) (map[string]string, error) {
	if !validSplitPolicy(policy) {
		return nil, errors.New("unsupported or incomplete split policy")
	}
	parent := make([]int, len(samples))
	for index := range parent {
		parent[index] = index
	}
	var find func(int) int
	find = func(index int) int {
		if parent[index] != index {
			parent[index] = find(parent[index])
		}
		return parent[index]
	}
	union := func(left, right int) {
		leftRoot, rightRoot := find(left), find(right)
		if leftRoot != rightRoot {
			parent[rightRoot] = leftRoot
		}
	}

	owners := make(map[splitDimensionValue]int)
	seenIDs := make(map[string]bool, len(samples))
	for index, sample := range samples {
		if strings.TrimSpace(sample.ID) == "" || seenIDs[sample.ID] {
			return nil, ErrDuplicateID
		}
		seenIDs[sample.ID] = true
		values := [3]string{sample.OperatorRef, sample.ToolRef, sample.Scenario}
		for dimension, value := range values {
			if !validOpaqueRef(value) {
				return nil, fmt.Errorf("sample %q has incomplete split group metadata", sample.ID)
			}
			key := splitDimensionValue{dimension: policy.GroupKeys[dimension], value: value}
			if previous, exists := owners[key]; exists {
				union(index, previous)
			} else {
				owners[key] = index
			}
		}
	}

	components := make(map[int][3]map[string]struct{})
	for index, sample := range samples {
		root := find(index)
		values, exists := components[root]
		if !exists {
			for dimension := range values {
				values[dimension] = make(map[string]struct{})
			}
		}
		values[0][sample.OperatorRef] = struct{}{}
		values[1][sample.ToolRef] = struct{}{}
		values[2][sample.Scenario] = struct{}{}
		components[root] = values
	}
	componentSplits := make(map[int]string, len(components))
	for root, component := range components {
		var groups [3][]string
		for dimension, values := range component {
			groups[dimension] = make([]string, 0, len(values))
			for value := range values {
				groups[dimension] = append(groups[dimension], value)
			}
			sort.Strings(groups[dimension])
		}
		split, err := splitForGroups(policy, groups)
		if err != nil {
			return nil, err
		}
		componentSplits[root] = split
	}
	assignments := make(map[string]string, len(samples))
	for index, sample := range samples {
		assignments[sample.ID] = componentSplits[find(index)]
	}
	return assignments, nil
}

// Validate rejects a sample that could not be scored confidently later.
func (value Sample) Validate() error {
	if len(value.ID) < 3 || len(value.ID) > 64 || strings.ContainsAny(value.ID, " \t\r\n/\\") {
		return ErrInvalidSample
	}
	if !ValidLabel(value.Label) {
		return ErrInvalidLabel
	}
	if !ValidSource(value.Source) {
		return ErrInvalidSource
	}
	if len(value.Actions) < 1 || len(value.Actions) > 64 {
		return ErrInvalidSample
	}
	for _, action := range value.Actions {
		if action == "" || len(action) > 256 || !utf8.ValidString(action) || strings.ContainsAny(action, "\x00\r\n") {
			return ErrInvalidSample
		}
	}
	if value.CapturedAt != "" {
		if _, err := time.Parse(time.RFC3339, value.CapturedAt); err != nil {
			return ErrInvalidSample
		}
	}
	if value.Split != "" && !validSplit(value.Split) {
		return ErrInvalidSample
	}
	if (value.OperatorRef != "" && !validOpaqueRef(value.OperatorRef)) || (value.ToolRef != "" && !validOpaqueRef(value.ToolRef)) {
		return ErrInvalidSample
	}
	if value.LabelBasis == "" && value.LabelerRef == "" && value.LabelReviewStatus == "" {
		return nil
	}
	if (value.LabelBasis != LabelBasisIndependentAdjudication && value.LabelBasis != LabelBasisControlledManifest) ||
		len(value.LabelerRef) < 3 || len(value.LabelerRef) > 128 || strings.TrimSpace(value.LabelerRef) != value.LabelerRef ||
		strings.ContainsAny(value.LabelerRef, " \t\r\n") ||
		(value.LabelReviewStatus != LabelReviewVerified && value.LabelReviewStatus != LabelReviewPending && value.LabelReviewStatus != LabelReviewDisputed) {
		return ErrInvalidLabelProvenance
	}
	return nil
}

// ValidateSplitMetadata checks that an optional split policy is complete and
// that connected operator/tool/scenario groups never cross partitions.
// Without a policy, split fields must be absent so an unverified partition
// cannot silently influence metrics.
func ValidateSplitMetadata(manifest Manifest, samples []Sample) error {
	if manifest.SplitPolicy == nil {
		if len(manifest.Splits) != 0 {
			return errors.New("split counts require split policy")
		}
		for _, sample := range samples {
			if sample.Split != "" {
				return errors.New("sample split requires split policy")
			}
		}
		return nil
	}
	policy := manifest.SplitPolicy
	if !validSplitPolicy(*policy) {
		return errors.New("unsupported or incomplete split policy")
	}
	if len(manifest.Splits) == 0 {
		return errors.New("split policy requires split counts")
	}
	assignments, err := AssignSplits(*policy, samples)
	if err != nil {
		return err
	}
	counts := make(map[string]int, len(manifest.Splits))
	for _, sample := range samples {
		if !validSplit(sample.Split) || sample.Split == SplitSmoke {
			return fmt.Errorf("sample %q has invalid controlled split", sample.ID)
		}
		expected := assignments[sample.ID]
		if expected != sample.Split {
			return fmt.Errorf("sample %q split %s does not match connected-group assignment %s", sample.ID, sample.Split, expected)
		}
		counts[sample.Split]++
	}
	if len(counts) != len(manifest.Splits) {
		return errors.New("manifest split counts mismatch")
	}
	for split, count := range manifest.Splits {
		if !validSplit(split) || split == SplitSmoke || count < 1 || counts[split] != count {
			return fmt.Errorf("manifest split count mismatch for %s", split)
		}
	}
	return nil
}

func Hash(samples []Sample) (string, error) {
	if samples == nil {
		sum := sha256.Sum256([]byte("null"))
		return hex.EncodeToString(sum[:]), nil
	}
	hasher := sha256.New()
	_, _ = hasher.Write([]byte{'['})
	for index, sample := range samples {
		if index != 0 {
			_, _ = hasher.Write([]byte{','})
		}
		encoded, err := json.Marshal(sample)
		if err != nil {
			return "", err
		}
		_, _ = hasher.Write(encoded)
	}
	_, _ = hasher.Write([]byte{']'})
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func decodeCorpusJSON(raw []byte, destination any) error {
	if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("corpus JSON has trailing content")
		}
		return err
	}
	return nil
}

func validateManifest(manifest Manifest) error {
	if manifest.SchemaVersion != SchemaVersion || strings.TrimSpace(manifest.Version) == "" {
		return errors.New("corpus manifest version is missing or unsupported")
	}
	if _, err := time.Parse(time.RFC3339, manifest.Created); err != nil {
		return errors.New("corpus manifest creation time is invalid")
	}
	if len(manifest.SamplesSHA256) != sha256.Size*2 || strings.ToLower(manifest.SamplesSHA256) != manifest.SamplesSHA256 {
		return errors.New("corpus manifest SHA-256 is missing or invalid")
	}
	if _, err := hex.DecodeString(manifest.SamplesSHA256); err != nil {
		return errors.New("corpus manifest SHA-256 is missing or invalid")
	}
	labels := []Label{LabelHuman, LabelScript, LabelLLMAgent, LabelUnknown}
	if len(manifest.Counts) != len(labels) {
		return errors.New("corpus manifest label counts are incomplete")
	}
	for _, label := range labels {
		count, exists := manifest.Counts[label]
		if !exists || count < 0 {
			return fmt.Errorf("corpus manifest count for %s is missing or invalid", label)
		}
	}
	for label := range manifest.Counts {
		if !ValidLabel(label) {
			return fmt.Errorf("corpus manifest has unknown label count %q", label)
		}
	}
	return nil
}

// LoadSamplesForHash validates the sample file without enforcing the manifest's
// current hash, counts, or split totals. It is only for regenerating those
// manifest fields after an intentional corpus edit.
func LoadSamplesForHash(dir string) ([]Sample, error) {
	samples, err := loadSamples(filepath.Join(dir, "samples.jsonl"))
	if err != nil {
		return nil, err
	}
	if len(samples) == 0 {
		return nil, errors.New("corpus contains no samples")
	}
	return samples, nil
}

func loadSamples(path string) ([]Sample, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	seen := map[string]bool{}
	samples := []Sample{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256<<10)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var sample Sample
		if err := decodeCorpusJSON([]byte(line), &sample); err != nil {
			return nil, err
		}
		if err := sample.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", sample.ID, err)
		}
		if seen[sample.ID] {
			return nil, ErrDuplicateID
		}
		seen[sample.ID] = true
		samples = append(samples, sample)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return samples, nil
}

// Load reads a versioned directory: manifest.json + samples.jsonl.
func Load(dir string) (Manifest, []Sample, error) {
	var manifest Manifest
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return manifest, nil, err
	}
	if len(raw) > 1<<20 {
		return manifest, nil, errors.New("corpus manifest exceeds size limit")
	}
	if err := decodeCorpusJSON(raw, &manifest); err != nil {
		return manifest, nil, err
	}
	if err := validateManifest(manifest); err != nil {
		return manifest, nil, err
	}
	samples, err := loadSamples(filepath.Join(dir, "samples.jsonl"))
	if err != nil {
		return manifest, nil, err
	}
	counts := map[Label]int{}
	for _, sample := range samples {
		counts[sample.Label]++
	}
	if len(samples) == 0 {
		return manifest, nil, errors.New("corpus contains no samples")
	}
	for label, want := range manifest.Counts {
		if counts[label] != want {
			return manifest, nil, fmt.Errorf("manifest count mismatch for %s: %d != %d", label, counts[label], want)
		}
	}
	if err := ValidateSplitMetadata(manifest, samples); err != nil {
		return manifest, nil, err
	}
	hash, err := Hash(samples)
	if err != nil {
		return manifest, nil, err
	}
	if manifest.SamplesSHA256 != "" && manifest.SamplesSHA256 != hash {
		return manifest, nil, errors.New("corpus hash mismatch")
	}
	return manifest, samples, nil
}
