package control

import (
	"context"
	"database/sql"
	"encoding/json"
)

// Project only lifecycle metadata, never the complete recovery details,
// wrapped keys, device delivery bindings or operator session identifiers.
type deviceChange struct {
	ID      int64   `json:"id"`
	Created float64 `json:"created"`
	Action  string  `json:"action"`
	Actor   string  `json:"actor,omitempty"`
	Version int     `json:"version"`
	Batch   string  `json:"batch_id,omitempty"`
	Archive string  `json:"archive_sha256,omitempty"`
}

func deviceLifecycle(ctx context.Context, tx *sql.Tx, nodes []topologyNode) error {
	byID := make(map[string]*topologyNode, len(nodes))
	for i := range nodes {
		byID[nodes[i].ID] = &nodes[i]
	}
	// Read from the same verified transaction as the batch receipts. Match
	// the registration generation independently: registry and audit are sampled
	// separately and can legitimately differ during concurrent changes.
	rows, err := tx.QueryContext(ctx, `SELECT id,created,action,detail,json_extract(detail,'$.node_id')
 FROM audit WHERE action IN ('node_created','node_rotated','node_revoked','node_evidence_key_rotated','fleet_recovered','fleet_recovery_prepared')
 AND json_type(detail,'$.node_id')='text' ORDER BY id DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item deviceChange
		var raw, id string
		if err := rows.Scan(&item.ID, &item.Created, &item.Action, &raw, &id); err != nil {
			return err
		}
		n := byID[id]
		if n == nil || len(n.Lifecycle) >= 5 {
			continue
		}
		var detail struct {
			Actor   string `json:"actor"`
			Version int    `json:"version"`
			Batch   string `json:"batch_id"`
			Archive string `json:"archive_sha256"`
		}
		if err := json.Unmarshal([]byte(raw), &detail); err != nil {
			return err
		}
		item.Actor, item.Version, item.Batch, item.Archive = detail.Actor, detail.Version, detail.Batch, detail.Archive
		n.Lifecycle = append(n.Lifecycle, item)
		if n.LifecycleStatus == "unknown" && item.Action != "fleet_recovery_prepared" {
			n.LifecycleStatus = "current_version_unconfirmed"
			if item.Version == n.RegistrationVersion && (item.Action == "node_revoked") == (n.Registration == "revoked") {
				n.LifecycleStatus = "verified"
			}
		}
	}
	return rows.Err()
}
