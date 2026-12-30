package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"
)

var ErrReviewBacklog = errors.New("review backlog disposition required or changed")

type reviewRuleIdentity struct {
	Enabled       bool        `json:"enabled"`
	Assist        bool        `json:"assist"`
	Merge         bool        `json:"merge"`
	Packet        string      `json:"packet_id"`
	PacketVersion int         `json:"packet_version"`
	Task          string      `json:"task"`
	Triggers      []string    `json:"triggers"`
	Cooldown      int         `json:"cooldown"`
	DailyCap      int         `json:"daily_cap"`
	Scope         ReviewScope `json:"scope"`
}

func sameBacklogIdentity(old, next reviewRuleIdentity, oldFeed, newFeed []byte) bool {
	if old.Task == "" {
		old.Task = "auto"
	}
	if next.Task == "" {
		next.Task = "auto"
	}
	return old.Assist == next.Assist && old.Merge == next.Merge && old.Packet == next.Packet &&
		old.PacketVersion == next.PacketVersion && old.Task == next.Task && old.Scope == next.Scope &&
		old.Cooldown == next.Cooldown && old.DailyCap == next.DailyCap &&
		slices.Equal(old.Triggers, next.Triggers) && bytes.Equal(oldFeed, newFeed)
}

// Rules that have not consumed their stream offsets must either preserve the
// cursor or explicitly acknowledge the exact skipped range. The watermark
// belongs to this writer transaction, including work arriving after preview.
func (s *Store) reviewDisposition(ctx context.Context, tx *sql.Tx, c RuleChange, version int, cursor, head int64,
	old, next reviewRuleIdentity, oldFeed, newFeed []byte) (int64, error) {
	if cursor > head {
		return 0, ErrReviewBacklog
	}
	if version == 0 || cursor == head {
		if c.BacklogMode == "" && c.BacklogReason == "" && c.BacklogThrough == nil {
			return head, nil
		}
		if version == 0 {
			return 0, ErrReviewBacklog
		}
	}
	mode, reason := c.BacklogMode, c.BacklogReason
	compatible := sameBacklogIdentity(old, next, oldFeed, newFeed)
	nextCursor := cursor
	switch mode {
	case "", "pause":
		// Disabling an existing rule remains immediate, including a rule
		// whose model request is in flight. Its pending cursor is retained.
		if next.Enabled || !compatible || reason != "" || c.BacklogThrough != nil {
			return 0, ErrReviewBacklog
		}
		mode, reason = "pause", "operator_disabled"
	case "resume":
		if !next.Enabled || old.Assist || next.Assist || !compatible || reason != "" || c.BacklogThrough != nil {
			return 0, ErrReviewBacklog
		}
		reason = "same_read_only_review"
	case "skip":
		if c.BacklogThrough == nil || *c.BacklogThrough != head ||
			!slices.Contains([]string{"manual_review", "superseded_scope", "obsolete_rule"}, reason) {
			return 0, ErrReviewBacklog
		}
		nextCursor = head
	default:
		return 0, ErrReviewBacklog
	}
	var retained int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM siem_offsets WHERE sequence>? AND sequence<=?`, cursor, head).Scan(&retained); err != nil {
		return 0, err
	}
	if err := s.Audit(ctx, tx, "review_backlog_disposition", map[string]any{
		"slot": c.Slot, "previous_version": version, "new_version": version + 1, "mode": mode, "reason": reason,
		"from_exclusive": cursor, "through_inclusive": head, "retained_offsets": retained, "next_cursor": nextCursor,
	}); err != nil {
		return 0, err
	}
	return nextCursor, nil
}
