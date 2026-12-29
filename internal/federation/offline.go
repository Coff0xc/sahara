package federation

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
)

const OfflineFormat = "sahara-offline-drill-v1"

var ErrOffline = errors.New("invalid offline checkpoint or step")

// Grant is the intersection supplied by the local authority. It does not
// authorize an install, extend a node's cache or grant a second writer lease.
type OfflineGrant struct {
	Home           enterprise.Binding `json:"scope"`
	Authority      string             `json:"authority_id"`
	Epoch          int                `json:"authority_epoch"`
	Lease          time.Time          `json:"lease_until"`
	Revision       int                `json:"revision"`
	Baseline       string             `json:"baseline_sha256"`
	Approval       string             `json:"approval_ref"`
	Confirmed      time.Time          `json:"confirmed_at"`
	Until          time.Time          `json:"expires_at"`
	OfflineSeconds int64              `json:"offline_seconds"`
	SettleSeconds  int64              `json:"settle_seconds"`
	MinimumFree    int64              `json:"minimum_free_bytes"`
	Capacity       int                `json:"queue_capacity"`
	Alerts         bool               `json:"local_alerts"`
}

// A gate is a decision from the trusted gateway, not a newer deployment. A
// change of epoch, baseline or grant requires independent reconciliation.
type OfflineGate struct {
	Home        enterprise.Binding `json:"scope"`
	Authority   string             `json:"authority_id"`
	Epoch       int                `json:"authority_epoch"`
	Revision    int                `json:"revision"`
	Baseline    string             `json:"baseline_sha256"`
	Revocations string             `json:"revocations"`
}

// Only references to approved regional summaries and receipts are journaled.
// The referenced content remains with its original evidence owner.
type OfflineItem struct {
	Sequence int64  `json:"sequence"`
	Kind     string `json:"kind"`
	Digest   string `json:"sha256"`
}

type OfflineStep struct {
	Index   int64                `json:"step"`
	At      time.Time            `json:"at"`
	Link    string               `json:"link"`
	Clock   string               `json:"clock"`
	Free    int64                `json:"free_bytes"`
	Revoke  bool                 `json:"emergency_stop,omitempty"`
	Gate    *OfflineGate         `json:"gateway_check,omitempty"`
	Enqueue *OfflineItem         `json:"enqueue,omitempty"`
	Ack     *OfflineItem         `json:"ack,omitempty"`
	Cache   *model.PolicyReceipt `json:"policy_receipt,omitempty"`
	CacheAt time.Time            `json:"cache_saved_at,omitzero"`
	Restart bool                 `json:"restart,omitempty"`
}

type OfflineDrill struct {
	Format string        `json:"format"`
	Source string        `json:"source"`
	Grant  OfflineGrant  `json:"grant"`
	Steps  []OfflineStep `json:"steps"`
}

func DecodeOffline(in io.Reader) (OfflineDrill, error) {
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	var v OfflineDrill
	var tree any
	if err != nil || enterprise.Decode(bytes.NewReader(raw), &v) != nil || json.Unmarshal(raw, &tree) != nil || !keysValid(tree) ||
		v.Format != OfflineFormat || v.Source != "synthetic" || !v.Grant.valid() || len(v.Steps) == 0 || len(v.Steps) > 4096 {
		return OfflineDrill{}, ErrOffline
	}
	for _, step := range v.Steps {
		if !step.valid() {
			return OfflineDrill{}, ErrOffline
		}
	}
	return v, nil
}

func (g OfflineGrant) valid() bool {
	b, err := enterprise.ParseBinding(g.Home.Key())
	return err == nil && b == g.Home && idPattern.MatchString(g.Authority) && g.Epoch > 0 && g.Revision > 0 &&
		hashPattern.MatchString(g.Baseline) && idPattern.MatchString(g.Approval) && validRange(g.Confirmed, g.Until) &&
		validRange(g.Confirmed, g.Lease) && g.OfflineSeconds > 0 && g.OfflineSeconds <= 365*86400 &&
		g.SettleSeconds > 0 && g.SettleSeconds <= 86400 && g.MinimumFree > 0 && g.Capacity > 0 && g.Capacity <= 2048
}

func (s OfflineStep) valid() bool {
	if s.Index < 1 || s.At.Year() < 1970 || s.At.Year() > 9999 || s.Free < 0 || (s.Clock != "trusted" && s.Clock != "unavailable") {
		return false
	}
	switch s.Link {
	case "online", "hq_lost", "region_lost", "center_lost":
	default:
		return false
	}
	for _, item := range []*OfflineItem{s.Ack, s.Enqueue} {
		if item != nil && (item.Sequence < 1 || !hashPattern.MatchString(item.Digest) || item.Kind != "summary" && item.Kind != "receipt") {
			return false
		}
	}
	return true
}

// Step results are evidence for the drill. There is no executable action or
// original queue payload in them.
type OfflineResult struct {
	Next      *OfflineItem `json:"next,omitempty"`
	Index     int64        `json:"step"`
	At        time.Time    `json:"at"`
	Link      string       `json:"link"`
	Phase     string       `json:"phase"`
	Reason    string       `json:"reason,omitempty"`
	Revision  int          `json:"revision"`
	Cursor    int64        `json:"ack_cursor"`
	Pending   int          `json:"pending"`
	Alerts    bool         `json:"local_alerts_allowed"`
	CacheMode string       `json:"cache_mode,omitempty"`
	Restart   bool         `json:"reloaded"`
}

// The previous successful validation is only reusable within the current
// process. Reopening the journal always clears validation and settling time.
type offlineState struct {
	NeedsCheck bool          `json:"requires_confirmation"`
	Format     string        `json:"format"`
	Grant      OfflineGrant  `json:"grant"`
	Index      int64         `json:"step"`
	LastDigest string        `json:"last_step_sha256"`
	Trusted    time.Time     `json:"last_trusted"`
	Contact    time.Time     `json:"last_confirmed"`
	Link       string        `json:"link"`
	Revoked    bool          `json:"revoked"`
	Synced     bool          `json:"synced"`
	EmptySince time.Time     `json:"empty_since,omitzero"`
	LastAck    OfflineItem   `json:"last_ack"`
	Pending    []OfflineItem `json:"pending"`
}

func (s *offlineState) pause() {
	s.Synced = false
	s.EmptySince = time.Time{}
}

func (s *offlineState) apply(in OfflineStep, actualFree int64) (OfflineResult, error) {
	g := s.Grant
	out := OfflineResult{Index: in.Index, At: in.At.UTC(), Link: in.Link, Revision: g.Revision,
		Cursor: s.LastAck.Sequence, Pending: len(s.Pending)}
	h, err := checksum(in)
	if err != nil {
		return OfflineResult{}, err
	}
	stop := func(reason string) (OfflineResult, error) {
		s.pause()
		out.Phase, out.Reason = "paused", reason
		return out, nil
	}
	// A stop must take effect even alongside a stale version, failed clock,
	// delayed command or acknowledgement. No later input can clear the latch.
	trustedGate := in.Gate != nil && in.Gate.Home == g.Home && in.Gate.Authority == g.Authority && in.Gate.Epoch == g.Epoch
	if in.Revoke || trustedGate && in.Gate.Revocations == "revoked" || s.Revoked {
		s.Revoked = true
		return stop("revoked")
	}
	if in.Index == s.Index && h == s.LastDigest {
		out.Phase = "duplicate"
		return out, nil
	}
	if in.Index != s.Index+1 {
		return OfflineResult{}, ErrOffline
	}
	s.Index, s.LastDigest, s.Link = in.Index, h, in.Link
	if in.Clock != "trusted" || in.At.Before(s.Trusted) {
		s.NeedsCheck = true
		return stop("clock_untrusted")
	}
	s.Trusted = in.At.UTC()
	if !in.At.Before(g.Until) || !in.At.Before(g.Lease) {
		return stop("authorization_expired")
	}
	if in.Link != "online" {
		s.pause()
		if s.NeedsCheck {
			return stop("validation_required")
		}
		if in.At.Sub(s.Contact) >= time.Duration(g.OfflineSeconds)*time.Second {
			return stop("offline_limit")
		}
	}
	if min(in.Free, actualFree) < g.MinimumFree {
		return stop("disk_low")
	}
	if in.Link == "center_lost" {
		// This only checks the conservative metadata of a policy receipt.
		// It never opens, extends or replaces the sensor's authenticated cache.
		out.CacheMode = "paused"
		age := in.At.Sub(in.CacheAt)
		if p := in.Cache; p != nil && p.Valid() && p.State == "cached" && p.Policy.Mode == "observe" && age >= 0 && age <= 5*time.Minute &&
			(p.Policy.ExpiresAt == nil || *p.Policy.ExpiresAt > model.Epoch(in.At)) {
			out.CacheMode = "observe"
		}
		return stop("node_control_lost")
	}
	if in.Gate != nil {
		a := in.Gate
		s.NeedsCheck = true
		if in.Link != "online" || a.Revocations != "clear" || !trustedGate {
			return stop("authority_unverified")
		}
		if a.Revision != g.Revision || a.Baseline != g.Baseline {
			return stop("version_mismatch")
		}
		if in.Ack != nil || in.Enqueue != nil {
			return stop("reconcile_first")
		}
		s.NeedsCheck = false
		if len(s.Pending) > 0 {
			out.Next = &s.Pending[0]
		}
		s.Contact = in.At.UTC()
		s.Synced = true
		s.EmptySince = time.Time{}
		out.Phase = "reconciled"
		return out, nil
	}
	if in.Link == "online" && (!s.Synced || s.NeedsCheck || in.At.Sub(s.Contact) >= time.Duration(g.OfflineSeconds)*time.Second) {
		return stop("validation_required")
	}
	if in.Ack != nil && in.Enqueue != nil {
		return stop("ambiguous_step")
	}
	if a := in.Ack; a != nil {
		if !s.Synced || in.Link != "online" {
			return stop("validation_required")
		}
		switch {
		case *a == s.LastAck:
			out.Phase = "duplicate_ack"
			return out, nil
		case len(s.Pending) == 0 || *a != s.Pending[0]:
			return stop("ack_mismatch")
		default:
			s.LastAck = *a
			s.Pending = s.Pending[1:]
		}
	}
	if item := in.Enqueue; item != nil {
		if len(s.Pending) >= g.Capacity {
			return stop("queue_full")
		}
		if item.Sequence != s.LastAck.Sequence+int64(len(s.Pending))+1 {
			return stop("queue_gap")
		}
		s.Pending = append(s.Pending, *item)
	}
	out.Alerts = g.Alerts
	out.Cursor, out.Pending = s.LastAck.Sequence, len(s.Pending)
	switch {
	case in.Link != "online":
		out.Phase = "autonomous"
	case out.Pending > 0:
		s.EmptySince = time.Time{}
		out.Phase = "replay_pending"
		out.Next = &s.Pending[0]
	default:
		if s.EmptySince.IsZero() {
			s.EmptySince = in.At.UTC()
		}
		out.Phase = "settling"
		if in.At.Sub(s.EmptySince) >= time.Duration(g.SettleSeconds)*time.Second {
			out.Phase = "review_only"
		}
	}
	return out, nil
}
