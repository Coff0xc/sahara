package federation

import (
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

func summaryUUID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && id == u.String()
}

// Follow the existing SiteSnapshot Ed25519 protocol with a distinct domain.
// Never reinterpret a v1 telemetry envelope as a health/version statement.
func (s Summary) message() ([]byte, error) {
	b, err := enterprise.ParseBinding(s.Key())
	const maxCount = (1<<53 - 1) / 512
	if err != nil || b != s.Binding || !summaryUUID(s.Stream) || !validRange(s.From, s.Until) ||
		s.Generated.Before(s.Until) || s.Heartbeat.IsZero() || s.Heartbeat.After(s.Generated) ||
		s.Revision < 1 || s.Revision > 1024 || (s.Revision == 1 && s.Previous != "") || (s.Revision > 1 && !hashPattern.MatchString(s.Previous)) ||
		s.ActualRevision < 0 || s.TargetRevision < 0 || int64(s.ActualRevision) > 1<<53-1 || int64(s.TargetRevision) > 1<<53-1 ||
		s.Registered < 0 || int64(s.Registered) > maxCount || s.Healthy < 0 || s.Healthy > s.Registered ||
		s.Requests < 0 || s.Requests > maxCount || s.Rejected < 0 || s.Rejected > s.Requests ||
		s.QueueAgeSeconds != nil && (*s.QueueAgeSeconds < 0 || *s.QueueAgeSeconds > 1<<53-1) {
		return nil, ErrSummary
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil, ErrSummary
	}
	return append([]byte("sahara-regional-health-v1\n"), data...), nil
}

func summaryHash(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func (s Summary) Sign(key ed25519.PrivateKey) (SignedSummary, error) {
	if s.QueueAgeSeconds != nil {
		v := *s.QueueAgeSeconds
		s.QueueAgeSeconds = &v
	}
	msg, err := s.message()
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return SignedSummary{}, ErrSummary
	}
	return SignedSummary{Summary: s, Digest: summaryHash(msg), Signature: hex.EncodeToString(ed25519.Sign(key, msg))}, nil
}

func (item SignedSummary) verified(pin analytics.SitePin, now time.Time) bool {
	s := item.Summary
	msg, err := s.message()
	if err != nil || !now.Before(pin.Expires) || !s.Generated.Before(pin.Expires) || s.Generated.After(now.Add(time.Minute)) ||
		!hashPattern.MatchString(pin.PublicKey) || summaryHash(msg) != item.Digest || len(item.Signature) != 2*ed25519.SignatureSize {
		return false
	}
	pub, err := hex.DecodeString(pin.PublicKey)
	if err != nil {
		return false
	}
	sig, err := hex.DecodeString(item.Signature)
	return err == nil && hex.EncodeToString(sig) == item.Signature && ed25519.Verify(ed25519.PublicKey(pub), msg, sig)
}

// Validate every envelope before emitting even the first row. Only a trusted
// pin identifies the lineage. Neither the request nor a restored stream UUID
// can substitute a different enterprise, home region or expected site.
func ReviewSummaries(window SummaryWindow, signed []SignedSummary, trust analytics.Trust, now time.Time) (SummaryReview, error) {
	if now.IsZero() || !validRange(window.From, window.Until) || window.Until.After(now) ||
		len(window.Sites) < 1 || len(window.Sites) > 512 || len(signed) > 1024 || len(trust) == 0 {
		return SummaryReview{}, ErrSummary
	}
	roster := map[string]SummarySite{}
	names := map[string]bool{}
	for _, site := range window.Sites {
		parsed, err := enterprise.ParseBinding(site.Key())
		if err != nil || parsed != site.Binding || site.Tenant != window.Tenant || !summaryUUID(site.Lineage) ||
			site.RetentionDays < 1 || site.RetentionDays > 365 || site.MaxAgeSeconds < 1 || site.MaxAgeSeconds > int64(site.RetentionDays)*86400 ||
			names[site.Site] || roster[site.Lineage].Site != "" {
			return SummaryReview{}, ErrSummary
		}
		roster[site.Lineage], names[site.Site] = site, true
	}
	groups := map[string][]SignedSummary{}
	signers := map[string]string{}
	for _, item := range signed {
		s := item.Summary
		pin, known := trust[s.Stream]
		site, approved := roster[pin.Lineage]
		if !known || !approved || site.Binding != s.Binding || !s.From.Equal(window.From) || !s.Until.Equal(window.Until) ||
			!now.Before(s.Until.AddDate(0, 0, site.RetentionDays)) || !item.verified(pin, now) {
			return SummaryReview{}, ErrSummary
		}
		if prior, ok := signers[pin.PublicKey]; ok && prior != pin.Lineage {
			return SummaryReview{}, ErrSummary
		}
		signers[pin.PublicKey] = pin.Lineage
		groups[pin.Lineage] = append(groups[pin.Lineage], item)
	}
	out := SummaryReview{Tenant: window.Tenant, From: window.From, Until: window.Until, Sites: make([]SummaryRow, 0, len(window.Sites))}
	for _, site := range window.Sites {
		row := SummaryRow{Binding: site.Binding, Status: "missing"}
		if group := groups[site.Lineage]; len(group) > 0 {
			latest, duplicates, ok := latestSummary(group)
			age := time.Duration(site.MaxAgeSeconds) * time.Second
			switch {
			case !ok:
				row.Status = "conflict"
			default:
				out.Duplicates += duplicates
				out.Corrections += latest.Revision - 1
				if now.Sub(latest.Generated) >= age || now.Sub(latest.Heartbeat) >= age {
					row.Status = "stale"
				} else {
					if latest.QueueAgeSeconds != nil {
						v := *latest.QueueAgeSeconds
						latest.QueueAgeSeconds = &v
					}
					row.Status, row.Data = "current", &latest
				}
			}
		}
		out.Sites = append(out.Sites, row)
	}
	return out, nil
}

// Keep all verified aliases for a restored stream so the next correction can
// refer to either signed copy. Equal revision with divergent data, gaps and
// broken correction links require a local review and contribute no numbers.
func latestSummary(group []SignedSummary) (Summary, int, bool) {
	slices.SortFunc(group, func(a, b SignedSummary) int {
		return cmp.Or(cmp.Compare(a.Summary.Revision, b.Summary.Revision), cmp.Compare(a.Digest, b.Digest))
	})
	var current Summary
	aliases := map[string]bool{}
	duplicates := 0
	for _, item := range group {
		s := item.Summary
		if s.Revision == current.Revision {
			s.Stream = current.Stream
			x, _ := json.Marshal(current)
			y, _ := json.Marshal(s)
			if string(x) != string(y) {
				return Summary{}, 0, false
			}
			duplicates++
		} else {
			if s.Revision != current.Revision+1 || current.Revision > 0 && (!aliases[s.Previous] || !s.Generated.After(current.Generated)) {
				return Summary{}, 0, false
			}
			clear(aliases)
			current = s
		}
		aliases[item.Digest] = true
	}
	return current, duplicates, true
}
