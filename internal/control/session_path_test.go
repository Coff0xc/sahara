package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/workflow"
)

func TestSessionPathAPI(t *testing.T) {
	f := workflowReplayFixture(t)
	const path = "/api/v1/sessions/" + replaySession + "/path"
	for _, role := range []string{operator.Analyst, operator.Administrator, operator.Evidence, operator.Auditor, operator.Approver, operator.Publisher} {
		if permits(role, "GET", sessionPathRoute) != permits(role, "GET", "GET /api/v1/sessions/{session_id}") {
			t.Fatal(role)
		}
	}
	if scopedPermission(sessionPathRoute) != scopedPermission("GET /api/v1/sessions/{session_id}") {
		t.Fatal("site grant mismatch")
	}
	for _, tc := range []struct {
		url, token string
		code       int
	}{
		{path, "", 401}, {path, f.node, 401}, {path + "?tenant=other", f.admin, 422},
		{"/api/v1/sessions/not-uuid/path", f.admin, 422},
		{"/api/v1/sessions/90000000-0000-4000-8000-000000000009/path", f.admin, 404},
	} {
		if w := f.request(t, "GET", tc.url, tc.token, nil); w.Code != tc.code {
			t.Fatal(tc.url, w.Code)
		}
	}
	f.server.swarm.mu.Lock()
	f.server.swarm.current = swarmPlan{Revision: 3, Cards: []swarmCard{{Node: "edge-01", Generation: 1, Services: []string{"vpn", "wiki"}}}}
	f.server.swarm.mu.Unlock()
	update := func(q string) {
		t.Helper()
		if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	update(`INSERT INTO alerts(id,session_id,severity,status,created,updated,version) VALUES('alert','` + replaySession + `','high','open',1,1,1)`)
	read := func() observedPath {
		t.Helper()
		w := f.request(t, "GET", path, f.admin, nil)
		var data struct {
			ID       string       `json:"session_id"`
			Observed observedPath `json:"observed"`
			Planned  plannedPath  `json:"planned"`
			Sources  struct {
				Status string `json:"status"`
			} `json:"sources"`
			Advisories struct {
				Manual bool `json:"manual_review"`
			} `json:"public_advisories"`
		}
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &data) != nil ||
			data.ID != replaySession || data.Sources.Status != "available" || !data.Advisories.Manual {
			t.Fatal(w.Code, "missing session evidence")
		}
		for _, secret := range []string{"hidden-", "event-", "fixture", "10000000-0000", "20000000-0000", "peer_ref", "session_key", "source_ref", "policy_scope"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("private field in response", secret)
			}
		}
		if data.Planned.Status != "available" || data.Planned.Revision != 3 || len(data.Planned.Nodes) != 2 || len(data.Planned.Edges) != 1 || data.Planned.Edges[0].Kind != "remote_access" {
			t.Fatal(data.Planned)
		}
		return data.Observed
	}
	// The historic receipt was inside the issuance window on both hops.
	p := read()
	if len(p.Nodes) != 3 || len(p.Edges) != 2 || len(p.Gaps) != 0 || p.Nodes[0].Protocol != "http" || p.Nodes[1].Protocol != "ssh" ||
		p.Nodes[2].Protocol != "mcp" || !p.Nodes[2].Selected || p.Nodes[1].Count != 1 || p.Edges[0].From != p.Nodes[0].ID ||
		p.Edges[0].To != p.Nodes[1].ID || p.Edges[1].First != 1700000003 || p.Edges[1].Basis != "workflow_handoff" {
		t.Fatal(p)
	}
	// All three sessions have the same exit. A withdrawn middle hop isolates
	// the selected receipt, including from the still verified first hop.
	update(`INSERT INTO workflow_handoff_revocations(origin_event,revoked_at) VALUES('event-2',1700000004)`)
	if p = read(); len(p.Edges) != 0 || len(p.Nodes) != 1 || !slices.Contains(p.Gaps, pathGap{"revoked", 1}) {
		t.Fatal(p)
	}
	// A matching peer and signal without a retained redemption prove no link.
	update(`DELETE FROM workflow_handoffs WHERE origin_event='event-2'`)
	if p = read(); len(p.Edges) != 0 || len(p.Nodes) != 1 || !slices.Contains(p.Gaps, pathGap{"missing_endpoint", 1}) {
		t.Fatal(p)
	}
}

func TestSessionPathObservedBusiness(t *testing.T) {
	f := workflowReplayFixture(t)
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE sessions SET steps=4 WHERE id=?", replaySession); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
    VALUES('one',?1,2,1700000004,'simflow','POST','[]','observed',0,'{"simflow":{"entry":"mcp"}}'),
    ('two',?1,3,1700000005,'simflow','POST','[]','observed',0,'{"simflow":{"entry":"mcp"}}'),
    ('three',?1,4,1700000006,'simflow','POST','[]','observed',0,'{"simflow":{"entry":"http"}}')`, replaySession)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w := f.request(t, "GET", "/api/v1/sessions/"+replaySession+"/path", f.admin, nil)
	var result struct {
		Observed observedPath `json:"observed"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatal(w.Code)
	}
	p := result.Observed
	if len(p.Edges) != 2 || len(p.Nodes) != 5 || p.Nodes[3].Protocol != "mcp" || p.Nodes[3].Target != "business" ||
		p.Nodes[3].Count != 2 || p.Nodes[3].First != 1700000004 || p.Nodes[3].Last != 1700000005 || p.Nodes[4].Protocol != "http" {
		t.Fatal(p)
	}
}

func TestSessionPathTenantIsolation(t *testing.T) {
	a, b := workflowReplayFixture(t), newControlFixture(t)
	center := TenantCenter{tenants: map[string]tenantControl{"first.localhost": {server: a.server}, "second.localhost": {server: b.server}}}
	for host, want := range map[string]int{"first.localhost": 200, "second.localhost": 404, "unknown.localhost": 421} {
		r := httptest.NewRequest("GET", "/api/v1/sessions/"+replaySession+"/path", nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+a.admin)
		w := httptest.NewRecorder()
		center.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(host, w.Code)
		}
	}
	for _, ctx := range []context.Context{
		withOperator(t.Context(), operator.Session{Account: operator.Account{Role: operator.Analyst}}),
		withOperator(t.Context(), operator.Session{Account: operator.Account{Role: operator.Evidence}}),
		context.WithValue(t.Context(), policyContextKey{}, policyContext{}),
	} {
		if p := a.server.sessionPathPlan(ctx); p.Status != "restricted" || len(p.Nodes) != 0 || len(p.Edges) != 0 {
			t.Fatal(p)
		}
	}
}

func TestSessionPathWeakEvidenceAndBounds(t *testing.T) {
	from := workflow.Event{ID: "a", Session: "a", Action: job.Submit, Protocol: "http", Signals: []string{job.SSHOffered}, Received: 10}
	to := workflow.Event{ID: "b", Session: "b", Action: job.Open, Protocol: "ssh", Signals: []string{job.SSHJoined}, Received: 20}
	link := workflow.Edge{OriginSession: "a", DestinationSession: "b", Destination: "ssh", Association: "verified_reference", Expires: 20}
	if gap := pathHandoffGap(link, from, to, 1, 30); gap != "expired" {
		t.Fatal(gap)
	}
	link.Expires = 21
	if pathHandoffGap(link, from, to, 2, 30) != "unverified" {
		t.Fatal("ambiguous destination")
	}
	to.Signals = nil
	if pathHandoffGap(link, from, to, 1, 30) != "unverified" {
		t.Fatal("missing redemption marker")
	}
	link.Association = "investigation_review"
	if pathHandoffGap(link, from, to, 1, 30) != "unverified" {
		t.Fatal("withdrawn investigation")
	}
	link.Association = "issued_only"
	if pathHandoffGap(link, from, to, 0, 30) != "expired" || pathHandoffGap(link, from, to, 0, 15) != "issued_only" {
		t.Fatal("issuance misreported")
	}
	events := make([]workflow.Event, pathEventLimit+1)
	for i := range events {
		events[i] = workflow.Event{ID: string(rune(i + 1)), Session: "a", Protocol: "http", Action: "root", Received: float64(i + 1), Sequence: i + 1}
	}
	p := projectSessionPath("a", len(events), events, nil, 300)
	if !p.Truncated || len(p.Nodes) != 1 || p.Nodes[0].Count != pathEventLimit || len(p.Edges) != 0 {
		t.Fatal(p)
	}
	p = projectSessionPath("a", 5, events[2:4], nil, 300)
	if !slices.Contains(p.Gaps, pathGap{"retention_gap", 1}) || p.Nodes[0].First != 3 || p.Nodes[0].Last != 4 {
		t.Fatal(p)
	}
}
