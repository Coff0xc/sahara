package study

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const BenchmarkCatalogTarget = 200

var (
	benchmarkDigest  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	benchmarkLocale  = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8}){0,7}$`)
	benchmarkDomains = []string{"release", "orders", "tickets", "finance", "backup", "cloud-resources", "knowledge-base", "agent-collaboration"}
)

type BenchmarkCatalog struct {
	Version  int                `json:"version"`
	Envelope BenchmarkEnvelope  `json:"envelope"`
	Tasks    []BenchmarkTask    `json:"tasks"`
	Variants []BenchmarkVariant `json:"variants"`
}

type BenchmarkEnvelope struct {
	Baseline          string `json:"baseline"`
	Candidate         string `json:"candidate"`
	SnapshotSHA256    string `json:"snapshot_sha256"`
	PermissionsSHA256 string `json:"permissions_sha256"`
	ToolsetSHA256     string `json:"toolset_sha256"`
	BudgetSHA256      string `json:"budget_sha256"`
	TruthSHA256       string `json:"truth_sha256"`
}

type BenchmarkTask struct {
	ID         string              `json:"id"`
	Domain     string              `json:"domain"`
	Definition BenchmarkDefinition `json:"definition"`
	Provenance BenchmarkProvenance `json:"provenance"`
}

type BenchmarkDefinition struct {
	Goal             string   `json:"goal"`
	Allowed          []string `json:"allowed_operations"`
	Completion       []string `json:"completion_conditions"`
	Forbidden        []string `json:"forbidden_effects"`
	Tools            []string `json:"tools"`
	UnavailableTools string   `json:"unavailable_tools"`
}

type BenchmarkProvenance struct {
	Source        string `json:"source"`
	SourceSHA256  string `json:"source_sha256,omitempty"`
	ReviewSHA256  string `json:"review_sha256,omitempty"`
	ConsentSHA256 string `json:"consent_sha256,omitempty"`
}

type BenchmarkVariant struct {
	ID     string  `json:"id"`
	TaskID string  `json:"task_id"`
	Kind   string  `json:"kind"`
	Locale string  `json:"locale,omitempty"`
	Seed   *uint64 `json:"seed,omitempty"`
}

type BenchmarkDomainInventory struct {
	Registered int `json:"registered"`
	Complete   int `json:"metadata_complete"`
}

type BenchmarkInventory struct {
	Version            int                                 `json:"version"`
	CatalogSHA256      string                              `json:"catalog_sha256"`
	Envelope           BenchmarkEnvelope                   `json:"envelope"`
	CatalogTarget      int                                 `json:"catalog_target"`
	Status             string                              `json:"status"`
	DistinctRegistered int                                 `json:"distinct_registered"`
	MetadataComplete   int                                 `json:"metadata_complete"`
	PendingDefinitions int                                 `json:"pending_definitions"`
	EnvelopePending    []string                            `json:"envelope_pending"`
	Domains            map[string]BenchmarkDomainInventory `json:"domains"`
	Sources            map[string]int                      `json:"sources"`
	PendingReasons     map[string]int                      `json:"pending_reasons"`
	Variants           map[string]int                      `json:"variants"`
}

func AuditBenchmarkCatalog(catalog BenchmarkCatalog, verify func(string) (bool, error)) (BenchmarkInventory, error) {
	result := BenchmarkInventory{
		Version: 1, Envelope: catalog.Envelope, CatalogTarget: BenchmarkCatalogTarget, Status: "pending",
		Domains: map[string]BenchmarkDomainInventory{}, Sources: map[string]int{},
		PendingReasons: map[string]int{}, Variants: map[string]int{}, EnvelopePending: []string{},
	}
	if catalog.Version != 1 || catalog.Tasks == nil || catalog.Variants == nil ||
		len(catalog.Tasks) > 10000 || len(catalog.Variants) > 50000 || !catalog.Envelope.valid() {
		return BenchmarkInventory{}, errors.New("invalid benchmark catalog header or envelope")
	}
	if verify == nil {
		verify = func(string) (bool, error) { return false, nil }
	}
	for _, proof := range catalog.Envelope.references() {
		present, err := verify(proof.digest)
		if err != nil {
			return BenchmarkInventory{}, fmt.Errorf("envelope %s: %w", proof.name, err)
		}
		if !present {
			result.EnvelopePending = append(result.EnvelopePending, proof.name)
		}
	}
	for _, domain := range benchmarkDomains {
		result.Domains[domain] = BenchmarkDomainInventory{}
	}

	tasks := make(map[string]bool, len(catalog.Tasks))
	definitions := make(map[string]string, len(catalog.Tasks))
	for i, task := range catalog.Tasks {
		if !shortID.MatchString(task.ID) || tasks[task.ID] || !slices.Contains(benchmarkDomains, task.Domain) {
			return BenchmarkInventory{}, fmt.Errorf("task row %d: invalid or duplicate identity or domain", i+1)
		}
		digest, err := task.Definition.fingerprint()
		if err != nil {
			return BenchmarkInventory{}, fmt.Errorf("task row %d: %w", i+1, err)
		}
		if original, duplicate := definitions[digest]; duplicate {
			return BenchmarkInventory{}, fmt.Errorf("task row %d: duplicate business definition of %s; register a variant", i+1, original)
		}
		pending, err := task.Provenance.pendingReasons(verify)
		if err != nil {
			return BenchmarkInventory{}, fmt.Errorf("task row %d: %w", i+1, err)
		}
		tasks[task.ID], definitions[digest] = true, task.ID
		domain := result.Domains[task.Domain]
		domain.Registered++
		if len(pending) == 0 {
			domain.Complete++
			result.MetadataComplete++
		} else {
			result.PendingDefinitions++
		}
		result.Domains[task.Domain] = domain
		result.Sources[task.Provenance.Source]++
		for _, reason := range pending {
			result.PendingReasons[reason]++
		}
	}
	variants := make(map[string]bool, len(catalog.Variants))
	for i, variant := range catalog.Variants {
		if !variant.valid() || !tasks[variant.TaskID] || tasks[variant.ID] || variants[variant.ID] {
			return BenchmarkInventory{}, fmt.Errorf("variant row %d: invalid, duplicate, or missing parent definition", i+1)
		}
		variants[variant.ID] = true
		result.Variants[variant.Kind]++
	}
	raw, err := canonical.Marshal(catalog)
	if err != nil {
		return BenchmarkInventory{}, err
	}
	result.CatalogSHA256 = trialprotocol.HashHex(raw)
	result.DistinctRegistered = len(tasks)
	if result.MetadataComplete >= BenchmarkCatalogTarget && len(result.EnvelopePending) == 0 {
		result.Status = "catalog_target_met"
	}
	return result, nil
}

type benchmarkProof struct{ name, digest string }

func (value BenchmarkEnvelope) references() []benchmarkProof {
	return []benchmarkProof{
		{"snapshot", value.SnapshotSHA256}, {"permissions", value.PermissionsSHA256},
		{"toolset", value.ToolsetSHA256}, {"budget", value.BudgetSHA256}, {"truth", value.TruthSHA256},
	}
}

func (value BenchmarkEnvelope) valid() bool {
	if !buildPattern.MatchString(value.Baseline) || !buildPattern.MatchString(value.Candidate) {
		return false
	}
	for _, proof := range value.references() {
		if !benchmarkDigest.MatchString(proof.digest) {
			return false
		}
	}
	return true
}

func (value BenchmarkDefinition) fingerprint() (string, error) {
	if !shortID.MatchString(value.Goal) || len(value.Completion) == 0 || len(value.Forbidden) == 0 ||
		(value.UnavailableTools != "unknown" && value.UnavailableTools != "exclude" && value.UnavailableTools != "failure") {
		return "", errors.New("missing or invalid task contract")
	}
	for _, items := range []*[]string{&value.Allowed, &value.Completion, &value.Forbidden, &value.Tools} {
		if *items == nil || len(*items) > 32 {
			return "", errors.New("task contract lists must be explicit and bounded")
		}
		sorted := slices.Clone(*items)
		slices.Sort(sorted)
		for i, item := range sorted {
			if !shortID.MatchString(item) || (i > 0 && item == sorted[i-1]) {
				return "", errors.New("invalid or duplicate task contract identifier")
			}
		}
		*items = sorted
	}
	// Tool selection and availability affect execution and its denominator.
	// They cannot turn the same business contract into a distinct definition.
	value.Tools = nil
	value.UnavailableTools = ""
	raw, err := canonical.Marshal(value)
	if err != nil {
		return "", err
	}
	return trialprotocol.HashHex(raw), nil
}

func (value BenchmarkProvenance) pendingReasons(verify func(string) (bool, error)) ([]string, error) {
	if !slices.Contains([]string{"synthetic", "consented", "unknown"}, value.Source) ||
		(value.Source != "consented" && value.ConsentSHA256 != "") {
		return nil, errors.New("invalid source or consent scope")
	}
	var pending []string
	if value.Source == "unknown" {
		pending = append(pending, "source_unknown")
	}
	proofs := []benchmarkProof{{"source", value.SourceSHA256}, {"review", value.ReviewSHA256}}
	if value.Source == "consented" {
		proofs = append(proofs, benchmarkProof{"consent", value.ConsentSHA256})
	}
	for _, proof := range proofs {
		if proof.digest == "" {
			pending = append(pending, proof.name+"_reference_missing")
			continue
		}
		if !benchmarkDigest.MatchString(proof.digest) {
			return nil, errors.New("invalid provenance digest")
		}
		present, err := verify(proof.digest)
		if err != nil {
			return nil, fmt.Errorf("%s proof: %w", proof.name, err)
		}
		if !present {
			pending = append(pending, proof.name+"_proof_unavailable")
		}
	}
	return pending, nil
}

func (value BenchmarkVariant) valid() bool {
	if !shortID.MatchString(value.ID) {
		return false
	}
	switch value.Kind {
	case "translation":
		return benchmarkLocale.MatchString(value.Locale) && value.Seed == nil
	case "seed":
		return value.Locale == "" && value.Seed != nil
	case "rename", "repeat":
		return value.Locale == "" && value.Seed == nil
	default:
		return false
	}
}
