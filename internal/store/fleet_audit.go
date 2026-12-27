package store

import (
	"context"
	"database/sql"
)

// VerifyAuditTransaction checks the same snapshot used by a conditional
// administrative mutation, including every link preceding the pinned head.
func (s *Store) VerifyAuditTransaction(ctx context.Context, tx *sql.Tx) (bool, error) {
	return s.verifyAudit(ctx, tx)
}
