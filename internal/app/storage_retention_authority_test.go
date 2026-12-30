package app

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestStorageRetainSignedApprovalProjection(t *testing.T) {
	o := standaloneRetentionFixture(t)
	ctx := t.Context()
	path := filepath.Join(o.root, "control.db")
	s, err := store.Open(ctx, path, o.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, eventID := uuid.NewString(), uuid.NewString()
	at := time.Now().UTC()
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		// Keep the old lower-layer fixture protection independent from a
		// newly issued, genuine signed approval in this temporary site.
		if _, err := tx.Exec(`DELETE FROM evidence_access_requests WHERE id='1'`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions VALUES (?,'n','signed-hold','p','http',1,1,0,'',0,'','','','','','','')`, sessionID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES(?,?,1,1,'signed-hold','GET','[]','observed',0,'{}')`, eventID, sessionID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	reader := store.WithActor(ctx, "operator:retention-reader", "evidence", "reader-reference")
	reviewer := store.WithActor(ctx, "operator:retention-reviewer", "approver", "reviewer-reference")
	grant, err := s.RequestEvidenceAccess(reader, store.AccessInput{Resource: "session", Object: sessionID, Reason: "triage"}, at)
	if err != nil {
		t.Fatal(err)
	}
	grant, err = s.DecideEvidence(reviewer, grant.ID, "approve", grant.Version, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO evidence_access_requests (id,requester,session_ref,resource,object_id,reason,state,requested,expires,version) VALUES ('1','operator','p','session','held','triage','pending',1,?,1)`, at.Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("DELETE FROM evidence_access_requests WHERE id=?", grant.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, o.root)
	o.cli(t, errRetentionApply)
	o.cli(t, errRetentionApply, "--apply")
	if !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatal("refused maintenance changed the source files")
	}
	if _, err := os.Lstat(o.archive); !os.IsNotExist(err) {
		t.Fatal("refused maintenance produced an archive")
	}
	s, err = store.Open(ctx, path, o.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO evidence_access_requests(id,requester,session_ref,resource,object_id,reason,state,requested,expires,decided,reviewer,version) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, grant.ID, grant.Requester, grant.Reference, grant.Resource, grant.Object, grant.Reason, grant.State, grant.Requested, grant.Expires, grant.Decided, grant.Reviewer, grant.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	preview := o.cli(t, nil)
	if preview.Planned["events"] != 1 {
		t.Fatal("recovered preview protected the wrong set")
	}
	result := o.cli(t, nil, "--apply")
	if !result.Verified || result.Removed["events"] != 1 || result.Recovery == nil || result.Recovery.RetainedEvents != 3 {
		t.Fatal("wrong confirmed archive result")
	}
	s, err = store.Open(ctx, path, o.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var signed, legacy, expired int
	if err := s.DB.QueryRow(`SELECT (SELECT count(*) FROM events WHERE id=?),(SELECT count(*) FROM events WHERE session_id='held'),(SELECT count(*) FROM events WHERE session_id='expired')`, eventID).Scan(&signed, &legacy, &expired); err != nil || signed != 1 || legacy != 1 || expired != 0 {
		t.Fatal("actual surviving evidence scope", signed, legacy, expired, err)
	}
	if ok, err := s.VerifyAudit(ctx); !ok || err != nil {
		t.Fatal("audit after archived recovery", err)
	}
}
