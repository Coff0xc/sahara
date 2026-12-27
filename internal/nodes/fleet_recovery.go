package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/fleet"
)

// Validate the original issuance, not just the currently supplied directory.
// A restored controller missing any authenticated prefix is not authoritative.
func (r *Registry) fleetOrigin(ctx context.Context, tx *sql.Tx, t fleetTicket, b fleet.Batch) error {
	valid, err := r.Store.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return fleet.ErrBatch
	}
	var n int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM audit WHERE id=? AND hash=? AND action='fleet_prepared'
 AND json_extract(detail,'$.batch_id')=? AND json_extract(detail,'$.delivery_sha256')=?`, t.AuditSequence, t.AuditHash, b.BatchID, t.Digest).Scan(&n)
	if err != nil {
		return err
	}
	if n != 1 {
		return fleet.ErrBatch
	}
	return nil
}

// WitnessFleet appends an explicit custody point. Superseded witnesses from
// this batch cannot authorize recovery even during their time window.
func (r *Registry) WitnessFleet(ctx context.Context, b fleet.Batch, now time.Time) (fleet.Witness, error) {
	t, err := r.openTicket(b)
	if err != nil {
		return fleet.Witness{}, err
	}
	w := fleet.Witness{Format: fleet.WitnessFormat, Batch: b.Digest(), Issued: now.Unix()}
	err = r.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := r.fleetOrigin(ctx, tx, t, b); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM audit WHERE action='fleet_activated' AND json_extract(detail,'$.batch_id')=? AND json_extract(detail,'$.sha256')=?`, b.BatchID, w.Batch).Scan(&active); err != nil {
			return err
		}
		if active != 1 || w.Issued < b.Created {
			return ErrConflict
		}
		if err := r.Store.Audit(ctx, tx, "fleet_witness", map[string]any{"batch_id": b.BatchID, "sha256": w.Batch, "issued": w.Issued}); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1").Scan(&w.Sequence, &w.Hash)
	})
	return w, err
}

type fleetProposal struct {
	Format, Witness, ID, Source, Archive, Destination, TokenHash string
	Version                                                      int
	Issued                                                       int64
}

// Refuse a partial database rollback as well as a stale audit chain. This
// original enrollment may only advance through managed recoveries. A manual
// credential or evidence-key change ends this recovery lineage.
func recoveryLineage(ctx context.Context, tx *sql.Tx, b fleet.Batch, item fleet.Delivery, version int) error {
	rows, err := tx.QueryContext(ctx, `SELECT action,json_extract(detail,'$.batch_id'),json_extract(detail,'$.version'),
 json_extract(detail,'$.delivery_sha256'),coalesce(json_extract(detail,'$.source_sha256'),'')
 FROM audit WHERE action IN ('node_created','fleet_recovered','node_revoked','node_rotated','node_evidence_key_rotated')
 AND json_extract(detail,'$.node_id')=? ORDER BY id`, item.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count, previous := 0, ""
	for rows.Next() {
		var action, batch, digest, source string
		var generation int
		count++
		if rows.Scan(&action, &batch, &generation, &digest, &source) != nil || batch != b.BatchID || generation != count || source != previous ||
			count == 1 && (action != "node_created" || digest != item.SHA256) || count > 1 && (action != "fleet_recovered" || len(digest) != 64) {
			return ErrConflict
		}
		previous = digest
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != version {
		return ErrConflict
	}
	return nil
}

func (r *Registry) RecoverFleet(ctx context.Context, req fleet.Recovery, now time.Time) (fleet.RecoveryReply, error) {
	var out fleet.RecoveryReply
	b, w := req.Batch, req.Witness
	if !req.Valid(now) {
		return out, fleet.ErrBatch
	}
	t, err := r.openTicket(b)
	if err != nil {
		return out, err
	}
	var index int
	for index < len(b.Nodes) && b.Nodes[index].ID != req.ID {
		index++
	}
	if index >= len(b.Nodes) {
		return out, fleet.ErrBatch
	}
	item := b.Nodes[index]
	vault, err := r.ticketVault()
	if err != nil {
		return out, err
	}
	err = r.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := r.fleetOrigin(ctx, tx, t, b); err != nil {
			return err
		}
		var seq, issued int64
		var hash string
		if err := tx.QueryRowContext(ctx, `SELECT id,hash,json_extract(detail,'$.issued') FROM audit WHERE action='fleet_witness'
 AND json_extract(detail,'$.batch_id')=? AND json_extract(detail,'$.sha256')=? ORDER BY id DESC LIMIT 1`, b.BatchID, w.Batch).Scan(&seq, &hash, &issued); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		if seq != w.Sequence || issued != w.Issued || hash != w.Hash {
			return ErrConflict
		}
		var version int
		var row enrollmentRecord
		var label string
		var revoked bool
		if err := tx.QueryRowContext(ctx, `SELECT version,token_hash,persona_seed,evidence_key,label,revoked FROM nodes WHERE id=?`, req.ID).Scan(&version, &row.Hash, &row.Seed, &row.Wrapped, &label, &revoked); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		original := t.Records[index]
		if err := recoveryLineage(ctx, tx, b, item, version); err != nil {
			return err
		}
		if revoked || version < 1 || row.Seed != original.Seed || row.Wrapped != original.Wrapped || label != item.Label {
			return ErrConflict
		}
		// The only acceptable successor to the original enrollment is the exact
		// previous recovery. Manual rotations, revocations and stale copies fail.
		delivery := item.SHA256
		if version == 1 {
			if row != original || req.Phase == "check" {
				return ErrConflict
			}
		} else {
			var recoveredAt int64
			var prior struct {
				Delivery    string `json:"delivery_sha256"`
				Destination string `json:"destination_sha256"`
				Archive     string `json:"archive_sha256"`
				Source      string `json:"source_sha256"`
				Witness     string `json:"witness_sha256"`
				Binding     string `json:"binding"`
			}
			var data string
			err := tx.QueryRowContext(ctx, `SELECT id,detail FROM audit WHERE action='fleet_recovered'
 AND json_extract(detail,'$.batch_id')=? AND json_extract(detail,'$.node_id')=? AND json_extract(detail,'$.version')=? ORDER BY id DESC LIMIT 1`, b.BatchID, req.ID, version).Scan(&recoveredAt, &data)
			if err != nil || json.Unmarshal([]byte(data), &prior) != nil || prior.Binding != recoveryBinding(row.Hash, prior.Delivery) {
				return ErrConflict
			}
			if req.Phase == "check" {
				if prior.Delivery != req.Delivery || prior.Archive != req.Archive || prior.Destination != req.Destination || prior.Source != req.Source || prior.Witness != w.Digest() {
					return ErrConflict
				}
				out = fleet.RecoveryReply{State: "active", ID: req.ID, Version: version, Delivery: req.Delivery}
				return nil
			}
			if recoveredAt >= w.Sequence {
				return ErrConflict
			}
			delivery = prior.Delivery
		}
		if delivery != req.Source {
			return ErrConflict
		}
		p := fleetProposal{Format: "sahara-fleet-candidate-v1", Witness: w.Digest(), ID: req.ID, Source: req.Source, Archive: req.Archive, Destination: req.Destination, Version: version}
		switch req.Phase {
		case "prepare":
			token, err := randomToken()
			if err != nil {
				return err
			}
			p.Issued, p.TokenHash = now.Unix(), tokenDigest(token)
			raw, err := json.Marshal(p)
			if err != nil {
				return err
			}
			ticket, err := vault.Encrypt(raw)
			if err != nil {
				return err
			}
			out = fleet.RecoveryReply{State: "prepared", ID: req.ID, Version: version, Token: token, Ticket: ticket}
			return r.Store.Audit(ctx, tx, "fleet_recovery_prepared", map[string]any{"node_id": req.ID, "version": version, "archive_sha256": req.Archive, "witness_id": w.Sequence})
		case "commit":
			raw, err := vault.Decrypt(req.Ticket)
			var signed fleetProposal
			if err != nil || json.Unmarshal(raw, &signed) != nil {
				return ErrConflict
			}
			p.Issued, p.TokenHash = signed.Issued, signed.TokenHash
			if signed != p || p.Issued < w.Issued || p.Issued > now.Unix() || now.Unix()-p.Issued >= 600 || len(p.TokenHash) != 64 || p.TokenHash == row.Hash {
				return ErrConflict
			}
			res, err := tx.ExecContext(ctx, `UPDATE nodes SET token_hash=?,version=version+1 WHERE id=? AND version=? AND revoked=0 AND token_hash=?`, p.TokenHash, req.ID, version, row.Hash)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return ErrConflict
			}
			out = fleet.RecoveryReply{State: "active", ID: req.ID, Version: version + 1, Delivery: req.Delivery}
			return r.Store.Audit(ctx, tx, "fleet_recovered", map[string]any{"batch_id": b.BatchID, "node_id": req.ID, "version": version + 1, "source_sha256": req.Source, "archive_sha256": req.Archive, "delivery_sha256": req.Delivery, "destination_sha256": req.Destination, "witness_sha256": p.Witness, "binding": recoveryBinding(p.TokenHash, req.Delivery)})
		}
		return ErrConflict
	})
	if err != nil {
		return fleet.RecoveryReply{}, err
	}
	return out, nil
}

func recoveryBinding(hash, delivery string) string {
	return fleet.SHA256([]byte("sahara/fleet/recovery/v1\x00" + hash + "\x00" + delivery))
}
