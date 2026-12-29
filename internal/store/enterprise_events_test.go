package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

func TestEnterpriseEventProjection(t *testing.T) {
	db, session := searchFixture(t)
	ctx := t.Context()
	b, _ := enterprise.ParseBinding("test/asia/site/local")
	scope := b
	id := searchInsert(t, db, session, 1, 100)
	if _, err := db.EnterpriseEvent(ctx, scope, id); !errors.Is(err, enterprise.ErrScope) {
		t.Fatal("unbound site", err)
	}
	change := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "node-01", Generation: 1, Zone: "office"}}}
	preview, err := db.Inventory(ctx, b, &change, false)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = preview.Digest
	if _, err = db.Inventory(ctx, b, &change, true); err != nil {
		t.Fatal(err)
	}
	missing, err := db.EnterpriseEvent(ctx, scope, id)
	if err != nil || missing.Node != "" || missing.Fingerprint != "" || missing.EvidenceRef != "" {
		t.Fatal(missing, err)
	}
	// The search index can infer a node by name. E09 requires actual evidence.
	fp := strings.Repeat("a", 64)
	searchExec(t, db, "INSERT INTO requests VALUES(?,?)", id, fp)
	searchExec(t, db, "INSERT INTO event_evidence VALUES(?,'node-01','hidden_fixture','hidden_fixture')", id)
	searchExec(t, db, "INSERT INTO event_risk(event_id,decision) VALUES(?,'{}')", id)
	searchExec(t, db, "UPDATE nodes SET version=2 WHERE id='node-01'")
	var before, after int
	if err = db.DB.QueryRow("SELECT count(*) FROM audit").Scan(&before); err != nil {
		t.Fatal(err)
	}
	ev, err := db.EnterpriseEvent(ctx, scope, id)
	if err != nil || ev.Binding != b || !ev.EventScope.Valid() || ev.Node != "node-01" || ev.Generation != 0 || ev.Zone != "" || ev.Fingerprint != fp || ev.Action != "config" || ev.Origin != "unknown" || ev.Clock != "unknown" || ev.Result != "unknown" || ev.EvidenceRef != id || ev.DecisionRef != id || ev.Received.Unix() != 100 || !ev.Observed.IsZero() {
		t.Fatal(ev, err)
	}
	raw, err := json.Marshal(ev)
	if err != nil || strings.Contains(string(raw), "hidden_fixture") || strings.Contains(string(raw), "192.0.2.55") {
		t.Fatal("private content exported")
	}
	other := scope
	other.Tenant = "different"
	if _, err = db.EnterpriseEvent(ctx, other, id); !errors.Is(err, enterprise.ErrScope) {
		t.Fatal("wrong scope", err)
	}
	if _, err = db.EnterpriseEvent(ctx, scope, uuid.NewString()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing", err)
	}
	if _, err = db.EnterpriseEvent(ctx, scope, "bad"); !errors.Is(err, enterprise.ErrEvent) {
		t.Fatal("invalid", err)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = db.EnterpriseEvent(c, scope, id); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = db.DB.QueryRow("SELECT count(*) FROM audit").Scan(&after); err != nil || before != after {
		t.Fatal("read path wrote audit", before, after, err)
	}
	if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err = db.RenewSIEMStream(ctx); err != nil {
		t.Fatal(err)
	}
	again, err := db.EnterpriseEvent(ctx, scope, id)
	if err != nil || ev != again {
		t.Fatal("new stream changed event", again, err)
	}
	var sealed string
	if err = db.DB.QueryRow("SELECT sealed FROM event_evidence WHERE event_id=?", id).Scan(&sealed); err != nil || sealed != "hidden_fixture" {
		t.Fatal(err)
	}
	connection, closed := uuid.NewString(), uuid.NewString()
	searchExec(t, db, `INSERT INTO ssh_connections(id,node_id,sensor_id,session_key,peer_ref,source_ref,created)
        VALUES(?,'node-01','node-01-ssh','fixture','hidden_fixture','hidden_fixture',0)`, connection)
	searchExec(t, db, `INSERT INTO ssh_lifecycle(id,connection_id,stage,created,observed_at,metadata,sealed,fingerprint)
        VALUES(?,?,'closed',101,90.25,'hidden_fixture','hidden_fixture',?)`, closed, connection, fp)
	ssh, err := db.EnterpriseEvent(ctx, scope, "ssh-close-"+closed)
	if err != nil || ssh.ID != closed || ssh.Node != "node-01" || ssh.Origin != "unknown" || ssh.EvidenceRef != closed || ssh.Fingerprint != fp || ssh.Received.Unix() != 101 || !ssh.Observed.Equal(time.Unix(90, 250000000)) {
		t.Fatal(ssh, err)
	}
	searchExec(t, db, "UPDATE requests SET fingerprint='hidden_fixture' WHERE event_id=?", id)
	if v, err := db.EnterpriseEvent(ctx, scope, id); !errors.Is(err, enterprise.ErrEvent) || v.ID != "" {
		t.Fatal(v, err)
	}
}
