package store

import (
	"context"
	"database/sql"
	"errors"
)

// CheckControlUpgradeLayout is intentionally narrower than Open. Standalone
// rehearsal supports the stock 22 layout and approved stock 23 successors.
// Never apply DDL supplied by an old database to the reference schema.
func CheckControlUpgradeLayout(ctx context.Context, db *sql.DB, version int) error {
	unsupported := errors.New("control database does not have the stock standalone upgrade layout")
	var actual int
	if SchemaVersion != 23 || (version != 22 && version != 23) ||
		db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&actual) != nil || actual != version {
		return unsupported
	}
	reference, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return unsupported
	}
	defer reference.Close()
	reference.SetMaxOpenConns(1)
	if err := (&Store{DB: reference}).initialize(ctx, false); err != nil {
		return unsupported
	}
	// Older stores lack the audit lookup indexes. Only omit the full set on
	// the trusted side. Partial sets and modified definitions must still fail.
	var auditIndexes int
	if db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='index'
 AND name IN ('audit_by_action','audit_by_actor','audit_by_time')`).Scan(&auditIndexes) != nil {
		return unsupported
	}
	if auditIndexes == 0 {
		if _, err := reference.ExecContext(ctx, `DROP INDEX audit_by_action; DROP INDEX audit_by_actor; DROP INDEX audit_by_time;`); err != nil {
			return unsupported
		}
	}
	// The two workflow lookup indexes were introduced together without a
	// schema version change. Accept the earlier exact layout as well. Never
	// ignore objects in the input: a partial pair or a changed index must fail
	// the full catalog comparison below.
	var lookupIndexes int
	if db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='index'
 AND name IN ('events_workflow_object_latest','events_workflow_list_latest')`).Scan(&lookupIndexes) != nil {
		return unsupported
	}
	if version == 22 || lookupIndexes == 0 {
		if _, err := reference.ExecContext(ctx, `DROP INDEX events_workflow_object_latest;
 DROP INDEX events_workflow_list_latest;`); err != nil {
			return unsupported
		}
	}
	// The privacy-preserving lookup is an additive index. Accept the older
	// exact layout when it predates scoped investigation receipts; any
	// changed index definition still fails the catalog comparison below.
	var scopeIndex bool
	if db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='index'
 AND name='audit_investigation_origin_commitment')`).Scan(&scopeIndex) != nil {
		return unsupported
	}
	if scopeIndex && (version != 23 || lookupIndexes != 2) {
		return unsupported
	}
	if version == 22 || !scopeIndex {
		if _, err := reference.ExecContext(ctx, "DROP INDEX audit_investigation_origin_commitment"); err != nil {
			return unsupported
		}
	}

	if version == 23 {
		regionalActivity, err := regionalActivityLayout(ctx, db)
		if err != nil {
			return unsupported
		}
		if regionalActivity {
			for _, ddl := range regionalActivitySchema {
				if _, err := reference.ExecContext(ctx, ddl); err != nil {
					return unsupported
				}
			}
		}
		var ledger bool
		if db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='ingress_batches')").Scan(&ledger) != nil {
			return unsupported
		}
		if ledger {
			if _, err := reference.ExecContext(ctx, ingressSchema); err != nil {
				return unsupported
			}
		}
		if db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='defense_regressions')").Scan(&ledger) != nil {
			return unsupported
		}
		if ledger {
			if _, err := reference.ExecContext(ctx, regressionSchema); err != nil {
				return unsupported
			}
		}
	}

	// This covers indexes (including implicit ones), triggers and views, not
	// just column names. Exclude the three new tables *and their indexes*
	// on the trusted side only. Extra objects in a mixed layout must fail.
	const objects = `SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema`
	const order = " ORDER BY type,name"
	expected := objects
	if version == 22 {
		expected += ` WHERE tbl_name NOT IN
('investigation_case_assignments','investigation_case_assignment_history','evidence_access_requests')`
	}
	want, err := reference.QueryContext(ctx, expected+order)
	if err != nil {
		return unsupported
	}
	defer want.Close()
	have, err := db.QueryContext(ctx, objects+order)
	if err != nil {
		return unsupported
	}
	defer have.Close()
	for want.Next() {
		var left, right [4]string
		if !have.Next() || want.Scan(&left[0], &left[1], &left[2], &left[3]) != nil ||
			have.Scan(&right[0], &right[1], &right[2], &right[3]) != nil || left != right {
			return unsupported
		}
	}
	if have.Next() || have.Err() != nil || want.Err() != nil {
		return unsupported
	}
	return nil
}
