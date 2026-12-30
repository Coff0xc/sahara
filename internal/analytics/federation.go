package analytics

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/google/uuid"
)

var ErrSiteTrust = errors.New("unauthorized, expired or overlapping telemetry sources")

// Operations describes the signed health sample at Generated. Counts do not
// include identifiable node names, policy bodies, staff or fleet IDs.
type Operations struct {
	Generated   time.Time                 `json:"generated_at"`
	Nodes       map[string]int            `json:"nodes"`
	Policies    map[string]int            `json:"policies"`
	Services    map[string]map[string]int `json:"services"`
	Scenarios   map[string]int            `json:"scenarios"`
	Accounts    map[string]int            `json:"service_accounts"`
	RequiresSSO bool                      `json:"operator_sso_required"`
}

func operationsCountsValid(counts map[string]int, allowed ...string) bool {
	for name, count := range counts {
		if !slices.Contains(allowed, name) || count < 0 || int64(count) > 1<<53-1 {
			return false
		}
	}
	return true
}

// Operations maps use only the finite health vocabulary emitted by the site
// topology and account registry. A valid signature cannot authorize an
// arbitrary map key to cross the site's data boundary.
func (o Operations) valid() bool {
	if !operationsCountsValid(o.Nodes, "ready", "reported", "degraded", "revoked") ||
		!operationsCountsValid(o.Policies, "matched", "not_reported", "incomplete_or_mismatched") ||
		!operationsCountsValid(o.Scenarios, "active", "revoked", "cleanup_requested", "cleaned") ||
		!operationsCountsValid(o.Accounts, "active", "revoked", "not_yet_valid", "expired") {
		return false
	}
	services := []string{"http", "ssh", "agent", "mcp"}
	for _, service := range model.EmptyProtocolServices() {
		services = append(services, service.Protocol)
	}
	localModels := model.LocalModelNames()
	services = append(services, localModels[:]...)
	for service, states := range o.Services {
		if !slices.Contains(services, service) || !operationsCountsValid(states, "unknown", "revoked", "stale", "reported", "ready", "degraded", "disabled") {
			return false
		}
	}
	return true
}

type SiteSnapshot struct {
	Summary    SiteSummary  `json:"summary"`
	Tasks      Distribution `json:"by_task_family"`
	Operations Operations   `json:"operations"`
}

type SignedSite struct {
	SiteSnapshot
	Digest    string `json:"sha256"`
	Signature string `json:"signature"`
}

type SitePin struct {
	PublicKey string    `json:"public_key_hex"`
	Lineage   string    `json:"lineage_id"`
	Expires   time.Time `json:"expires_at"`
}

type Trust map[string]SitePin

func ReadTrust(path string) (Trust, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, ErrSiteTrust
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil || len(raw) > 64<<10 || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return nil, ErrSiteTrust
	}
	var trust Trust
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&trust) != nil || dec.Decode(new(any)) != io.EOF || len(trust) == 0 || len(trust) > 256 {
		return nil, ErrSiteTrust
	}
	for stream, pin := range trust {
		id, err := uuid.Parse(stream)
		if err != nil || id == uuid.Nil || id.String() != stream || !digestRE.MatchString(pin.PublicKey) || pin.Expires.IsZero() {
			return nil, ErrSiteTrust
		}
		group, err := uuid.Parse(pin.Lineage)
		if err != nil || group == uuid.Nil || group.String() != pin.Lineage {
			return nil, ErrSiteTrust
		}
	}
	return trust, nil
}

func (s SiteSnapshot) message() ([]byte, error) {
	if s.Summary.Node != "" || !s.Summary.valid() || s.Operations.Generated.IsZero() || s.Operations.Generated.Before(s.Summary.Until) || !s.Operations.valid() || s.Tasks == nil {
		return nil, ErrSiteTrust
	}
	var total TelemetryTotals
	for family, v := range s.Tasks {
		switch family {
		case "job", "other", "restore", "ssh_lifecycle":
		default:
			return nil, ErrSiteTrust
		}
		if (s.Summary.Task != "" && family != s.Summary.Task) || !v.Counts.valid() || v.Counts.totals() != v.Totals || v.Timed < 0 || v.Timed > v.Closures || v.Late < 0 || v.Ahead < 0 || v.Ahead > v.Timed || v.Late > v.Timed-v.Ahead {
			return nil, ErrSiteTrust
		}
		total = total.add(v)
	}
	if total != s.Summary.Totals {
		return nil, ErrSiteTrust
	}
	raw, err := json.Marshal(s)
	return append([]byte("sahara-site-telemetry-v1\n"), raw...), err
}

func (s SiteSnapshot) Sign(key ed25519.PrivateKey) (SignedSite, error) {
	msg, err := s.message()
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return SignedSite{}, ErrSiteTrust
	}
	return SignedSite{s, hash(msg), hex.EncodeToString(ed25519.Sign(key, msg))}, nil
}

type SourceCoverage struct {
	Age        int64     `json:"age_seconds"`
	Expires    time.Time `json:"trust_expires"`
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
	Retained   int64     `json:"stream_retained"`
	High       int64     `json:"stream_high"`
	Missing    int64     `json:"stream_missing"`
	ClockAhead int64     `json:"clock_ahead_seconds"`
	WindowLag  int64     `json:"window_end_to_signature_seconds"`
	Records    int64     `json:"window_records"`
	Timed      int64     `json:"timed_closures"`
	Untimed    int64     `json:"untimed_closures"`
}

// Only input positions and a fixed vocabulary cross the API. Neither a
// registry lookup nor an invalid signature can identify a registered site.
type SiteDiagnosis struct {
	Reason       string   `json:"reason"`
	Entry        int      `json:"entry,omitempty"`
	ComparedWith int      `json:"compared_with,omitempty"`
	Fields       []string `json:"fields,omitempty"`
}

type VerificationTotals struct {
	At        time.Time `json:"as_of"`
	Sites     int       `json:"independent_sites"`
	Stale     int       `json:"stale_operations"`
	Ahead     int       `json:"ahead_operations"`
	NoRecords int       `json:"sites_without_window_records"`
	WithGaps  int       `json:"sites_with_stream_gaps"`
}

type VerifiedSites struct {
	Coverage     map[string]SourceCoverage `json:"coverage_by_site"`
	Verification VerificationTotals        `json:"verification"`
	SiteRollup
	Operations map[string]Operations `json:"operations"`
	Digests    map[string]string     `json:"sha256_by_site"`
	Stale      map[string]bool       `json:"stale_by_site"`
	Tasks      Distribution          `json:"by_task_family"`
}

// Trust comes from an independent, private registry. A restored copy changes
// stream UUID, so both its signing identity and its declared ancestry must be
// disjoint from the rest of this comparison.
func VerifySites(sites []SignedSite, trust Trust, now time.Time) (VerifiedSites, error) {
	v, _, err := ReviewSites(sites, trust, now)
	return v, err
}

func scopeDifferences(a, b Window) []string {
	var fields []string
	for _, pair := range []struct {
		name string
		diff bool
	}{
		{"from", !a.From.Equal(b.From)}, {"until", !a.Until.Equal(b.Until)},
		{"timezone", a.Timezone != b.Timezone}, {"bucket", a.Bucket != b.Bucket},
		{"protocol", a.Protocol != b.Protocol}, {"task_family", a.Task != b.Task}, {"evidence", a.Evidence != b.Evidence},
	} {
		if pair.diff {
			fields = append(fields, pair.name)
		}
	}
	return fields
}

// ReviewSites authorizes the entire set before identifying any related
// files or mismatched reporting fields. Refusal always returns zero totals.
func ReviewSites(sites []SignedSite, trust Trust, now time.Time) (VerifiedSites, *SiteDiagnosis, error) {
	if len(sites) < 2 || len(sites) > 32 {
		return VerifiedSites{}, &SiteDiagnosis{Reason: "source_count"}, ErrRange
	}
	unknown := &SiteDiagnosis{Reason: "unverified_source"}
	expired := false
	for _, s := range sites {
		id := s.Summary.Site
		pin, ok := trust[id]
		if !ok || pin.Lineage == "" {
			return VerifiedSites{}, unknown, ErrSiteTrust
		}
		pub, err := hex.DecodeString(pin.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize || hex.EncodeToString(pub) != pin.PublicKey {
			return VerifiedSites{}, unknown, ErrSiteTrust
		}
		msg, err := s.message()
		if err != nil || hash(msg) != s.Digest {
			return VerifiedSites{}, unknown, ErrSiteTrust
		}
		sig, err := hex.DecodeString(s.Signature)
		if err != nil || hex.EncodeToString(sig) != s.Signature || !ed25519.Verify(pub, msg, sig) {
			return VerifiedSites{}, unknown, ErrSiteTrust
		}
		expired = expired || !now.Before(pin.Expires)
	}
	if expired {
		return VerifiedSites{}, &SiteDiagnosis{Reason: "authorization_expired"}, ErrSiteTrust
	}
	summaries := make([]SiteSummary, 0, len(sites))
	streams, ancestry, signers := map[string]int{}, map[string]int{}, map[string]int{}
	out := VerifiedSites{Coverage: map[string]SourceCoverage{}, Operations: map[string]Operations{}, Digests: map[string]string{}, Stale: map[string]bool{}, Tasks: Distribution{}}
	out.Verification = VerificationTotals{At: now.UTC(), Sites: len(sites)}
	for i, s := range sites {
		id := s.Summary.Site
		pin := trust[id]
		if s.Operations.Generated.After(now.Add(time.Minute)) {
			return VerifiedSites{}, &SiteDiagnosis{Reason: "clock_ahead", Entry: i + 1}, ErrSiteTrust
		}
		if first := streams[id]; first > 0 {
			reason := "same_stream"
			if sites[first-1].Digest == s.Digest {
				reason = "duplicate_snapshot"
			}
			return VerifiedSites{}, &SiteDiagnosis{Reason: reason, Entry: i + 1, ComparedWith: first}, ErrSiteTrust
		}
		if first := ancestry[pin.Lineage]; first > 0 {
			return VerifiedSites{}, &SiteDiagnosis{Reason: "shared_lineage", Entry: i + 1, ComparedWith: first}, ErrSiteTrust
		}
		if first := signers[pin.PublicKey]; first > 0 {
			return VerifiedSites{}, &SiteDiagnosis{Reason: "shared_signer", Entry: i + 1, ComparedWith: first}, ErrSiteTrust
		}
		if fields := scopeDifferences(sites[0].Summary.Window, s.Summary.Window); len(fields) > 0 {
			return VerifiedSites{}, &SiteDiagnosis{Reason: "incompatible_scope", Entry: i + 1, ComparedWith: 1, Fields: fields}, ErrRange
		}
		streams[id], ancestry[pin.Lineage], signers[pin.PublicKey] = i+1, i+1, i+1
		summaries = append(summaries, s.Summary)
		out.Operations[id] = s.Operations
		out.Digests[id] = s.Digest
		age := now.Sub(s.Operations.Generated)
		lag := s.Operations.Generated.Sub(s.Summary.Until)
		totals := s.Summary.Totals
		out.Coverage[id] = SourceCoverage{Age: max(0, int64(age/time.Second)), Expires: pin.Expires, From: s.Summary.From, Until: s.Summary.Until,
			Retained: s.Summary.Retained, High: s.Summary.High, Missing: s.Summary.Missing,
			ClockAhead: max(0, int64((-age+time.Second-1)/time.Second)), WindowLag: int64(lag / time.Second),
			Records: totals.Records, Timed: totals.Timed, Untimed: totals.Closures - totals.Timed}
		out.Stale[id] = age >= 90*time.Second
		if out.Stale[id] {
			out.Verification.Stale++
		}
		if age < 0 {
			out.Verification.Ahead++
		}
		if s.Summary.Missing > 0 {
			out.Verification.WithGaps++
		}
		if totals.Records == 0 {
			out.Verification.NoRecords++
		}
		for k, v := range s.Tasks {
			out.Tasks[k] = out.Tasks[k].add(v)
		}
	}
	rollup, err := AggregateSites(summaries)
	if err != nil {
		return VerifiedSites{}, &SiteDiagnosis{Reason: "incompatible_totals"}, err
	}
	out.SiteRollup = rollup
	out.Scope = "verified_pinned_streams"
	return out, nil, nil
}
