package directoryreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

type Scope struct {
	Registry         operator.Registry
	Issuer, ClientID string
	MaxAge           time.Duration
}

// A Detail is for a local terminal only. It carries no directory attributes.
type Detail struct {
	Row      int
	ID       string
	Revision int
	Reason   string
}

type Report struct {
	Format          string     `json:"format"`
	Status          string     `json:"status"`
	Reason          string     `json:"reason,omitempty"`
	CheckedAt       time.Time  `json:"checked_at"`
	Source          string     `json:"source,omitempty"`
	CapturedAt      *time.Time `json:"captured_at,omitempty"`
	MaxAgeSeconds   int64      `json:"max_age_seconds"`
	DigestMatched   bool       `json:"sha256_matched"`
	ReceiptVerified bool       `json:"receipt_verified,omitempty"`
	Compared        bool       `json:"compared"`
	Rows            int        `json:"rows"`
	ActiveOIDC      int        `json:"active_oidc"`
	InactiveOIDC    int        `json:"inactive_oidc"`
	LocalOnly       int        `json:"local_accounts_out_of_scope"`
	Unambiguous     int        `json:"mapped_active_oidc"`
	Clear           int        `json:"enabled_not_expired"`
	Disabled        int        `json:"disabled"`
	Expired         int        `json:"expired"`
	UnknownStatus   int        `json:"unknown_status"`
	DuplicateRows   int        `json:"duplicate_rows"`
	UnmatchedRows   int        `json:"unmatched_rows"`
	Missing         int        `json:"missing_active_oidc"`
	Details         []Detail   `json:"-"`
	until           time.Time
}

func Unknown(now time.Time, maxAge time.Duration, reason string) Report {
	return Report{Format: Format, Status: "unknown", Reason: reason, CheckedAt: now.UTC(),
		MaxAgeSeconds: int64(maxAge / time.Second)}
}

// Crossings of a freshness or entitlement boundary during the comparison
// require a new observation. Do not publish an apparently clear stale result.
func (r Report) Finish(now time.Time) Report {
	if r.Compared && (now.Before(r.CheckedAt) || !now.Before(r.until)) {
		return Unknown(now, time.Duration(r.MaxAgeSeconds)*time.Second, "time_changed")
	}
	return r
}

func (r *Report) limit(t time.Time) {
	if t.After(r.CheckedAt) && t.Before(r.until) {
		r.until = t
	}
}

// Evaluate only asks the local registry to match subjects explicitly present
// in the scoped snapshot. It cannot distinguish a suspended binding from an
// unknown subject, and deliberately does not infer one from another attribute.
func (s Scope) Evaluate(ctx context.Context, raw []byte, pin string, now time.Time) Report {
	failure := func(reason string) Report { return Unknown(now, s.MaxAge, reason) }
	if ctx.Err() != nil || s.MaxAge < time.Minute || s.MaxAge > 24*time.Hour || s.MaxAge%time.Second != 0 {
		return failure("invalid_scope")
	}
	if len(raw) > MaxInput {
		return failure("invalid_snapshot")
	}
	digest := sha256.Sum256(raw)
	if hex.EncodeToString(digest[:]) != pin {
		return failure("digest_mismatch")
	}
	r := failure("invalid_snapshot")
	r.DigestMatched = true
	snapshot, err := parse(raw)
	if err != nil {
		return r
	}
	captured := snapshot.captured
	r.Rows, r.Source, r.CapturedAt = len(snapshot.entries), snapshot.source, &captured
	r.until = snapshot.captured.Add(s.MaxAge)
	switch {
	case snapshot.issuer != s.Issuer || snapshot.client != s.ClientID:
		r.Reason = "provider_mismatch"
		return r
	case snapshot.captured.After(now):
		r.Reason = "future_snapshot"
		return r
	case !now.Before(r.until):
		r.Reason = "stale_snapshot"
		return r
	}
	all, err := s.Registry.List(ctx, now)
	if err != nil {
		return failure("registry_unavailable")
	}
	active := make(map[string]operator.Account)
	for _, grant := range all {
		switch {
		case grant.Login != operator.OIDC:
			r.LocalOnly++
		case grant.Status == "active":
			active[grant.ID] = grant
			r.ActiveOIDC++
			r.limit(time.Unix(grant.Expires, 0))
		default:
			r.InactiveOIDC++
			if grant.Status == "not_yet_valid" {
				r.limit(time.Unix(grant.Issued, 0))
			}
		}
	}
	objects, subjects := map[uuid.UUID]int{}, map[string]int{}
	for _, e := range snapshot.entries {
		objects[e.object]++
		subjects[e.subject]++
	}
	seen := make(map[string]bool)
	bindings := make(map[string]operator.Account)
	for i, e := range snapshot.entries {
		if ctx.Err() != nil {
			return failure("interrupted")
		}
		local, found := bindings[e.subject]
		if !found {
			account, err := s.Registry.FederatedAccount(ctx, operator.Identity{
				Issuer: s.Issuer, ClientID: s.ClientID, Subject: e.subject,
			}, now)
			if err != nil && !errors.Is(err, operator.ErrInvalid) {
				return failure("registry_unavailable")
			}
			if err == nil && active[account.ID] != account {
				return failure("inputs_changed")
			}
			local = account
			bindings[e.subject] = account
		}
		if local.ID != "" {
			seen[local.ID] = true
		}
		add := func(reason string) {
			r.Details = append(r.Details, Detail{Row: i + 1, ID: local.ID, Revision: local.Revision, Reason: reason})
		}
		if objects[e.object] > 1 || subjects[e.subject] > 1 {
			r.DuplicateRows++
			add("duplicate")
			continue
		}
		if local.ID == "" {
			r.UnmatchedRows++
			add("unmatched")
			continue
		}
		r.Unambiguous++
		r.limit(e.expiration)
		before := len(r.Details)
		if e.enabled == nil || !e.expirationKnown {
			r.UnknownStatus++
			add("unknown_status")
		}
		if e.enabled != nil && !*e.enabled {
			r.Disabled++
			add("disabled")
		}
		if !e.expiration.IsZero() && !now.Before(e.expiration) {
			r.Expired++
			add("expired")
		}
		if len(r.Details) == before {
			r.Clear++
		}
	}
	for _, a := range all {
		if a.Login == operator.OIDC && a.Status == "active" && !seen[a.ID] {
			r.Missing++
			r.Details = append(r.Details, Detail{ID: a.ID, Revision: a.Revision, Reason: "missing"})
		}
	}
	r.Compared = true
	switch {
	case r.ActiveOIDC == 0:
		r.Reason = "no_active_grants"
	case r.DuplicateRows+r.UnmatchedRows+r.UnknownStatus+r.Missing > 0:
		r.Reason = "incomplete"
	case r.Disabled+r.Expired > 0:
		r.Status, r.Reason = "review_required", "status_changed"
	case r.Clear == r.ActiveOIDC && r.Clear == r.Rows:
		r.Status, r.Reason = "matched", ""
	default:
		return failure("inputs_changed")
	}
	return r
}
