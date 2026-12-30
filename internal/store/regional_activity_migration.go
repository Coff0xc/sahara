package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

type RegionalActivitySource struct {
	Scope     enterprise.EventScope
	Migration enterprise.ActivityMigration
	Changes   []enterprise.ActivityChange
	Pair      RegionalActivityPairProof
}

// RegionalActivitySource verifies the old local authority in a read-only
// transaction. Only its authorized non-visitor activity records are imported.
// The source remains authoritative until a separately verified activation.
func (s *Store) RegionalActivitySource(ctx context.Context, b enterprise.Binding) (RegionalActivitySource, error) {
	var source RegionalActivitySource
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		source, err = s.regionalActivitySource(ctx, tx, b, nil)
		return err
	})
	return source, err
}

func (s *Store) regionalActivitySource(ctx context.Context, tx *sql.Tx, b enterprise.Binding, pair *RegionalActivityPairProof) (RegionalActivitySource, error) {
	var source RegionalActivitySource
	if enabled, err := regionalActivityLayout(ctx, tx); err != nil || enabled {
		return source, ErrRegionalActivity
	}
	var paired bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recovery_pair)`).Scan(&paired); err != nil || paired != (pair != nil) {
		return source, ErrRegionalActivity
	}
	if err := requireEnterpriseHome(ctx, tx, b, false); err != nil {
		return source, err
	}
	scope, err := enterpriseEventScopeTx(ctx, tx, b)
	if err != nil {
		return source, err
	}
	if err := s.verifyActivityAudit(ctx, tx); err != nil {
		return source, err
	}
	source.Scope = scope
	if err := tx.QueryRowContext(ctx, `SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1`).Scan(&source.Migration.SourceSequence, &source.Migration.SourceHead); err != nil ||
		source.Migration.SourceSequence <= 0 || !activityDigestValid(source.Migration.SourceHead) {
		return RegionalActivitySource{}, ErrRegionalActivity
	}
	if pair != nil {
		if !pair.valid() || pair.AuditHead != source.Migration.SourceHead {
			return RegionalActivitySource{}, ErrRegionalActivity
		}
		source.Pair = *pair
	}
	var collision bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit a WHERE action='enterprise_activity_accepted' AND
 (EXISTS(SELECT 1 FROM events WHERE id=json_extract(a.detail,'$.event_id')) OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=json_extract(a.detail,'$.event_id'))))`).Scan(&collision); err != nil || collision {
		return RegionalActivitySource{}, ErrRegionalActivity
	}
	rows, err := tx.QueryContext(ctx, `SELECT action,detail FROM audit WHERE action IN ('enterprise_activity_authorized','enterprise_activity_accepted','enterprise_activity_quarantined') ORDER BY id`)
	if err != nil {
		return RegionalActivitySource{}, err
	}
	defer rows.Close()
	source.Changes = []enterprise.ActivityChange{}
	for rows.Next() {
		var action, raw string
		if rows.Scan(&action, &raw) != nil || len(raw) > 16<<10 || len(source.Changes) >= enterprise.MaxActivityAuthorizations*(2+enterprise.MaxActivityConflicts) {
			return RegionalActivitySource{}, ErrRegionalActivity
		}
		var change enterprise.ActivityChange
		switch action {
		case "enterprise_activity_authorized":
			var row struct {
				Operation string                           `json:"operation_id"`
				Grant     enterprise.ActivityAuthorization `json:"grant"`
			}
			if json.Unmarshal([]byte(raw), &row) != nil || row.Grant.Operation != row.Operation || !row.Grant.Valid() || row.Grant.Scope != scope {
				return RegionalActivitySource{}, ErrRegionalActivity
			}
			change.Grant = &row.Grant
		case "enterprise_activity_accepted":
			var row enterprise.ActivityRecord
			if json.Unmarshal([]byte(raw), &row) != nil || row.Binding != b.Key() || row.Receipt.Event.EventScope != scope {
				return RegionalActivitySource{}, ErrRegionalActivity
			}
			change.Accepted = &row
		case "enterprise_activity_quarantined":
			var row enterprise.ActivityConflict
			if json.Unmarshal([]byte(raw), &row) != nil || row.Binding != b.Key() || row.Lineage != scope.Lineage {
				return RegionalActivitySource{}, ErrRegionalActivity
			}
			change.Conflict = &row
		default:
			return RegionalActivitySource{}, ErrRegionalActivity
		}
		source.Changes = append(source.Changes, change)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return RegionalActivitySource{}, err
	}
	source.Migration.ChangesSHA256, err = enterprise.ActivityChangesSHA256(source.Changes)
	if err != nil {
		return RegionalActivitySource{}, err
	}
	return source, nil
}

// ActivateRegionalActivity compares the still-current signed source against
// the independently imported and verified destination. No cross-database
// operation occurs while holding this local transaction. If the source has
// changed the destination stays a candidate, and no local mode switch occurs.
// With a verified stopped pair, the same local transaction also installs the
// pending mirror and advances the original signed pair commitment.
func (s *Store) ActivateRegionalActivity(ctx context.Context, b enterprise.Binding, activation RegionalActivityActivation) error {
	paired := activation.Pair != (RegionalActivityPairProof{})
	if !activation.valid() || activation.Checkpoint.Scope.Binding != b || s.paired != paired || paired && s.replica == nil {
		return ErrRegionalActivity
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		f, err := s.regionalActivityFence(ctx, tx)
		if err != nil {
			return err
		}
		if f != nil {
			if f.Activation == activation {
				return nil
			}
			return ErrRegionalActivityChanged
		}
		var pair *RegionalActivityPairProof
		if paired {
			proof, _, err := s.regionalActivityPairProofTx(ctx, tx, 1)
			if err != nil || proof != activation.Pair {
				return ErrReplica
			}
			pair = &proof
		}
		source, err := s.regionalActivitySource(ctx, tx, b, pair)
		if err != nil || source.Scope != activation.Checkpoint.Scope || source.Migration != activation.Migration || source.Pair != activation.Pair || activation.Checkpoint.Sequence != int64(len(source.Changes))+1 {
			return ErrRegionalActivityChanged
		}
		if err := s.managementSchema(ctx, tx, regionalActivitySchema[0], "regional_activity_pending"); err != nil {
			return err
		}
		for _, ddl := range regionalActivitySchema[1:] {
			if _, err := tx.ExecContext(ctx, ddl); err != nil {
				return err
			}
		}
		return s.Audit(ctx, tx, activityActivated, map[string]any{"activation": activation})
	})
}
