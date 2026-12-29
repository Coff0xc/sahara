package store

import (
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestEnterpriseHoldsReplicaAndRecovery(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	key := strings.Repeat("m", 48)
	mirror := filepath.Join(root, "paired.db")
	primary := filepath.Join(root, "state", "control.db")
	recovered := filepath.Join(root, "recovered.db")
	s, err := OpenWriter(ctx, primary, key, mirror)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	home, _ := enterprise.ParseBinding("tenant-a/asia/site-a/local")
	const id = "afa43639-33ef-47f3-850b-ccfa3d297ac0"
	err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO nodes(id,label,token_hash,persona_seed,version,created) VALUES ('n','test','hash','seed',1,1);
INSERT INTO sessions VALUES ('afa43639-33ef-47f3-850b-ccfa3d297ac0','s','s1','p','http',1,1,0,'',0,'','','','','','',''),
 ('unheld','s','s2','p','http',1,1,0,'',0,'','','','','','','');
INSERT INTO events (id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT 'e-'||id,id,1,1,'test','GET','[]','state',1,'{}' FROM sessions;
INSERT INTO event_evidence SELECT id,'n','sealed','ref' FROM events;
INSERT INTO requests SELECT id,'synthetic' FROM events;
INSERT INTO ssh_connections VALUES('afa43639-33ef-47f3-850b-ccfa3d297ac0','n','s','k','peer','source',1);
INSERT INTO ssh_lifecycle VALUES('stage','afa43639-33ef-47f3-850b-ccfa3d297ac0','closed',1,1,'{}','sealed','fingerprint');
INSERT INTO agent_events VALUES ('afa43639-33ef-47f3-850b-ccfa3d297ac0','n','a','p','e','action','r','s',0,0,'','[]','sealed',1);`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	change := enterprise.DirectoryChange{AllowedZones: []string{"office"}, Operation: "bind-one", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "n", Generation: 1, Zone: "office"}}}
	preview, err := s.Inventory(ctx, home, &change, false)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = preview.Digest
	if _, err = s.Inventory(ctx, home, &change, true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	until := now.Add(2 * time.Hour)
	reviewer := WithActor(ctx, "operator:synthetic", "approver", "session-ref")
	for _, resource := range []string{"session", "ssh", "agent"} {
		hold := EnterpriseHold{Resource: resource, Object: id, Until: until.Unix()}
		if err = s.SetEnterpriseHold(ctx, home, hold, now); !errors.Is(err, ErrEvidenceApproval) {
			t.Fatal(err)
		}
		if err = s.SetEnterpriseHold(reviewer, home, hold, now); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = MaterializeReplica(ctx, mirror, recovered, key); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, recovered, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	plan, err := RetentionPlan(ctx, db.DB, now, 7)
	if err != nil || plan["events"] != 1 || plan["event_evidence"] != 1 || plan["sessions"] != 1 || plan["ssh_lifecycle"]+plan["ssh_connections"]+plan["agent_events"]+plan["enterprise_holds"] != 0 {
		t.Fatal(plan, err)
	}
	if n, err := db.Prune(ctx, 7); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	before, err := RetentionPlan(ctx, db.DB, until.Add(-time.Second), 7)
	if err != nil {
		t.Fatal(err)
	}
	for key, n := range before {
		if n != 0 {
			t.Fatal(key, n)
		}
	}
	after, err := RetentionPlan(ctx, db.DB, until, 7)
	if err != nil || after["enterprise_holds"] != 3 {
		t.Fatal(after, err)
	}
	for _, key := range []string{"events", "event_evidence", "sessions", "ssh_lifecycle", "ssh_connections", "agent_events"} {
		if after[key] != 1 {
			t.Fatal(after)
		}
	}
	if err = db.Write(ctx, func(tx *sql.Tx) error {
		counts, err := db.PruneArchived(ctx, tx, until, 7, after, strings.Repeat("f", 64))
		if err == nil && !maps.Equal(counts, after) {
			t.Fatal(counts)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.VerifyAudit(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err = db.DB.Exec("DROP TABLE enterprise_holds"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Prune(ctx, 7); !errors.Is(err, errRetention) {
		t.Fatal("lost policy table", err)
	}
}

func TestEnterpriseHoldsAuditFailureRollback(t *testing.T) {
	db := managementFixture(t)
	ctx := WithActor(t.Context(), "operator:synthetic", "approver", "ref")
	home, _ := enterprise.ParseBinding("tenant-a/asia/site-a/local")
	if _, err := db.DB.Exec(directorySchema + `
 INSERT INTO enterprise_inventory VALUES(1,'tenant-a/asia/site-a/local','import','test','test',1,'{}');
 INSERT INTO nodes(id,label,token_hash,persona_seed,version,created) VALUES ('n','test','hash','seed',1,1);
 INSERT INTO agent_events VALUES ('afa43639-33ef-47f3-850b-ccfa3d297ac0','n','a','p','e','action','r','s',0,0,'','[]','sealed',1);
 CREATE TRIGGER fail_hold BEFORE INSERT ON audit WHEN NEW.action='enterprise_hold_set' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END;`); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h := EnterpriseHold{Resource: "agent", Object: "afa43639-33ef-47f3-850b-ccfa3d297ac0", Until: now.Add(time.Hour).Unix()}
	if err := db.SetEnterpriseHold(ctx, home, h, now); err == nil {
		t.Fatal("hold survived audit failure")
	}
	var n int
	if err := db.DB.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='enterprise_holds'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
