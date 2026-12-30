package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestCapacityBackfillAndIncrementalCountsMatchRawEvidence(t *testing.T) {
	ctx := context.Background()
	path, key := filepath.Join(t.TempDir(), "center.db"), strings.Repeat("a", 48)
	open := func() *Store {
		t.Helper()
		db, err := Open(ctx, path, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	db := open()
	now := time.Now().UTC()
	anchor := model.Epoch(now)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Remove v16 objects to obtain a populated version-15 database with
	// valid legacy records and no pre-existing counters.
	rows, err := db.DB.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='trigger' AND name GLOB 'center_*'")
	if err != nil {
		t.Fatal(err)
	}
	var drop []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		drop = append(drop, "DROP TRIGGER "+name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	for _, query := range drop {
		exec(query)
	}
	exec("DROP TABLE center_counts; DROP TABLE center_event_hours; DROP TABLE center_overview_signals; PRAGMA user_version=15")
	exec(`
INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
VALUES ('a','synthetic','a','anon','http',?1-900000,?1,3,'observed',0,'unknown','["job_offered","planted_credential"]','','','[]'),
 ('b','synthetic','b','anon','ssh',?1-900000,?1-900000,1,'probing',1,'suspected_agent','["handoff_ssh_joined"]','','','[]')`, anchor)
	const addEvent = `INSERT OR IGNORE INTO events(id,session_id,seq,created,target,method,signals,state,score,response,credential_id)
 VALUES(?,?,?,?,'root','GET','[]','observed',0,'{}',?)`
	exec(addEvent, "live", "a", 1, anchor-100, "credential-fixture")
	exec(addEvent, "old", "a", 2, anchor-900000, "")
	exec(addEvent, "cascade", "b", 1, anchor-10000, "")
	exec("INSERT INTO event_risk VALUES('live','{}'),('cascade','{}')")
	exec("INSERT INTO alerts VALUES('alert','a','high','open',?1,?1,1)", anchor)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	var version int
	if err := db.DB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("schema=%d err=%v", version, err)
	}

	reconcile := func() {
		t.Helper()
		err := db.Read(ctx, func(tx *sql.Tx) error {
			counters, groups, err := dashboardCounts(ctx, tx, anchor)
			if err != nil {
				return err
			}
			var mismatch int
			if err := tx.QueryRowContext(ctx, "WITH actual AS (SELECT sensor_id name,COUNT(*) total FROM sessions GROUP BY sensor_id), stored AS (SELECT name,total FROM center_counts WHERE kind='sensor') SELECT COUNT(*) FROM actual FULL JOIN stored USING(name) WHERE actual.total IS NOT stored.total").Scan(&mismatch); err != nil || mismatch != 0 {
				t.Fatalf("sensor aggregates differ on %d rows: %v", mismatch, err)
			}
			raw := map[string]string{
				"sessions": "SELECT COUNT(*) FROM sessions", "interactions": "SELECT COALESCE(SUM(steps),0) FROM sessions",
				"active": "SELECT COUNT(*) FROM sessions WHERE last_seen>?", "events": "SELECT COUNT(*) FROM events",
				"planted":         "SELECT COUNT(*) FROM sessions WHERE instr(signals,'planted_credential')",
				"suspected":       "SELECT COUNT(*) FROM sessions WHERE classification='suspected_agent'",
				"credential_uses": "SELECT COUNT(*) FROM events WHERE credential_id<>''", "alerts_open": "SELECT COUNT(*) FROM alerts WHERE status='open'",
				"risk_assessed": "SELECT COUNT(*) FROM event_risk", "agent_events": "SELECT COUNT(*) FROM agent_events",
			}
			for _, signal := range overviewSignals {
				raw[signal] = `SELECT COUNT(*) FROM sessions WHERE instr(signals,'"` + signal + `"')`
			}
			for name, query := range raw {
				var expected int
				var args []any
				if name == "active" {
					args = append(args, anchor-900)
				}
				if err := tx.QueryRowContext(ctx, query, args...).Scan(&expected); err != nil {
					return err
				}
				if actual, found := counters[name]; !found || actual != expected {
					t.Errorf("%s: got %d (present=%v), raw=%d", name, actual, found, expected)
				}
			}
			for kind, column := range map[string]string{"classification": "classification", "state": "state", "protocol": "transport"} {
				expected := map[string]int{}
				if kind == "classification" {
					expected = map[string]int{"unknown": 0, "automation": 0, "suspected_agent": 0}
				}
				rows, err := tx.QueryContext(ctx, "SELECT "+column+",COUNT(*) FROM sessions GROUP BY "+column)
				if err != nil {
					return err
				}
				for rows.Next() {
					var key string
					var total int
					if err := rows.Scan(&key, &total); err != nil {
						rows.Close()
						return err
					}
					expected[key] = total
				}
				if err := errors.Join(rows.Err(), rows.Close()); err != nil {
					return err
				}
				if !reflect.DeepEqual(groups[kind], expected) {
					t.Errorf("%s: got %v, raw=%v", kind, groups[kind], expected)
				}
			}
			want := []map[string]any{}
			rows, err := tx.QueryContext(ctx, "SELECT CAST(created/3600 AS INTEGER)*3600,COUNT(*) FROM events WHERE created>? GROUP BY 1 ORDER BY 1", anchor-86400)
			if err != nil {
				return err
			}
			for rows.Next() {
				var hour int64
				var count int
				if err := rows.Scan(&hour, &count); err != nil {
					rows.Close()
					return err
				}
				want = append(want, map[string]any{"hour": hour, "count": count})
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			actual, err := dashboardTimeline(ctx, tx, anchor-86400)
			if !reflect.DeepEqual(actual, want) {
				t.Errorf("hourly aggregate %v, raw=%v", actual, want)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	exec(addEvent, "live", "a", 1, anchor-100, "credential-fixture")
	exec(addEvent, "out-of-order", "a", 4, anchor-86399.5, "")
	exec(addEvent, "left-boundary", "a", 5, anchor-86400, "")
	exec("UPDATE events SET created=?,credential_id='' WHERE id='live'", anchor-8200)
	exec(`UPDATE sessions SET sensor_id='moved',steps=5,state='engaged',classification='automation',transport='mcp',signals='["job_matched"]' WHERE id='a'`)
	exec("UPDATE alerts SET status='closed' WHERE id='alert'")
	rollback := errors.New("fixture rollback")
	err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM sessions")
		return errors.Join(err, rollback)
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	reconcile()
	// The populated legacy fixture contains a still-retained child of an
	// expired session. Automatic maintenance must preserve it and its
	// incremental projections just as the archive preview does.
	if removed, err := db.Prune(ctx, 7); removed != 0 || !errors.Is(err, errRetention) {
		t.Fatalf("inconsistent retention must fail atomically: %d %v", removed, err)
	}
	reconcile()
	// Give the synthetic child an expired timestamp so the following
	// deletion exercises valid retention and the existing counter checks.
	exec("UPDATE events SET created=? WHERE id='cascade'", anchor-900000)
	reconcile()
	if removed, err := db.Prune(ctx, 7); err != nil || removed != 2 {
		t.Fatalf("pruned=%d err=%v", removed, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	reconcile()
	usage, err := db.CenterUsage(ctx, now)
	if err != nil || usage.Events != 3 || usage.Assessed != 1 || usage.Sessions != 1 || usage.Interactions != 5 || usage.RecentEvents != 0 {
		t.Fatalf("post-prune usage: %+v %v", usage, err)
	}
}
