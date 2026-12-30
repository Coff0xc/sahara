package notify

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const handoffSchema = "sahara.handoff.v1"
const receiptSchema = "sahara.handoff.receipt.v1"

// Only generated keys and a fixed, typed summary cross the boundary. There
// are no commands, callback URLs, account names or evidence fields.
type HandoffLink struct {
	Channel    string `json:"channel"`
	Key        string `json:"handoff_key"`
	EventKey   string `json:"event_key"`
	Supersedes string `json:"supersedes,omitempty"`
}

type handoffNotice struct {
	Schema string `json:"schema"`
	HandoffLink
	Operation string `json:"operation"`
	EventType string `json:"event_type"`
	Created   int64  `json:"created"`
	Count     int    `json:"event_count"`
	Window    int64  `json:"window_seconds"`
	Severity  string `json:"severity,omitempty"`
	Risk      int    `json:"risk,omitempty"`
}

func handoffKey(key []byte, domain, id string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("sahara/handoff/" + domain + "/v1\x00"))
	mac.Write([]byte(id))
	return hex.EncodeToString(mac.Sum(nil))
}

func makeHandoffLink(key []byte, channel, delivery, event, original string) HandoffLink {
	link := HandoffLink{Channel: channel, Key: handoffKey(key, "delivery", delivery)}
	if original != "" {
		link.Supersedes = handoffKey(key, "delivery", original)
		prefix := handoffID(channel) + ":"
		if len(original) > len(prefix) && original[:len(prefix)] == prefix {
			event = original[len(prefix):]
		}
	}
	link.EventKey = handoffKey(key, "event", event)
	return link
}

type handoffResult struct {
	class         string
	permanent     bool
	delay         int
	receiptDigest string
}

func handoffDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func verifyHandoffReceipt(pub ed25519.PublicKey, challenge, id, digest string, header []string, raw []byte) string {
	if len(header) != 1 || len(raw) > 4096 || !utf8.Valid(raw) {
		return ""
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(header[0])
	if err != nil || len(signature) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(signature) != header[0] || len(pub) != ed25519.PublicKeySize {
		return ""
	}
	signed := append([]byte(receiptSchema+"\n"+challenge+"\n"), raw...)
	if !ed25519.Verify(pub, signed, signature) {
		return ""
	}
	var fields map[string]string
	if canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != 4 || fields["schema"] != receiptSchema ||
		fields["handoff_key"] != id || fields["request_sha256"] != digest {
		return ""
	}
	switch fields["status"] {
	case "accepted", "retry", "rejected":
		return fields["status"]
	}
	return ""
}

func (m *Manager) sendHandoff(ctx context.Context, id string, link HandoffLink, body []byte) handoffResult {
	target, ok := m.handoffs[id]
	if !ok || target.profile.Channel != link.Channel {
		return handoffResult{class: "key_unavailable", permanent: true}
	}
	challenge := uuid.NewString()
	timestamp := strconv.FormatInt(m.now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, "POST", target.endpoint, bytes.NewReader(body))
	if err != nil {
		return handoffResult{class: "handoff_unconfirmed", permanent: true}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Idempotency-Key", link.Key)
	req.Header.Set("X-Sahara-Timestamp", timestamp)
	req.Header.Set("X-Sahara-Receipt-Challenge", challenge)
	req.Header.Set("X-Sahara-Signature", "sha256="+Signature(target.requestKey, timestamp, link.Key+"."+challenge, body))
	resp, err := m.Client.Do(req)
	if err != nil {
		return handoffResult{class: "handoff_transport"}
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4097))
	closeErr := resp.Body.Close()
	defer clear(raw)
	code := resp.StatusCode
	if code == 408 || code == 429 || code >= 500 {
		return handoffResult{class: "handoff_transport", delay: retryDelay(resp.Header.Get("Retry-After"), m.now())}
	}
	unknown := handoffResult{class: "handoff_unconfirmed", permanent: true}
	if code != http.StatusOK || readErr != nil || closeErr != nil {
		return unknown
	}
	status := verifyHandoffReceipt(target.receiptKey, challenge, link.Key, handoffDigest(body), resp.Header.Values("X-Sahara-Receipt-Signature"), raw)
	result := handoffResult{receiptDigest: handoffDigest(raw)}
	switch status {
	case "accepted":
	case "retry":
		result.class = "handoff_retry"
		result.delay = retryDelay(resp.Header.Get("Retry-After"), m.now())
	case "rejected":
		result.class = "handoff_rejected"
		result.permanent = true
	default:
		return unknown
	}
	return result
}

var handoffOutcomes = []string{"accepted", "rejected", "retry", "unconfirmed", "correction_accepted", "correction_unconfirmed"}

func recordHandoff(ctx context.Context, tx *sql.Tx, link HandoffLink, attempt handoffResult, body []byte, status, class string, detail map[string]any) error {
	bindHandoffAttempt(detail, link, attempt, body)
	outcome := "unconfirmed"
	switch {
	case status == "delivered":
		outcome = "accepted"
	case class == "handoff_rejected":
		outcome = "rejected"
	case status == "pending":
		outcome = "retry"
	}
	if link.Supersedes != "" {
		if status == "delivered" {
			outcome = "correction_accepted"
		} else if status != "pending" {
			outcome = "correction_unconfirmed"
		}
	}
	detail["handoff_outcome"] = outcome
	return store.IncrementNotificationCounter(ctx, tx, "route:"+handoffID(link.Channel)+":handoff_"+outcome, 1)
}

// A verified receipt digest also remains meaningful when local authority for
// that attempt was superseded. Bind it without updating delivery counters.
func bindHandoffAttempt(detail map[string]any, link HandoffLink, attempt handoffResult, body []byte) {
	detail["template"] = link.Channel
	detail["handoff_key"] = link.Key
	detail["event_key"] = link.EventKey
	if body != nil {
		detail["request_sha256"] = handoffDigest(body)
	}
	if attempt.receiptDigest != "" {
		detail["receipt_sha256"] = attempt.receiptDigest
	}
	if link.Supersedes != "" {
		detail["supersedes"] = link.Supersedes
	}
}
