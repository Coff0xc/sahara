package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

const baselineFormat = "sahara-access-baseline-v1"
const baselineScope = "sahara/access-baseline/v1\x00"

type baselineCounts struct {
	Operators        int `json:"operators"`
	RevokedOperators int `json:"revoked_operators"`
	Suspended        int `json:"suspended_operators"`
	Services         int `json:"services"`
	RevokedServices  int `json:"revoked_services"`
	Nodes            int `json:"nodes"`
	RevokedNodes     int `json:"revoked_nodes"`
}
type baselineState struct {
	Counts baselineCounts    `json:"counts"`
	Tags   map[string]string `json:"bindings"`
}
type baselineBody struct {
	Format      string        `json:"format"`
	Schema      int           `json:"control_schema"`
	Kind        string        `json:"deployment"`
	Sequence    uint64        `json:"sequence"`
	Trust       string        `json:"trust_sha256"`
	Nonce       string        `json:"nonce"`
	Captured    time.Time     `json:"captured_at"`
	Expires     time.Time     `json:"expires_at"`
	NoOperators bool          `json:"operators_absent"`
	NoServices  bool          `json:"services_absent"`
	State       baselineState `json:"state"`
}
type baselineSigned struct {
	Body      baselineBody `json:"body"`
	Signature []byte       `json:"signature"`
}
type baselineReport struct {
	Action        string          `json:"action"`
	Status        string          `json:"status"`
	Reason        string          `json:"reason,omitempty"`
	Kind          string          `json:"deployment,omitempty"`
	Sequence      uint64          `json:"sequence,omitempty"`
	Digest        string          `json:"baseline_sha256,omitempty"`
	Captured      *time.Time      `json:"captured_at,omitempty"`
	Expires       *time.Time      `json:"expires_at,omitempty"`
	Expired       bool            `json:"expired"`
	VerifiedAt    *time.Time      `json:"evaluated_at,omitempty"`
	Gap           *int64          `json:"unobserved_seconds,omitempty"`
	Expected      *baselineCounts `json:"baseline_counts,omitempty"`
	Observed      *baselineCounts `json:"observed_counts,omitempty"`
	StreamChanged *bool           `json:"siem_stream_changed,omitempty"`
	Differences   []string        `json:"differences,omitempty"`
	Release       bool            `json:"release_authorized"`
	Current       bool            `json:"current_access_verified"`
}

// The only public receipt is for the complete randomized signed document.
// Per-principal names, credentials, hashes and audit heads never leave memory.
var baselineGroups = []string{
	"control_config", "deployment", "audit_chain", "schema", "siem_stream",
	"operator_grants", "operator_status", "operator_credentials", "operator_records", "operator_history",
	"service_grants", "service_status", "service_records",
	"node_status", "node_credentials", "node_registration", "node_key_history",
	"policy", "evidence_approvals", "workflow_revocations", "case_assignments", "connectors",
}

func (b baselineBody) tag(key, group string, value any) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(baselineScope + "binding\x00"))
	// Encode only typed data produced by the inventory readers.
	if json.NewEncoder(h).Encode([]any{b.Nonce, b.Trust, b.Sequence, b.Kind, group, value}) != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (b baselineBody) valid(now time.Time, auditOnly bool) error {
	ttl := b.Expires.Sub(b.Captured)
	if b.Format != baselineFormat || b.Schema != store.SchemaVersion || (b.Kind != "managed" && b.Kind != "standalone") ||
		!proofDigest(b.Trust) || !proofDigest(b.Nonce) || b.Nonce == strings.Repeat("0", 64) ||
		b.Sequence == 0 || b.Sequence > 1<<53-1 || len(b.State.Tags) != len(baselineGroups) {
		return errBaselineReceipt
	}
	if b.Captured.IsZero() || b.Captured.After(now) || b.Captured.Location() != time.UTC || b.Expires.Location() != time.UTC ||
		ttl < time.Minute || ttl > proofMaxAge || ttl%time.Second != 0 || !auditOnly && !now.Before(b.Expires) {
		return errBaselineTime
	}
	for _, name := range baselineGroups {
		if !proofDigest(b.State.Tags[name]) {
			return errBaselineReceipt
		}
	}
	c := b.State.Counts
	if c.Operators < 0 || c.Operators > operator.MaxUsers || c.RevokedOperators < 0 || c.Suspended < 0 || c.RevokedOperators > c.Operators || c.Suspended > c.Operators-c.RevokedOperators ||
		c.Services < 0 || c.Services > maxSnapshotFiles || c.RevokedServices < 0 || c.RevokedServices > c.Services ||
		c.Nodes < 0 || c.Nodes > maxSnapshotFiles || c.RevokedNodes < 0 || c.RevokedNodes > c.Nodes ||
		b.Kind == "managed" && c.Nodes == 0 || b.NoOperators != (c.Operators == 0) || b.NoServices != (c.Services == 0) {
		return errBaselineReceipt
	}
	return nil
}

func (p baselineInput) read(pub ed25519.PublicKey, now time.Time) (baselineBody, error) {
	var signed baselineSigned
	raw, err := readUpdateFile(p.file, proofMaxBytes)
	if err != nil || updates.Digest(raw) != p.receipt || json.Unmarshal(raw, &signed) != nil {
		return baselineBody{}, errBaselineReceipt
	}
	canonical, err := json.Marshal(signed)
	if err != nil || !bytes.Equal(raw, append(canonical, '\n')) {
		return baselineBody{}, errBaselineReceipt
	}
	body := signed.Body
	data, err := json.Marshal(body)
	if err != nil || body.Trust != p.pin || body.Sequence != p.sequence || len(pub) != ed25519.PublicKeySize ||
		!ed25519.Verify(pub, append([]byte(baselineScope), data...), signed.Signature) {
		return baselineBody{}, errBaselineReceipt
	}
	if err := body.valid(now, p.op == "inspect"); err != nil {
		return baselineBody{}, err
	}
	return body, nil
}

func (p *baselineInput) publish(body baselineBody, pub ed25519.PublicKey) error {
	if err := body.valid(time.Now().UTC(), false); err != nil {
		return err
	}
	key, err := p.private(pub)
	if err != nil {
		return errBaselineReceipt
	}
	defer clear(key)
	data, err := json.Marshal(body)
	if err != nil {
		return errProofOutput
	}
	sig := ed25519.Sign(key, append([]byte(baselineScope), data...))
	raw, err := json.Marshal(baselineSigned{Body: body, Signature: sig})
	if err != nil {
		return errProofOutput
	}
	raw = append(raw, '\n')
	p.receipt = updates.Digest(raw)
	return writeProofFile(p.file, raw)
}

func (p baselineInput) evaluate(ctx context.Context) (baselineReport, error) {
	var out baselineReport
	pub, err := p.public()
	if err != nil {
		return out, errBaselineReceipt
	}
	var body baselineBody
	kind := "standalone"
	if p.site != "" {
		kind = "managed"
	}
	if p.op != "capture" {
		body, err = p.read(pub, time.Now().UTC())
		if err != nil {
			return out, err
		}
		if p.op == "verify" && kind != body.Kind {
			return out, errBaselineReceipt
		}
	}
	var observed baselineState
	if p.op != "inspect" {
		release, err := p.lease()
		if err != nil {
			return out, err
		}
		defer release()
		if p.op == "capture" {
			now := time.Now().UTC()
			var nonce [32]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return out, errProofOutput
			}
			body = baselineBody{Format: baselineFormat, Schema: store.SchemaVersion, Kind: kind, Sequence: p.sequence, Trust: p.pin,
				Nonce: hex.EncodeToString(nonce[:]), Captured: now, Expires: now.Add(p.ttl), NoOperators: p.noOperators, NoServices: p.noServices}
		}
		observed, err = p.observeBaseline(ctx, body)
		if err != nil {
			return out, err
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if p.op == "capture" {
			body.State = observed
			if err := p.publish(body, pub); err != nil {
				return out, err
			}
		}
	}
	if _, err = p.public(); err != nil {
		return out, errBaselineReceipt
	}
	now := time.Now().UTC()
	body, err = p.read(pub, now)
	if err != nil {
		return out, err
	}
	gap := int64(now.Sub(body.Captured) / time.Second)
	if now.Sub(body.Captured)%time.Second != 0 {
		gap++
	}
	out = baselineReport{Action: p.op, Kind: body.Kind, Sequence: p.sequence, Captured: &body.Captured, Expires: &body.Expires,
		Expired: !now.Before(body.Expires), VerifiedAt: &now, Gap: &gap, Expected: &body.State.Counts}
	switch p.op {
	case "capture":
		out.Status = "captured"
		out.Digest = p.receipt
	case "inspect":
		out.Status = "signature_only"
	case "verify":
		return out.compare(body, observed, p.restoredStream)
	}
	return out, nil
}

func (out baselineReport) compare(body baselineBody, observed baselineState, renewed bool) (baselineReport, error) {
	out.Expected = &body.State.Counts
	out.Status = "matched_at_capture"
	out.Observed = &observed.Counts
	for _, name := range baselineGroups {
		differs := !hmac.Equal([]byte(body.State.Tags[name]), []byte(observed.Tags[name]))
		if name == "siem_stream" {
			// The official restore path intentionally renews this ID.
			out.StreamChanged = new(differs)
			differs = differs != renewed
		}
		if differs {
			out.Differences = append(out.Differences, name)
		}
	}
	if *out.Expected != *out.Observed {
		out.Differences = append(out.Differences, "counts")
	}
	if out.Expected.RevokedOperators > out.Observed.RevokedOperators {
		out.Differences = append(out.Differences, "operator_revocations_decreased")
	}
	if out.Expected.Suspended > out.Observed.Suspended {
		out.Differences = append(out.Differences, "operator_suspensions_decreased")
	}
	if out.Expected.RevokedServices > out.Observed.RevokedServices {
		out.Differences = append(out.Differences, "service_revocations_decreased")
	}
	if out.Expected.RevokedNodes > out.Observed.RevokedNodes {
		out.Differences = append(out.Differences, "node_revocations_decreased")
	}
	if len(out.Differences) > 0 {
		slices.Sort(out.Differences)
		out.Status = "changed"
		return out, errBaselineChanged
	}
	return out, nil
}
