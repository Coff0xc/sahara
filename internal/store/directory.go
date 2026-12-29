package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// Each snapshot is immutable. A change in site ownership cannot be inferred
// from environment variables on restart, even when a node ID happens to match.
const directorySchema = `CREATE TABLE IF NOT EXISTS enterprise_inventory(
 revision INTEGER PRIMARY KEY CHECK(revision>0),binding TEXT NOT NULL,
 operation TEXT NOT NULL UNIQUE, digest TEXT NOT NULL, approval TEXT NOT NULL,
 created INTEGER NOT NULL, body BLOB NOT NULL);`

// No-op confirmations get receipts but never mint a snapshot. This prevents
// reuse of a previously confirmed operation ID for different content.
const inventoryReceiptSchema = `CREATE TABLE IF NOT EXISTS enterprise_inventory_receipts(
 operation TEXT PRIMARY KEY, revision INTEGER NOT NULL REFERENCES enterprise_inventory(revision),
 digest TEXT NOT NULL,created INTEGER NOT NULL);`

func readDirectory(ctx context.Context, tx *sql.Tx, b enterprise.Binding) (enterprise.Directory, string, string, error) {
	var prior enterprise.Directory
	var present bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='enterprise_inventory')").Scan(&present); err != nil || !present {
		return prior, "", "", err
	}
	var key, op, digest string
	var raw []byte
	var rev int
	err := tx.QueryRowContext(ctx, "SELECT binding,revision,operation,digest,body FROM enterprise_inventory ORDER BY revision DESC LIMIT 1").Scan(&key, &rev, &op, &digest, &raw)
	if err != nil {
		return prior, "", "", err
	}
	if key != b.Key() {
		return prior, "", "", enterprise.ErrScope
	}
	if json.Unmarshal(raw, &prior) != nil || prior.Binding != b || prior.Revision != rev {
		return prior, "", "", enterprise.ErrRevision
	}
	return prior, op, digest, nil
}

func liveDirectory(ctx context.Context, tx *sql.Tx) (int, []enterprise.Registration, error) {
	var plans bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='swarm_plans')").Scan(&plans); err != nil {
		return 0, nil, err
	}
	var revision int
	services := map[string]ReleaseCard{}
	if plans {
		var raw []byte
		err := tx.QueryRowContext(ctx, "SELECT revision,cards FROM swarm_plans ORDER BY revision DESC LIMIT 1").Scan(&revision, &raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, nil, err
		}
		if err == nil {
			var cards []ReleaseCard
			if err = json.Unmarshal(raw, &cards); err != nil {
				return 0, nil, err
			}
			for _, c := range cards {
				services[c.Node] = c
			}
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,label,version,revoked FROM nodes ORDER BY id")
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var live []enterprise.Registration
	for rows.Next() {
		var r enterprise.Registration
		if err = rows.Scan(&r.ID, &r.Label, &r.Generation, &r.Revoked); err != nil {
			return 0, nil, err
		}
		if c, ok := services[r.ID]; ok && c.Generation == r.Generation && !r.Revoked {
			r.Services = c.Services
		}
		live = append(live, r)
	}
	return revision, live, rows.Err()
}

func (s *Store) Inventory(ctx context.Context, b enterprise.Binding, c *enterprise.DirectoryChange, commit bool) (enterprise.Inventory, error) {
	var view enterprise.Inventory
	execute := s.Read
	if commit {
		if c == nil || c.Digest == "" {
			return view, enterprise.ErrAssignment
		}
		execute = s.Write
	}
	err := execute(ctx, func(tx *sql.Tx) error {
		prior, op, previous, err := readDirectory(ctx, tx, b)
		if err != nil {
			return err
		}
		plan, live, err := liveDirectory(ctx, tx)
		if err != nil {
			return err
		}
		if commit && op == c.Operation && op != "" {
			if c.Digest != previous || c.Expected+1 != prior.Revision {
				return enterprise.ErrRevision
			}
			// Rebuild the approved result from the parent, not the just-written
			// snapshot. This also rejects replays after a rotation or plan change.
			if prior.Revision == 1 {
				prior = enterprise.Directory{}
			} else {
				var raw []byte
				if err = tx.QueryRowContext(ctx, "SELECT body FROM enterprise_inventory WHERE revision=?", prior.Revision-1).Scan(&raw); err != nil {
					return err
				}
				if err = json.Unmarshal(raw, &prior); err != nil {
					return err
				}
			}
		}
		view, err = enterprise.Project(b, prior, plan, live, c)
		if err != nil || !commit {
			return err
		}
		if c.Digest != view.Digest {
			return enterprise.ErrRevision
		}
		if op == c.Operation {
			view.Changed = false
			return nil
		}
		if err = s.managementSchema(ctx, tx, directorySchema, "enterprise_inventory"); err != nil {
			return err
		}
		var used bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM enterprise_inventory WHERE operation=?)", c.Operation).Scan(&used); err != nil {
			return err
		}
		if used {
			return enterprise.ErrRevision
		}
		if err = s.managementSchema(ctx, tx, inventoryReceiptSchema, "enterprise_inventory_receipts"); err != nil {
			return err
		}
		var confirmed string
		err = tx.QueryRowContext(ctx, "SELECT digest FROM enterprise_inventory_receipts WHERE operation=?", c.Operation).Scan(&confirmed)
		if err == nil {
			if !view.Changed && confirmed == c.Digest {
				return nil
			}
			return enterprise.ErrRevision
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !view.Changed {
			if _, err = tx.ExecContext(ctx, "INSERT INTO enterprise_inventory_receipts(operation,revision,digest,created) VALUES(?,?,?,?)", c.Operation, view.Revision, c.Digest, time.Now().Unix()); err != nil {
				return err
			}
			return s.Audit(ctx, tx, "enterprise_inventory_confirmed", map[string]any{"site": b.Site, "revision": view.Revision, "operation": c.Operation, "digest": c.Digest, "approval": c.Approval})
		}
		raw, err := json.Marshal(view.Directory)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO enterprise_inventory(revision,binding,operation,digest,approval,created,body) VALUES(?,?,?,?,?,?,?)", view.Revision, b.Key(), c.Operation, c.Digest, c.Approval, time.Now().Unix(), raw)
		if err != nil {
			return err
		}
		return s.Audit(ctx, tx, "enterprise_inventory_updated", map[string]any{"site": b.Site, "revision": view.Revision, "operation": c.Operation, "digest": c.Digest, "approval": c.Approval})
	})
	if err != nil {
		return enterprise.Inventory{}, err
	}
	return view, nil
}
