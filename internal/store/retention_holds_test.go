package store

import (
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The automatic maintenance path must fail closed on the same inconsistent
// session/event timestamps already rejected by the independent archive plan.
// A parent cascade must never discard a still-retained child event.
func TestAutomaticRetentionRefusesRetainedEventCascade(t *testing.T) {
	s := seedCredentials(t)
	ctx := t.Context()
	now := time.Now().UTC()
	if _, err := s.DB.ExecContext(ctx, `
INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES ('stale-parent','edge-01-http','stale','fixture','http',1,1,1,'observed',0,'unknown','[]','','','[]'),
 ('expired-parent','edge-01-http','expired','fixture','http',1,1,1,'observed',0,'unknown','[]','','','[]');
INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES ('retained','stale-parent',1,?,'test','GET','[]','observed',0,'{}'),
 ('expired','expired-parent',1,1,'test','GET','[]','observed',0,'{}');`, float64(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := RetentionPlan(ctx, s.DB, now, 7); !errors.Is(err, errRetention) {
		t.Fatal("archive preview accepted the inconsistent timestamp", err)
	}
	removed, refusal := s.Prune(ctx, 7)
	var events, sessions, audits int
	if err := s.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM events), (SELECT COUNT(*) FROM sessions),
 (SELECT COUNT(*) FROM audit WHERE action='retention_pruned')`).Scan(&events, &sessions, &audits); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refusal, errRetention) || removed != 0 || events != 2 || sessions != 2 || audits != 0 {
		t.Fatalf("automatic retention did not refuse atomically: removed=%d err=%v, remaining events=%d sessions=%d audit rows=%d", removed, refusal, events, sessions, audits)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE sessions SET last_seen=? WHERE id='stale-parent'", float64(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Prune(ctx, 7); n != 1 || err != nil {
		t.Fatalf("valid retention could not recover: %d %v", n, err)
	}
	var kept string
	if err := s.DB.QueryRow("SELECT id FROM events").Scan(&kept); err != nil || kept != "retained" {
		t.Fatalf("wrong surviving event %q: %v", kept, err)
	}
	if valid, err := s.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal("audit invalid after recovery", err)
	}
}

func TestRetentionHolds(t *testing.T) {
	for _, name := range []string{"automatic", "archived"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, err := Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("r", 48))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			at := time.Now().UTC()
			if _, err = s.DB.ExecContext(ctx, `
INSERT INTO nodes(id,label,token_hash,persona_seed,version,created) VALUES ('n','test','hash','seed',1,1);
INSERT INTO sessions VALUES ('one','s','s1','p','http',1,1,0,'',0,'','','','','','',''),
 ('two','s','s2','p','http',1,1,0,'',0,'','','','','','',''),
 ('three','s','s3','p','http',1,1,0,'',0,'','','','','','','');
INSERT INTO events (id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT 'e-'||id,id,1,1,'test','GET','[]','state',1,'{}' FROM sessions;
INSERT INTO event_evidence SELECT id,'n','sealed','ref' FROM events;
INSERT INTO ssh_connections VALUES('connection','n','s','k','peer','source',1);
INSERT INTO ssh_lifecycle VALUES('stage','connection','closed',1,1,'{}','sealed','fingerprint');
INSERT INTO agent_events VALUES ('agent','n','a','p','e','action','r','s',0,0,'','[]','sealed',1);
INSERT INTO evidence_access_requests (id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
 VALUES ('1','operator','p','session','one','triage','pending',1,?1,1),
 ('2','operator','p','source','two','triage','approved',1,?1,1),
 ('3','operator','p','source','three','triage','rejected',1,?1,1),
 ('4','operator','p','ssh','connection','triage','approved',1,?1,1),
 ('5','operator','p','agent','agent','triage','pending',1,?1,1),
 ('6','operator','p','agent','expired','triage','approved',1,1,1);
INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES('local','synthetic','https://example.test','test','active',1,1,1);
INSERT INTO notification_events VALUES('original','n','{}',1),('withdraw','n','{}',1),('other','n','{}',1),('dead','n','{}',1);
INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated,retraction_of)
 VALUES ('1','local','original','delivered',1,1,1,''),('2','local','withdraw','pending',1,1,1,'1'),
 ('3','local','other','delivered',1,1,1,''),('4','local','dead','dead_letter',1,1,1,'');`, at.Add(time.Hour).Unix()); err != nil {
				t.Fatal(err)
			}
			plan, err := RetentionPlan(ctx, s.DB, at, 7)
			if err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"evidence_access_requests", "events", "event_evidence", "sessions", "notification_deliveries", "notification_events"} {
				if plan[table] != 1 {
					t.Fatalf("plan for %s: %+v", table, plan)
				}
			}
			if plan["ssh_lifecycle"]+plan["ssh_connections"]+plan["agent_events"] != 0 {
				t.Fatalf("active evidence scheduled: %+v", plan)
			}
			if name == "automatic" {
				if n, err := s.Prune(ctx, 7); err != nil || n != 1 {
					t.Fatalf("automatic prune: %d %v", n, err)
				}
			} else {
				err := s.Write(ctx, func(tx *sql.Tx) error {
					counts, err := s.PruneArchived(ctx, tx, at, 7, plan, strings.Repeat("f", 64))
					if err == nil && !maps.Equal(counts, plan) {
						t.Error("counts differ")
					}
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			for table, want := range map[string]int{"sessions": 2, "events": 2, "event_evidence": 2, "ssh_connections": 1, "ssh_lifecycle": 1, "agent_events": 1, "notification_deliveries": 3, "notification_events": 3, "evidence_access_requests": 5} {
				var have int
				if err := s.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&have); err != nil || have != want {
					t.Fatalf("%s count %d, want %d: %v", table, have, want, err)
				}
			}
			if _, err := s.DB.Exec("UPDATE evidence_access_requests SET expires=1; UPDATE notification_deliveries SET status='canceled' WHERE id='2'"); err != nil {
				t.Fatal(err)
			}
			released, err := RetentionPlan(ctx, s.DB, at, 7)
			if err != nil || released["events"] != 2 || released["event_evidence"] != 2 || released["agent_events"] != 1 || released["ssh_lifecycle"] != 1 || released["ssh_connections"] != 1 || released["notification_deliveries"] != 2 || released["notification_events"] != 2 {
				t.Fatalf("release plan: %+v, %v", released, err)
			}
			if err := s.Write(ctx, func(tx *sql.Tx) error {
				_, err := s.PruneArchived(ctx, tx, at, 7, released, strings.Repeat("e", 64))
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
