package store

import (
	"context"
	"database/sql"
	"sync/atomic"
)

// The regression ledger is an optional schema 23 extension. Opening a legacy
// site or rehearsing a 22 -> 23 upgrade must not change its table inventory.
const regressionSchema = `CREATE TABLE defense_regressions (
 id TEXT PRIMARY KEY, case_id TEXT NOT NULL REFERENCES investigation_cases(id),
 revision INTEGER NOT NULL CHECK(revision>0), record TEXT NOT NULL
);
CREATE INDEX defense_regressions_case ON defense_regressions(case_id);`

func (s *Store) EnsureRegressions(ctx context.Context) error {
	return s.ensureLedger(ctx, "defense_regressions", regressionSchema, "regression_ledger_enabled", &s.regressionsReady, nil)
}

// Each optional v23 ledger is enabled independently. Table and DDL names are
// internal constants, never derived from a request or backup.
func (s *Store) ensureLedger(ctx context.Context, table, ddl, action string, ready *atomic.Bool, starts *atomic.Uint64) error {
	if ready.Load() {
		return nil
	}
	err := s.writeCounted(ctx, starts, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name=? AND type='table')", table).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.ExecContext(ctx, ddl); err != nil {
				return err
			}
		}
		if s.replica != nil {
			// Another writer might have created the ledger after this
			// connection attached. Each pinned writer needs its own mirrors.
			var installed bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM temp.sqlite_schema WHERE name=?)", "replicate_INSERT_"+table).Scan(&installed); err != nil {
				return err
			}
			if installed {
				return nil
			}
			tables, err := mirrorTables(ctx, tx)
			if err != nil {
				return err
			}
			for _, t := range tables {
				if t.name == table {
					if err := t.install(ctx, tx, !exists); err != nil {
						return err
					}
					break
				}
			}
		} else if exists {
			return nil
		}
		// The durable marker also advances the paired commit for DDL alone.
		return s.Audit(ctx, tx, action, map[string]any{"version": 1})
	})
	if err == nil {
		ready.Store(true)
	}
	return err
}
