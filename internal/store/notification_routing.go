package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// NotificationPolicy applies to newly inserted notification events, never to
// their source facts, recovery actions, or previously frozen deliveries.
type NotificationPolicy struct {
	Template         string   `json:"template"`
	Kinds            []string `json:"kinds"`
	MinimumSeverity  string   `json:"minimum_severity"`
	MinimumAgentRisk int      `json:"minimum_agent_risk"`
	WindowSeconds    int64    `json:"window_seconds"`
	MuteFrom         int64    `json:"mute_from,omitempty"`
	MuteUntil        int64    `json:"mute_until,omitempty"`
}

var ErrNotificationPolicy = errors.New("invalid notification policy")

func (p NotificationPolicy) Validate() error {
	if !slices.Contains([]string{"webhook", "slack", "wecom", "teams_card", "email", "ticket", "soar"}, p.Template) || (p.MinimumSeverity != "medium" && p.MinimumSeverity != "high") ||
		p.MinimumAgentRisk < 35 || p.MinimumAgentRisk > 100 || len(p.Kinds) < 1 || len(p.Kinds) > 3 ||
		!slices.Contains([]int64{0, 30, 60, 300, 900}, p.WindowSeconds) {
		return ErrNotificationPolicy
	}
	for i, k := range p.Kinds {
		if (k != "alert.raised" && k != "agent.assessment" && k != "decoy.hit") || slices.Contains(p.Kinds[:i], k) {
			return ErrNotificationPolicy
		}
	}
	if (p.MuteFrom != 0 || p.MuteUntil != 0) && (p.MuteFrom < 1 || p.MuteUntil <= p.MuteFrom || p.MuteUntil-p.MuteFrom > 7*86400) {
		return ErrNotificationPolicy
	}
	return nil
}

// ValidateSubmission limits an administrator's ability to accidentally leave
// a dormant mute far in the future. Past windows in active policies stay valid.
func (p NotificationPolicy) ValidateSubmission(now time.Time) error {
	if p.MuteUntil != 0 && (p.MuteUntil <= now.Unix() || p.MuteFrom > now.Unix()+30*86400) {
		return ErrNotificationPolicy
	}
	return p.Validate()
}

// The original column used to carry an HTTPS destination. New managed routes
// expose only a public descriptor. A legacy dispatcher cannot post to this
// non-URL, and its Fernet decoder also rejects the versioned secret envelope.
type NotificationRoute struct {
	Origin      string              `json:"origin"`
	Fingerprint string              `json:"fingerprint"`
	Policy      *NotificationPolicy `json:"policy,omitempty"`
}

func (r NotificationRoute) Encode() string {
	data, _ := json.Marshal(r)
	return "route-v1:" + string(data)
}

func ParseNotificationRoute(encoded string) (route NotificationRoute, legacy bool, err error) {
	if encoded == "" || (len(encoded) >= 8 && strings.EqualFold(encoded[:8], "https://")) {
		return NotificationRoute{}, true, nil
	}
	raw, ok := strings.CutPrefix(encoded, "route-v1:")
	if !ok || len(raw) > 4096 || json.Unmarshal([]byte(raw), &route) != nil || route.Encode() != encoded ||
		len(route.Fingerprint) != 64 ||
		(route.Policy != nil && route.Policy.Validate() != nil) {
		return NotificationRoute{}, false, ErrNotificationPolicy
	}
	origin, err := url.Parse(route.Origin)
	scheme := "https://"
	if route.Policy != nil && route.Policy.Template == "email" {
		scheme = "mail://"
	}
	if err != nil || origin.Hostname() == "" || route.Origin != scheme+origin.Host || (scheme == "mail://" && origin.Hostname() != origin.Host) {
		return NotificationRoute{}, false, ErrNotificationPolicy
	}
	if _, err := hex.DecodeString(route.Fingerprint); err != nil {
		return NotificationRoute{}, false, ErrNotificationPolicy
	}
	return route, false, nil
}

// Outcome names are fixed. Raw data is never copied to a grouping key, policy
// counter, audit detail or preview.
func (p *NotificationPolicy) Filter(kind string, detail map[string]any, now time.Time) string {
	if p == nil {
		return ""
	}
	if !slices.Contains(p.Kinds, kind) {
		return "filtered_kind"
	}
	switch kind {
	case "alert.raised":
		level, _ := detail["severity"].(string)
		if level != "high" && (level != "medium" || p.MinimumSeverity == "high") {
			return "below_threshold"
		}
	case "agent.assessment":
		score, ok := detail["risk"].(int)
		if !ok || score < p.MinimumAgentRisk || score > 100 {
			return "below_threshold"
		}
	}
	if now.Unix() >= p.MuteFrom && now.Unix() < p.MuteUntil {
		return "muted"
	}
	return ""
}

func (p *NotificationPolicy) Group(kind string, detail map[string]any) (string, int64) {
	if p == nil {
		return notificationGroup(kind, detail), NotificationGroupWindowSeconds
	}
	if p.WindowSeconds == 0 {
		return "", 0
	}
	var parts []any
	switch kind {
	case "decoy.hit":
		return notificationGroup(kind, detail), p.WindowSeconds
	case "alert.raised":
		sensor, _ := detail["sensor_id"].(string)
		level, _ := detail["severity"].(string)
		if sensor == "" || level == "" {
			return "", 0
		}
		parts = []any{kind, sensor, level}
	case "agent.assessment":
		node, _ := detail["node_id"].(string)
		decision, _ := detail["decision"].(string)
		score, ok := detail["risk"].(int)
		if node == "" || decision == "" || !ok {
			return "", 0
		}
		parts = []any{kind, node, decision, score}
	default:
		return "", 0
	}
	body, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(body)), p.WindowSeconds
}

func recordNotificationPolicyOutcome(ctx context.Context, tx *sql.Tx, target, reason string) error {
	if err := IncrementNotificationCounter(ctx, tx, "route:"+target+":"+reason, 1); err != nil {
		return err
	}
	if reason == "aggregated" || reason == "omitted_capacity" {
		return nil
	} // global counters recorded by enqueueNotificationTx
	return IncrementNotificationCounter(ctx, tx, reason, 1)
}
