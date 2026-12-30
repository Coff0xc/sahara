package sensor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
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
