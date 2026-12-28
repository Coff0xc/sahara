package analytics

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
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
	if s.Summary.Node != "" || !s.Summary.valid() || s.Operations.Generated.IsZero() || s.Operations.Generated.Before(s.Summary.Until) || s.Tasks == nil {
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

type VerifiedSites struct {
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
	if len(sites) < 2 || len(sites) > 32 {
		return VerifiedSites{}, ErrRange
	}
	summaries := make([]SiteSummary, 0, len(sites))
	seen := map[string]bool{}
	out := VerifiedSites{Operations: map[string]Operations{}, Digests: map[string]string{}, Stale: map[string]bool{}, Tasks: Distribution{}}
	for _, s := range sites {
		id := s.Summary.Site
		pin, ok := trust[id]
		if !ok || !now.Before(pin.Expires) || pin.Lineage == "" || seen[pin.Lineage] || seen[pin.PublicKey] || s.Operations.Generated.After(now.Add(time.Minute)) {
			return VerifiedSites{}, ErrSiteTrust
		}
		pub, err := hex.DecodeString(pin.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize || hex.EncodeToString(pub) != pin.PublicKey {
			return VerifiedSites{}, ErrSiteTrust
		}
		msg, err := s.message()
		if err != nil || hash(msg) != s.Digest {
			return VerifiedSites{}, ErrSiteTrust
		}
		sig, err := hex.DecodeString(s.Signature)
		if err != nil || hex.EncodeToString(sig) != s.Signature || !ed25519.Verify(pub, msg, sig) {
			return VerifiedSites{}, ErrSiteTrust
		}
		seen[pin.Lineage], seen[pin.PublicKey] = true, true
		summaries = append(summaries, s.Summary)
		out.Operations[id] = s.Operations
		out.Digests[id] = s.Digest
		out.Stale[id] = now.Sub(s.Operations.Generated) >= 90*time.Second
		for k, v := range s.Tasks {
			out.Tasks[k] = out.Tasks[k].add(v)
		}
	}
	rollup, err := AggregateSites(summaries)
	if err != nil {
		return VerifiedSites{}, err
	}
	out.SiteRollup = rollup
	out.Scope = "verified_pinned_streams"
	return out, nil
}
