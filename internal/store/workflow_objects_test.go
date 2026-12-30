package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestWorkflowLookupIndexesExistingStore(t *testing.T) {
	for _, paired := range []bool{false, true} {
		t.Run(map[bool]string{false: "standalone", true: "paired"}[paired], func(t *testing.T) {
			ctx := t.Context()
			path, key := filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("s", 48)
			var recovery string
			if paired {
				recovery = filepath.Join(t.TempDir(), "private", "recovery.db")
				if err := privatefile.Mkdir(filepath.Dir(recovery)); err != nil {
					t.Fatal(err)
				}
			}
			open := func() *Store {
				t.Helper()
				db, err := OpenWriter(ctx, path, key, recovery)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Close() })
				return db
			}
			check := func(db *Store, want int) {
				t.Helper()
				var count, version int
				if err := db.DB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='index'
 AND name IN ('events_workflow_object_latest','events_workflow_list_latest')`).Scan(&count); err != nil || count != want {
					t.Fatalf("lookup indices: got %d, want %d: %v", count, want, err)
				}
				if err := db.DB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
					t.Fatalf("lookup indices changed schema version: %d: %v", version, err)
				}
			}
			db := open()
			check(db, 2)
			// Simulate the previous v23 layout while preserving all data and the
			// paired manifest. Removing these lookup indices does not change rows.
			if _, err := db.DB.ExecContext(ctx, "DROP INDEX events_workflow_object_latest; DROP INDEX events_workflow_list_latest"); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if paired {
				offline, err := Open(ctx, path, key)
				if err != nil {
					t.Fatal(err)
				}
				defer offline.Close()
				check(offline, 0)
				if err := offline.Close(); err != nil {
					t.Fatal(err)
				}
			}
			check(open(), 2)
		})
	}
}

func TestControlUpgradeWorkflowIndexLayouts(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("s", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(wantValid bool) {
		t.Helper()
		err := CheckControlUpgradeLayout(ctx, s.DB, SchemaVersion)
		if (err == nil) != wantValid {
			t.Fatalf("layout validity: wanted %v, got %v", wantValid, err)
		}
	}
	exec := func(query string) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	exec("DROP INDEX events_workflow_object_latest")
	check(false)
	exec("DROP INDEX events_workflow_list_latest")
	check(false)
	exec("DROP INDEX audit_investigation_origin_commitment")
	check(true)
	exec("CREATE INDEX unexpected_lookup ON events(seq)")
	check(false)
	exec("DROP INDEX unexpected_lookup")
	exec(workflowObjectIndexes)
	check(true)
	exec(investigationScopeIndexSQL)
	check(true)
	exec("DROP INDEX audit_investigation_origin_commitment")
	check(true)
	exec("CREATE INDEX audit_investigation_origin_commitment ON audit(id)")
	check(false)
	exec("DROP INDEX audit_investigation_origin_commitment")
	exec(investigationScopeIndexSQL)
	check(true)
	exec("DROP INDEX events_workflow_list_latest; CREATE INDEX events_workflow_list_latest ON events(seq)")
	check(false)
	// Neither new index existed in the schema 22 predecessor.
	exec(`DROP INDEX events_workflow_list_latest;
 DROP INDEX events_workflow_object_latest;
 DROP INDEX audit_investigation_origin_commitment;
 DROP TABLE investigation_case_assignment_history;
 DROP TABLE investigation_case_assignments;
 DROP TABLE evidence_access_requests;
 PRAGMA user_version=22;`)
	if err := CheckControlUpgradeLayout(ctx, s.DB, 22); err != nil {
		t.Fatal("previous schema rejected", err)
	}
	exec(workflowObjectIndexes)
	if err := CheckControlUpgradeLayout(ctx, s.DB, 22); err == nil {
		t.Fatal("unshipped schema 22 with new lookup indexes accepted")
	}
}
