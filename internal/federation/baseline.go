// Package federation checks regional rollout metadata. It neither delivers a
// package nor treats operator-supplied review receipts as verified signatures.
package federation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

const Format = "sahara-regional-review-v1"

var (
	ErrInput    = errors.New("invalid regional review")
	idPattern   = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}$")
	hashPattern = regexp.MustCompile("^[a-f0-9]{64}$")
	keyPattern  = regexp.MustCompile("^[a-z][a-z0-9_]*$")
)

// The regional gateway consumes one immutable baseline and an independent
// local policy snapshot. Current versions describe the state before review.
type ReviewInput struct {
	Format   string    `json:"format"`
	Source   string    `json:"source"`
	Baseline Baseline  `json:"baseline"`
	Local    Region    `json:"local"`
	Receipts []Receipt `json:"receipts"`
}

type Baseline struct {
	Tenant         string    `json:"tenant_id"`
	Region         string    `json:"region_id"`
	Gateway        string    `json:"gateway_id"`
	Change         string    `json:"change_id"`
	Revision       int       `json:"revision"`
	Previous       string    `json:"previous_sha256,omitempty"`
	Protocol       int       `json:"protocol"`
	From           time.Time `json:"valid_from"`
	Until          time.Time `json:"expires_at"`
	Approval       string    `json:"approval_ref"`
	Representative string    `json:"representative_site"`
	BatchSize      int       `json:"batch_size"`
	Targets        []Target  `json:"targets"`
}

type Target struct {
	Site      string   `json:"site_id"`
	Residency string   `json:"owner_region"`
	Authority string   `json:"authority_id"`
	Epoch     int      `json:"authority_epoch"`
	Expected  int      `json:"expected_revision"`
	Desired   int      `json:"target_revision"`
	Plan      string   `json:"plan_sha256"`
	Changes   []string `json:"change_types"`
}

type Region struct {
	Tenant   string    `json:"tenant_id"`
	ID       string    `json:"region_id"`
	Gateway  string    `json:"gateway_id"`
	Protocol int       `json:"protocol"`
	Current  int       `json:"accepted_revision"`
	Digest   string    `json:"accepted_sha256,omitempty"`
	Approval string    `json:"approval_ref"`
	From     time.Time `json:"valid_from"`
	Until    time.Time `json:"expires_at"`
	Paused   bool      `json:"paused"`
	Allowed  []string  `json:"allowed_changes"`
	Sites    []Site    `json:"sites"`
}

type Site struct {
	enterprise.Binding
	Authority     string    `json:"authority_id"`
	Epoch         int       `json:"authority_epoch"`
	Lease         time.Time `json:"lease_until"`
	Current       int       `json:"current_revision"`
	Approved      string    `json:"approved_plan_sha256"`
	Approval      string    `json:"approval_ref"`
	Allowed       []string  `json:"allowed_changes"`
	Delivery      string    `json:"delivery"`
	PackageReview string    `json:"package_review_ref,omitempty"`
	Timezone      string    `json:"timezone"`
	Maintenance   []string  `json:"maintenance"`
	LastAttempt   time.Time `json:"last_attempt,omitzero"`
}

// An operator-reviewed receipt must bind the exact baseline, regional and
// site grants, target and local calendar slot originally proposed.
type Receipt struct {
	Site      string    `json:"site_id"`
	Operation string    `json:"operation_id"`
	Issued    time.Time `json:"issued_at"`
	Completed time.Time `json:"completed_at"`
	Result    string    `json:"result"`
	Actual    int       `json:"actual_revision"`
	Plan      string    `json:"actual_plan_sha256"`
	Loaded    bool      `json:"loaded"`
	SelfTest  bool      `json:"self_test"`
	Business  bool      `json:"business_verified"`
}

type Decision struct {
	Site      string `json:"site_id"`
	Batch     int    `json:"batch"`
	Delivery  string `json:"delivery"`
	Current   int    `json:"current_revision"`
	Target    int    `json:"target_revision"`
	Status    string `json:"status"`
	Window    string `json:"window_start_date,omitempty"`
	Operation string `json:"operation_id,omitempty"`
}

type Report struct {
	Format      string     `json:"format"`
	Source      string     `json:"source"`
	Authorized  bool       `json:"field_authorized"`
	AsOf        time.Time  `json:"as_of"`
	Region      string     `json:"region_id"`
	Current     int        `json:"accepted_revision"`
	Target      int        `json:"target_revision"`
	Digest      string     `json:"baseline_sha256"`
	Status      string     `json:"status"`
	Blocker     string     `json:"blocker,omitempty"`
	InputDigest string     `json:"input_sha256"`
	Untargeted  *int       `json:"untargeted_sites,omitempty"`
	Decisions   []Decision `json:"sites"`
}

// Decode uses the project's bounded, duplicate-rejecting decoder. Reject
// case aliases before a later spelling can override an approved value.
func Decode(in io.Reader) (ReviewInput, error) {
	var v ReviewInput
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil || enterprise.Decode(bytes.NewReader(raw), &v) != nil {
		return ReviewInput{}, ErrInput
	}
	var tree any
	if json.Unmarshal(raw, &tree) != nil || !keysValid(tree) {
		return ReviewInput{}, ErrInput
	}
	return v, nil
}

func keysValid(tree any) bool {
	switch x := tree.(type) {
	case nil:
		return false
	case map[string]any:
		// Zero is a legal initial revision and false means not paused.
		// Missing values must not silently acquire those meanings.
		if x["sites"] != nil && (x["accepted_revision"] == nil || x["paused"] == nil) ||
			x["plan_sha256"] != nil && x["expected_revision"] == nil ||
			x["approved_plan_sha256"] != nil && x["current_revision"] == nil {
			return false
		}
		for key, val := range x {
			if !keyPattern.MatchString(key) || !keysValid(val) {
				return false
			}
		}
	case []any:
		for _, val := range x {
			if !keysValid(val) {
				return false
			}
		}
	}
	return true
}

func checksum(input any) (string, error) {
	data, err := canonical.Marshal(input)
	if err != nil {
		return "", ErrInput
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}

func validChanges(names []string) bool {
	if len(names) == 0 {
		return false
	}
	for i, n := range names {
		switch n {
		case "placement", "scenario", "policy":
		default:
			return false
		}
		if slices.Contains(names[:i], n) {
			return false
		}
	}
	return true
}

func validRange(start, end time.Time) bool {
	return !start.IsZero() && start.Before(end) && start.Year() >= 1970 && end.Year() <= 9999
}

func (v ReviewInput) valid() bool {
	b, r := v.Baseline, v.Local
	if v.Format != Format || v.Source != "synthetic" && v.Source != "proposal" || len(b.Targets) < 1 || len(b.Targets) > 512 ||
		len(r.Sites) < 1 || len(r.Sites) > 512 || v.Receipts == nil || len(v.Receipts) > 1024 ||
		b.BatchSize < 1 || b.BatchSize > 512 || b.Protocol < 1 || r.Protocol < 1 || !validRange(b.From, b.Until) || !validRange(r.From, r.Until) ||
		!validChanges(r.Allowed) || r.Current < 0 || b.Revision < 1 ||
		(r.Current == 0 && r.Digest != "" || r.Current > 0 && !hashPattern.MatchString(r.Digest)) ||
		(b.Revision == 1 && b.Previous != "" || b.Revision > 1 && !hashPattern.MatchString(b.Previous)) {
		return false
	}
	for _, id := range []string{b.Tenant, b.Region, b.Gateway, b.Change, b.Representative, b.Approval, r.Tenant, r.ID, r.Gateway, r.Approval} {
		if !idPattern.MatchString(id) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, t := range b.Targets {
		if !idPattern.MatchString(t.Site) || !idPattern.MatchString(t.Residency) || !idPattern.MatchString(t.Authority) || seen[t.Site] ||
			t.Epoch < 1 || t.Expected < 0 || t.Desired <= t.Expected || !hashPattern.MatchString(t.Plan) || !validChanges(t.Changes) {
			return false
		}
		seen[t.Site] = true
	}
	if !seen[b.Representative] {
		return false
	}
	seen = map[string]bool{}
	for _, s := range r.Sites {
		b, err := enterprise.ParseBinding(s.Key())
		if err != nil || b != s.Binding || s.Region != r.ID || s.Tenant != r.Tenant || seen[s.Site] || !idPattern.MatchString(s.Authority) ||
			!idPattern.MatchString(s.Approval) || s.Epoch < 1 || s.Current < 0 || s.Lease.IsZero() || !validChanges(s.Allowed) ||
			!hashPattern.MatchString(s.Approved) || s.Delivery != "online" && s.Delivery != "offline" ||
			s.Delivery == "online" && s.PackageReview != "" {
			return false
		}
		seen[s.Site] = true
	}
	return true
}
