package casework

import (
	"errors"
	"github.com/Coff0xc/sahara/internal/canonical"
	"regexp"
	"slices"
	"strings"
)

const MaxShadowSamples = 32

type ShadowSample struct {
	CaseID   string `json:"case_id"`
	Expected string `json:"expected"`
}

type ShadowObservation struct {
	CaseID   string  `json:"case_id"`
	Revision int     `json:"revision"`
	Expected string  `json:"expected"`
	Finding  Finding `json:"finding"`
}

type ShadowResult struct {
	Version       string              `json:"version"`
	Observations  []ShadowObservation `json:"observations"`
	TruePositive  int                 `json:"true_positive"`
	TrueNegative  int                 `json:"true_negative"`
	FalsePositive int                 `json:"false_positive"`
	FalseNegative int                 `json:"false_negative"`
	Insufficient  int                 `json:"insufficient_evidence"`
}

func ValidShadowSamples(samples []ShadowSample) bool {
	if len(samples) == 0 || len(samples) > MaxShadowSamples {
		return false
	}
	seen := make(map[string]bool, len(samples))
	for _, sample := range samples {
		if !ValidID(sample.CaseID) || seen[sample.CaseID] ||
			(sample.Expected != "positive" && sample.Expected != "benign") {
			return false
		}
		seen[sample.CaseID] = true
	}
	return true
}

func (result *ShadowResult) Record(sample ShadowSample, snapshot Snapshot) {
	finding := snapshot.Findings[0]
	result.Observations = append(result.Observations, ShadowObservation{CaseID: sample.CaseID,
		Revision: snapshot.Case.Revision, Expected: sample.Expected, Finding: finding})
	switch {
	case finding.Result == "insufficient_evidence":
		result.Insufficient++
	case finding.Result == "matched" && sample.Expected == "positive":
		result.TruePositive++
	case finding.Result == "matched":
		result.FalsePositive++
	case sample.Expected == "benign":
		result.TrueNegative++
	default:
		result.FalseNegative++
	}
}

const AdvisoryRuleVersion = "advisory-inventory-v1"

var (
	ErrAdvisoryInput = errors.New("invalid advisory inventory")
	productToken     = regexp.MustCompile(`^[a-z0-9][a-z0-9_./-]{0,79}$`)
	versionToken     = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+~-]{0,63}$`)
	advisoryToken    = regexp.MustCompile(`^(CVE-[0-9]{4}-[0-9]{4,}|GHSA-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4})$`)
)

type AdvisoryInput struct {
	CatalogVersion string        `json:"catalog_version"`
	Fact           InventoryFact `json:"fact"`
	Advisories     []Advisory    `json:"advisories"`
}

type InventoryFact struct {
	Product  string `json:"product"`
	Version  string `json:"version"`
	Behavior string `json:"behavior"`
}

type Advisory struct {
	ID       string   `json:"advisory_id"`
	Product  string   `json:"product"`
	Versions []string `json:"affected_versions"`
	Behavior string   `json:"behavior"`
}

type AdvisoryCandidate struct {
	ID     string `json:"advisory_id"`
	Result string `json:"result"`
	Reason string `json:"reason"`
}

type AdvisoryResult struct {
	Digest         string              `json:"catalog_sha256"`
	Version        string              `json:"version"`
	CatalogVersion string              `json:"catalog_version"`
	Classification string              `json:"classification"`
	Candidates     []AdvisoryCandidate `json:"candidates"`
}

func validBehavior(behavior string) bool {
	return slices.Contains([]string{"read_only", "permission_denied", "unexpected_state_change", "availability_loss"}, behavior)
}

// MatchAdvisories compares operator-supplied inventory to a frozen, curated
// list. It consumes only inert identifiers and exact versions.
func MatchAdvisories(input AdvisoryInput) (AdvisoryResult, error) {
	fact := input.Fact
	if !versionToken.MatchString(input.CatalogVersion) || !productToken.MatchString(fact.Product) ||
		(fact.Version != "" && !versionToken.MatchString(fact.Version)) ||
		(fact.Behavior != "" && !validBehavior(fact.Behavior)) || len(input.Advisories) > 128 {
		return AdvisoryResult{}, ErrAdvisoryInput
	}
	result := AdvisoryResult{Version: AdvisoryRuleVersion, CatalogVersion: input.CatalogVersion,
		Classification: "unclassified", Candidates: []AdvisoryCandidate{}}
	seen := make(map[string]bool)
	for _, advisory := range input.Advisories {
		if len(advisory.ID) > 32 || !advisoryToken.MatchString(advisory.ID) || !productToken.MatchString(advisory.Product) ||
			!validBehavior(advisory.Behavior) || len(advisory.Versions) == 0 || len(advisory.Versions) > 32 {
			return AdvisoryResult{}, ErrAdvisoryInput
		}
		key := advisory.ID + ":" + advisory.Product
		if seen[key] {
			return AdvisoryResult{}, ErrAdvisoryInput
		}
		seen[key] = true
		for _, version := range advisory.Versions {
			if !versionToken.MatchString(version) {
				return AdvisoryResult{}, ErrAdvisoryInput
			}
		}
		if advisory.Product != fact.Product {
			continue
		}
		candidate := AdvisoryCandidate{ID: advisory.ID, Result: "counterexample", Reason: "version_not_listed"}
		switch {
		case fact.Version == "" || fact.Behavior == "":
			candidate.Result, candidate.Reason = "insufficient_evidence", "inventory_fact_missing"
			result.Classification = "insufficient_evidence"
		case !slices.Contains(advisory.Versions, fact.Version):
		case advisory.Behavior != fact.Behavior:
			candidate.Reason = "behavior_differs"
		default:
			candidate.Result, candidate.Reason = "known_advisory_candidate", "exact_inventory_and_behavior"
			result.Classification = "known_advisory_candidate"
		}
		result.Candidates = append(result.Candidates, candidate)
	}
	slices.SortFunc(result.Candidates, func(a, b AdvisoryCandidate) int {
		return strings.Compare(a.ID, b.ID)
	})
	advisories := slices.Clone(input.Advisories)
	for index := range advisories {
		advisories[index].Versions = slices.Clone(advisories[index].Versions)
		slices.Sort(advisories[index].Versions)
		advisories[index].Versions = slices.Compact(advisories[index].Versions)
	}
	slices.SortFunc(advisories, func(a, b Advisory) int {
		return strings.Compare(a.ID+":"+a.Product, b.ID+":"+b.Product)
	})
	raw, err := canonical.Marshal(advisories)
	if err != nil {
		return AdvisoryResult{}, err
	}
	result.Digest = digest(raw)
	if fact.Version == "" || fact.Behavior == "" {
		result.Classification = "insufficient_evidence"
	}
	return result, nil
}

type AdvisoryGroup struct {
	ID     string         `json:"sample_id"`
	Fact   InventoryFact  `json:"fact"`
	Result AdvisoryResult `json:"result"`
	First  int64          `json:"first_unix_ms"`
	Last   int64          `json:"last_unix_ms"`
	Events []string       `json:"event_ids"`
}

func AdvisorySampleID(fact InventoryFact, result AdvisoryResult) (string, error) {
	raw, err := canonical.Marshal([]any{fact, result.Version, result.CatalogVersion, result.Digest})
	if err != nil {
		return "", err
	}
	return digest(raw), nil
}
