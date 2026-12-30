package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

type investigationRetirementGroup struct {
	Origin     string `json:"origin"`
	Generation int    `json:"generation"`
	Count      int    `json:"count"`
}

// Retention may erase the retained facts but must leave an authenticated,
// privacy-preserving declaration distinguishing retirement from incomplete
// recovery. Selection and declaration both belong to the actual deletion
// transaction. The origin itself never enters this audit record.
func (s *Store) prepareInvestigationRetirements(ctx context.Context, tx *sql.Tx, predicate string, args []any, at time.Time, days int) ([]investigationRetirementGroup, error) {
	rows, err := tx.QueryContext(ctx, `SELECT origin_event,generation,count(*) FROM workflow_investigation_revisions
 WHERE `+predicate+` GROUP BY origin_event,generation ORDER BY origin_event,generation`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []investigationRetirementGroup
	for rows.Next() {
		var group investigationRetirementGroup
		if err := rows.Scan(&group.Origin, &group.Generation, &group.Count); err != nil {
			return nil, err
		}
		groups = append(groups, group)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	cutoff := model.Epoch(at) - float64(days*86400)
	for _, group := range groups {
		head, err := s.verifiedInvestigationHead(ctx, tx, group.Origin, group.Generation)
		if err != nil {
			return nil, err
		}
		if head.Status != "review" || head.RecordedAt >= cutoff || head.Revision != group.Count {
			return nil, ErrWorkflowInvestigationAuthority
		}
		var retained bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_investigation_revisions i
 JOIN events e ON e.id=i.origin_event OR e.id=i.destination_event
 WHERE i.origin_event=? AND i.generation=?)`, group.Origin, group.Generation).Scan(&retained); err != nil {
			return nil, err
		}
		if retained {
			return nil, ErrWorkflowInvestigationAuthority
		}
		state, err := s.missingInvestigationStatus(ctx, tx, group.Origin, group.Generation, 0)
		if err != nil {
			return nil, err
		}
		if state == investigationHistoryRetired {
			return nil, ErrWorkflowInvestigationAuthority
		}
		if err := s.Audit(ctx, tx, "workflow_investigation_retired", map[string]any{
			"origin_commitment": s.investigationOriginCommitment(group.Origin),
			"generation":        group.Generation, "head_watermark": head.Watermark, "revisions": head.Revision,
			"selection_at": at.UTC().Format(time.RFC3339Nano), "retention_days": days,
		}); err != nil {
			return nil, err
		}
	}
	return groups, nil
}

func verifyInvestigationRetirements(ctx context.Context, tx *sql.Tx, groups []investigationRetirementGroup, removed int64) error {
	var expected int64
	for _, group := range groups {
		expected += int64(group.Count)
	}
	if removed != expected {
		return ErrWorkflowInvestigationAuthority
	}
	if len(groups) == 0 {
		return nil
	}
	encoded, err := json.Marshal(groups)
	if err != nil {
		return err
	}
	var remains bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM json_each(?) j
 CROSS JOIN workflow_investigation_revisions i ON i.origin_event=json_extract(j.value,'$.origin') AND i.generation=json_extract(j.value,'$.generation'))`, string(encoded)).Scan(&remains); err != nil {
		return err
	}
	if remains {
		return ErrWorkflowInvestigationAuthority
	}
	return nil
}
