package notify

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/store"
)

// New writes protect the full destination, including path tokens. Both the
// public route and the submitted version are bound inside the sealed record.
type destination struct {
	HandoffProfile string                    `json:"handoff_profile,omitempty"`
	MailProfile    string                    `json:"mail_profile,omitempty"`
	ID             string                    `json:"id"`
	Version        int                       `json:"version"`
	URL            string                    `json:"url"`
	Secret         string                    `json:"secret"`
	Policy         *store.NotificationPolicy `json:"policy,omitempty"`
}

var errDestination = errors.New("notification destination unavailable")
var slackPath = regexp.MustCompile(`^/services/[A-Za-z0-9_-]{1,128}/[A-Za-z0-9_-]{1,128}/[A-Za-z0-9_-]{1,256}$`)

func validHTTPS(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.Opaque == ""
}
func publicEndpoint(endpoint string, policy *store.NotificationPolicy) bool {
	if len(endpoint) > 2048 || !utf8.ValidString(endpoint) || strings.ContainsAny(endpoint, "#\x00\r\n\t ") {
		return false
	}
	u, err := url.Parse(endpoint)
	if err != nil || !validHTTPS(u) {
		return false
	}
	if policy != nil && policy.Template == "slack" {
		return u.Host == "hooks.slack.com" && u.RawPath == "" && slackPath.MatchString(u.Path)
	}
	return true
}

func validDestination(endpoint string, policy *store.NotificationPolicy, secret string) bool {
	if !publicEndpoint(endpoint, policy) {
		return false
	}
	if policy != nil && policy.Template == "slack" {
		return secret == ""
	}
	return len(secret) >= 32 && len(secret) <= 256 && !strings.ContainsAny(secret, "\x00\r\n")
}

// DestinationFingerprint lets the destination owner provide the approver with
// an independent digest without sharing a bearer URL. No request is made.
func DestinationFingerprint(template string, raw []byte) (string, error) {
	hash := sha256.New()
	switch template {
	case "wecom":
		if !wecomKey.Match(raw) {
			return "", errDestination
		}
		hash.Write([]byte(wecomEndpoint))
	case "slack", "teams_card", "webhook":
		if !publicEndpoint(string(raw), &store.NotificationPolicy{Template: template}) {
			return "", errDestination
		}
	default:
		return "", errDestination
	}
	hash.Write(raw)
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func routeFor(endpoint string, policy *store.NotificationPolicy) (store.NotificationRoute, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return store.NotificationRoute{}, errDestination
	}
	return store.NotificationRoute{Origin: "https://" + u.Host, Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte(endpoint))), Policy: policy}, nil
}

func (m *Manager) bindRoute(id string, input Input) (store.NotificationRoute, error) {
	if isWeCom(input.Policy) {
		if id != WeComConnectorID || !validWeCom(input) {
			return store.NotificationRoute{}, store.ErrNotificationPolicy
		}
		return routeFor(wecomEndpoint+input.Secret, input.Policy)
	}
	if id == WeComConnectorID {
		return store.NotificationRoute{}, store.ErrNotificationPolicy
	}
	if isHandoff(input.Policy) {
		if id != handoffID(input.Policy.Template) {
			return store.NotificationRoute{}, store.ErrNotificationPolicy
		}
		profile, ok := m.handoffs[id]
		if !ok || input.HandoffProfile != profile.profile.Fingerprint {
			return store.NotificationRoute{}, store.ErrStateConflict
		}
		return store.NotificationRoute{Origin: profile.profile.Origin, Fingerprint: profile.profile.Fingerprint, Policy: input.Policy}, nil
	}
	if handoffChannel(id) != "" {
		return store.NotificationRoute{}, store.ErrNotificationPolicy
	}
	if isEmail(input.Policy) {
		if id != MailConnectorID {
			return store.NotificationRoute{}, store.ErrNotificationPolicy
		}
		if m.mail == nil || input.MailProfile != m.mail.fingerprint {
			return store.NotificationRoute{}, store.ErrStateConflict
		}
		return store.NotificationRoute{Origin: "mail://" + m.mail.domain, Fingerprint: m.mail.fingerprint, Policy: input.Policy}, nil
	}
	if id == MailConnectorID {
		return store.NotificationRoute{}, store.ErrNotificationPolicy
	}
	return routeFor(input.URL, input.Policy)
}

func (m *Manager) sealDestination(vault *fernet.Key, id string, input Input) (store.NotificationRoute, string, error) {
	route, err := m.bindRoute(id, input)
	if err != nil {
		return route, "", err
	}
	raw, err := json.Marshal(destination{ID: id, Version: input.ExpectedVersion + 1, URL: input.URL, Secret: input.Secret, Policy: input.Policy, MailProfile: input.MailProfile, HandoffProfile: input.HandoffProfile})
	if err != nil {
		return route, "", err
	}
	defer clear(raw)
	sealed, err := vault.Encrypt(raw)
	return route, "destination-v1:" + sealed, err
}

func (m *Manager) openDestination(vault *fernet.Key, id string, submittedVersion int, descriptor, sealed string) (string, []byte, *store.NotificationPolicy, error) {
	_, legacy, err := store.ParseNotificationRoute(descriptor)
	if err != nil {
		return "", nil, nil, errDestination
	}
	blob, managed := strings.CutPrefix(sealed, "destination-v1:")
	if legacy == managed || legacy && id == WeComConnectorID {
		return "", nil, nil, errDestination
	}
	raw, err := vault.Decrypt(blob)
	if err != nil {
		return "", nil, nil, errDestination
	}
	if legacy {
		if !validDestination(descriptor, nil, string(raw)) {
			clear(raw)
			return "", nil, nil, errDestination
		}
		return descriptor, raw, nil, nil
	}
	defer clear(raw)
	var d destination
	if json.Unmarshal(raw, &d) != nil || d.ID != id || d.Version != submittedVersion {
		return "", nil, nil, errDestination
	}
	input := Input{Label: "verified", URL: d.URL, Secret: d.Secret, Policy: d.Policy, MailProfile: d.MailProfile, HandoffProfile: d.HandoffProfile}
	route, err := m.bindRoute(id, input)
	if err != nil || route.Encode() != descriptor || Validate(input) != nil {
		return "", nil, nil, errDestination
	}
	return d.URL, []byte(d.Secret), d.Policy, nil
}

func connectorAudit(id string, version int, route store.NotificationRoute) map[string]any {
	detail := map[string]any{"connector_id": id, "version": version, "destination_sha256": route.Fingerprint}
	if p := route.Policy; p != nil {
		detail["template"] = p.Template
		detail["kinds"] = p.Kinds
		detail["minimum_severity"] = p.MinimumSeverity
		detail["minimum_agent_risk"] = p.MinimumAgentRisk
		detail["window_seconds"] = p.WindowSeconds
		detail["mute_from"] = p.MuteFrom
		detail["mute_until"] = p.MuteUntil
	}
	return detail
}
