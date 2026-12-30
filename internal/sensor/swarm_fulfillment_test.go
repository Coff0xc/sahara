package sensor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/simflow"
	"github.com/Coff0xc/sahara/internal/swarm"
)

const (
	ordersPath       = "/fulfillment/v1/orders"
	reservationsPath = "/fulfillment/v1/reservations"
	createDraft      = `{"action":"create","item":"SKU-1001","quantity":2,"request_id":"private-marker"}`
)

func fulfillmentHTTP(t *testing.T, v *Runtime, cookie, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	w := performRequest(v, method, path, []byte(body), "192.0.2.3:1234", map[string]string{
		"Cookie": cookie, "Origin": "http://example.com", "Content-Type": "application/json",
	})
	if w.Code != want || strings.Contains(w.Body.String(), "private-marker") {
		t.Fatalf("%s %s got %d want %d or private input exposed", method, path, w.Code, want)
	}
	return w
}

func TestSwarmFulfillmentHTTP(t *testing.T) {
	f := newSensorFixture(t, false, 120)
	v := f.runtime
	p := &swarm.Program{Generation: 1, Revision: 1, ReadResultsVersion: 2, Services: []string{"fulfillment-orders", "fulfillment-reservations", "fulfillment-receipts"}}
	v.swarm.apply(p, v.now())
	w := fulfillmentHTTP(t, v, "", ordersPath, "", 200)
	item, _ := swarm.Lookup("fulfillment-orders")
	cookies := w.Result().Cookies()
	if w.Body.String() != swarm.Render(item, "en") || !strings.Contains(w.Header().Get("Link"), "?action=list") ||
		len(cookies) != 1 || cookies[0].SameSite != http.SameSiteStrictMode || !cookies[0].HttpOnly || cookies[0].MaxAge <= 0 {
		t.Fatal("snapshot, discovery or session cookie")
	}
	cookie := cookies[0].String()
	call := func(path, body string, status int) simflow.Result {
		t.Helper()
		w := fulfillmentHTTP(t, v, cookie, path, body, status)
		var result simflow.Result
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Status != status {
			t.Fatal("bad result", status)
		}
		return result
	}
	list := func() simflow.Result { return call(reservationsPath+"?action=list", "", 200) }
	if start := list(); len(start.Items) < 1 || start.Items[0].Available != 24 || len(start.Orders) != 0 {
		t.Fatal("unexpected start")
	}
	first := call(ordersPath, createDraft, 200)
	if first.Order == nil || first.Order.State != "draft" || first.Order.Revision != 1 || first.Replayed {
		t.Fatal("draft missing")
	}
	if !call(ordersPath, createDraft, 200).Replayed || call(ordersPath, strings.Replace(createDraft, ":2", ":3", 1), 409).Code != "request_conflict" {
		t.Fatal("retry semantics")
	}
	v.swarm.apply(p, v.now())
	updated := call(reservationsPath, `{"action":"update","id":"ORD-0001","quantity":5,"revision":1,"request_id":"u"}`, 200)
	if updated.Order == nil || updated.Order.Revision != 2 {
		t.Fatal("revision missing")
	}
	if state := list(); len(state.Orders) != 1 || state.Items[0].Available != 19 || state.Items[0].Reserved != 5 {
		t.Fatal("reservation not visible")
	}
	if call(ordersPath, `{"action":"confirm","id":"ORD-0001","revision":1,"request_id":"stale"}`, 409).Code != "revision_conflict" {
		t.Fatal("lost revision check")
	}
	confirm := `{"action":"confirm","id":"ORD-0001","revision":2,"request_id":"accept"}`
	if call(ordersPath, confirm, 200).Order.State != "confirmed" || !call(ordersPath, confirm, 200).Replayed {
		t.Fatal("confirmation replay")
	}
	if call(ordersPath, `{"action":"cancel","id":"ORD-0001","request_id":"no"}`, 409).Code != "state_conflict" {
		t.Fatal("terminal order changed")
	}
	call(ordersPath, strings.Replace(createDraft, "private-marker", "another", 1), 200)
	call(ordersPath, `{"action":"cancel","id":"ORD-0002","request_id":"release"}`, 200)
	if state := list(); len(state.Orders) != 2 || state.Items[0].Available != 19 || state.Items[0].Reserved != 0 || state.Orders[1].State != "cancelled" {
		t.Fatal("wrong available balance")
	}
	if history := call(ordersPath+"?action=history", "", 200); len(history.History) != 5 || history.History[4].Action != "cancel" {
		t.Fatal("duplicate or missing history")
	}
	other := fulfillmentHTTP(t, v, "", ordersPath+"?action=list", "", 200)
	if strings.Contains(other.Body.String(), "ORD-") {
		t.Fatal("another session saw orders")
	}
	fulfillmentHTTP(t, v, other.Result().Cookies()[0].String(), ordersPath, confirm, 404)
	q := "revision=1&order_id=PO-0412"
	snapshot, _ := swarm.RenderQuery(item, "en", q)
	if fulfillmentHTTP(t, v, cookie, ordersPath+"?"+q, "", 200).Body.String() != snapshot {
		t.Fatal("historical snapshot changed")
	}
	if !v.swarm.snapshot().Valid() {
		t.Fatal("invalid read results")
	}
	var sealed, response string
	err := f.database.DB.QueryRow(`SELECT a.sealed,e.response FROM event_evidence a JOIN events e ON e.id=a.event_id WHERE e.target='simflow' AND e.method='POST' ORDER BY a.rowid LIMIT 1`).Scan(&sealed, &response)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := evidence.Open(v.Config.EvidenceKey, sealed)
	var saved struct {
		SimFlow *model.SimFlow `json:"simflow"`
	}
	if err != nil || json.Unmarshal([]byte(response), &saved) != nil || saved.SimFlow == nil || saved.SimFlow.Kind != "stock" || saved.SimFlow.Action != "create" ||
		!saved.SimFlow.MatchesEvidence(opened) || strings.Contains(response, "private-marker") || strings.Contains(response, cookies[0].Value) {
		t.Fatal("unsafe or missing event")
	}
}

func TestSwarmFulfillmentBoundaries(t *testing.T) {
	f := newSensorFixture(t, false, 120)
	v := f.runtime
	p := &swarm.Program{Generation: 1, Revision: 1, Services: []string{"fulfillment-orders", "fulfillment-receipts"}}
	v.swarm.apply(p, v.now())
	open := func() string { return fulfillmentHTTP(t, v, "", ordersPath, "", 200).Result().Cookies()[0].String() }
	cookie := open()
	fulfillmentHTTP(t, v, cookie, ordersPath, `{"action":"workspace_create"}`, 403)
	fulfillmentHTTP(t, v, "", ordersPath, createDraft, 403)
	fulfillmentHTTP(t, v, cookie, "/fulfillment/v1/receipts", createDraft, 405)
	fulfillmentHTTP(t, v, cookie, ordersPath+"?revision=1", createDraft, 400)
	fulfillmentHTTP(t, v, cookie, ordersPath, strings.Repeat("x", 2049), 413)
	for _, body := range []string{
		`{"action":"create","item":"SKU-1001","quantity":2}`,
		`{"action":"create","item":"SKU-1001","quantity":2,"request_id":"c","ID":"private-marker"}`,
		`{"action":"create","item":"SKU-1001","quantity":2,"request_id":"c","revision":null}`,
		`{"action":"history"}`,
	} {
		fulfillmentHTTP(t, v, cookie, ordersPath, body, 400)
	}
	for _, origin := range []string{"", "null", "https://example.com", "http://other.example", "http://example.com:8080", "http://example.com"} {
		h := map[string]string{"Cookie": cookie, "Origin": origin, "Content-Type": "application/json"}
		if origin == "http://example.com" {
			h["Sec-Fetch-Site"] = "same-site"
		}
		if w := performRequest(v, "POST", ordersPath, []byte(createDraft), "192.0.2.3:1234", h); w.Code != 403 {
			t.Fatal("accepted foreign origin", origin)
		}
	}
	v.Config.EnterpriseSite = "tenant-b/east/site-b/local"
	fulfillmentHTTP(t, v, cookie, ordersPath, createDraft, 403)
	v.Config.EnterpriseSite = ""
	key := v.Config.EvidenceKey
	v.Config.EvidenceKey = "invalid"
	fulfillmentHTTP(t, v, cookie, ordersPath, createDraft, 503)
	v.Config.EvidenceKey = key
	// A newly paused center can still accept an observation while rejecting
	// a response. The sensor has not received the updated policy yet.
	for i, mode := range []string{"paused", "observe"} {
		change := model.PolicyChange{ExpectedVersion: 2 + i, Mode: mode, SamplePercent: 100, TTLSeconds: 300}
		if _, _, err := f.database.ChangePolicy(t.Context(), change, ""); err != nil {
			t.Fatal(err)
		}
		if mode == "paused" {
			fulfillmentHTTP(t, v, cookie, ordersPath, createDraft, 503)
		}
	}
	if got := fulfillmentHTTP(t, v, cookie, ordersPath+"?action=list", "", 200); strings.Contains(got.Body.String(), "ORD-") {
		t.Fatal("failed admission mutated state")
	}
	fulfillmentHTTP(t, v, cookie, ordersPath, createDraft, 200)
	p.Revision++
	v.swarm.apply(p, v.now())
	fulfillmentHTTP(t, v, cookie, ordersPath, createDraft, 403)
	cookie = open()
	p.Generation++
	v.swarm.apply(p, v.now())
	fulfillmentHTTP(t, v, cookie, ordersPath, createDraft, 403)
	cookie = open()
	now := v.now()
	for range 45 {
		now = now.Add(20 * time.Second)
		v.swarm.apply(p, now)
	}
	v.now = func() time.Time { return now }
	v.seen = now
	v.policy.ExpiresAt = nil
	fulfillmentHTTP(t, v, cookie, ordersPath, createDraft, 403)
	v.swarm.apply(nil, now)
	if w := performRequest(v, "POST", ordersPath, []byte(createDraft), "192.0.2.3:1234", nil); strings.Contains(w.Body.String(), "ORD-") || len(w.Result().Cookies()) != 0 {
		t.Fatal("withdrawn route still active")
	}
}

func TestSwarmFulfillmentWorkspace(t *testing.T) {
	fixture := newSensorFixture(t, false, 120)
	v := fixture.runtime
	cfg := v.Config
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.SimFlowEnabled = true
	cfg.SimFlowSite, cfg.SimFlowGeneration = "lab-a", "run-1"
	cfg.SimFlowDir, err = privatefile.MkdirTemp(dir, "simflow-")
	if err != nil {
		t.Fatal(err)
	}
	v.simFlow, err = openSimFlow(cfg)
	if err != nil {
		t.Fatal(err)
	}
	program := &swarm.Program{Generation: 1, Revision: 1, Services: []string{
		"fulfillment-orders", "fulfillment-reservations",
	}}
	v.swarm.apply(program, v.now())
	lastSync := v.now()
	open := func() string { return fulfillmentHTTP(t, v, "", ordersPath, "", 200).Result().Cookies()[0].String() }
	first, second := open(), open()
	var code string
	call := func(cookie, path, body string, status int) fulfillmentReply {
		t.Helper()
		// The fixture has no heartbeat loop. Refresh the same publication
		// and policy on slower filesystems during this multi-visit flow.
		if v.now().Sub(lastSync) >= policyStaleAfter/3 {
			if err := v.Synchronize(t.Context()); err != nil {
				t.Fatal(err)
			}
			lastSync = v.now()
			v.swarm.apply(program, lastSync)
		}
		w := fulfillmentHTTP(t, v, cookie, path, body, status)
		var reply fulfillmentReply
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Status != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid business response")
		}
		if code != "" && (strings.Contains(w.Body.String(), code) || reply.Resume != "") {
			t.Fatal("code repeated outside issuance")
		}
		return reply
	}
	list := func(cookie string) fulfillmentReply { return call(cookie, ordersPath+"?action=list", "", 200) }
	local := call(first, reservationsPath, createDraft, 200)
	if local.Shared || !local.Enabled || local.Version == "" {
		t.Fatal("unexpected initial workspace")
	}
	const create = `{"action":"workspace_create"}`
	const leave = `{"action":"workspace_leave"}`
	for _, body := range []string{
		`{"action":"workspace_create","path":"invalid"}`,
		`{"action":"workspace_open","resume_code":null}`,
		`{"action":"workspace_leave","resume_code":"private-marker"}`,
		`{"action":"workspace_open","resume_code":"private-marker","id":"ORD-0001"}`,
		`{"action":"dispatch","id":"ORD-0001","request_id":"d"}`,
		`{"action":"receive","id":"ORD-0001","quantity":1,"revision":1}`,
		`{"action":"return","id":"ORD-0001","quantity":0,"revision":1,"request_id":"r"}`,
	} {
		call(first, ordersPath, body, 400)
	}
	key := v.Config.EvidenceKey
	v.Config.EvidenceKey = "invalid"
	fulfillmentHTTP(t, v, first, ordersPath, create, 503)
	v.Config.EvidenceKey = key
	created := call(first, ordersPath, create, 200)
	code = created.Resume
	if !simflow.ValidLedgerCode(code) || !created.Shared || created.Version == local.Version || len(list(first).Orders) != 0 {
		t.Fatal("workspace issuance or isolation failed")
	}
	call(first, ordersPath, create, 409)
	stale := strings.TrimSuffix(createDraft, "}") + `,"workspace_version":"` + local.Version + `"}`
	if call(first, ordersPath, stale, 409).Code != "workspace_changed" {
		t.Fatal("stale tab wrote to wrong workspace")
	}
	call(first, reservationsPath, createDraft, 200)
	if len(list(second).Orders) != 0 {
		t.Fatal("sessions merged")
	}
	call(second, reservationsPath, `{"action":"workspace_open","resume_code":"private-marker"}`, 404)
	resume := `{"action":"workspace_open","resume_code":"` + code + `"}`
	opened := call(second, reservationsPath, resume, 200)
	if !opened.Shared || opened.Version == created.Version || !call(second, ordersPath, createDraft, 200).Replayed {
		t.Fatal("resumption or replay failed")
	}
	for _, body := range []string{
		`{"action":"confirm","id":"ORD-0001","revision":1,"request_id":"c"}`,
		`{"action":"dispatch","id":"ORD-0001","revision":2,"request_id":"d"}`,
		`{"action":"receive","id":"ORD-0001","revision":3,"quantity":1,"request_id":"p"}`,
		`{"action":"return","id":"ORD-0001","revision":4,"request_id":"r"}`,
		`{"action":"settle","id":"ORD-0001","revision":5,"request_id":"s"}`,
		`{"action":"create","item":"MNT-1001","quantity":1,"request_id":"m"}`,
		`{"action":"confirm","id":"ORD-0002","revision":1,"request_id":"mc"}`,
		`{"action":"start","id":"ORD-0002","revision":2,"request_id":"ms"}`,
		`{"action":"complete","id":"ORD-0002","revision":3,"request_id":"me"}`,
	} {
		call(second, reservationsPath, body, 200)
	}
	l := list(first)
	if len(l.Orders) != 2 || l.Orders[0].SettledCents != 1299 || l.Orders[0].Returned != 1 ||
		l.Orders[1].State != "completed" || l.Items[3].Available != 4 || l.Items[0].Available != 23 {
		t.Fatal("shared fulfillment mismatch")
	}
	if call(first, ordersPath, leave, 200).Shared || list(first).Orders[0].State != "draft" {
		t.Fatal("local draft was lost")
	}
	if got := call(second, reservationsPath+"?action=history", "", 200); len(got.History) != 10 {
		t.Fatal("leaving affected other participants")
	}
	rows, err := fixture.database.DB.Query(`SELECT a.sealed,e.response FROM event_evidence a JOIN events e ON e.id=a.event_id WHERE e.target='simflow'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var found bool
	for rows.Next() {
		var sealed, response string
		if err := rows.Scan(&sealed, &response); err != nil {
			t.Fatal(err)
		}
		ev, err := evidence.Open(v.Config.EvidenceKey, sealed)
		data, marshalErr := json.Marshal(ev)
		if err != nil || marshalErr != nil || strings.Contains(string(data)+response, code) {
			t.Fatal("unsafe workspace evidence")
		}
		found = found || strings.Contains(response, "workspace_opened")
	}
	if rows.Err() != nil || !found {
		t.Fatal("missing workspace event")
	}
}
