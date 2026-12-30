package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// Control updates are local cache invalidations, not network delivery receipts.
// The row coalesces superseded versions. Only the exact installed revision may
// clear it. On restart the authoritative tables are always loaded first.
const updateSchema = `CREATE TABLE IF NOT EXISTS management_updates (
 topic TEXT NOT NULL, slot INTEGER NOT NULL, revision INTEGER NOT NULL CHECK(revision>0),
 PRIMARY KEY(topic,slot));`

type ManagementUpdate struct {
	Topic          string
	Slot, Revision int
}

func (s *Store) queueManagement(ctx context.Context, tx *sql.Tx, u ManagementUpdate) error {
	if err := s.managementSchema(ctx, tx, updateSchema, "management_updates"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO management_updates(topic,slot,revision) VALUES(?,?,?)
 ON CONFLICT(topic,slot) DO UPDATE SET revision=excluded.revision`, u.Topic, u.Slot, u.Revision)
	return err
}

func (s *Store) ConfirmManagement(ctx context.Context, u ManagementUpdate) error {
	var exists bool
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='management_updates')").Scan(&exists); err != nil || !exists {
		return err
	}
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM management_updates WHERE topic=? AND slot=? AND revision=?)", u.Topic, u.Slot, u.Revision).Scan(&exists); err != nil || !exists {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM management_updates WHERE topic=? AND slot=? AND revision=?", u.Topic, u.Slot, u.Revision)
		return err
	})
}

// Keep the schema-23 optional tables lazy. In paired mode install the same
// protection and mirror triggers as at startup, before the first business row.
func (s *Store) managementSchema(ctx context.Context, tx *sql.Tx, ddl string, names ...string) error {
	if _, err := tx.ExecContext(ctx, ddl); err != nil {
		return err
	}
	if s.replica == nil {
		return nil
	}
	var missing []string
	for _, name := range names {
		var installed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM temp.sqlite_schema WHERE name=?)", "replicate_INSERT_"+name).Scan(&installed); err != nil {
			return err
		}
		if !installed {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	tables, err := mirrorTables(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range tables {
		i := slices.Index(missing, t.name)
		if i < 0 {
			continue
		}
		var exists bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery.sqlite_schema WHERE name=?)", "copy_"+t.name).Scan(&exists); err != nil {
			return err
		}
		if err = t.install(ctx, tx, !exists); err != nil {
			return err
		}
		missing = slices.Delete(missing, i, i+1)
	}
	if len(missing) != 0 {
		return errors.New("missing management table")
	}
	return nil
}

// Restore only known optional layouts, never SQL taken from the recovery file.
// A pre-trial release may have plans alone. If audit metadata indicates
// a modern publish, losing both release and draft tables is still fatal.
func restoreManagementSchema(ctx context.Context, tx *sql.Tx) error {
	for _, group := range []struct {
		ddl   string
		names []string
		audit string
	}{
		{swarmTables, []string{"swarm_plans", "swarm_releases", "swarm_drafts"}, "swarm_published"},
		{reviewSchema, []string{"review_rules", "review_runs", "review_skips", "review_feedback"}, "review_rule_updated"},
		{reviewClaimSchema, []string{"review_readonly_claims"}, "review_claim_acquired"},
		{reviewUsageSchema, []string{"review_usage"}, ""},
		{reviewBudgetSchema, []string{"review_budget"}, ""},
		{updateSchema, []string{"management_updates"}, ""},
		{directorySchema, []string{"enterprise_inventory"}, "enterprise_inventory_updated"},
		{inventoryReceiptSchema, []string{"enterprise_inventory_receipts"}, "enterprise_inventory_confirmed"},
		{enterpriseHoldSchema, []string{"enterprise_holds"}, "enterprise_hold_set"},
		{placementSchema, []string{"enterprise_release_reviews"}, "enterprise_release_reviewed"},
		{dutySchema, []string{"enterprise_case_duties"}, "enterprise_duty_assigned"},
		{workflowInvestigationSchema, []string{"workflow_investigation_revisions"}, "workflow_investigation_recorded"},
		{swarmReadSchema, []string{"swarm_read_totals", "swarm_read_results"}, "swarm_reads_recorded"},
		{sceneCommitSchema, []string{"scene_commits"}, "scene_commits_confirmed"},
		{sceneReviewSchema, []string{"scene_reviews"}, "scene_reviews_confirmed"},
	} {
		count := 0
		for _, name := range group.names {
			var found bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery.sqlite_schema WHERE type='table' AND name=?)", "copy_"+name).Scan(&found); err != nil {
				return err
			}
			if found {
				count++
			}
		}
		if count == 0 {
			if group.audit != "" {
				var expected bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery.copy_audit WHERE action=?)", group.audit).Scan(&expected); err != nil {
					return err
				}
				if expected {
					return ErrReplica
				}
			}
			continue
		}
		if count != len(group.names) {
			if group.audit != "swarm_published" || count != 1 {
				return ErrReplica
			}
			var legacy bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recovery.sqlite_schema
 WHERE type='table' AND name='copy_swarm_plans')
 AND NOT EXISTS(SELECT 1 FROM recovery.copy_audit WHERE action='swarm_published'
 AND (NOT json_valid(detail) OR json_type(detail,'$.trial_node') IS NOT NULL))`).Scan(&legacy); err != nil || !legacy {
				return ErrReplica
			}
			group.ddl = planTable
		}
		if _, err := tx.ExecContext(ctx, group.ddl); err != nil {
			return err
		}
	}
	return nil
}
