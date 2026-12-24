package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/model"
)

// TraceEvent is one recorded observation in a credential chain.
type TraceEvent struct {
	Relation     string  `json:"relation"`
	EventID      string  `json:"event_id"`
	SessionID    string  `json:"session_id"`
	SensorID     string  `json:"sensor_id"`
	NodeID       string  `json:"node_id"`
	Transport    string  `json:"transport"`
	Target       string  `json:"target"`
	Method       string  `json:"method"`
	Signals      string  `json:"signals"`
	CredentialID string  `json:"credential_id"`
	PlacementID  string  `json:"placement_id"`
	KeyScheme    string  `json:"key_scheme"`
	SourceRef    string  `json:"source_ref"`
	Created      float64 `json:"created"`
}

// CredentialChain is the retrospective answer for one login event: which lure
// was used, where it was planted, and every later use of the same token.
type CredentialChain struct {
	Bindings     []CredentialBinding `json:"root_bindings"`
	Gaps         []string            `json:"gaps"`
	RootEventID  string              `json:"root_event_id"`
	Correlation  string              `json:"correlation_key"`
	CredentialID string              `json:"credential_id"`
	PlacementID  string              `json:"placement_id"`
	Protocols    []string            `json:"protocols"`
	KeySchemes   []string            `json:"key_schemes"`
	FirstSeen    float64             `json:"first_seen"`
	LastSeen     float64             `json:"last_seen"`
	Events       []TraceEvent        `json:"events"`
	Complete     bool                `json:"complete"`
	Warning      string              `json:"warning,omitempty"`
	// Boundaries are facts the store cannot prove, kept next to the chain so a
	// reader cannot mistake correlation for identity.
	Boundaries []string `json:"boundaries"`
}

var ErrTraceMissing = errors.New("event not found for credential trace")

type CredentialBinding struct {
	CredentialID   string `json:"credential_id"`
	PlacementID    string `json:"placement_id"`
	Relation       string `json:"relation"`
	CorrelationKey string `json:"-"`
	Scheme         string `json:"key_scheme"`
}

var ErrBindingMissing = errors.New("credential is not bound to the selected event")

// Earlier schemas retained only the first key per session. Do not manufacture
// provenance by copying that key to every event during a migration.
const credentialSchema = `
CREATE TABLE IF NOT EXISTS credential_links(
 event_id TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
 credential_id TEXT NOT NULL, placement_id TEXT NOT NULL, correlation_key TEXT NOT NULL,
 scheme TEXT NOT NULL CHECK(scheme IN ('derived_v1','per_node_fallback')),
 relation TEXT NOT NULL CHECK(relation IN ('presented','generated')),
 PRIMARY KEY(event_id,credential_id,relation)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS events_credential ON events(credential_id) WHERE credential_id<>'';
CREATE INDEX IF NOT EXISTS credential_lookup ON credential_links(credential_id,correlation_key,scheme,placement_id);
CREATE TABLE IF NOT EXISTS credential_gaps(credential_id TEXT PRIMARY KEY) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS credential_removed AFTER DELETE ON credential_links BEGIN
 INSERT OR IGNORE INTO credential_gaps SELECT OLD.credential_id WHERE EXISTS
  (SELECT 1 FROM credential_links WHERE credential_id=OLD.credential_id);
 DELETE FROM credential_gaps WHERE credential_id=OLD.credential_id AND NOT EXISTS
  (SELECT 1 FROM credential_links WHERE credential_id=OLD.credential_id);
END;`

func insertCredentialLinks(ctx context.Context, tx *sql.Tx, event Event) error {
	insert := func(id, placement, key, scheme, relation string) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO credential_links(event_id,credential_id,placement_id,correlation_key,scheme,relation)
 VALUES(?,?,?,?,?,?)`, event.ID, id, placement, key, scheme, relation)
		return err
	}
	if event.CredentialID != "" && event.CorrelationKey != "" {
		if err := insert(event.CredentialID, event.PlacementID, event.CorrelationKey, event.KeyScheme, "presented"); err != nil {
			return err
		}
	}
	for _, d := range event.Disclosures {
		if err := insert(d.CredentialID, d.PlacementID, d.CorrelationKey, d.KeyScheme, "generated"); err != nil {
			return err
		}
	}
	return nil
}

func (value *Store) TraceByEvent(ctx context.Context, eventID string) (CredentialChain, error) {
	return value.TraceCredential(ctx, eventID, "")
}

// TraceCredential reads the root and all its direct links in a single snapshot.
// Other events in the same session remain accessible through the session API.
func (value *Store) TraceCredential(ctx context.Context, eventID, credential string) (CredentialChain, error) {
	c := CredentialChain{RootEventID: eventID, Events: []TraceEvent{}, Bindings: []CredentialBinding{}, Gaps: []string{},
		Boundaries: []string{
			"仅包含与所选凭据、投放点、关联键及方案一致的留存事件；会话上下文不代表使用了同一凭据。",
			"generated 表示生成材料，不能证明客户端收到了内容。凭据关联不证明操作者身份。",
			"complete 只描述当前留存范围内已知的关联缺口，不证明采集覆盖率。",
		}}
	err := value.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT credential_id,placement_id,relation,correlation_key,scheme
 FROM credential_links WHERE event_id=? ORDER BY relation='presented' DESC,credential_id`, eventID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var b CredentialBinding
			if err := rows.Scan(&b.CredentialID, &b.PlacementID, &b.Relation, &b.CorrelationKey, &b.Scheme); err != nil {
				rows.Close()
				return err
			}
			c.Bindings = append(c.Bindings, b)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		const fields = `SELECT e.id,e.session_id,s.sensor_id,COALESCE(v.node_id,''),s.transport,e.target,e.method,e.signals,
 COALESCE(v.source_ref,''),e.created,`
		const sessions = ` JOIN sessions s ON s.id=e.session_id LEFT JOIN event_evidence v ON v.event_id=e.id `
		query := fields + `e.credential_id,e.placement_id,'','unbound' FROM events e` + sessions + ` WHERE e.id=?`
		args := []any{eventID}
		if len(c.Bindings) > 0 {
			b := c.Bindings[0]
			if credential != "" {
				index := slices.IndexFunc(c.Bindings, func(v CredentialBinding) bool { return v.CredentialID == credential })
				if index < 0 {
					return ErrBindingMissing
				}
				b = c.Bindings[index]
			}
			c.Correlation, c.CredentialID, c.PlacementID = b.CorrelationKey, b.CredentialID, b.PlacementID
			var pruned, other, unbound bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM credential_gaps WHERE credential_id=?1),
 EXISTS(SELECT 1 FROM credential_links WHERE credential_id=?1 AND
 (correlation_key<>?2 OR scheme<>?3 OR placement_id<>?4)),
 EXISTS(SELECT 1 FROM events e WHERE e.credential_id<>'' AND e.credential_id=?1 AND NOT EXISTS
 (SELECT 1 FROM credential_links l WHERE l.event_id=e.id AND l.credential_id=?1 AND l.relation='presented'))`, b.CredentialID, b.CorrelationKey, b.Scheme, b.PlacementID).Scan(&pruned, &other, &unbound); err != nil {
				return err
			}
			if unbound {
				c.Gaps = append(c.Gaps, "event_binding_unavailable")
			}
			if pruned {
				c.Gaps = append(c.Gaps, "retention_gap")
			}
			if other {
				c.Gaps = append(c.Gaps, "different_binding")
			}
			if b.Scheme != model.KeySchemeDerived {
				c.Gaps = append(c.Gaps, "per_node_fallback")
			}
			// If a single response both accepted and generated this credential,
			// preserve both facts without double-counting the underlying event.
			query = fields + `l.credential_id,l.placement_id,l.scheme,
 CASE WHEN COUNT(*)=2 THEN 'presented_and_generated' ELSE MIN(l.relation) END
 FROM credential_links l JOIN events e ON e.id=l.event_id` + sessions + `
 WHERE l.credential_id=?1 AND l.correlation_key=?2 AND l.scheme=?3 AND l.placement_id=?4
 AND (?3='derived_v1' OR COALESCE('node:'||v.node_id,'sensor:'||s.sensor_id)=
 (SELECT COALESCE('node:'||evidence.node_id,'sensor:'||r.sensor_id) FROM events t
 JOIN sessions r ON r.id=t.session_id LEFT JOIN event_evidence evidence ON evidence.event_id=t.id WHERE t.id=?5))
 GROUP BY e.id ORDER BY e.created,e.id`
			args = []any{b.CredentialID, b.CorrelationKey, b.Scheme, b.PlacementID, eventID}
		}
		rows, err = tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item TraceEvent
			if err := rows.Scan(&item.EventID, &item.SessionID, &item.SensorID, &item.NodeID, &item.Transport, &item.Target, &item.Method, &item.Signals, &item.SourceRef, &item.Created, &item.CredentialID, &item.PlacementID, &item.KeyScheme, &item.Relation); err != nil {
				return err
			}
			if !slices.Contains(c.Protocols, item.Transport) {
				c.Protocols = append(c.Protocols, item.Transport)
			}
			if item.KeyScheme != "" && !slices.Contains(c.KeySchemes, item.KeyScheme) {
				c.KeySchemes = append(c.KeySchemes, item.KeyScheme)
			}
			c.Events = append(c.Events, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(c.Events) == 0 {
			return ErrTraceMissing
		}
		if len(c.Bindings) == 0 {
			if credential != "" {
				return ErrBindingMissing
			}
			c.CredentialID, c.PlacementID = c.Events[0].CredentialID, c.Events[0].PlacementID
			c.Gaps = append(c.Gaps, "event_binding_unavailable")
		}
		c.FirstSeen, c.LastSeen = c.Events[0].Created, c.Events[len(c.Events)-1].Created
		c.Complete = len(c.Gaps) == 0
		c.Warning = strings.Join(c.Gaps, ", ")
		return nil
	})
	return c, err
}
