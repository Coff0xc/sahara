package nodes

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
)

// The issuer keeps no queued plaintext enrollment data. A prepared package
// contains one device ciphertext per recipient and a hub-only sealed ticket.
// The ticket has no recoverable node token. A matching preparation audit row
// must also exist on this hub before a ticket is eligible for activation.
type fleetTicket struct {
	Digest        string
	AuditSequence int
	AuditHash     string
	Records       []enrollmentRecord
}

func (r *Registry) ticketVault() (*fernet.Key, error) {
	k := hmac.New(sha256.New, r.Store.AuditKey)
	k.Write([]byte("sahara/fleet/ticket/v1"))
	return fernet.ParseKey(base64.URLEncoding.EncodeToString(k.Sum(nil)))
}

func (r *Registry) PrepareFleet(ctx context.Context, p fleet.Plan, now time.Time) (fleet.Batch, error) {
	if err := p.Validate(now); err != nil {
		return fleet.Batch{}, err
	}
	if len(p.Nodes) > r.Limit {
		return fleet.Batch{}, ErrCapacity
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return fleet.Batch{}, err
	}
	b := fleet.Batch{Format: fleet.BatchFormat, BatchID: hex.EncodeToString(id[:]), Origin: p.Origin,
		CASHA256: fleet.SHA256(p.CA), CA: p.CA, Created: now.Unix(), Expires: now.Unix() + int64(p.Minutes)*60}
	var ticket fleetTicket
	ids := make([]string, 0, len(p.Nodes))
	for _, target := range p.Nodes {
		if err := ctx.Err(); err != nil {
			return fleet.Batch{}, err
		}
		secret, record, err := r.enrollment()
		if err != nil {
			return fleet.Batch{}, err
		}
		data, err := fleet.Seal(fleet.Bundle{
			ID: target.ID, Origin: b.Origin, BatchID: b.BatchID, Created: b.Created, Expires: b.Expires,
			Recipient: target.Recipient, CA: p.CA, SensorToken: secret.Token, PrivacyKey: secret.Privacy,
			EvidenceKey: secret.Evidence, PersonaSeed: record.Seed, CorrelationKey: privacy.Digest(r.Wrapping, "correlation-v1", 64),
		})
		if err != nil {
			return fleet.Batch{}, err
		}
		b.Nodes = append(b.Nodes, fleet.Delivery{Target: target, SHA256: fleet.SHA256(data), Bundle: data})
		ids = append(ids, target.ID)
		ticket.Records = append(ticket.Records, record)
	}
	ticket.Digest = b.Digest()
	vault, err := r.ticketVault()
	if err != nil {
		return fleet.Batch{}, err
	}
	err = r.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := r.checkAvailable(ctx, tx, b); err != nil {
			return err
		}
		if err := r.Store.Audit(ctx, tx, "fleet_prepared", map[string]any{
			"batch_id": b.BatchID, "delivery_sha256": ticket.Digest, "node_ids": ids,
			"expires": b.Expires, "ca_sha256": b.CASHA256,
		}); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1").Scan(&ticket.AuditSequence, &ticket.AuditHash); err != nil {
			return err
		}
		raw, err := json.Marshal(ticket)
		if err != nil {
			return err
		}
		defer clear(raw)
		b.Ticket, err = vault.Encrypt(raw)
		if err != nil {
			return err
		}
		return b.Validate()
	})
	if err != nil {
		return fleet.Batch{}, err
	}
	return b, nil
}

func (r *Registry) checkAvailable(ctx context.Context, tx *sql.Tx, b fleet.Batch) error {
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM nodes").Scan(&n); err != nil {
		return err
	}
	for _, item := range b.Nodes {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)", item.ID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrConflict
		}
	}
	if n+len(b.Nodes) > r.Limit {
		return ErrCapacity
	}
	return nil
}

func (r *Registry) openTicket(b fleet.Batch) (fleetTicket, error) {
	var t fleetTicket
	if err := b.Validate(); err != nil {
		return t, err
	}
	vault, err := r.ticketVault()
	if err != nil {
		return t, err
	}
	decoded, err := base64.URLEncoding.Strict().DecodeString(b.Ticket)
	if err != nil || base64.URLEncoding.EncodeToString(decoded) != b.Ticket {
		return t, fleet.ErrBatch
	}
	data, err := vault.Decrypt(b.Ticket)
	if err != nil {
		return t, fleet.ErrBatch
	}
	defer clear(data)
	b.Ticket = ""
	if json.Unmarshal(data, &t) != nil || t.Digest != b.Digest() || len(t.Records) != len(b.Nodes) || t.AuditSequence <= 0 || len(t.AuditHash) != 64 {
		return fleetTicket{}, fleet.ErrBatch
	}
	return t, nil
}

// CheckFleet verifies the hub binding, then reconciles each node and the
// preparation record in one transaction. Activation is all-or-none. An exact
// retry acknowledges the existing registration without changing credentials.
func (r *Registry) CheckFleet(ctx context.Context, b fleet.Batch, now time.Time, activate bool) (fleet.Status, error) {
	t, err := r.openTicket(b)
	if err != nil {
		return fleet.Status{}, err
	}
	result := fleet.Status{BatchID: b.BatchID, Digest: b.Digest(), Created: b.Created, Expires: b.Expires}
	err = r.Store.Write(ctx, func(tx *sql.Tx) error {
		var entryHash, detail string
		err := tx.QueryRowContext(ctx, "SELECT hash,detail FROM audit WHERE id=? AND action='fleet_prepared'", t.AuditSequence).Scan(&entryHash, &detail)
		if errors.Is(err, sql.ErrNoRows) {
			return fleet.ErrBatch
		}
		if err != nil {
			return err
		}
		var preparation struct {
			ID     string `json:"batch_id"`
			Digest string `json:"delivery_sha256"`
		}
		if entryHash != t.AuditHash || json.Unmarshal([]byte(detail), &preparation) != nil || preparation.ID != b.BatchID || preparation.Digest != t.Digest {
			return fleet.ErrBatch
		}
		active, missing := 0, 0
		for i, n := range b.Nodes {
			item := fleet.NodeStatus{ID: n.ID}
			var row enrollmentRecord
			var label string
			var revoked bool
			err := tx.QueryRowContext(ctx, `SELECT label,token_hash,persona_seed,evidence_key,version,revoked FROM nodes WHERE id=?`, n.ID).
				Scan(&label, &row.Hash, &row.Seed, &row.Wrapped, &item.Version, &revoked)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				item.State = "unregistered"
				missing++
			case err != nil:
				return err
			case revoked:
				item.State = "revoked"
			case row != t.Records[i] || item.Version != 1 || label != n.Label:
				item.State = "changed"
			default:
				item.State = "active"
				active++
			}
			result.Nodes = append(result.Nodes, item)
		}
		switch {
		case active == len(b.Nodes):
			result.State = "active"
		case missing != len(b.Nodes):
			result.State = "conflict"
		case now.Unix() < b.Created || now.Unix() >= b.Expires:
			result.State = "expired"
		default:
			if err := r.checkAvailable(ctx, tx, b); err != nil {
				if errors.Is(err, ErrCapacity) && !activate {
					result.State = "conflict"
				} else {
					return err
				}
			} else {
				result.State = "prepared"
			}
		}
		action := "fleet_status_read"
		if activate {
			switch result.State {
			case "active":
				action = "fleet_activation_rechecked"
			case "prepared":
				for i, n := range b.Nodes {
					rec := t.Records[i]
					if _, err := tx.ExecContext(ctx, `INSERT INTO nodes(id,label,token_hash,persona_seed,version,created,revoked,evidence_key)
                        VALUES(?,?,?,?,1,?,0,?)`, n.ID, n.Label, rec.Hash, rec.Seed, model.Epoch(now), rec.Wrapped); err != nil {
						return err
					}
					if err := r.Store.Audit(ctx, tx, "node_created", map[string]any{
						"batch_id": b.BatchID, "node_id": n.ID, "version": 1, "delivery_sha256": n.SHA256,
					}); err != nil {
						return err
					}
					result.Nodes[i].State = "active"
					result.Nodes[i].Version = 1
				}
				result.State = "active"
				action = "fleet_activated"
			default:
				return ErrConflict
			}
		}
		return r.Store.Audit(ctx, tx, action, map[string]any{
			"batch_id": b.BatchID, "sha256": result.Digest, "state": result.State, "nodes": len(result.Nodes),
		})
	})
	if err != nil {
		return fleet.Status{}, err
	}
	return result, nil
}
