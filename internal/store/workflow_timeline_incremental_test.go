package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/workflow"
)

func seedTimelineIncremental(t *testing.T, s *Store) {
	t.Helper()
	err := s.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<100)
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('s%03d',i),'edge',printf('%064x',i),'lab','http',1,1,1,'observed',0,'unknown','[]','','','[]' FROM ids;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT id||'-open',id,1,1,'job_open','GET','["job_offered"]','observed',0,'{"scenario_version":"base@1"}' FROM sessions`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func checkTimelineProjection(t *testing.T, s *Store, wantIncremental bool) *WorkflowTimelineIndex {
	t.Helper()
	ctx := t.Context()
	idx, err := s.WorkflowTimeline(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	var full []workflow.Task
	if err = s.Read(ctx, func(tx *sql.Tx) error {
		full, err = WorkflowTasksTx(ctx, tx, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ref, err := projectTimeline(ctx, full, idx.generation)
	if err != nil {
		t.Fatal(err)
	}
	if idx.incremental != wantIncremental {
		t.Fatalf("incremental=%t want=%t generation=%d rebuilt=%d", idx.incremental, wantIncremental, idx.generation, idx.reprojected)
	}
	if !slices.Equal(idx.versions, ref.versions) || !reflect.DeepEqual(idx.rows, ref.rows) {
		for i := range min(len(idx.rows), len(ref.rows)) {
			if !reflect.DeepEqual(idx.rows[i], ref.rows[i]) {
				t.Fatalf("stale row %d got=%+v expected=%+v", i, idx.rows[i], ref.rows[i])
			}
		}
		t.Fatalf("length or versions differs %d %v expected %d %v", len(idx.rows), idx.versions, len(ref.rows), ref.versions)
	}
	seen := map[string]bool{}
	for offset := 0; ; offset += 20 {
		items, versions, more := idx.Page("", "", "", "", offset)
		expected, v, m := ref.Page("", "", "", "", offset)
		if !reflect.DeepEqual(items, expected) || !slices.Equal(versions, v) || more != m {
			t.Fatal("inconsistent full page", offset)
		}
		for _, item := range items {
			if seen[item.Session] {
				t.Fatal("repeated task", item.Session)
			}
			seen[item.Session] = true
		}
		if !more {
			break
		}
	}
	if len(seen) != len(full) {
		t.Fatal("missing tasks", len(seen), len(full))
	}
	summary, err := s.WorkflowSummary(ctx)
	if err != nil || !reflect.DeepEqual(summary, workflow.Summarize(full)) {
		t.Fatal("summary differs from canonical graph", err, summary)
	}
	return idx
}

func TestWorkflowTimelineIncrementalGraph(t *testing.T) {
	ctx := t.Context()
	s := seedCredentials(t)
	seedTimelineIncremental(t, s)
	initial := checkTimelineProjection(t, s, false)
	write := func(query string) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(query); return err }); err != nil {
			t.Fatal(err)
		}
	}
	check := func(query string, limit int) {
		t.Helper()
		write(query)
		idx := checkTimelineProjection(t, s, true)
		if idx.reprojected > limit {
			t.Fatalf("unexpectedly rebuilt %d rows for %s", idx.reprojected, query)
		}
	}
	check(`INSERT INTO event_risk VALUES('s002-open','{"level":"high"}')`, 1)
	check(`UPDATE event_risk SET decision='{"level":"medium"}'`, 1)
	check("DELETE FROM event_risk", 1)
	check(`INSERT INTO alerts VALUES ('a','s003','high','open',1,1,1)`, 1)
	check("UPDATE alerts SET session_id='s004'", 2)
	check("DELETE FROM alerts", 1)
	check("UPDATE sessions SET steps=2 WHERE id='s005'", 1)
	check(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES
 ('late','s005',2,0.5,'job_list','GET','["job_listed"]','observed',0,'{"scenario_version":"late@1"}')`, 1)
	check("UPDATE events SET created=5 WHERE id='late'", 1)
	check(`INSERT INTO workflow_handoffs(proof,node_id,destination,policy_scope,origin_event,redeemed_event,expires_at,from_http) VALUES
 ('one','edge-01','ssh','lab','s001-open','s002-open',100,1),
 ('two','edge-01','mcp','lab','s002-open','s003-open',100,0)`, 1)
	check("INSERT INTO workflow_handoff_revocations(origin_event,revoked_at) VALUES('s001-open',7)", 1)
	check("UPDATE workflow_handoffs SET redeemed_event='s004-open' WHERE proof='one'", 2)
	check("DELETE FROM workflow_handoffs WHERE proof='one'", 2)
	check("DELETE FROM events WHERE id='s003-open'", 1)
	check(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('s003-open','s003',1,8,'job_open','GET','["job_offered"]','observed',0,'{}')`, 1)
	check("DELETE FROM events WHERE id='s002-open'", 1)
	check(`INSERT INTO ssh_connections SELECT 'c','edge-01',sensor_id,session_key,'fixture','fixture',1 FROM sessions WHERE id='s006';
 INSERT INTO ssh_lifecycle VALUES ('closed','c','closed',9,9,'{"reason":"user_exit"}','','')`, 1)
	check("DELETE FROM ssh_connections WHERE id='c'", 1)
	check("DELETE FROM sessions WHERE id='s005'", 0)
	if initial.rows[0].item.Session != "s001" || len(initial.rows) != 100 || initial.rows[1].item.Risk != "unknown" {
		t.Fatal("old immutable page mutated")
	}
	if _, err := s.WorkflowTimeline(ctx, initial.generation); !errors.Is(err, ErrTimelineChanged) {
		t.Fatal(err)
	}
}

func TestWorkflowTimelineIncrementalFallback(t *testing.T) {
	ctx := t.Context()
	s := seedCredentials(t)
	seedTimelineIncremental(t, s)
	initial := checkTimelineProjection(t, s, false)
	abort := errors.New("rollback")
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM events WHERE id='s008-open'"); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	idx, err := s.WorkflowTimeline(ctx, -1)
	if err != nil || initial != idx {
		t.Fatal("rolled back projection invalidated", err)
	}
	write := func(query string) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(query); return err }); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		// Force new connections with no TEMP state between writes.
		s.DB.SetMaxIdleConns(0)
		write(fmt.Sprintf("UPDATE events SET created=created+1 WHERE id='s%03d-open'", i+1))
		s.DB.SetMaxIdleConns(8)
	}
	if idx = checkTimelineProjection(t, s, true); idx.reprojected != 3 {
		t.Fatal(idx.reprojected)
	}
	// An untracked writer between tracked commits forces an exact rebuild.
	write("UPDATE events SET created=4 WHERE id='s004-open'")
	if _, err := s.DB.Exec("DELETE FROM events WHERE id='s005-open'"); err != nil {
		t.Fatal(err)
	}
	write("UPDATE events SET created=5 WHERE id='s006-open'")
	checkTimelineProjection(t, s, false)
	write("UPDATE events SET created=7; UPDATE events SET created=8")
	checkTimelineProjection(t, s, false)
	write("UPDATE sessions SET steps=6 WHERE id='s003'")
	checkTimelineProjection(t, s, true)
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM main.sqlite_schema WHERE name GLOB 'sahara_timeline_*'").Scan(&count); err != nil || count != 0 {
		t.Fatal("persistent DDL changed", count, err)
	}
}

func TestWorkflowTimelineIncrementalPaired(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, secondary, key := filepath.Join(dir, "home.db"), filepath.Join(dir, "other.db"), strings.Repeat("m", 48)
	s, err := OpenWriter(ctx, path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			_ = s.Close()
		}
	})
	seedTimelineIncremental(t, s)
	checkTimelineProjection(t, s, false)
	if err = s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec("UPDATE sessions SET steps=4 WHERE id='s008'"); return err }); err != nil {
		t.Fatal(err)
	}
	checkTimelineProjection(t, s, true)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = nil
	reopened, err := OpenWriter(ctx, path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	checkTimelineProjection(t, reopened, false)
}

func TestWorkflowTimelineColdRiskParity(t *testing.T) {
	s := seedCredentials(t)
	seedTimelineIncremental(t, s)
	if _, err := s.DB.Exec(`INSERT INTO event_risk VALUES
  ('s001-open','{"level":"low"}'), ('s002-open','{"level":"medium"}'),
  ('s003-open','{"level":"high"}'), ('s004-open','{"level":"unknown"}'),
  ('s005-open','{"level":"custom"}'), ('s006-open','{"level":"low"}'),
  ('s007-open','{"level":"high"}'), ('s008-open','{"level":"medium"}');
 UPDATE sessions SET steps=3 WHERE id='s004';
 INSERT INTO workflow_handoffs VALUES ('merge','edge-01','ssh','lab','s006-open','s007-open',100,1);
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('second','s008',2,3,'job_list','GET','["job_listed"]','observed',0,'{}');
 INSERT INTO event_risk VALUES ('second','{"level":"high"}');
 INSERT INTO alerts VALUES ('a','s003','high','open',1,1,1)`); err != nil {
		t.Fatal(err)
	}
	checkTimelineProjection(t, s, false)
	// A risk change outside Store.Write cannot be satisfied from an old row.
	if _, err := s.DB.Exec(`UPDATE event_risk SET decision='{"level":"high"}' WHERE event_id='s001-open'`); err != nil {
		t.Fatal(err)
	}
	idx := checkTimelineProjection(t, s, false)
	items, _, _ := idx.Page("", "high", "", "", 0)
	if len(items) != 4 || items[0].Session != "s008" || items[1].Session != "s001" {
		t.Fatal("risk selection or ordering differs", items)
	}
}

func TestWorkflowTimelineDenseFallbackAndCancellation(t *testing.T) {
	s := seedCredentials(t)
	ctx := t.Context()
	const seed = `WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<?)
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('s%03d',i),'edge',printf('%064x',i),'lab','http',1,1,2,'observed',0,'unknown','[]','','','[]' FROM ids;`
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(seed, timelineMaxChanges+1); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT id||'-open',id,1,1,'job_open','GET','["job_offered"]','observed',0,'{}' FROM sessions`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	initial := checkTimelineProjection(t, s, false)
	if len(initial.rows) != timelineMaxChanges+1 || initial.rows[0].item.Gaps != 1 {
		t.Fatal("dense graph lost retention gaps", len(initial.rows))
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET steps=1 WHERE id='s001'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.WorkflowTimeline(cancelled, -1); !errors.Is(err, context.Canceled) || s.summary.timeline.current.Load() != initial {
		t.Fatal("canceled read replaced a valid snapshot", err)
	}
	idx := checkTimelineProjection(t, s, true)
	if idx.reprojected != 1 || idx.rows[0].item.Gaps != 0 || initial.rows[0].item.Gaps != 1 {
		t.Fatal("incremental correction after cold fallback")
	}
}

func TestWorkflowTimelineIncrementalConflictAndReinstall(t *testing.T) {
	ctx := t.Context()
	s := seedCredentials(t)
	seedTimelineIncremental(t, s)
	checkTimelineProjection(t, s, false)
	mutate := func(stmt string) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(stmt); return err }); err != nil {
			t.Fatal(err)
		}
		checkTimelineProjection(t, s, true)
	}
	mutate(`INSERT INTO workflow_handoffs(proof,node_id,destination,policy_scope,origin_event,redeemed_event,expires_at,from_http) VALUES
 ('left','edge-01','ssh','lab','s010-open','s012-open',100,1),
 ('right','edge-01','ssh','lab','s011-open','s012-open',100,1)`)
	mutate("DELETE FROM workflow_handoffs WHERE proof='right'")
	mutate(`INSERT INTO workflow_handoffs VALUES ('cycle','edge-01','ssh','lab','s012-open','s010-open',100,1)`)
	mutate("DELETE FROM events WHERE id='s012-open'")
	mutate(`SAVEPOINT candidate; DELETE FROM events WHERE id='s008-open'; ROLLBACK TO candidate; RELEASE candidate; UPDATE events SET created=6 WHERE id='s007-open'`)
	// Force one connection and remove a hint trigger. Recovery must reinstall
	// it before accepting the next mutation as complete.
	s.DB.SetMaxOpenConns(1)
	mutate("UPDATE events SET created=7 WHERE id='s007-open'")
	if _, err := s.DB.Exec("DROP TRIGGER temp.sahara_timeline_watch_1"); err != nil {
		t.Fatal(err)
	}
	mutate(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('late','s008',2,8,'job_list','GET','["job_listed"]','observed',0,'{}')`)
	var installed int
	if err := s.DB.QueryRow("SELECT count(*) FROM temp.sqlite_schema WHERE name GLOB 'sahara_timeline_watch_*'").Scan(&installed); err != nil || installed != timelineCaptureCount {
		t.Fatal("incomplete capture", installed, err)
	}
}

func TestWorkflowTimelineContinuousGeneration(t *testing.T) {
	s := seedCredentials(t)
	seedTimelineIncremental(t, s)
	first := checkTimelineProjection(t, s, false)
	ctx := t.Context()
	begin := make(chan struct{})
	readers := make(chan error, 8)
	for range cap(readers) {
		go func() {
			<-begin
			for range 100 {
				idx, err := s.WorkflowTimeline(ctx, -1)
				if err != nil {
					readers <- err
					return
				}
				items, _, more := idx.Page("", "", "", "", 0)
				expected := "unknown"
				if idx.generation > first.generation {
					expected = "high"
					if (idx.generation-first.generation)%2 == 0 {
						expected = "low"
					}
				}
				if len(items) != 20 || !more || items[0].Session != "s001" || items[0].Risk != expected {
					readers <- fmt.Errorf("generation %d got inconsistent risk, expected %s", idx.generation, expected)
					return
				}
			}
			readers <- nil
		}()
	}
	close(begin)
	for i := range 20 {
		level := "high"
		if i%2 != 0 {
			level = "low"
		}
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			if i == 0 {
				_, err := tx.Exec("INSERT INTO event_risk VALUES('s001-open',json_object('level',?))", level)
				return err
			}
			_, err := tx.Exec("UPDATE event_risk SET decision=json_object('level',?) WHERE event_id='s001-open'", level)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	for range cap(readers) {
		if err := <-readers; err != nil {
			t.Fatal(err)
		}
	}
	last, err := s.WorkflowTimeline(ctx, -1)
	if err != nil || last.generation != first.generation+20 || last.rows[0].item.Risk != "low" || first.rows[0].item.Risk != "unknown" {
		t.Fatal(err)
	}
}
