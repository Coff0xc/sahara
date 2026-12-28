package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const (
	NotificationBacklogLimit       = 100000
	NotificationGroupWindowSeconds = 30
)

const notificationPolicySchema = `
CREATE TABLE IF NOT EXISTS notification_groups (
 connector_id TEXT NOT NULL REFERENCES connectors(id), connector_version INTEGER NOT NULL,
 group_key TEXT NOT NULL, window INTEGER NOT NULL,
 delivery_id TEXT NOT NULL UNIQUE REFERENCES notification_deliveries(id) ON DELETE CASCADE,
 event_count INTEGER NOT NULL DEFAULT 1, closed INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(connector_id,connector_version,group_key,window)
);
CREATE TABLE IF NOT EXISTS notification_rate (
 connector_id TEXT PRIMARY KEY REFERENCES connectors(id), minute INTEGER NOT NULL, used INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS notification_counters (
 name TEXT PRIMARY KEY, total INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS notification_latency (
 id INTEGER PRIMARY KEY CHECK(id=1), samples INTEGER NOT NULL DEFAULT 0, total REAL NOT NULL DEFAULT 0,
 le1 INTEGER NOT NULL DEFAULT 0,le5 INTEGER NOT NULL DEFAULT 0,le30 INTEGER NOT NULL DEFAULT 0,
 le120 INTEGER NOT NULL DEFAULT 0,le600 INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO notification_latency(id) VALUES(1);
INSERT INTO notification_counters(name,total)
 SELECT 'backlog',(SELECT COUNT(*) FROM notification_deliveries WHERE status NOT IN ('delivered','canceled','retracted'))
 WHERE NOT EXISTS(SELECT 1 FROM notification_counters WHERE name='backlog');
CREATE TRIGGER IF NOT EXISTS notification_backlog_added AFTER INSERT ON notification_deliveries
 WHEN NEW.status NOT IN ('delivered','canceled','retracted') BEGIN
 UPDATE notification_counters SET total=total+1 WHERE name='backlog'; END;
CREATE TRIGGER IF NOT EXISTS notification_backlog_removed AFTER DELETE ON notification_deliveries
 WHEN OLD.status NOT IN ('delivered','canceled','retracted') BEGIN
 UPDATE notification_counters SET total=total-1 WHERE name='backlog'; END;
CREATE TRIGGER IF NOT EXISTS notification_backlog_changed AFTER UPDATE OF status ON notification_deliveries
 WHEN (NEW.status NOT IN ('delivered','canceled','retracted'))<>(OLD.status NOT IN ('delivered','canceled','retracted')) BEGIN
 UPDATE notification_counters SET total=total+(NEW.status NOT IN ('delivered','canceled','retracted'))-
  (OLD.status NOT IN ('delivered','canceled','retracted')) WHERE name='backlog'; END;
`

// UnmarshalJSON uses exact policy member names so that offline previews,
// connector submissions and stored policies all interpret the same object.
func (p *NotificationPolicy) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return ErrNotificationPolicy
	}
	for name, value := range fields {
		switch name {
		case "template", "kinds", "minimum_severity", "minimum_agent_risk", "window_seconds", "mute_from", "mute_until":
		default:
			return ErrNotificationPolicy
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return ErrNotificationPolicy
		}
	}
	// Preserve the standard object's omitted-field behaviour, while refusing
	// malformed input without partially mutating an established policy.
	type wire NotificationPolicy
	next := wire(*p)
	next.Kinds = slices.Clone(p.Kinds)
	if json.Unmarshal(raw, &next) != nil {
		return ErrNotificationPolicy
	}
	*p = NotificationPolicy(next)
	return nil
}

type notificationTarget struct {
	id      string
	version int
	policy  *NotificationPolicy
	invalid bool
}

func notificationTargets(ctx context.Context, tx *sql.Tx) ([]notificationTarget, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,version,url FROM connectors WHERE status='active' ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []notificationTarget
	for rows.Next() {
		var target notificationTarget
		var encoded string
		if err := rows.Scan(&target.id, &target.version, &encoded); err != nil {
			return nil, err
		}
		route, _, err := ParseNotificationRoute(encoded)
		target.policy, target.invalid = route.Policy, err != nil
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

func notificationGroup(kind string, detail map[string]any) string {
	if kind != "decoy.hit" {
		return ""
	}
	node, _ := detail["node_id"].(string)
	decoy, _ := detail["decoy_id"].(string)
	generation, _ := detail["generation"].(int)
	if node == "" || decoy == "" || generation < 1 {
		return ""
	}
	// Bound the key and keep it independent of any visitor-supplied fields.
	body, _ := json.Marshal([]any{node, decoy, generation})
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func enqueueNotificationTx(ctx context.Context, tx *sql.Tx, id, kind string, detail map[string]any, now time.Time, capacity int) error {
	created := float64(now.UnixNano()) / 1e9
	payload, err := json.Marshal(map[string]any{"schema_version": 1, "id": id, "type": kind, "created": created, "data": detail})
	if err != nil {
		return err
	}
	// Keep the immutable notification event even if no connector can accept
	// it. Duplicate ingress cannot fan out to connectors approved later.
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO notification_events(id,kind,payload,created) VALUES(?,?,?,?)", id, kind, string(payload), created)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 0 {
		return err
	}
	targets, err := notificationTargets(ctx, tx)
	if err != nil || len(targets) == 0 {
		return err
	}
	backlog, err := NotificationBacklog(ctx, tx)
	if err != nil {
		return err
	}
	aggregated, omitted := 0, 0
	for _, target := range targets {
		reason := target.policy.Filter(kind, detail, now)
		if target.invalid {
			reason = "invalid_route"
		}
		if reason != "" {
			if err := recordNotificationPolicyOutcome(ctx, tx, target.id, reason); err != nil {
				return err
			}
			continue
		}
		key, seconds := target.policy.Group(kind, detail)
		var window int64
		scheduled := created
		if key != "" {
			window = now.Unix() / seconds
			scheduled = float64((window + 1) * seconds)
			result, err := tx.ExecContext(ctx, `
 UPDATE notification_groups SET event_count=event_count+1
 WHERE connector_id=? AND connector_version=? AND group_key=? AND window=? AND closed=0
  AND EXISTS(SELECT 1 FROM notification_deliveries d WHERE d.id=delivery_id AND d.status='pending' AND d.attempts=0)`,
				target.id, target.version, key, window)
			if err != nil {
				return err
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if changed == 1 {
				if err := recordNotificationPolicyOutcome(ctx, tx, target.id, "aggregated"); err != nil {
					return err
				}
				aggregated++
				continue
			}
		}
		if backlog >= capacity {
			if err := recordNotificationPolicyOutcome(ctx, tx, target.id, "omitted_capacity"); err != nil {
				return err
			}
			omitted++
			continue
		}
		deliveryID := target.id + ":" + id
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated,connector_version)
 VALUES(?,?,?,'pending',?,?,?,?)`, deliveryID, target.id, id, scheduled, created, created, target.version); err != nil {
			return err
		}
		backlog++
		if key != "" {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO notification_groups
 (connector_id,connector_version,group_key,window,delivery_id) VALUES(?,?,?,?,?)`, target.id, target.version, key, window, deliveryID); err != nil {
				return err
			}
		}
	}
	if err := IncrementNotificationCounter(ctx, tx, "aggregated", aggregated); err != nil {
		return err
	}
	return IncrementNotificationCounter(ctx, tx, "omitted_capacity", omitted)
}

func NotificationBacklog(ctx context.Context, tx *sql.Tx) (int, error) {
	var count int
	err := tx.QueryRowContext(ctx, "SELECT total FROM notification_counters WHERE name='backlog'").Scan(&count)
	return count, err
}

func IncrementNotificationCounter(ctx context.Context, tx *sql.Tx, name string, count int) error {
	if count == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO notification_counters(name,total) VALUES(?,?)
 ON CONFLICT(name) DO UPDATE SET total=total+excluded.total`, name, count)
	return err
}
