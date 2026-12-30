package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Pending is the first unfinished event after a committed prefix. It never
// appears in review_runs and survives controller restart and paired restore.
type ReviewPending struct {
	Event      string `json:"-"`
	Sequence   int64  `json:"sequence"`
	Reason     string `json:"reason"`
	Reserved   bool   `json:"reserved"`
	Retryable  bool   `json:"retryable"`
	CallID     string `json:"call_id,omitempty"`
	RetryAfter int64  `json:"retry_after,omitempty"`
}

func readReviewPending(ctx context.Context, db reviewDB, slot, version int, cursor int64) (*ReviewPending, error) {
	var action string
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT action,detail FROM audit
 WHERE action IN ('review_model_pending','review_model_retry') AND json_extract(detail,'$.slot')=?
 AND json_extract(detail,'$.version')=? AND json_extract(detail,'$.sequence')=?
 AND EXISTS(SELECT 1 FROM siem_offsets WHERE sequence=? AND kind='interaction')
 ORDER BY id DESC LIMIT 1`, slot, version, cursor+1, cursor+1).Scan(&action, &raw)
	if errors.Is(err, sql.ErrNoRows) || action == "review_model_retry" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pending ReviewPending
	if err := json.Unmarshal(raw, &pending); err != nil {
		return nil, err
	}
	return &pending, nil
}

func (s *Store) ReviewPending(ctx context.Context, slot, version int, cursor int64) (*ReviewPending, error) {
	return readReviewPending(ctx, s.DB, slot, version, cursor)
}

// A timeout, missing settlement or lost successful result cannot authorize
// another dispatch. Require an actual provider response and a signed failure.
func confirmedReviewFailure(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var failed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action='model_call'
 AND json_extract(detail,'$.call_id')=? AND json_extract(detail,'$.function')='review_rank'
 AND json_extract(detail,'$.budget_reserved')=1 AND json_extract(detail,'$.result')='failure'
 AND json_extract(detail,'$.provider_status') BETWEEN 100 AND 599
 AND json_extract(detail,'$.reason') NOT IN ('timeout','canceled'))`, id).Scan(&failed)
	return failed, err
}

func (s *Store) recordReviewPending(ctx context.Context, tx *sql.Tx, b ReviewBatch) error {
	p := *b.Pending
	id, err := reviewReservation(ctx, tx, b.Slot, b.Version, p.Sequence)
	if err != nil {
		return err
	}
	if !modelAlias.MatchString(p.Reason) || p.Reserved != (id != "") || p.Reserved && p.CallID != id {
		return ErrReviewClaimStale
	}
	p.RetryAfter = 0
	p.Retryable = !p.Reserved
	if p.Reserved {
		p.Retryable, err = confirmedReviewFailure(ctx, tx, id)
		if err != nil {
			return err
		}
	} else {
		now := time.Now().UTC()
		switch p.Reason {
		case "daily_limit":
			p.RetryAfter = now.Truncate(24 * time.Hour).Add(24 * time.Hour).Unix()
		case "model_unconfigured", "invalid_config":
		default:
			p.RetryAfter = now.Add(time.Minute).Unix()
		}
	}
	return s.Audit(ctx, tx, "review_model_pending", map[string]any{
		"slot": b.Slot, "version": b.Version, "sequence": p.Sequence, "reason": p.Reason,
		"call_id": id, "reserved": p.Reserved, "retryable": p.Retryable, "retry_after": p.RetryAfter,
	})
}

// RetryReview accepts one explicit, version-bound authorization for a fresh
// budgeted call. Admission checks the live lease and both caps again.
func (s *Store) RetryReview(ctx context.Context, slot, version int, sequence int64, id string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_rules WHERE id=? AND version=? AND cursor=?
 AND json_extract(CAST(options AS TEXT),'$.enabled') AND json_extract(CAST(options AS TEXT),'$.assist'))`, slot, version, sequence-1).Scan(&current); err != nil {
			return err
		}
		if !current {
			return ErrReviewVersion
		}
		p, err := readReviewPending(ctx, tx, slot, version, sequence-1)
		if err != nil {
			return err
		}
		if p == nil || !p.Reserved || !p.Retryable || p.CallID != id {
			return ErrReviewVersion
		}
		prior, err := reviewReservation(ctx, tx, slot, version, sequence)
		if err != nil {
			return err
		}
		failed, err := confirmedReviewFailure(ctx, tx, id)
		if err != nil {
			return err
		}
		ok, err := s.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !ok || !failed || prior != id {
			return ErrReviewVersion
		}
		return s.Audit(ctx, tx, "review_model_retry", map[string]any{"slot": slot, "version": version, "sequence": sequence, "call_id": id})
	})
}
