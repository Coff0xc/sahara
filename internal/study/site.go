package study

import (
	"errors"
	"regexp"
)

var sha256Pattern = regexp.MustCompile("^[0-9a-f]{64}$")

// SiteEvidence is only read from the embedded verifier's output. Operators
// supply the original reviewed bundle, never an editable pass/fail summary.
type SiteEvidence struct {
	Version      int                   `json:"version"`
	Scope        string                `json:"scope"`
	Site         string                `json:"site"`
	Commit       string                `json:"commit"`
	BinarySHA256 string                `json:"binary_sha256"`
	Schema       int                   `json:"schema"`
	Status       string                `json:"status"`
	Checks       map[string]FieldCheck `json:"checks"`
}

type FieldCheck struct {
	Status         string   `json:"status"`
	ManifestSHA256 *string  `json:"manifest_sha256"`
	Pending        []string `json:"pending"`
	Violations     []string `json:"violations"`
	BurstCount     int      `json:"burst_count,omitempty"`
	P99MS          *int     `json:"p99_ms,omitempty"`
	Queued         int      `json:"queued,omitempty"`
	RTOMS          int64    `json:"rto_ms,omitempty"`
	ActiveMS       int64    `json:"active_recovery_ms,omitempty"`
}

func (s SiteEvidence) validate(plan Plan, policy CutoverPolicy) error {
	if s.Version != 1 || s.Scope != "site" || s.Site != plan.Environment || s.Commit != plan.Build ||
		!sha256Pattern.MatchString(s.BinarySHA256) || s.BinarySHA256 != policy.BinarySHA256 || s.Schema != 22 || len(s.Checks) != 3 {
		return errors.New("site verification does not match candidate, schema, site or required scenarios")
	}
	overall := "verified"
	for _, name := range []string{"independent_storage", "power_loss", "production_wan"} {
		check := s.Checks[name]
		switch check.Status {
		case "verified":
			if check.ManifestSHA256 == nil || !sha256Pattern.MatchString(*check.ManifestSHA256) ||
				len(check.Pending)+len(check.Violations) != 0 || check.BurstCount != 10500 || check.P99MS == nil ||
				*check.P99MS < 0 || *check.P99MS > 500 || check.Queued < 10000 ||
				check.ActiveMS <= 0 || check.RTOMS <= 60000 || check.RTOMS > 900000 || check.RTOMS-check.ActiveMS < 60000 {
				return errors.New("inconsistent verified site measurements")
			}
		case "pending":
			if overall != "failed" {
				overall = "pending"
			}
		case "failed":
			overall = "failed"
		default:
			return errors.New("missing or invalid site scenario")
		}
	}
	if s.Status != overall {
		return errors.New("site conclusion disagrees with scenario outcomes")
	}
	return nil
}
