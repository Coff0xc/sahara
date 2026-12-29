package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestEnterpriseInventoryHandoffExport(t *testing.T) {
	const path = "/api/v1/enterprise/inventory?view=handoff-history"
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.EnterpriseSite = "tenant-a/asia/site-a/local" })
	checkDenied := func(token, suffix string, status int) {
		t.Helper()
		r := f.request(t, "GET", path+suffix, token, nil)
		if r.Code != status || strings.Contains(r.Body.String(), "observations") || r.Header().Get("Content-Disposition") != "" {
			t.Fatalf("expected denial %d, got %d %s", status, r.Code, r.Body)
		}
	}
	checkDenied("", "", 401)
	checkDenied(f.admin, "", 403)
	checkDenied(f.admin, "&site_id=foreign", 400)
	b, _ := enterprise.ParseBinding(f.config.EnterpriseSite)
	d := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	view, err := f.server.Store.Inventory(t.Context(), b, &d, false)
	if err != nil {
		t.Fatal(err)
	}
	d.Digest = view.Digest
	if _, err = f.server.Store.Inventory(t.Context(), b, &d, true); err != nil {
		t.Fatal(err)
	}
	reader := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	checkDenied(reader, "", 403)
	f.server.Config.EnterpriseSite = "other/asia/site-a/local"
	checkDenied(f.admin, "", 403)
	f.server.Config.EnterpriseSite = f.config.EnterpriseSite
	r := f.request(t, "GET", path, f.admin, nil)
	var page struct {
		Snapshot string `json:"snapshot"`
		store.HandoffHistoryPage
	}
	if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" ||
		r.Header().Get("Content-Type") != "application/x-ndjson" ||
		json.Unmarshal(r.Body.Bytes(), &page) != nil || !page.Complete || page.Snapshot == "" ||
		page.Page != 1 || page.Retained != 0 || page.DirectoryRevision != 1 || page.Observations == nil {
		t.Fatalf("missing completion for empty export: %d %s", r.Code, r.Body)
	}
	var detail string
	if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='inventory_history_requested'").Scan(&detail); err != nil || !strings.Contains(detail, page.Snapshot) {
		t.Fatal("missing snapshot audit", err)
	}
	for _, query := range []string{
		`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('lab','edge-01-http','fixture','private','http',1,5,3,'observed',0,'unknown','[]','','','[]')`,
		`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<258)
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT 'private-'||i,'lab',i,i,'config','GET','[]','observed',0,'{}' FROM n`,
		`INSERT INTO event_evidence SELECT id,'edge-01','private','private' FROM events WHERE session_id='lab'`,
		`INSERT INTO workflow_handoffs SELECT 'private-proof-'||seq,'edge-01','ssh','synthetic',id,'private-'||(seq+1),310,1
 FROM events WHERE session_id='lab' AND seq%2=1 ORDER BY seq`,
	} {
		if _, err = f.server.Store.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	r = f.request(t, "GET", path, f.admin, nil)
	lines := strings.Split(strings.TrimSpace(r.Body.String()), "\n")
	if r.Code != 200 || len(lines) != 2 || strings.Contains(r.Body.String(), "private") {
		t.Fatalf("invalid stream, status %d, lines %d", r.Code, len(lines))
	}
	snapshot := ""
	counts := []int{128, 1}
	for i, line := range lines {
		if err = json.Unmarshal([]byte(line), &page); err != nil || page.Snapshot == "" ||
			page.Page != i+1 || page.Retained != 128+i || page.Complete != (i == 1) ||
			len(page.Observations) != counts[i] || (i > 0 && page.Snapshot != snapshot) {
			t.Fatal("page sequence or snapshot changed", i, err)
		}
		snapshot = page.Snapshot
	}
	if _, err := f.server.Store.DB.Exec("CREATE TRIGGER stop_export BEFORE INSERT ON audit WHEN NEW.action='inventory_history_requested' BEGIN SELECT RAISE(ABORT,'unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	checkDenied(f.admin, "", 503)
}
