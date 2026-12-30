package notify

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/store"
)

const HandoffStatusFormat = "sahara.handoff.status.v1"

var ErrHandoffStatusReceipt = errors.New("invalid handoff status receipt")

// HandoffStatusReceipt records a receiver's signed statement of downstream
// status. It carries no instruction and cannot modify a delivery or execute
// a downstream action.
type HandoffStatusReceipt struct {
	Schema            string `json:"schema"`
	Channel           string `json:"channel"`
	HandoffKey        string `json:"handoff_key"`
	RequestSHA256     string `json:"request_sha256"`
	AcceptedSHA256    string `json:"accepted_receipt_sha256"`
	ExternalReference string `json:"external_reference"`
	Revision          int    `json:"revision"`
	PreviousSHA256    string `json:"previous_sha256"`
	State             string `json:"reported_state"`
	ObservedAt        int64  `json:"observed_at"`
}

type HandoffStatusInput struct {
	Receipt   HandoffStatusReceipt `json:"receipt"`
	Signature string               `json:"signature"`
}

type HandoffStatusView struct {
	State             string `json:"reported_state"`
	Authenticated     bool   `json:"authenticated_receipt"`
	CurrentProfile    bool   `json:"current_profile"`
	ExternalReference string `json:"external_reference,omitempty"`
	Revision          int    `json:"revision,omitempty"`
	ObservedAt        int64  `json:"observed_at,omitempty"`
	ReceiptSHA256     string `json:"receipt_sha256,omitempty"`
	RequestSHA256     string `json:"request_sha256,omitempty"`
	AcceptedSHA256    string `json:"accepted_receipt_sha256,omitempty"`
}

type statusAnchor struct {
	id, connector, event, channel string
	version                       int
	key, request, accepted        string
	acceptedAt                    float64
}

type statusHistoryEntry struct {
	input  HandoffStatusInput
	key    ed25519.PublicKey
	digest string
}

func statusHex(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (r HandoffStatusReceipt) valid() bool {
	if r.Schema != HandoffStatusFormat || handoffID(r.Channel) == "" || !statusHex(r.HandoffKey) || !statusHex(r.RequestSHA256) || !statusHex(r.AcceptedSHA256) ||
		r.Revision < 1 || r.Revision > 16 || r.ObservedAt <= 0 || len(r.ExternalReference) < 1 || len(r.ExternalReference) > 128 ||
		r.Revision == 1 && r.PreviousSHA256 != "" || r.Revision > 1 && !statusHex(r.PreviousSHA256) {
		return false
	}
	for _, c := range r.ExternalReference {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._:-", c)) {
			return false
		}
	}
	return true
}

func (input HandoffStatusInput) verify(public ed25519.PublicKey) (string, bool) {
	if len(public) != ed25519.PublicKeySize || !input.Receipt.valid() {
		return "", false
	}
	body, err := canonical.Marshal(input.Receipt)
	sig, sigErr := base64.StdEncoding.Strict().DecodeString(input.Signature)
	if err != nil || sigErr != nil || len(sig) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(sig) != input.Signature ||
		!ed25519.Verify(public, append([]byte(HandoffStatusFormat+"\n"), body...), sig) {
		return "", false
	}
	return handoffDigest(append(body, sig...)), true
}

func statusTransition(channel, previous, next string) bool {
	if channel == "ticket" {
		switch previous {
		case "":
			return next == "opened"
		case "opened":
			return next == "in_progress" || next == "failed" || next == "closed"
		case "in_progress":
			return next == "completed" || next == "failed" || next == "closed"
		case "completed", "failed":
			return next == "closed"
		}
	} else if channel == "soar" {
		switch previous {
		case "":
			return next == "awaiting_approval"
		case "awaiting_approval":
			return next == "approved" || next == "denied" || next == "failed"
		case "approved":
			return next == "completed" || next == "failed"
		case "completed", "failed", "denied":
			return next == "closed"
		}
	}
	return false
}

func (m *Manager) readStatusAnchor(ctx context.Context, tx *sql.Tx, id string) (statusAnchor, error) {
	a := statusAnchor{id: id}
	var retraction string
	err := tx.QueryRowContext(ctx, `SELECT connector_id,event_id,connector_version,retraction_of FROM notification_deliveries WHERE id=?`, id).Scan(&a.connector, &a.event, &a.version, &retraction)
	if errors.Is(err, sql.ErrNoRows) {
		return a, store.ErrOperationMissing
	}
	if err != nil {
		return a, err
	}
	a.channel = handoffChannel(a.connector)
	if a.channel == "" || retraction != "" {
		return a, store.ErrOperationMissing
	}
	a.key = makeHandoffLink(m.Store.AuditKey, a.channel, id, a.event, "").Key
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT detail FROM audit WHERE action='notification_attempt' AND json_extract(detail,'$.delivery_id')=? AND json_extract(detail,'$.handoff_outcome')='accepted' ORDER BY id DESC LIMIT 1`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	var proof struct {
		Key        string  `json:"handoff_key"`
		Request    string  `json:"request_sha256"`
		Accepted   string  `json:"receipt_sha256"`
		Version    int     `json:"connector_version"`
		ObservedAt float64 `json:"observed_at"`
	}
	if json.Unmarshal([]byte(raw), &proof) != nil || proof.Key != a.key || proof.Version != a.version || !statusHex(proof.Request) || !statusHex(proof.Accepted) || proof.ObservedAt <= 0 {
		return a, store.ErrControlAuthority
	}
	a.request, a.accepted, a.acceptedAt = proof.Request, proof.Accepted, proof.ObservedAt
	return a, nil
}

func (m *Manager) currentStatusTarget(ctx context.Context, tx *sql.Tx, a statusAnchor) (handoffTarget, bool, error) {
	target, ok := m.handoffs[a.connector]
	if !ok || target.profile.Channel != a.channel {
		return target, false, nil
	}
	var descriptor, status string
	var version int
	err := tx.QueryRowContext(ctx, `SELECT url,status,version FROM connectors WHERE id=?`, a.connector).Scan(&descriptor, &status, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return target, false, nil
	}
	if err != nil {
		return target, false, err
	}
	route, _, err := store.ParseNotificationRoute(descriptor)
	if err != nil || version != a.version || status != "active" || !isHandoff(route.Policy) || route.Policy.Template != a.channel || route.Fingerprint != target.profile.Fingerprint || route.Origin != target.profile.Origin {
		return target, false, nil
	}
	// The projection alone cannot restore an approved connection after a
	// signed revoke. Verify its latest independently authenticated decision
	// in the same transaction used to import or read the status history.
	var action, raw string
	err = tx.QueryRowContext(ctx, `SELECT action,detail FROM audit WHERE action IN ('connector_submitted','connector_approve','connector_reject','connector_revoke','connector_mail_profile_changed','connector_handoff_profile_changed') AND json_extract(detail,'$.connector_id')=? ORDER BY id DESC LIMIT 1`, a.connector).Scan(&action, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return target, false, nil
	}
	if err != nil {
		return target, false, err
	}
	var approval struct {
		Version     int    `json:"version"`
		Fingerprint string `json:"destination_sha256"`
		Template    string `json:"template"`
		Actor       string `json:"actor"`
		Role        string `json:"actor_role"`
	}
	return target, action == "connector_approve" && json.Unmarshal([]byte(raw), &approval) == nil &&
		approval.Version == version && approval.Fingerprint == target.profile.Fingerprint && approval.Template == a.channel && approval.Actor != "" && approval.Role == "approver", nil
}

func statusFollows(a statusAnchor, previous statusHistoryEntry, next HandoffStatusInput, digest string) bool {
	r, p := next.Receipt, previous.input.Receipt
	return r.Channel == a.channel && r.HandoffKey == a.key && r.RequestSHA256 == a.request && r.AcceptedSHA256 == a.accepted && r.ObservedAt >= int64(a.acceptedAt) &&
		r.Revision == p.Revision+1 && r.PreviousSHA256 == previous.digest && (p.Revision == 0 || r.ExternalReference == p.ExternalReference && r.ObservedAt >= p.ObservedAt) &&
		statusTransition(a.channel, p.State, r.State) && digest != ""
}

type sealedHandoffStatus struct {
	Input     HandoffStatusInput `json:"input"`
	PublicKey string             `json:"public_key"`
}

func (m *Manager) statusReferenceCommitment(connector, reference string) string {
	mac := hmac.New(sha256.New, m.Store.AuditKey)
	_, _ = mac.Write([]byte("sahara:handoff-status-reference:v1\x00" + connector + "\x00" + reference))
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *Manager) readStatusHistory(ctx context.Context, tx *sql.Tx, a statusAnchor) (statusHistoryEntry, error) {
	var last statusHistoryEntry
	rows, err := tx.QueryContext(ctx, `SELECT detail FROM audit WHERE action='notification_handoff_status' AND json_extract(detail,'$.delivery_id')=? ORDER BY id`, a.id)
	if err != nil {
		return last, err
	}
	defer rows.Close()
	vault, err := fernet.ParseKey(m.wrapping)
	if err != nil {
		return last, err
	}
	for rows.Next() {
		var raw string
		var detail struct {
			Digest              string `json:"receipt_sha256"`
			Version             int    `json:"connector_version"`
			Key                 string `json:"handoff_key"`
			Revision            int    `json:"revision"`
			State               string `json:"reported_state"`
			ReferenceCommitment string `json:"reference_commitment"`
			Sealed              string `json:"sealed_status"`
		}
		if err := rows.Scan(&raw); err != nil {
			return last, err
		}
		if json.Unmarshal([]byte(raw), &detail) != nil || detail.Version != a.version || detail.Key != a.key {
			return last, store.ErrControlAuthority
		}
		plain, err := vault.Decrypt(detail.Sealed)
		var record sealedHandoffStatus
		if err != nil || json.Unmarshal(plain, &record) != nil {
			clear(plain)
			return last, store.ErrControlAuthority
		}
		clear(plain)
		public, err := base64.StdEncoding.Strict().DecodeString(record.PublicKey)
		digest, verified := record.Input.verify(ed25519.PublicKey(public))
		receipt := record.Input.Receipt
		if err != nil || !verified || digest != detail.Digest || !statusFollows(a, last, record.Input, digest) ||
			detail.Revision != receipt.Revision || detail.State != receipt.State || detail.ReferenceCommitment != m.statusReferenceCommitment(a.connector, receipt.ExternalReference) ||
			last.key != nil && !hmac.Equal(last.key, public) {
			return last, store.ErrControlAuthority
		}
		last = statusHistoryEntry{input: record.Input, key: ed25519.PublicKey(public), digest: digest}
	}
	return last, rows.Err()
}

func statusView(a statusAnchor, entry statusHistoryEntry, current bool) HandoffStatusView {
	view := HandoffStatusView{State: "unknown", CurrentProfile: current, RequestSHA256: a.request, AcceptedSHA256: a.accepted}
	if entry.digest != "" {
		r := entry.input.Receipt
		view.State, view.Authenticated, view.ExternalReference, view.Revision, view.ObservedAt, view.ReceiptSHA256 = r.State, true, r.ExternalReference, r.Revision, r.ObservedAt, entry.digest
	}
	return view
}

func (m *Manager) HandoffStatus(ctx context.Context, id string) (HandoffStatusView, error) {
	var view HandoffStatusView
	err := m.Store.Read(ctx, func(tx *sql.Tx) error {
		valid, err := m.Store.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return store.ErrControlAuthority
		}
		a, err := m.readStatusAnchor(ctx, tx, id)
		if err != nil {
			return err
		}
		entry, err := m.readStatusHistory(ctx, tx, a)
		if err != nil {
			return err
		}
		_, active, err := m.currentStatusTarget(ctx, tx, a)
		if err != nil {
			return err
		}
		view = statusView(a, entry, active)
		return nil
	})
	return view, err
}

func (m *Manager) RecordHandoffStatus(ctx context.Context, id string, input HandoffStatusInput) (HandoffStatusView, error) {
	var view HandoffStatusView
	err := m.Store.Write(ctx, func(tx *sql.Tx) error {
		valid, err := m.Store.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return store.ErrControlAuthority
		}
		a, err := m.readStatusAnchor(ctx, tx, id)
		if err != nil {
			return err
		}
		target, active, err := m.currentStatusTarget(ctx, tx, a)
		if err != nil {
			return err
		}
		if !active || a.accepted == "" {
			return store.ErrStateConflict
		}
		digest, verified := input.verify(target.receiptKey)
		if !verified || input.Receipt.ObservedAt > m.now().Unix() {
			return ErrHandoffStatusReceipt
		}
		last, err := m.readStatusHistory(ctx, tx, a)
		if err != nil {
			return err
		}
		if digest == last.digest {
			view = statusView(a, last, true)
			return nil
		}
		if !statusFollows(a, last, input, digest) || last.key != nil && !hmac.Equal(last.key, target.receiptKey) {
			return store.ErrStateConflict
		}
		vault, err := fernet.ParseKey(m.wrapping)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(sealedHandoffStatus{Input: input, PublicKey: base64.StdEncoding.EncodeToString(target.receiptKey)})
		if err != nil {
			return err
		}
		defer clear(raw)
		sealed, err := vault.Encrypt(raw)
		if err != nil {
			return err
		}
		r := input.Receipt
		if err := m.Store.Audit(ctx, tx, "notification_handoff_status", map[string]any{"delivery_id": id, "connector_version": a.version, "handoff_key": a.key, "receipt_sha256": digest, "reference_commitment": m.statusReferenceCommitment(a.connector, r.ExternalReference), "revision": r.Revision, "reported_state": r.State, "sealed_status": sealed}); err != nil {
			return err
		}
		view = statusView(a, statusHistoryEntry{input: input, key: target.receiptKey, digest: digest}, true)
		return nil
	})
	return view, err
}
