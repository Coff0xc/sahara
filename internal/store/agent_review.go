package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

// AgentReviewEligible checks one snapshot of node ownership, policy, quota
// and event identity. A normal authenticated ingest and transaction still
// follow every human-approved retry. This check reserves no space or ID.
func (s *Store) AgentReviewEligible(ctx context.Context, node string, version int, eventID string, limit int, now time.Time) (bool, error) {
	eligible := false
	err := s.Read(ctx, func(tx *sql.Tx) error {
		policy, _, err := s.readPolicyTx(ctx, tx, node)
		if err != nil {
			return err
		}
		if (policy.Mode != "observe" && policy.Mode != "adaptive") || policy.ExpiresAt != nil && *policy.ExpiresAt <= model.Epoch(now) {
			return nil
		}
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE id=? AND version=? AND revoked=0)
		 AND NOT EXISTS (SELECT 1 FROM agent_events WHERE id=?)
		 AND EXISTS (SELECT 1 FROM center_counts WHERE kind='total' AND name='agent_events' AND total>=0 AND total<?)`,
			node, version, eventID, limit).Scan(&eligible)
	})
	return err == nil && eligible, err
}
