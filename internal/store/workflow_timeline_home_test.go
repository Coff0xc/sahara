package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/workflow"
)

// A SQLite maintenance operation can replace the last candidate
// for a session without leaving a candidate on the new row. Both public
// projections must follow the committed graph even when it becomes smaller.
func TestWorkflowTimelineHomeReplaceLastCandidate(t *testing.T) {
	const replace = `INSERT OR REPLACE INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(`
	const tail = `,5,'config','GET','[]','observed',0,'{}')`
	const replacement = replace + `'replacement','s001',1` + tail
	for _, tc := range []struct {
		name, query string
	}{
		{"same_id", replace + `'s001-open','s001',1` + tail},
		{"same_sequence", replacement},
		{"other_writer", replacement},
		{"reopened_writer", replacement},
		{"id_only", replace + `'s001-open','s001',2` + tail},
		{"cross_session_id", replace + `'s001-open','s101',2` + tail},
		{"explicit_rowid", `INSERT OR REPLACE INTO events(rowid,id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT rowid,'replacement','s101',2,5,'config','GET','[]','observed',0,'{}' FROM events WHERE id='s001-open'`},
		{"update_id", `UPDATE OR REPLACE events SET id='s001-open' WHERE id='ordinary'`},
		{"update_sequence", `UPDATE OR REPLACE events SET session_id='s001' WHERE id='ordinary'`},
		{"update_rowid", `UPDATE OR REPLACE events SET rowid=(SELECT rowid FROM events WHERE id='s001-open') WHERE id='ordinary'`},
		{"rollback", replacement},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "control.db")
			open := func() *Store {
				t.Helper()
				s, err := Open(ctx, path, strings.Repeat("a", 48))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				return s
			}
			s := open()
			seedTimelineIncremental(t, s)
			if _, err := s.DB.ExecContext(ctx, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('s101','edge',printf('%064x',101),'lab','http',1,1,1,'observed',0,'unknown','[]','','','[]');
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('ordinary','s101',1,1,'config','GET','[]','observed',0,'{}')`); err != nil {
				t.Fatal(err)
			}
			before := checkTimelineProjection(t, s, false)
			if len(before.rows) != 100 || before.rows[0].item.Session != "s001" {
				t.Fatal("expected 100 initial tasks headed by s001")
			}
			apply := func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, tc.query)
				return err
			}
			var err error
			switch tc.name {
			case "other_writer":
				_, err = s.DB.ExecContext(ctx, tc.query)
			case "reopened_writer":
				second := open()
				if _, err := s.WorkflowTimeline(ctx, before.Generation()); err != nil {
					t.Fatal("reopening without a data change expired the prior cursor", err)
				}
				err = second.Write(ctx, apply)
			case "rollback":
				abort := errors.New("cancel replacement")
				err = s.Write(ctx, func(tx *sql.Tx) error {
					if err := apply(tx); err != nil {
						return err
					}
					return abort
				})
				if !errors.Is(err, abort) {
					t.Fatal("rollback", err)
				}
				if got, err := s.WorkflowTimeline(ctx, before.Generation()); err != nil || got != before {
					t.Fatal("rolled-back replacement expired the prior cursor", err)
				}
				checkTimelineProjection(t, s, false)
				// Retrying after rollback must invalidate exactly the committed state.
				err = s.Write(ctx, apply)
			default:
				err = s.Write(ctx, apply)
			}
			if err != nil {
				t.Fatal(err)
			}
			var full []workflow.Task
			if err = s.Read(ctx, func(tx *sql.Tx) error {
				var err error
				full, err = WorkflowTasksTx(ctx, tx, "")
				return err
			}); err != nil || len(full) != 99 {
				t.Fatal("maintenance fixture", err, len(full))
			}
			idx, err := s.WorkflowTimeline(ctx, -1)
			if err != nil {
				t.Fatal(err)
			}
			rows, _, _ := idx.Page("", "", "", "", 0)
			if len(rows) != 20 {
				t.Fatalf("home page size=%d", len(rows))
			}
			if idx.Generation() <= before.Generation() || len(idx.rows) != len(full) || rows[0].Session != "s002" {
				t.Errorf("prior generation=%d current=%d page=%s cached=%d full=%d", before.Generation(), idx.Generation(), rows[0].Session, len(idx.rows), len(full))
			}
			summary, err := s.WorkflowSummary(ctx)
			if err != nil || !reflect.DeepEqual(summary, workflow.Summarize(full)) {
				t.Errorf("summary entries=%v full=%d err=%v", summary.Entries, len(full), err)
			}
			if _, err := s.WorkflowTimeline(ctx, before.Generation()); !errors.Is(err, ErrTimelineChanged) {
				t.Errorf("prior generation not invalidated: %v", err)
			}
			if tc.name == "reopened_writer" {
				reloaded := checkTimelineProjection(t, open(), false)
				if idx.Generation() != reloaded.Generation() || !reflect.DeepEqual(idx.rows, reloaded.rows) {
					t.Error("warm projection differs from a reopened database")
				}
			}
		})
	}
}

// Compare the same ordinary write before and after the first home page load.
// Each iteration writes to two independent databases in alternating order.
// These are diagnostics for the writer's idle cost, not mixed-load API timings.
func BenchmarkWorkflowTimelineHomeWrite(b *testing.B) {
	benchmarkWorkflowTimelineHomeWrites(b, true)
}

// Repeat the same SQL in a private transaction per side and roll both back.
// This isolates statement preparation and incremental bookkeeping from WAL
// commit latency. It does not measure acknowledged writes or mixed traffic.
func BenchmarkWorkflowTimelineHomeCapture(b *testing.B) {
	benchmarkWorkflowTimelineHomeWrites(b, false)
}

func benchmarkWorkflowTimelineHomeWrites(b *testing.B, durable bool) {
	ctx := b.Context()
	var stores [2]*Store
	for i := range stores {
		s, err := Open(ctx, filepath.Join(b.TempDir(), "control.db"), strings.Repeat("a", 48))
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = s.Close() })
		stores[i] = s
		err = s.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `WITH RECURSIVE ids(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM ids WHERE i<100)
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('s%03d',i),'edge',printf('%064x',i),'lab','http',1,1,i>0,'observed',0,'unknown','[]','','','[]' FROM ids;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT id||'-open',id,1,1,'job_open','GET','["job_offered"]','observed',0,'{"scenario_version":"base@1"}' FROM sessions WHERE id<>'s000'`)
			return err
		})
		if err != nil {
			b.Fatal(err)
		}
	}
	home, err := stores[1].WorkflowTimeline(ctx, -1)
	if err != nil || len(home.rows) != 100 {
		b.Fatal("expected 100 tasks", err)
	}
	var held [2]*sql.Tx
	if !durable {
		for i, s := range stores {
			tx, err := s.DB.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			held[i] = tx
		}
	}
	write := func(i, n int) {
		s := stores[i]
		apply := func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET last_seen=?,steps=? WHERE id='s000'`, n, n); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(?,'s000',?,?,'config','GET','[]','observed',0,'{}')`, fmt.Sprintf("other-%d", n), n, n)
			return err
		}
		if tx := held[i]; tx != nil {
			from := s.summary.timeline.beginCapture(ctx, tx)
			if (i == 1) != (from >= 0) {
				b.Fatal("missing or unexpected capture", i, from)
			}
			if err := apply(tx); err != nil {
				b.Fatal(err)
			}
			if delta := captureTimeline(ctx, tx, from); len(delta.sessions) != 0 {
				b.Fatal("unrelated write changed the timeline", delta)
			}
		} else if err := s.Write(ctx, apply); err != nil {
			b.Fatal(err)
		}
	}
	var samples [2][]int64
	group, metric := 1, ""
	if !durable {
		// Windows wall clock resolution can exceed one SQL application.
		// Report per-write means of 12-write groups in this mode only.
		group, metric = 12, "-group12"
	}
	for i := range stores {
		samples[i] = make([]int64, b.N)
		for j := 1; j <= 10; j++ {
			write(i, j)
		}
	}
	b.ResetTimer()
	for j := range b.N {
		for side := range stores {
			i := (j + side) % len(stores)
			start := time.Now()
			for k := range group {
				write(i, 11+j*group+k)
			}
			samples[i][j] = time.Since(start).Nanoseconds() / int64(group)
		}
	}
	b.StopTimer()
	for i, s := range stores {
		if tx := held[i]; tx != nil {
			var generation int64
			if err := tx.QueryRowContext(ctx, "SELECT generation FROM workflow_revision WHERE id=1").Scan(&generation); err != nil || generation != home.Generation() {
				b.Fatal("unrelated write changed the revision", i, err)
			}
			if err := tx.Rollback(); err != nil {
				b.Fatal(err)
			}
		}
		idx, err := s.WorkflowTimeline(ctx, home.Generation())
		if err != nil || len(idx.rows) != len(home.rows) || (i == 1 && idx != home) {
			b.Fatal("unrelated write changed the timeline", i, err)
		}
		slices.Sort(samples[i])
		name := []string{"unloaded", "cached"}[i] + metric
		var total int64
		for _, ns := range samples[i] {
			total += ns
		}
		b.ReportMetric(float64(total)/float64(b.N), name+"-mean-ns")
		b.ReportMetric(float64(samples[i][(b.N-1)/2]), name+"-p50-ns")
		b.ReportMetric(float64(samples[i][(95*b.N-1)/100]), name+"-p95-ns")
	}
}

// Prewarming must not change the answer, including when the old task
// disappears entirely and a different one is promoted to the first page.
func TestWorkflowTimelineHomeReorderAndRecovery(t *testing.T) {
	s := seedCredentials(t)
	seedTimelineIncremental(t, s)
	initial := checkTimelineProjection(t, s, false)
	ctx := t.Context()
	for i, query := range []string{
		`UPDATE events SET created=9 WHERE session_id='s070'`,
		`UPDATE events SET target='config',signals='[]' WHERE session_id='s070'`,
		`UPDATE events SET target='job_open',signals='["job_offered"]' WHERE session_id='s070'`,
		`DELETE FROM events WHERE session_id='s070'`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			if err := s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, query); return err }); err != nil {
				t.Fatal(err)
			}
			current := checkTimelineProjection(t, s, true)
			got, _, _ := current.Page("", "", "", "", 0)
			want := "s001"
			if i%2 == 0 {
				want = "s070"
			}
			if len(got) != 20 || got[0].Session != want {
				t.Fatal("home did not follow changed task", want)
			}
		})
	}
	old, _, _ := initial.Page("", "", "", "", 0)
	if len(old) != 20 || old[0].Session != "s001" {
		t.Fatal("prior generation changed")
	}
}

// Ordinary observations in a mixed batch must not consume the hint budget.
// The next inserted candidate can be detected by its target or its signals.
func TestWorkflowTimelineHomeMixedBatch(t *testing.T) {
	ctx := t.Context()
	s := seedCredentials(t)
	s.DB.SetMaxOpenConns(1)
	seedTimelineIncremental(t, s)
	if _, err := s.DB.ExecContext(ctx, `WITH RECURSIVE ids(i) AS (SELECT 101 UNION ALL SELECT i+1 FROM ids WHERE i<400)
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('s%03d',i),'edge',printf('%064x',i),'lab','http',1,1,0,'observed',0,'unknown','[]','','','[]' FROM ids`); err != nil {
		t.Fatal(err)
	}
	home := checkTimelineProjection(t, s, false)
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET steps=1 WHERE id>='s101';
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT id||'-ordinary',id,1,1,'config','GET','[]','observed',0,'{}' FROM sessions WHERE id>='s101'`); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM temp.sahara_timeline_touched").Scan(&count); err != nil || count != 0 {
			return fmt.Errorf("ordinary session hints=%d: %v", count, err)
		}
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET steps=2 WHERE id IN ('s101','s102');
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES
 ('by-target','s101',2,5,'job_open','GET','["job_offered"]','observed',0,'{}'),
 ('by-signal','s102',2,4,'config','GET','["workflow_entry_display"]','observed',0,'{}')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	next := checkTimelineProjection(t, s, true)
	if next.Generation() != home.Generation()+2 || next.reprojected != 2 {
		t.Fatalf("expected just the two candidates, generation=%d prior=%d rebuilt=%d", next.Generation(), home.Generation(), next.reprojected)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET steps=3 WHERE id='s101';
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('ordinary-after','s101',3,6,'config','GET','[]','observed',0,'{}')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if idx := checkTimelineProjection(t, s, true); idx.reprojected != 1 {
		t.Fatalf("expected one affected task, got %d", idx.reprojected)
	}
}

func TestWorkflowTimelineHomeConflictLookups(t *testing.T) {
	s := seedCredentials(t)
	seedTimelineIncremental(t, s)
	predicate := strings.NewReplacer("NEW.id", "?", "NEW.rowid", "?", "NEW.session_id", "?", "NEW.seq", "?").Replace(timelineInsertConflict)
	rows, err := s.DB.QueryContext(t.Context(), "EXPLAIN QUERY PLAN SELECT '' WHERE "+predicate, "new", -1, "ordinary", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var a, b, c int
		var plan string
		if err := rows.Scan(&a, &b, &c, &plan); err != nil {
			t.Fatal(err)
		}
		t.Log(plan)
		if strings.Contains(plan, "SCAN events") {
			t.Fatal("ordinary insertion would scan retained event history")
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
