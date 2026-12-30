package store

import (
	"database/sql"
	"reflect"
	"slices"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
)

// Compare the entire list projection with a fresh investigation, including
// all filters, not just the first page of unconnected sessions.
func TestWorkflowTimelineProjectionParity(t *testing.T) {
	ctx := t.Context()
	s := seedCredentials(t)
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<30)
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('s%02d',i),'fixture',printf('%064x',i),'fixture',CASE i WHEN 29 THEN 'ssh' ELSE 'http' END,1,1,
        CASE WHEN i IN (2,12,15) THEN 2 ELSE 1 END,'observed',0,'unknown','[]','','','[]' FROM seq;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT id||'-open',id,1,1,CASE id WHEN 's30' THEN 'job_review_receipt' ELSE 'job_open' END,'GET',
 CASE id WHEN 's01' THEN '["job_offered","handoff_ssh_offered"]'
         WHEN 's03' THEN '["handoff_ssh_joined"]'
         WHEN 's10' THEN '["workflow_entry_display"]'
         WHEN 's11' THEN '["workflow_entry_not_sampled"]'
         WHEN 's29' THEN '["handoff_ssh_joined","handoff_mcp_offered"]'
         WHEN 's30' THEN '["handoff_mcp_joined"]'
         ELSE '["job_offered"]' END,
 'observed',0,CASE id WHEN 's13' THEN '{}' WHEN 's14' THEN '{"scenario_version":7}'
         WHEN 's30' THEN '{"scenario_version":"receipt@3"}'
         ELSE '{"status":200,"scenario_version":"root@1"}' END FROM sessions;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES
 ('s02-preview','s02',2,2,'job_preview','GET','["job_denied"]','observed',0,'{"status":503,"scenario_version":"alias@2"}'),
 ('s15-ordinary','s15',2,2,'root','GET','[]','observed',0,'{}');
 INSERT INTO alerts VALUES ('fixture-alert','s30','high','open',1,1,1);
 INSERT INTO event_risk VALUES ('s30-open','{"level":"high"}'),('s02-preview','{"level":"low"}');
 INSERT INTO workflow_handoffs(proof,node_id,destination,policy_scope,origin_event,redeemed_event,expires_at,from_http) VALUES
 ('a','edge-01','ssh','fixture','s01-open','s29-open',100,1),
 ('b','edge-01','mcp','fixture','s29-open','s30-open',100,0),
 ('c','edge-01','ssh','fixture','s04-open','missing',100,1),
 ('d','edge-01','ssh','fixture','s05-open','s07-open',100,1),
 ('e','edge-01','ssh','fixture','s06-open','s07-open',100,1),
 ('f','edge-01','ssh','fixture','s08-open','s09-open',100,1),
 ('g','edge-01','ssh','fixture','s09-open','s08-open',100,1);
 INSERT INTO ssh_connections SELECT 'c','edge-01',sensor_id,session_key,'fixture','fixture',1 FROM sessions WHERE id='s29';
 INSERT INTO ssh_lifecycle VALUES ('closed','c','closed',3,3,'{"reason":"idle_timeout"}','','');`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var full []workflow.Task
	if err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		full, err = WorkflowTasksTx(ctx, tx, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(full) != 28 || full[0].ID != "s01" || full[1].ID != "s02" || full[0].Stages[workflow.Stop] != "unknown" {
		t.Fatal("detail ordering, grouping or explicit unknown changed")
	}
	first, last := full[0].Events[0], full[1].Events[1]
	if !slices.Equal(first.Signals, []string{job.Offered, job.SSHOffered}) || len(first.AlertIDs) != 0 ||
		last.Failure != "service_unavailable" || last.RiskLevel != "low" || len(last.AlertIDs) != 0 || !slices.Equal(last.Signals, []string{job.Denied}) {
		t.Fatal("cross-row response, risk, alert or signal data")
	}
	idx, err := s.WorkflowTimeline(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := projectTimeline(ctx, full, idx.Generation())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(idx.rows, ref.rows) || !slices.Equal(idx.versions, ref.versions) {
		t.Fatal("all rows, stages, gaps and aliases must match investigation details")
	}
	items, versions, more := idx.Page("", "", "", "", 0)
	if !slices.IsSorted(versions) || !slices.Contains(versions, "alias@2") || !slices.Contains(versions, "receipt@3") {
		t.Fatalf("missing or unsorted filter options for event versions: %v", versions)
	}
	tail, _, again := idx.Page("", "", "", "", 20)
	if !more || again || len(items) != 20 || len(tail) != 8 ||
		items[0] != (WorkflowListItem{Session: "s29", Entry: "http", Version: "root@1", Risk: "high", Last: 3}) ||
		items[1] != (WorkflowListItem{Session: "s02", Entry: "http", Version: "root@1", Risk: "low", Last: 2}) {
		t.Fatal(items, tail)
	}
	for _, stage := range []string{workflow.Handoff, workflow.Alert, workflow.Timeout, workflow.Receipt} {
		got, _, _ := idx.Page(stage, "high", "receipt@3", "none", 0)
		if !slices.Equal(got, items[:1]) {
			t.Fatal(stage, got)
		}
	}
	filtered, _, _ := idx.Page(workflow.Denial, "low", "alias@2", "none", 0)
	if !slices.Equal(filtered, items[1:2]) {
		t.Fatal(filtered)
	}
	for gap, want := range map[string][]string{
		"retention_gap":                {"s12"},
		"origin_unavailable":           {"s03", "s07", "s08", "s09"},
		"retained_destination_missing": {"s04", "s05", "s06", "s08", "s09"},
	} {
		got, _, _ := idx.Page("", "", "", gap, 0)
		var ids []string
		for _, r := range got {
			ids = append(ids, r.Session)
		}
		if !slices.Equal(ids, want) {
			t.Fatal(gap, ids)
		}
	}
}
