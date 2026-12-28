package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

const (
	proofFormat = "sahara-site-access-proof-v1"
	proofScope  = "sahara/site-access-proof/v1\x00"
)

// A signed observation about one specific encrypted backup. There are no
// per-account names, credential digests, signing seeds or stream IDs here.
type proofBody struct {
	Format   string       `json:"format"`
	Schema   int          `json:"control_schema"`
	Sequence uint64       `json:"sequence"`
	Trust    string       `json:"trust_sha256"`
	Archive  string       `json:"archive_sha256"`
	Binding  string       `json:"archive_binding"`
	Expires  time.Time    `json:"expires_at"`
	Report   accessReport `json:"at_registration"`
}
type proofEnvelope struct {
	Body      proofBody `json:"body"`
	Signature []byte    `json:"signature"`
}
type proofSummary struct {
	Action          string       `json:"action"`
	Scope           string       `json:"scope"`
	Sequence        uint64       `json:"sequence"`
	Digest          string       `json:"proof_sha256"`
	Expires         time.Time    `json:"expires_at"`
	Report          accessReport `json:"at_registration"`
	At              time.Time    `json:"evaluated_at"`
	Gap             int64        `json:"unobserved_seconds"`
	CurrentVerified bool         `json:"current_access_verified"`
	Release         bool         `json:"release_authorized"`
}

func proofDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func (a accessArchive) binding(pin string, seq uint64) string {
	mac := hmac.New(sha256.New, []byte(a.site.cfg.AuditKey))
	mac.Write([]byte("sahara/site-access-archive/v1\x00"))
	_ = json.NewEncoder(mac).Encode([]any{a.tables.Stream, a.site.hash("site.json"), a.digest, pin, seq})
	return hex.EncodeToString(mac.Sum(nil))
}

func (body proofBody) bytes() ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, errProofReceipt
	}
	return append([]byte(proofScope), raw...), nil
}

// Accept only counters emitted by this version for the stated category.
// A valid signature by itself cannot turn incomplete readings into a match.
func validAccessDifference(group, code string, n int, g accessGroup) bool {
	if n < 1 || n > maxSnapshotFiles {
		return false
	}
	switch code {
	case "admin_changed", "approver_changed", "approval_weakened", "approval_changed", "control_config_changed", "collector_config_changed":
		return group == "control" && n == 1
	case "policy_changed", "node_policies_changed", "source_rules_changed", "agent_baselines_changed", "evidence_access_requests_changed", "node_evidence_key_history_changed":
		return group == "policies" && n == 1
	case "registry_presence_changed":
		return group == "operators" && n == 1
	case "current_node_mismatch":
		return group == "nodes" && n == 1
	}
	if g.Current == nil || g.Restored == nil {
		return false
	}
	shared := *g.Current - g.Differences["current_only"]
	switch code {
	case "restored_only":
		return n <= *g.Restored
	case "current_only":
		return n <= *g.Current
	case "active_without_reference":
		return n <= g.Differences["restored_only"]
	case "suspension_undone":
		return group == "operators" && n <= g.Differences["status_changed"]
	case "revocation_undone", "inactive_to_active":
		return n <= g.Differences["status_changed"]
	case "role_changed", "validity_changed":
		return group != "nodes" && n <= shared
	case "revision_changed":
		return group != "services" && n <= shared
	case "login_changed":
		return group == "operators" && n <= shared
	case "evidence_key_changed":
		return group == "nodes" && n <= shared
	case "registration_changed", "status_changed", "credential_changed":
		return n <= shared
	}
	return false
}

func (body proofBody) validate(now time.Time) error {
	r := body.Report
	if body.Format != proofFormat || body.Schema != store.SchemaVersion || body.Sequence == 0 || !proofDigest(body.Trust) || !proofDigest(body.Archive) || !proofDigest(body.Binding) ||
		r.Format != "sahara-site-access-v1" || r.Reason != "" || r.BackupAt == nil || len(r.Groups) != 5 {
		return errProofReceipt
	}
	lifetime := body.Expires.Sub(r.CheckedAt)
	if lifetime < time.Minute || lifetime > proofMaxAge || lifetime%time.Second != 0 || r.BackupAt.IsZero() || r.BackupAt.After(r.CheckedAt) ||
		r.CheckedAt.After(now) || !now.Before(body.Expires) || body.Expires.Location() != time.UTC || r.CheckedAt.Location() != time.UTC || r.BackupAt.Location() != time.UTC {
		return errProofTime
	}
	overall := "matched"
	for _, name := range []string{"control", "policies", "operators", "nodes", "services"} {
		g, ok := r.Groups[name]
		if !ok || g.Differences == nil {
			return errProofReceipt
		}
		switch name {
		case "control", "policies":
			if g.Current != nil || g.Restored != nil {
				return errProofReceipt
			}
		default:
			if g.Current == nil || g.Restored == nil || *g.Current < 0 || *g.Restored < 0 || *g.Current > maxSnapshotFiles || *g.Restored > maxSnapshotFiles ||
				*g.Current-g.Differences["current_only"] != *g.Restored-g.Differences["restored_only"] ||
				name == "nodes" && (*g.Current == 0 || *g.Restored == 0) {
				return errProofReceipt
			}
		}
		if len(g.Differences) == 0 {
			if g.Status != "matched" {
				return errProofReceipt
			}
		} else {
			if g.Status != "changed" {
				return errProofReceipt
			}
			overall = "changed"
			for code, n := range g.Differences {
				if !validAccessDifference(name, code, n, g) {
					return errProofReceipt
				}
			}
		}
	}
	if r.Status != overall {
		return errProofReceipt
	}
	return nil
}

func (p proofInput) verify(raw []byte, pub ed25519.PublicKey, now time.Time) (proofBody, error) {
	var envelope proofEnvelope
	if len(raw) == 0 || len(raw) > proofMaxBytes || updates.Digest(raw) != p.receipt || json.Unmarshal(raw, &envelope) != nil {
		return proofBody{}, errProofReceipt
	}
	canonical, err := json.Marshal(envelope)
	if err != nil || !bytes.Equal(raw, append(canonical, '\n')) {
		return proofBody{}, errProofReceipt
	}
	body := envelope.Body
	msg, err := body.bytes()
	if err != nil || body.Sequence != p.sequence || body.Trust != p.pin || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, msg, envelope.Signature) {
		return proofBody{}, errProofReceipt
	}
	if err := body.validate(now); err != nil {
		return proofBody{}, err
	}
	return body, nil
}

func (p *proofInput) issue(body proofBody, pub ed25519.PublicKey) error {
	if err := body.validate(time.Now().UTC()); err != nil {
		return err
	}
	msg, err := body.bytes()
	if err != nil {
		return err
	}
	key, err := p.private(pub)
	if err != nil {
		return err
	}
	defer clear(key)
	envelope := proofEnvelope{Body: body, Signature: ed25519.Sign(key, msg)}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return errProofOutput
	}
	raw = append(raw, '\n')
	p.receipt = updates.Digest(raw)
	if _, err := p.verify(raw, pub, time.Now().UTC()); err != nil {
		return err
	}
	return writeProofFile(p.file, raw)
}

func (p proofInput) observe(ctx context.Context, pub ed25519.PublicKey, w io.Writer) error {
	issue := p.op == "issue"
	root := p.restored
	var body proofBody
	if issue {
		root = p.current
	} else {
		raw, err := readUpdateFile(p.file, proofMaxBytes)
		if err != nil {
			return errProofReceipt
		}
		body, err = p.verify(raw, pub, time.Now().UTC())
		if err != nil {
			return err
		}
	}
	release, err := holdAccessLease(root)
	if err != nil {
		return errSiteBusy
	}
	defer release()
	site, err := readLocalSite(root)
	if err != nil {
		return errAccessUnknown
	}
	unreserve, err := reserveSite(site)
	if err != nil {
		return errSiteBusy
	}
	defer unreserve()
	now := time.Now().UTC()
	target, err := loadAccessSite(ctx, root, issue)
	if err != nil {
		return errAccessUnknown
	}
	var restored *accessSite
	if !issue {
		restored = &target
	}
	result := p.withVerifiedArchive(ctx, now, []string{root}, restored, func(a accessArchive) accessReport {
		binding := a.binding(p.pin, p.sequence)
		if issue {
			if !a.matchesCurrent(ctx, target) {
				return unknownAccessReport(now, "lineage_mismatch")
			}
			body = proofBody{Format: proofFormat, Schema: store.SchemaVersion, Sequence: p.sequence, Trust: p.pin, Archive: a.digest, Binding: binding,
				Expires: now.Add(p.ttl), Report: compareAccessState(ctx, target, a.site, now, a.created)}
			return body.Report
		}
		if body.Archive != a.digest || !hmac.Equal([]byte(body.Binding), []byte(binding)) || !a.created.Equal(*body.Report.BackupAt) {
			return unknownAccessReport(now, "restore_mismatch")
		}
		return body.Report
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if result.Status == "unknown" || !target.unchanged(ctx) {
		return errAccessUnknown
	}
	if _, err := p.public(); err != nil {
		return err
	}
	if issue {
		if err := p.issue(body, pub); err != nil {
			return err
		}
	}
	// Recheck receipt, signature, independent trust and expiry after all work,
	// including time spent replaying and verifying a large backup.
	raw, err := readUpdateFile(p.file, proofMaxBytes)
	if err != nil {
		return errProofReceipt
	}
	at := time.Now().UTC()
	body, err = p.verify(raw, pub, at)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	seconds := at.Sub(body.Report.CheckedAt)
	out := proofSummary{Action: p.op, Scope: "at_registration_only", Sequence: p.sequence, Digest: p.receipt, Expires: body.Expires, Report: body.Report, At: at,
		Gap: int64((seconds + time.Second - 1) / time.Second)}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		return err
	}
	if !issue && out.Report.Status != "matched" {
		return errProofChanged
	}
	return nil
}
