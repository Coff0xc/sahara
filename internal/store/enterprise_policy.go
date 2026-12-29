package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

// A hold outlives the reviewer's login and never grants read access. Do not
// rewrite an evidence approval's expiry to implement a retention exception.
const enterpriseHoldSchema = `CREATE TABLE IF NOT EXISTS enterprise_holds(
 resource TEXT NOT NULL CHECK(resource IN ('session','ssh','agent')),
 object_id TEXT NOT NULL, expires INTEGER NOT NULL CHECK(expires>0),
 PRIMARY KEY(resource,object_id));`

type EnterpriseHold struct {
	Resource string `json:"resource"`
	Object   string `json:"object_id"`
	Until    int64  `json:"expires_at"`
}

func (h EnterpriseHold) Valid(now time.Time) bool {
	return (h.Resource == "session" || h.Resource == "ssh" || h.Resource == "agent") &&
		casework.ValidID(h.Object) && h.Until > now.Unix() && h.Until <= now.Add(365*24*time.Hour).Unix()
}

// Check the persisted home in the same snapshot as protected work. Only the
// initial directory import can run on a site without a committed home.
func requireEnterpriseHome(ctx context.Context, tx *sql.Tx, b enterprise.Binding, bootstrap bool) error {
	if parsed, err := enterprise.ParseBinding(b.Key()); err != nil || parsed != b {
		return enterprise.ErrScope
	}
	var present bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='enterprise_inventory')").Scan(&present); err != nil {
		return err
	}
	if !present {
		if bootstrap {
			return nil
		}
		return enterprise.ErrScope
	}
	var key string
	if err := tx.QueryRowContext(ctx, "SELECT binding FROM enterprise_inventory ORDER BY revision DESC LIMIT 1").Scan(&key); err != nil {
		return err
	}
	if key != b.Key() {
		return enterprise.ErrScope
	}
	return nil
}

func (s *Store) RequireEnterpriseHome(ctx context.Context, b enterprise.Binding, bootstrap bool) error {
	return s.Read(ctx, func(tx *sql.Tx) error { return requireEnterpriseHome(ctx, tx, b, bootstrap) })
}

// SetEnterpriseHold only extends an existing deadline. An early release
// requires an independent process and is deliberately not a side effect of
// revoking an evidence reader. The audit contains no original object ID.
func (s *Store) SetEnterpriseHold(ctx context.Context, b enterprise.Binding, h EnterpriseHold, now time.Time) error {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.ID == "" || actor.Role != "approver" || actor.Reference == "" || !h.Valid(now) {
		return ErrEvidenceApproval
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := requireEnterpriseHome(ctx, tx, b, false); err != nil {
			return err
		}
		source := map[string]string{"session": "sessions", "ssh": "ssh_connections", "agent": "agent_events"}[h.Resource]
		var ok bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+source+" WHERE id=?)", h.Object).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrOperationMissing
		}
		if err := s.managementSchema(ctx, tx, enterpriseHoldSchema, "enterprise_holds"); err != nil {
			return err
		}
		var old int64
		err := tx.QueryRowContext(ctx, "SELECT expires FROM enterprise_holds WHERE resource=? AND object_id=?", h.Resource, h.Object).Scan(&old)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if h.Until < old {
			return ErrStateConflict
		}
		if h.Until == old {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO enterprise_holds(resource,object_id,expires) VALUES(?,?,?) ON CONFLICT(resource,object_id) DO UPDATE SET expires=excluded.expires`, h.Resource, h.Object, h.Until); err != nil {
			return err
		}
		ref := sha256.Sum256([]byte(b.Key() + "/" + h.Resource + "/" + h.Object))
		return s.Audit(ctx, tx, "enterprise_hold_set", map[string]any{"resource": h.Resource, "ref": hex.EncodeToString(ref[:]), "expires_at": h.Until})
	})
}
