package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

type fleetEnrollmentReceipt struct {
	BatchID             string   `json:"batch_id"`
	NodeIDs             []string `json:"node_ids"`
	PreparedBy          string   `json:"prepared_by,omitempty"`
	ActivatedBy         string   `json:"activated_by,omitempty"`
	PreparedAt          float64  `json:"prepared_at"`
	ExpiresAt           int64    `json:"expires_at"`
	ActivatedAt         float64  `json:"activated_at,omitempty"`
	State               string   `json:"state"`
	InstallationExpired bool     `json:"installation_expired"`
}

// Return a bounded history from a single verified audit snapshot. Activation
// is a historical approval receipt; current enrollment and device liveness
// still come from the node registry.
func (s *Server) fleetEnrollmentReceipts(ctx context.Context, now time.Time) ([]fleetEnrollmentReceipt, bool, error) {
	return s.fleetAudit(ctx, now, nil)
}

func (s *Server) fleetAudit(ctx context.Context, now time.Time, nodes []topologyNode) ([]fleetEnrollmentReceipt, bool, error) {
	receipts := []fleetEnrollmentReceipt{}
	verified := false
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		valid, err := s.Store.VerifyAuditTransaction(ctx, tx)
		if err != nil || !valid {
			return err
		}
		if len(nodes) > 0 {
			if err := deviceLifecycle(ctx, tx, nodes); err != nil {
				return err
			}
		}
		verified = true
		rows, err := tx.QueryContext(ctx, `SELECT p.created,p.detail,
            COALESCE(a.created,0),COALESCE(a.detail,'')
            FROM audit p LEFT JOIN audit a ON a.id=(
                SELECT MIN(x.id) FROM audit x WHERE x.action='fleet_activated' AND x.id>p.id
                AND json_extract(x.detail,'$.batch_id')=json_extract(p.detail,'$.batch_id'))
            WHERE p.action='fleet_prepared'
            ORDER BY p.id DESC LIMIT 30`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var receipt fleetEnrollmentReceipt
			var raw, activationRaw string
			var details struct {
				Actor   string   `json:"actor"`
				BatchID string   `json:"batch_id"`
				NodeIDs []string `json:"node_ids"`
				Expires int64    `json:"expires"`
			}
			if err := rows.Scan(&receipt.PreparedAt, &raw, &receipt.ActivatedAt, &activationRaw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &details); err != nil {
				return err
			}
			receipt.PreparedBy = details.Actor
			if activationRaw != "" {
				var activation struct {
					Actor string `json:"actor"`
				}
				if err := json.Unmarshal([]byte(activationRaw), &activation); err != nil {
					return err
				}
				receipt.ActivatedBy = activation.Actor
			}
			receipt.BatchID, receipt.NodeIDs, receipt.ExpiresAt = details.BatchID, details.NodeIDs, details.Expires
			receipt.InstallationExpired = now.Unix() >= receipt.ExpiresAt
			receipt.State = "awaiting_activation"
			if receipt.ActivatedAt > 0 {
				receipt.State = "activated"
			} else if receipt.InstallationExpired {
				receipt.State = "expired"
			}
			receipts = append(receipts, receipt)
		}
		return rows.Err()
	})
	return receipts, verified, err
}
