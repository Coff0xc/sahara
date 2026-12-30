package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// The protection query is intentionally conservative about additional
// legacy hold rows. Such rows cannot authorize a read, but should still
// prevent deletion. Every signed current approval that protects this
// control database must be materialized exactly in the deletion snapshot.
// The AI evidence journal and enterprise holds have separate authorities.
func (s *Store) verifyRetentionEvidenceHolds(ctx context.Context, tx *sql.Tx, at time.Time) error {
	projected, err := s.verifiedEvidenceReceipts(ctx, tx, at.Unix())
	if err != nil {
		return err
	}
	for id, expected := range projected {
		if expected.State != "pending" && expected.State != "approved" {
			continue
		}
		switch expected.Resource {
		case "session", "source", "ssh", "agent":
		default:
			continue
		}
		actual, err := scanAccess(tx.QueryRowContext(ctx, "SELECT "+evidenceFields+" FROM evidence_access_requests WHERE id=?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEvidenceAuthority
		}
		if err != nil {
			return err
		}
		if actual != expected {
			return ErrEvidenceAuthority
		}
	}
	return nil
}

// VerifiedRetentionPlan is the stopped-site, read-only preview used by
// the archive workflow. It authenticates protection and counts in the
// same read transaction. RetentionPlan remains the compatible row-counting
// primitive for callers already operating within a verified transaction.
func VerifiedRetentionPlan(ctx context.Context, db *sql.DB, auditKey string, at time.Time, days int) (map[string]int64, error) {
	if len(auditKey) < 32 {
		return nil, errRetention
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s := Store{AuditKey: []byte(auditKey)}
	if err := s.verifyRetentionEvidenceHolds(ctx, tx, at); err != nil {
		return nil, errors.Join(errRetention, err)
	}
	return RetentionPlan(ctx, tx, at, days)
}
