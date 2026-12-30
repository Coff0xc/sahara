package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"math"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

func enterpriseEventScopeTx(ctx context.Context, tx *sql.Tx, b enterprise.Binding) (enterprise.EventScope, error) {
	// A restore deliberately rotates siem_stream.uuid. Revision 1 and
	// the audit chain root survive this operation, unlike that cursor.
	var first, root string
	if err := tx.QueryRowContext(ctx, `SELECT i.digest,a.hash FROM enterprise_inventory i CROSS JOIN audit a WHERE i.revision=1 AND a.id=1 AND i.binding=?`, b.Key()).Scan(&first, &root); err != nil {
		if err == sql.ErrNoRows {
			return enterprise.EventScope{}, enterprise.ErrScope
		}
		return enterprise.EventScope{}, err
	}
	if len(first) != 64 || len(root) != 64 {
		return enterprise.EventScope{}, enterprise.ErrScope
	}
	h := sha256.Sum256([]byte("sahara/site-lineage/v1/" + b.Tenant + "/" + b.Site + "/" + first + "/" + root))
	return enterprise.EventScope{Binding: b, Lineage: "site-" + hex.EncodeToString(h[:24])}, nil
}

// EnterpriseEvent projects a v23 record under a confirmed site binding.
// The recovery lineage is derived from immutable, local enrollment history.
// No historical generation is inferred from a current registration and no
// ciphertext, source address, request or response body is fetched.
func (s *Store) EnterpriseEvent(ctx context.Context, b enterprise.Binding, id string) (enterprise.EventEnvelope, error) {
	var ev enterprise.EventEnvelope
	if !searchEventID.MatchString(id) {
		return ev, enterprise.ErrEvent
	}
	key, ssh := strings.CutPrefix(id, "ssh-close-")
	parsed, err := uuid.Parse(key)
	if err != nil || parsed == uuid.Nil {
		return ev, enterprise.ErrEvent
	}
	kind := "interaction"
	if ssh {
		kind = "ssh_closed"
	}
	err = s.Read(ctx, func(tx *sql.Tx) error {
		if err := requireEnterpriseHome(ctx, tx, b, false); err != nil {
			return err
		}
		scope, err := enterpriseEventScopeTx(ctx, tx, b)
		if err != nil {
			return err
		}
		if !ssh && enterprise.ActivityEventID(key) {
			enabled, err := regionalActivityLayout(ctx, tx)
			if err != nil {
				return err
			}
			if enabled {
				owned, err := s.hasEnterpriseActivityTx(ctx, tx, key)
				if err != nil {
					return err
				}
				if owned {
					return ErrRegionalActivity
				}
			} else {
				if err := s.verifyActivityAudit(ctx, tx); err != nil {
					return err
				}
				activity, found, err := readActivityRecord(ctx, tx, scope, key)
				if err != nil {
					return err
				}
				if found {
					var legacy bool
					if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM events WHERE id=?) OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=?)", key, key).Scan(&legacy); err != nil {
						return err
					}
					if legacy {
						return enterprise.ErrEvent
					}
					ev = activity.Receipt.Event
					return nil
				}
			}
		}
		rows, err := tx.QueryContext(ctx, eventSearchExact, kind, key)
		if err != nil {
			return err
		}
		defer rows.Close()
		if !rows.Next() {
			if err = rows.Err(); err != nil {
				return err
			}
			return sql.ErrNoRows
		}
		match, err := readEventMatch(rows)
		if err != nil {
			return err
		}
		if match.ID != id || match.Kind != kind || rows.Next() {
			return enterprise.ErrEvent
		}
		if err = rows.Err(); err != nil {
			return err
		}
		ev = enterprise.EventEnvelope{EventScope: scope, Version: 2, ID: key, Received: match.Created.UTC(),
			Action: match.Action, Origin: "unknown", Result: "unknown", Clock: "unknown"}
		if match.NodeSource == "evidence" || match.NodeSource == "connection" {
			ev.Node = match.Node
		}
		if ssh {
			var observed float64
			if err = tx.QueryRowContext(ctx, "SELECT fingerprint,observed_at FROM ssh_lifecycle WHERE id=? AND stage='closed'", key).Scan(&ev.Fingerprint, &observed); err != nil {
				return err
			}
			if observed > 0 && observed < 253402300800 {
				seconds, frac := math.Modf(observed)
				ev.Observed = time.Unix(int64(seconds), int64(frac*1e9)).UTC()
			}
			ev.EvidenceRef = key
		} else {
			var evidence, decision bool
			if err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT fingerprint FROM requests WHERE event_id=?),''),
                EXISTS(SELECT 1 FROM event_evidence WHERE event_id=?),
                EXISTS(SELECT 1 FROM event_risk WHERE event_id=?)`, key, key, key).Scan(&ev.Fingerprint, &evidence, &decision); err != nil {
				return err
			}
			if evidence {
				ev.EvidenceRef = key
			}
			if decision {
				ev.DecisionRef = key
			}
		}
		if ev.Fingerprint != "" {
			if len(ev.Fingerprint) != 64 || ev.Fingerprint != strings.ToLower(ev.Fingerprint) {
				return enterprise.ErrEvent
			}
			if _, err = hex.DecodeString(ev.Fingerprint); err != nil {
				return enterprise.ErrEvent
			}
		}
		return nil
	})
	if err != nil {
		return enterprise.EventEnvelope{}, err
	}
	return ev, nil
}
