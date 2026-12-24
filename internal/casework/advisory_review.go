package casework

import (
	"encoding/hex"
	"regexp"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const (
	AdvisoryHistoryVersion = "sahara-advisory-history-v1"
	MaxAdvisoryReviews     = 32
)

var advisorySourceRef = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,63}$`)

type AdvisoryCatalog struct {
	Source     string     `json:"source"`
	SourceRef  string     `json:"source_ref"`
	Version    string     `json:"catalog_version"`
	Published  time.Time  `json:"published_at"`
	Advisories []Advisory `json:"advisories"`
}

type AdvisoryProvenance struct {
	Source    string    `json:"source"`
	SourceRef string    `json:"source_ref"`
	Version   string    `json:"catalog_version"`
	Published time.Time `json:"published_at"`
	Digest    string    `json:"catalog_sha256"`
}

type AdvisoryReviewInput struct {
	Operation string           `json:"operation_id"`
	Expected  *int             `json:"expected_revision"`
	Action    string           `json:"action"`
	Catalog   *AdvisoryCatalog `json:"catalog,omitempty"`
	Target    string           `json:"target_id,omitempty"`
	Reason    string           `json:"reason,omitempty"`
}

type AdvisoryEvidence struct {
	Event     string `json:"event_id"`
	Observed  int64  `json:"observed_unix_ms,omitempty"`
	Retention string `json:"retention"`
	Excerpt   string `json:"excerpt"`
}

type AdvisoryReview struct {
	ID            string              `json:"operation_id"`
	Revision      int                 `json:"revision"`
	Action        string              `json:"action"`
	Recorded      time.Time           `json:"recorded_at"`
	Target        string              `json:"target_id,omitempty"`
	Reason        string              `json:"reason,omitempty"`
	Result        *AdvisoryResult     `json:"result,omitempty"`
	Provenance    *AdvisoryProvenance `json:"provenance,omitempty"`
	Evidence      []AdvisoryEvidence  `json:"evidence"`
	FirstObserved int64               `json:"first_observed_unix_ms,omitempty"`
	Publication   string              `json:"publication_relation,omitempty"`
}

type AdvisoryConclusion struct {
	ID             string `json:"finding_id"`
	Classification string `json:"classification"`
	RetractedBy    string `json:"retracted_by,omitempty"`
}

type AdvisoryHistory struct {
	Version     string             `json:"version"`
	Original    AdvisoryGroup      `json:"original"`
	Revision    int                `json:"revision"`
	Current     AdvisoryConclusion `json:"current"`
	Evidence    []AdvisoryEvidence `json:"current_evidence"`
	Reviews     []AdvisoryReview   `json:"reviews"`
	Retractions map[string]string  `json:"retractions"`
}

func ValidSampleID(id string) bool {
	if len(id) != 64 {
		return false
	}
	raw, err := hex.DecodeString(id)
	return err == nil && hex.EncodeToString(raw) == id
}

func (input AdvisoryReviewInput) Valid() bool {
	if !ValidID(input.Operation) || input.Expected == nil || *input.Expected < 0 || *input.Expected > MaxAdvisoryReviews {
		return false
	}
	switch input.Action {
	case "reevaluate":
		if input.Catalog == nil || input.Target != "" || input.Reason != "" {
			return false
		}
		catalog := input.Catalog
		return slices.Contains([]string{"vendor", "cve", "ghsa", "kev"}, catalog.Source) &&
			advisorySourceRef.MatchString(catalog.SourceRef) &&
			versionToken.MatchString(catalog.Version) && !catalog.Published.Before(time.Unix(0, 0))
	case "retract":
		return input.Catalog == nil && (ValidID(input.Target) || ValidSampleID(input.Target)) &&
			slices.Contains([]string{"advisory_withdrawn", "analyst_correction", "insufficient_evidence"}, input.Reason)
	default:
		return false
	}
}

// CheckAdvisoryCatalog preserves the previously recorded inventory and assigns
// a stable identity to the new source revision and normalized catalog.
func CheckAdvisoryCatalog(fact InventoryFact, catalog AdvisoryCatalog) (AdvisoryResult, AdvisoryProvenance, string, error) {
	result, err := MatchAdvisories(AdvisoryInput{Fact: fact, CatalogVersion: catalog.Version, Advisories: catalog.Advisories})
	if err != nil {
		return AdvisoryResult{}, AdvisoryProvenance{}, "", err
	}
	provenance := AdvisoryProvenance{Source: catalog.Source, SourceRef: catalog.SourceRef, Version: catalog.Version,
		Published: catalog.Published.UTC(), Digest: result.Digest}
	raw, err := canonical.Marshal([]any{provenance.Source, provenance.SourceRef, provenance.Version,
		provenance.Published.Format(time.RFC3339Nano), provenance.Digest, result.Version})
	if err != nil {
		return AdvisoryResult{}, AdvisoryProvenance{}, "", err
	}
	return result, provenance, digest(raw), nil
}

func AdvisoryPublication(evidence []AdvisoryEvidence, published time.Time) (int64, string) {
	var first int64
	unknown := false
	for _, event := range evidence {
		if event.Observed == 0 {
			unknown = true
		} else if first == 0 || event.Observed < first {
			first = event.Observed
		}
	}
	switch {
	case first == 0:
		return first, "unknown"
	case first < published.UnixMilli():
		return first, "observed_before_publication"
	case unknown:
		return first, "unknown"
	default:
		return first, "observed_at_or_after_publication"
	}
}
