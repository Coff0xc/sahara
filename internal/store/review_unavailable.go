package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
)

const (
	ReviewEvidenceUnavailable    = "review_evidence_unavailable"
	ReviewObservationUnavailable = "observation_unavailable"
)

type ReviewStreamGap struct {
	First int64
	Last  int64
}

type ReviewUnavailableRecord struct {
	AuditID     int64  `json:"audit_id"`
	Kind        string `json:"kind"`
	Slot        int    `json:"slot"`
	Version     int    `json:"version"`
	Reason      string `json:"reason"`
	Eligibility string `json:"eligibility"`
	Sequence    int64  `json:"sequence,omitempty"`
	Event       string `json:"event,omitempty"`
	First       int64  `json:"first_sequence,omitempty"`
	Last        int64  `json:"last_sequence,omitempty"`
	Prior       string `json:"prior_disposition,omitempty"`
}

// Stream positions removed before a scan cannot establish an event's identity,
// scope or eligibility. Preserve only the independently observed empty range.
// Verify it again in the writer transaction committing the cursor.
func (s *Store) recordReviewStreamGaps(ctx context.Context, tx *sql.Tx, b ReviewBatch) error {
	last := b.Cursor
	for _, gap := range b.Gaps {
		if gap.First <= last || gap.Last < gap.First || gap.Last > b.End {
			return ErrReviewVersion
		}
		last = gap.Last
		for _, run := range b.Completed {
			if run.Sequence >= gap.First && run.Sequence <= gap.Last {
				return ErrReviewVersion
			}
		}
		for _, item := range b.Skipped {
			if item.Sequence >= gap.First && item.Sequence <= gap.Last {
				return ErrReviewVersion
			}
		}
		var present bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM siem_offsets WHERE sequence BETWEEN ? AND ?)`, gap.First, gap.Last).Scan(&present); err != nil {
			return err
		}
		if present {
			return ErrReviewVersion
		}
		if err := s.Audit(ctx, tx, "review_stream_gap", map[string]any{
			"slot": b.Slot, "version": b.Version, "reason": "unavailable_stream_positions", "eligibility": "unknown",
			"first_sequence": gap.First, "last_sequence": gap.Last,
		}); err != nil {
			return err
		}
	}
	return nil
}

// An observed source may expire between independent scan and commit. Keep a
// signed outcome for that known source without inventing review results or
// retrying an uncertain provider attempt.
func (s *Store) recordReviewTaskUnavailable(ctx context.Context, tx *sql.Tx, b ReviewBatch, sequence int64, event, reason, eligibility, prior string) error {
	id, err := uuid.Parse(event)
	if err != nil || id == uuid.Nil || id.String() != event || sequence <= b.Cursor || sequence > b.End {
		return ErrReviewVersion
	}
	detail := map[string]any{"slot": b.Slot, "version": b.Version, "sequence": sequence, "event": event, "reason": reason, "eligibility": eligibility}
	if prior != "" {
		detail["prior_disposition"] = prior
	}
	return s.Audit(ctx, tx, "review_task_unavailable", detail)
}

// ReviewUnavailable reads recent individually signed material outcomes and
// unavailable stream ranges for one rule from the same verified snapshot.
func (s *Store) ReviewUnavailable(ctx context.Context, slot int) ([]ReviewUnavailableRecord, error) {
	if slot < 1 || slot > 8 {
		return nil, ErrReviewVersion
	}
	var records []ReviewUnavailableRecord
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action IN ('review_task_unavailable','review_stream_gap'))`).Scan(&exists); err != nil || !exists {
			return err
		}
		valid, err := s.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return errors.New("unavailable review audit is invalid")
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,action,detail FROM audit WHERE action IN ('review_task_unavailable','review_stream_gap') AND json_extract(detail,'$.slot')=? ORDER BY id DESC LIMIT 30`, slot)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item ReviewUnavailableRecord
			var action, detail string
			if err := rows.Scan(&item.AuditID, &action, &detail); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(detail), &item); err != nil || item.Slot != slot || item.Version < 1 {
				return ErrReviewVersion
			}
			item.Kind = "task"
			if action == "review_stream_gap" {
				item.Kind = "stream_gap"
				if item.Eligibility != "unknown" || item.Reason != "unavailable_stream_positions" || item.First < 1 || item.Last < item.First || item.Sequence != 0 || item.Event != "" {
					return ErrReviewVersion
				}
			} else {
				id, err := uuid.Parse(item.Event)
				if err != nil || id == uuid.Nil || id.String() != item.Event || item.Sequence < 1 || item.First != 0 || item.Last != 0 {
					return ErrReviewVersion
				}
				switch item.Reason {
				case ReviewObservationUnavailable:
					if item.Eligibility != "unknown" || item.Prior != "" {
						return ErrReviewVersion
					}
				case ReviewEvidenceUnavailable, "event_removed_before_commit":
					if item.Eligibility != "selected" || item.Prior != "" {
						return ErrReviewVersion
					}
				case "event_removed_before_skip":
					if item.Eligibility != "selected" || item.Prior == "" {
						return ErrReviewVersion
					}
				default:
					return ErrReviewVersion
				}
			}
			records = append(records, item)
		}
		return rows.Err()
	})
	return records, err
}
