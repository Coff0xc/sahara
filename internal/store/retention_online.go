package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

// OnlineRetentionResult contains confirmed commits only. Complete means a
// fresh transaction found no eligible deletion or due investigation update
// at the chosen cutoff. A stopped or budget-limited pass may have more work.
type OnlineRetentionResult struct {
	Batches       int64
	RemovedRows   int64
	RemovedEvents int64
	Reconciled    int64
	Complete      bool
}

type onlineRetentionStep struct {
	rows, events, reconciled int
	complete                 bool
}

// PruneOnline commits a bounded number of independent retention transactions.
// It freezes the cutoff, rechecks the current eligible roots and protections
// in each transaction, and yields the writer between batches. A failed or
// canceled later transaction does not erase earlier confirmed progress. The
// rows limit concerns existing logical rows removed; investigation revisions
// have a separate per-batch limit of the same size. WAL, replicas and SQL
// scanning are not expressed as logical rows.
func (s *Store) PruneOnline(ctx context.Context, at time.Time, days, maxRows, maxBatches int) (OnlineRetentionResult, error) {
	var result OnlineRetentionResult
	if at.IsZero() || days < 1 || days > 365 || maxRows < 1 || maxRows > maxRetentionBoundaryRows || maxBatches < 1 {
		return result, ErrRetentionBoundary
	}
	for range maxBatches {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		var step onlineRetentionStep
		err := s.Write(ctx, func(tx *sql.Tx) error {
			var err error
			step, err = s.pruneOnlineStep(ctx, tx, at.UTC(), days, maxRows)
			return err
		})
		if err != nil {
			return result, err
		}
		if step.complete {
			result.Complete = true
			return result, nil
		}
		result.Batches++
		result.RemovedRows += int64(step.rows)
		result.RemovedEvents += int64(step.events)
		result.Reconciled += int64(step.reconciled)
	}
	return result, nil
}

func (s *Store) pruneOnlineStep(ctx context.Context, tx *sql.Tx, at time.Time, days, limit int) (onlineRetentionStep, error) {
	if err := validateRetentionSelection(ctx, tx, at, days); err != nil {
		return onlineRetentionStep{}, err
	}
	if err := s.verifyRetentionEvidenceHolds(ctx, tx, at); err != nil {
		return onlineRetentionStep{}, errors.Join(ErrRetentionBoundary, err)
	}
	tables, schemaSHA, err := verifyBoundarySchema(ctx, tx)
	if err != nil {
		return onlineRetentionStep{}, err
	}
	// Drain already-due investigation decisions before deleting evidence.
	// This makes any changes found after a deletion part of that transaction's
	// affected history, rather than mixing in an unbounded older backlog.
	changed, err := s.reconcileInvestigationsBounded(ctx, tx, "", model.Epoch(at), limit, false)
	if err != nil {
		return onlineRetentionStep{}, err
	}
	if changed > 0 {
		if err := s.Audit(ctx, tx, "retention_reconciled", map[string]any{
			"selection_at": at.Format(time.RFC3339Nano), "retention_days": days,
			"reconciled": changed, "max_reconciliations": limit,
		}); err != nil {
			return onlineRetentionStep{}, err
		}
		return onlineRetentionStep{reconciled: changed}, nil
	}
	rules, err := independentRetentionRules(ctx, tx, at, days)
	if err != nil {
		return onlineRetentionStep{}, err
	}
	for _, rule := range rules {
		batch, err := selectRetentionBatch(ctx, tx, tables, rule, limit, limit)
		if err != nil {
			return onlineRetentionStep{}, err
		}
		if batch == nil {
			continue
		}
		var retired []investigationRetirementGroup
		if batch.rule == "workflow_investigation_revisions" {
			encoded, err := boundaryKeyJSON(batch.roots)
			if err != nil {
				return onlineRetentionStep{}, err
			}
			retired, err = s.prepareInvestigationRetirements(ctx, tx, boundaryKey(batch.rule, "")+" IN (SELECT value FROM json_each(?))", []any{encoded}, at, days)
			if err != nil {
				return onlineRetentionStep{}, err
			}
		}
		if err := deleteRetentionBatch(ctx, tx, batch); err != nil {
			return onlineRetentionStep{}, err
		}
		if batch.rule == "workflow_investigation_revisions" {
			if err := verifyInvestigationRetirements(ctx, tx, retired, int64(len(batch.roots))); err != nil {
				return onlineRetentionStep{}, err
			}
		}
		changed, err := s.reconcileInvestigationsBounded(ctx, tx, "", model.Epoch(at), limit, true)
		if err != nil {
			return onlineRetentionStep{}, err
		}
		proof := boundaryBatch(batch.rule, len(batch.roots), batch.scope)
		removed := make(map[string]int, len(proof.Tables))
		for _, table := range proof.Tables {
			removed[table.Table] = table.Rows
		}
		if err := s.Audit(ctx, tx, "retention_pruned", map[string]any{
			"events": removed["events"], "agent_events": removed["agent_events"], "ssh_lifecycle": removed["ssh_lifecycle"],
			"swarm_read_results": removed["swarm_read_results"], "workflow_investigation_revisions": removed["workflow_investigation_revisions"],
			"selection_at": at.Format(time.RFC3339Nano), "retention_days": days, "removed": removed,
			"logical_rows": proof.Rows, "direct_rows": proof.DirectRows, "batch_rule": proof.Rule,
			"boundary_sha256": proof.SHA256, "schema_sha256": schemaSHA, "max_batch_rows": limit,
			"reconciled": changed, "max_reconciliations": limit,
		}); err != nil {
			return onlineRetentionStep{}, err
		}
		return onlineRetentionStep{rows: proof.Rows, events: removed["events"], reconciled: changed}, nil
	}
	return onlineRetentionStep{complete: true}, nil
}

// Every selected root belongs to the eligible rule in the same write
// transaction. Verify the affected root count and the absence of each
// projected existing key after recognized cascades and triggers have run.
func deleteRetentionBatch(ctx context.Context, tx *sql.Tx, batch *retentionSelection) error {
	encoded, err := boundaryKeyJSON(batch.roots)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM "+ident(batch.rule)+" WHERE "+boundaryKey(batch.rule, "")+" IN (SELECT value FROM json_each(?))", encoded)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != int64(len(batch.roots)) {
		return fmt.Errorf("%w: selected retention root count differs from actual delete", ErrRetentionBoundary)
	}
	for _, table := range slices.Sorted(maps.Keys(batch.scope)) {
		keys, err := boundaryKeyJSON(batch.scope[table])
		if err != nil {
			return err
		}
		var remains bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+ident(table)+" WHERE "+boundaryKey(table, "")+" IN (SELECT value FROM json_each(?)))", keys).Scan(&remains); err != nil {
			return err
		}
		if remains {
			return fmt.Errorf("%w: a projected retention key remains (%s)", ErrRetentionBoundary, table)
		}
	}
	return nil
}
