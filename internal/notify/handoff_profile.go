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
	"errors"
	"net/url"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/store"
)

const (
	TicketConnectorID = "ebea7b5e-b58f-49ad-be48-caf8401be784"
	SOARConnectorID   = "05dea954-e637-4e18-ba30-29fff28f72d5"
)

var ErrHandoffSettings = errors.New("invalid notification handoff settings or private *.handoff.json file")

type HandoffProfile struct {
	Channel     string `json:"channel"`
	ConnectorID string `json:"connector_id"`
	Origin      string `json:"origin"`
	Fingerprint string `json:"fingerprint"`
}

type handoffTarget struct {
	profile    HandoffProfile
	endpoint   string
	requestKey []byte
	receiptKey ed25519.PublicKey
}

func handoffID(channel string) string {
	switch channel {
	case "ticket":
		return TicketConnectorID
	case "soar":
		return SOARConnectorID
	}
	return ""
}

func handoffChannel(id string) string {
	switch id {
	case TicketConnectorID:
		return "ticket"
	case SOARConnectorID:
		return "soar"
	}
	return ""
}

func isHandoff(policy *store.NotificationPolicy) bool {
	return policy != nil && handoffID(policy.Template) != ""
}

func (m *Manager) HandoffProfiles() map[string]HandoffProfile {
	result := make(map[string]HandoffProfile)
	for _, target := range m.handoffs {
		result[target.profile.Channel] = target.profile
	}
	return result
}

func decodeHandoffKey(text string) []byte {
	raw, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil || len(raw) != 32 || base64.StdEncoding.EncodeToString(raw) != text || bytes.Equal(raw, make([]byte, 32)) {
		return nil
	}
	return raw
}

func parseHandoffProfiles(raw, key []byte) (map[string]handoffTarget, error) {
	var entries map[string]map[string]string
	if canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &entries) != nil || len(entries) < 1 || len(entries) > 2 {
		return nil, ErrHandoffSettings
	}
	targets := map[string]handoffTarget{}
	for channel, entry := range entries {
		id := handoffID(channel)
		if id == "" || len(entry) != 3 {
			return nil, ErrHandoffSettings
		}
		endpoint := entry["url"]
		u, err := url.Parse(endpoint)
		request := decodeHandoffKey(entry["request_key"])
		pub := decodeHandoffKey(entry["receipt_public_key"])
		if err != nil || !validHTTPS(u) || !validDomain(u.Hostname()) ||
			len(endpoint) > 2048 || strings.ContainsAny(endpoint, "#\x00\r\n\t ") || u.String() != endpoint ||
			request == nil || pub == nil || bytes.Equal(pub, request) {
			return nil, ErrHandoffSettings
		}
		for _, other := range targets {
			if bytes.Equal(request, other.requestKey) {
				return nil, ErrHandoffSettings
			}
		}
		// Bind the exact endpoint and both keys independently per channel.
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("sahara/handoff-profile/v1\x00" + channel + "\x00" + endpoint + "\x00"))
		mac.Write(request)
		mac.Write(pub)
		targets[id] = handoffTarget{profile: HandoffProfile{channel, id, "https://" + u.Host, hex.EncodeToString(mac.Sum(nil))}, endpoint: endpoint, requestKey: request, receiptKey: ed25519.PublicKey(pub)}
	}
	return targets, nil
}

// Only local startup configuration can authorize a target and receipt key.
// A profile change revokes outstanding approvals before dispatch can start.
func (m *Manager) ConfigureHandoffs(ctx context.Context, path string) error {
	var targets map[string]handoffTarget
	if path != "" {
		data := readNotificationFile(path, ".handoff.json")
		defer clear(data)
		var err error
		targets, err = parseHandoffProfiles(data, m.Store.AuditKey)
		if err != nil {
			return err
		}
	}
	m.handoffs = targets
	for _, id := range []string{TicketConnectorID, SOARConnectorID} {
		var descriptor string
		var version int
		err := m.Store.DB.QueryRowContext(ctx, `SELECT url,version FROM connectors WHERE id=? AND status IN ('active','pending_approval')`, id).Scan(&descriptor, &version)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		route, _, err := store.ParseNotificationRoute(descriptor)
		if err == nil && !isHandoff(route.Policy) {
			continue
		}
		t := targets[id].profile
		if err == nil && t.ConnectorID == id && route.Policy.Template == t.Channel && route.Fingerprint == t.Fingerprint && route.Origin == t.Origin {
			continue
		}
		if err = m.Transition(ctx, id, "handoff_profile_changed", version); err != nil {
			return err
		}
	}
	return nil
}
