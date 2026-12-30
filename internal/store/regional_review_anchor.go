package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

const regionalReviewCheckpointAction = "regional_review_checkpoint_confirmed"

var ErrRegionalReviewAnchor = errors.New("regional review confirmation unavailable")
var ErrRegionalReviewAnchorChanged = errors.New("regional review confirmation advanced")

type RegionalReviewIdentity struct {
	Format  string                `json:"format"`
	ID      string                `json:"authority_id"`
	Backend string                `json:"backend"`
	Scope   enterprise.EventScope `json:"scope"`
}

type RegionalReviewAnchor struct {
	RegionalReviewIdentity
	Sequence int64  `json:"sequence"`
	Head     string `json:"head"`
}

func (a RegionalReviewAnchor) valid() bool {
	id, err := uuid.Parse(a.ID)
	head, hashErr := hex.DecodeString(a.Head)
	return err == nil && id != uuid.Nil && id.String() == a.ID && a.Format == "sahara-regional-review-authority-v1" &&
		(a.Backend == "sqlite" || a.Backend == "postgres") && a.Scope.Valid() && a.Sequence >= 0 && hashErr == nil && len(head) == 32 &&
		hex.EncodeToString(head) == a.Head && a.Head != strings.Repeat("0", 64)
}

func (s *Store) readRegionalReviewAnchor(ctx context.Context, tx *sql.Tx, verifyEmpty bool) (*RegionalReviewAnchor, error) {
	rows, err := tx.QueryContext(ctx, `SELECT detail FROM audit WHERE action=? ORDER BY id`, regionalReviewCheckpointAction)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var previous *RegionalReviewAnchor
	for rows.Next() {
		var raw string
		var detail struct {
			Checkpoint RegionalReviewAnchor `json:"checkpoint"`
		}
		if rows.Scan(&raw) != nil || len(raw) > 4096 || json.Unmarshal([]byte(raw), &detail) != nil || !detail.Checkpoint.valid() {
			return nil, ErrRegionalReviewAnchor
		}
		current := detail.Checkpoint
		if previous != nil && (current.RegionalReviewIdentity != previous.RegionalReviewIdentity || current.Sequence <= previous.Sequence) {
			return nil, ErrRegionalReviewAnchor
		}
		previous = &current
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if previous != nil || verifyEmpty {
		if verified, err := s.VerifyAuditTransaction(ctx, tx); err != nil || !verified {
			return nil, ErrRegionalReviewAnchor
		}
	}
	return previous, nil
}

// RegionalReviewAnchor reads the independently signed local confirmation.
// The historical anchor is immutable and has the same retention as the audit.
func (s *Store) RegionalReviewAnchor(ctx context.Context) (*RegionalReviewAnchor, error) {
	var result *RegionalReviewAnchor
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = s.readRegionalReviewAnchor(ctx, tx, false)
		return err
	})
	return result, err
}

// ConfirmRegionalReviewAnchor compares the local confirmed watermark with
// the caller's independently verified prefix. A concurrent advance requires
// a new prefix verification. The caller never holds this local writer while
// performing regional database operations.
func (s *Store) ConfirmRegionalReviewAnchor(ctx context.Context, previous *RegionalReviewAnchor, next RegionalReviewAnchor, authorize func() error) error {
	if !next.valid() || previous != nil && (!previous.valid() || next.RegionalReviewIdentity != previous.RegionalReviewIdentity || next.Sequence < previous.Sequence || next.Sequence == previous.Sequence && next.Head != previous.Head) {
		return ErrRegionalReviewAnchor
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		current, err := s.readRegionalReviewAnchor(ctx, tx, true)
		if err != nil {
			return err
		}
		if (previous == nil) != (current == nil) || previous != nil && *previous != *current {
			return ErrRegionalReviewAnchorChanged
		}
		if authorize != nil {
			if err := authorize(); err != nil {
				return err
			}
		}
		if current != nil && *current == next {
			return nil
		}
		return s.Audit(ctx, tx, regionalReviewCheckpointAction, map[string]any{"checkpoint": next})
	})
}
