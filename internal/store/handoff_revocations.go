package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

const handoffRevocationSchema = `
CREATE TABLE IF NOT EXISTS workflow_handoff_revocations (
 origin_event TEXT PRIMARY KEY REFERENCES workflow_handoffs(origin_event) ON DELETE CASCADE,
 revoked_at REAL NOT NULL
);`

type HandoffState struct {
	Origin      string   `json:"origin_event"`
	Node        string   `json:"node_id"`
	Destination string   `json:"destination"`
	Status      string   `json:"status"`
	Expires     float64  `json:"expires_at"`
	RevokedAt   *float64 `json:"revoked_at,omitempty"`
}

var ErrHandoffNotFound = errors.New("handoff not found")

func HandoffScope(policy model.Policy, deployment WorkflowDeployment) string {
	scope := strconv.Itoa(policy.Version)
	if policy.ExpiresAt != nil {
		scope += ":" + strconv.FormatFloat(*policy.ExpiresAt, 'f', -1, 64)
	}
	return scope + deployment.Scope()
}

// ChangeHandoff returns the retained disposition by issuance event ID. The
// transaction serializes administrative revocation with ordinary redemption.
func (value *Store) ChangeHandoff(ctx context.Context, origin string, clock func() time.Time, revoke bool) (HandoffState, error) {
	var state HandoffState
	transaction := value.Read
	if revoke {
		transaction = value.Write
	}
	err := transaction(ctx, func(tx *sql.Tx) error {
		now := model.Epoch(clock())
		var redeemedEvent, scope string
		err := tx.QueryRowContext(ctx, `SELECT h.origin_event,h.node_id,h.destination,h.expires_at,h.redeemed_event,h.policy_scope,r.revoked_at
		  FROM workflow_handoffs h LEFT JOIN workflow_handoff_revocations r USING(origin_event)
		  WHERE h.origin_event=?`, origin).Scan(&state.Origin, &state.Node, &state.Destination, &state.Expires, &redeemedEvent, &scope, &state.RevokedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrHandoffNotFound
		}
		if err != nil {
			return err
		}
		switch {
		case state.RevokedAt != nil:
			state.Status = "revoked"
		case redeemedEvent != "":
			state.Status = "redeemed"
		case state.Expires <= now:
			state.Status = "expired"
		default:
			policy, err := value.PolicyTx(ctx, tx, state.Node)
			if err != nil {
				return err
			}
			deployment, err := WorkflowDeploymentTx(ctx, tx, state.Node)
			if err != nil {
				return err
			}
			switch {
			case !deployment.Loaded || HandoffScope(policy, deployment) != scope || policy.Mode != "adaptive" || !policy.ChallengeEnabled:
				state.Status = "scope_changed"
			case !revoke:
				state.Status = "issued"
			default:
				if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_handoff_revocations(origin_event,revoked_at) VALUES(?,?)`, origin, now); err != nil {
					return err
				}
				state.Status, state.RevokedAt = "revoked", &now
				if err := value.reconcileInvestigations(ctx, tx, origin, now); err != nil {
					return err
				}
				return value.Audit(ctx, tx, "workflow_handoff_revoked", map[string]any{
					"origin_event": state.Origin, "node_id": state.Node,
					"destination": state.Destination, "revoked_at": now,
				})
			}
		}
		return nil
	})
	return state, err
}

// HandoffFailureTx distinguishes retained evidence on the exact eligible scope
// tuple. The wire error remains generic and exposes no reference state.
func HandoffFailureTx(ctx context.Context, tx *sql.Tx, proof, node, destination, scope string, now float64) (string, error) {
	var reason string
	err := tx.QueryRowContext(ctx, `SELECT CASE
		  WHEN r.revoked_at IS NOT NULL THEN 'handoff_revoked'
		  WHEN h.expires_at<=? THEN 'handoff_expired'
		  WHEN h.redeemed_event<>'' THEN 'handoff_already_redeemed'
		  ELSE '' END
		  FROM workflow_handoffs h LEFT JOIN workflow_handoff_revocations r USING(origin_event)
		  WHERE h.proof=? AND h.node_id=? AND h.destination=? AND h.policy_scope=?`, now, proof, node, destination, scope).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return reason, err
}
