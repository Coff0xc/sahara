package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type reviewExecutionKey struct{}

const ReviewPriorResultUnavailable = "prior_result_unavailable"

const scheduledReservationFilter = ` FROM audit WHERE action='model_call_reserved'
 AND json_extract(detail,'$.function')='review_rank'
 AND json_extract(detail,'$.review_slot')=? AND json_extract(detail,'$.review_version')=?`

type reviewExecution struct {
	claim    ReviewClaim
	scope    ReviewScope
	sequence int64
	event    string
}

// WithReviewExecution binds only the local budget transaction. No claim,
// event identifier or stream position is passed to the provider.
func WithReviewExecution(ctx context.Context, claim ReviewClaim, scope ReviewScope, sequence int64, event string) context.Context {
	return context.WithValue(ctx, reviewExecutionKey{}, reviewExecution{claim, scope, sequence, event})
}

// A reservation is irreversible even if its worker died before recording
// the outcome. Neither the UTC day nor the lease generation is part of the key.
func reviewReservation(ctx context.Context, db reviewDB, slot, version int, sequence int64) (string, error) {
	var id string
	var count int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(json_extract(detail,'$.call_id')),'')`+scheduledReservationFilter+`
 AND json_extract(detail,'$.review_sequence')=?`, slot, version, sequence).Scan(&count, &id)
	if err != nil {
		return "", err
	}
	if count > 1 || count == 1 && !validModelCallID(id) {
		return "", errors.New("invalid scheduled review reservation")
	}
	return id, nil
}

func (s *Store) ReviewReservation(ctx context.Context, slot, version int, sequence int64) (string, error) {
	return reviewReservation(ctx, s.DB, slot, version, sequence)
}

func (s *Store) checkReviewExecutionTx(ctx context.Context, tx *sql.Tx, x reviewExecution, reservation *reviewModelReservation, slot, cap int) error {
	c := x.claim
	if !c.Assist || c.Slot != slot || x.sequence <= c.Cursor || reservation == nil || reservation.Function != "review_rank" {
		return ErrReviewClaimStale
	}
	if err := s.checkReviewClaimTx(ctx, tx, c, ReviewBatch{Slot: slot, Version: c.Version, Cursor: c.Cursor, Scope: x.scope}); err != nil {
		return err
	}
	var eligible bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_rules r, siem_offsets o
 WHERE r.id=? AND COALESCE(json_extract(CAST(r.options AS TEXT),'$.daily_cap'),0)=?
 AND o.kind='interaction' AND o.sequence=? AND o.source_id=?)`, slot, cap, x.sequence, x.event).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return ErrReviewVersion
	}
	prior, err := reviewReservation(ctx, tx, slot, c.Version, x.sequence)
	if err != nil {
		return err
	}
	if prior != "" {
		return ErrReviewClaimStale
	}
	return nil
}

func checkReviewReservations(ctx context.Context, tx *sql.Tx, b ReviewBatch) error {
	if len(b.Completed) == 0 {
		return nil
	}
	// Read the batch once under the writer lock. A later owner can account
	// for an old reservation, but cannot attach a new result to that exchange.
	rows, err := tx.QueryContext(ctx, `SELECT json_extract(detail,'$.review_sequence'),
 json_extract(detail,'$.call_id'),json_extract(detail,'$.review_generation')`+scheduledReservationFilter+`
 AND json_extract(detail,'$.review_sequence')>? AND json_extract(detail,'$.review_sequence')<=?`,
		b.Slot, b.Version, b.Cursor, b.End)
	if err != nil {
		return err
	}
	defer rows.Close()
	type reservation struct {
		id         string
		generation int64
	}
	reservations := make(map[int64]reservation, len(b.Completed))
	for rows.Next() {
		var seq int64
		var r reservation
		if err := rows.Scan(&seq, &r.id, &r.generation); err != nil {
			return err
		}
		if _, duplicate := reservations[seq]; duplicate || !validModelCallID(r.id) || r.generation < 1 || r.generation > b.Claim.Generation {
			return ErrReviewClaimStale
		}
		reservations[seq] = r
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, run := range b.Completed {
		var material reviewRunModelMaterial
		if json.Unmarshal(run.Raw, &material) != nil {
			return ErrReviewVersion
		}
		r, reserved := reservations[run.Sequence]
		prior := reserved && r.generation < b.Claim.Generation
		result := material.Result
		if result.Reserved != reserved || reserved && result.CallID != r.id ||
			(result.Reason == ReviewPriorResultUnavailable) != prior || prior && result.Source != "deterministic" {
			return ErrReviewClaimStale
		}
	}
	return nil
}
