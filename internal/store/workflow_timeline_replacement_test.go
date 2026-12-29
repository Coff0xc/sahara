package store

import (
	"database/sql"
	"errors"
	"testing"
)

// SQLite REPLACE can remove an old endpoint without running its DELETE
// trigger. The reference projection is rebuilt from the same committed DB.
func TestWorkflowTimelineReplacedAssociation(t *testing.T) {
	for _, tc := range []struct {
		name, mutation        string
		external, incremental bool
	}{
		{"handoff_update_proof", "UPDATE OR REPLACE workflow_handoffs SET proof='h1' WHERE proof='h2'", false, false},
		{"handoff_update_origin", "UPDATE OR REPLACE workflow_handoffs SET origin_event='s010-open' WHERE proof='h2'", false, false},
		{"handoff_insert_rowid", "INSERT OR REPLACE INTO workflow_handoffs(rowid,proof,node_id,destination,policy_scope,origin_event,redeemed_event,expires_at,from_http) SELECT rowid,'h3','edge-01','ssh','lab','s014-open','s015-open',100,1 FROM workflow_handoffs WHERE proof='h1'", false, false},
		{"ssh_update_id", "UPDATE OR REPLACE ssh_connections SET id='c1' WHERE id='c3'", false, false},
		{"lifecycle_update_id", "UPDATE OR REPLACE ssh_lifecycle SET id='closed1' WHERE id='closed2'", false, false},
		{"alert_update_id", "UPDATE OR REPLACE alerts SET id='left' WHERE id='right'", false, true},
		{"alert_update_rowid", "UPDATE OR REPLACE alerts SET rowid=(SELECT rowid FROM alerts WHERE id='left') WHERE id='right'", false, true},
		{"alert_insert_rowid", "INSERT OR REPLACE INTO alerts(rowid,id,session_id,severity,status,created,updated,version) SELECT rowid,'new','s003','high','open',1,1,1 FROM alerts WHERE id='left'", false, true},
		{"risk_update_rowid", "UPDATE OR REPLACE event_risk SET rowid=(SELECT rowid FROM event_risk WHERE event_id='s004-open') WHERE event_id='s005-open'", false, false},
		{"risk_insert_rowid", "INSERT OR REPLACE INTO event_risk(rowid,event_id,decision) SELECT rowid,'s003-open',decision FROM event_risk WHERE event_id='s004-open'", false, false},
		{"risk_external_ordinary", "INSERT OR REPLACE INTO event_risk(rowid,event_id,decision) SELECT rowid,'other',decision FROM event_risk WHERE event_id='s004-open'", true, false},
		{"risk_tracked_ordinary", "INSERT OR REPLACE INTO event_risk(rowid,event_id,decision) SELECT rowid,'other',decision FROM event_risk WHERE event_id='s004-open'", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := seedCredentials(t)
			seedTimelineIncremental(t, s)
			ctx := t.Context()
			if _, err := s.DB.ExecContext(ctx, `INSERT INTO alerts VALUES ('left','s001','high','open',1,1,1),('right','s002','high','open',1,1,1);
    INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
    VALUES('other','s006',2,2,'config','GET','[]','observed',0,'{}');
    INSERT INTO workflow_handoffs(proof,node_id,destination,policy_scope,origin_event,redeemed_event,expires_at,from_http)
    VALUES ('h1','edge-01','ssh','lab','s010-open','s011-open',100,1), ('h2','edge-01','mcp','lab','s012-open','s013-open',100,0);
    INSERT INTO ssh_connections SELECT 'c1','edge-01',sensor_id,session_key,'fixture','fixture',1 FROM sessions WHERE id='s020';
    INSERT INTO ssh_connections SELECT 'c2','edge-01',sensor_id,session_key,'fixture','fixture',1 FROM sessions WHERE id='s021';
    INSERT INTO ssh_connections SELECT 'c3','edge-01',sensor_id,session_key,'fixture','fixture',1 FROM sessions WHERE id='s022';
    INSERT INTO ssh_lifecycle VALUES ('closed1','c1','closed',9,9,'{"reason":"user_exit"}','',''),('closed2','c2','closed',9,9,'{"reason":"user_exit"}','','');
    INSERT INTO event_risk VALUES('s004-open','{"level":"high"}'),('s005-open','{"level":"medium"}')`); err != nil {
				t.Fatal(err)
			}
			first := checkTimelineProjection(t, s, false)
			if tc.name == "ssh_update_id" {
				// c2 is still referenced by a lifecycle row. Its rename
				// must fail atomically, leaving the original cursor usable.
				err := s.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "UPDATE OR REPLACE ssh_connections SET id='c1' WHERE id='c2'")
					return err
				})
				if err == nil {
					t.Fatal("referenced connection changed identity")
				}
				if idx, err := s.WorkflowTimeline(ctx, first.Generation()); err != nil || idx != first {
					t.Fatal("failed rename changed cursor", err)
				}
			}
			run := func(tx *sql.Tx) error {
				res, err := tx.ExecContext(ctx, tc.mutation)
				if err != nil {
					return err
				}
				if n, err := res.RowsAffected(); err != nil || n != 1 {
					t.Fatal("fixture", n, err)
				}
				return nil
			}
			cancel := errors.New("rollback")
			if err := s.Write(ctx, func(tx *sql.Tx) error {
				if err := run(tx); err != nil {
					return err
				}
				return cancel
			}); !errors.Is(err, cancel) {
				t.Fatal(err)
			}
			if idx, err := s.WorkflowTimeline(ctx, first.Generation()); err != nil || idx != first {
				t.Fatal("uncommitted revision", err)
			}
			if tc.external {
				if _, err := s.DB.ExecContext(ctx, tc.mutation); err != nil {
					t.Fatal(err)
				}
			} else if err := s.Write(ctx, run); err != nil {
				t.Fatal(err)
			}
			if _, err := s.WorkflowTimeline(ctx, first.Generation()); !errors.Is(err, ErrTimelineChanged) {
				t.Fatal("did not invalidate displaced session", err)
			}
			idx, err := s.WorkflowTimeline(ctx, -1)
			if err != nil {
				t.Fatal(err)
			}
			checkTimelineProjection(t, s, idx.incremental)
			if idx.incremental != tc.incremental {
				t.Fatalf("incremental=%t, expected %t", idx.incremental, tc.incremental)
			}
		})
	}
}
