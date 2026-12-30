package sensor

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/simflow"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func businessHTTP(t *testing.T, v *Runtime, cookie, path, body string, want int) businessReply {
	t.Helper()
	w := fulfillmentHTTP(t, v, cookie, path, body, want)
	var got businessReply
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Status != want || !got.Simulated || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid industry reply")
	}
	return got
}

func TestSwarmBusinessHTTP(t *testing.T) {
	fixture := newSensorFixture(t, false, 120)
	v := fixture.runtime
	output, _ := swarm.Lookup("factory-production-output")
	quality, _ := swarm.Lookup("factory-quality-inspections")
	program := &swarm.Program{Generation: 1, Revision: 1, ReadResultsVersion: 2, Services: []string{output.ID, quality.ID, "directory"}}
	v.swarm.apply(program, v.now())
	w := fulfillmentHTTP(t, v, "", output.Path, "", 200)
	if w.Body.String() != swarm.Render(output, "en") || len(w.Result().Cookies()) != 1 {
		t.Fatal("legacy JSON or cookie missing")
	}
	c := w.Result().Cookies()[0]
	if c.Name != businessCookie || c.Path != "/" || c.SameSite != http.SameSiteStrictMode || !c.HttpOnly {
		t.Fatal("bad industry cookie")
	}
	cookie := c.Name + "=" + c.Value
	page := performRequest(v, "GET", quality.Path, nil, "192.0.2.3:1234", map[string]string{"Cookie": cookie, "Accept": "text/html"})
	if page.Code != 200 || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") ||
		page.Body.String() != industryPage(quality.ID) || !strings.Contains(page.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal("missing browser view or CSP")
	}
	list := businessHTTP(t, v, cookie, output.Path+"?action=list", "", 200)
	if list.Version == "" || list.Resource != output.ID || len(list.Records) != 0 {
		t.Fatal("unexpected local book")
	}
	post := func(fields string) string {
		return `{"workspace_version":"` + list.Version + `",` + fields + `}`
	}
	create := post(`"action":"create","request_id":"private-marker","quantity":3`)
	fulfillmentHTTP(t, v, "", output.Path, create, 403)
	for _, origin := range []string{"http://elsewhere.invalid", "https://example.com"} {
		if got := performRequest(v, "POST", output.Path, []byte(create), "192.0.2.3:1234", map[string]string{
			"Cookie": cookie, "Origin": origin, "Content-Type": "application/json",
		}); got.Code != 403 {
			t.Fatal("cross-origin submission")
		}
	}
	for _, bad := range []string{
		`{"action":"create","quantity":2,"request_id":"create"}`,
		post(`"action":"create","resource":"gov-service-requests","quantity":2,"request_id":"create"`),
		post(`"action":"create","quantity":2,"request_id":"create","fields":{"value":null}`),
		post(`"action":"create","quantity":2,"request_id":"create","tick":2`),
		post(`"action":"workspace_create","resume_code":"private-marker"`),
		post(`"action":"inspect","request_id":"inspect","id":"BIZ-0001"`),
	} {
		businessHTTP(t, v, cookie, output.Path, bad, 400)
	}
	first := businessHTTP(t, v, cookie, output.Path, create, 200)
	if first.Record == nil || first.Record.Revision != 1 || !businessHTTP(t, v, cookie, quality.Path, create, 200).Replayed {
		t.Fatal("missing creation or alias replay")
	}
	inspect := post(`"action":"inspect","id":"` + first.Record.ID + `","revision":1,"fields":{"defects":"1"},"request_id":"grade"`)
	graded := businessHTTP(t, v, cookie, quality.Path, inspect, 200)
	if graded.Record == nil || graded.Record.Revision != 2 || graded.Record.State != "needs_rework" {
		t.Fatal("inspection not applied")
	}
	if businessHTTP(t, v, cookie, quality.Path, strings.Replace(inspect, "grade", "later", 1), 409).Code != "revision_conflict" ||
		businessHTTP(t, v, cookie, output.Path, strings.Replace(create, ":3", ":2", 1), 409).Code != "request_conflict" {
		t.Fatal("lost revision or idempotency protection")
	}
	if len(businessHTTP(t, v, "", output.Path+"?action=list", "", 200).Records) != 0 ||
		len(businessHTTP(t, v, cookie, output.Path+"?action=history", "", 200).History) != 2 || !v.swarm.snapshot().Valid() {
		t.Fatal("session leakage or duplicate history")
	}
	var sealed, response string
	err := fixture.database.DB.QueryRow(`SELECT a.sealed,e.response FROM event_evidence a JOIN events e ON e.id=a.event_id WHERE e.target='simflow' AND e.method='POST' ORDER BY a.rowid LIMIT 1`).Scan(&sealed, &response)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := evidence.Open(v.Config.EvidenceKey, sealed)
	var saved struct {
		Flow *model.SimFlow `json:"simflow"`
	}
	if err != nil || json.Unmarshal([]byte(response), &saved) != nil || saved.Flow == nil || saved.Flow.Kind != "business" || saved.Flow.Group != "manufacturing" ||
		!saved.Flow.MatchesEvidence(opened) || strings.Contains(response, "private-marker") || strings.Contains(response, list.Version) ||
		strings.Contains(response, c.Value) || strings.Contains(response, first.Record.ID) {
		t.Fatal("missing or unredacted evidence")
	}
	program.Revision++
	v.swarm.apply(program, v.now())
	fulfillmentHTTP(t, v, cookie, output.Path, create, 403)
	v.swarm.apply(nil, v.now())
	fulfillmentHTTP(t, v, cookie, output.Path, create, 404)
}

func TestSwarmBusinessSceneViews(t *testing.T) {
	v := newSensorFixture(t, false, 120).runtime
	s := syntheticSceneUpdate()
	s.Active.TickSeconds = 300
	s.Unix = s.Active.StartUnix + 900
	p := &swarm.Program{Generation: 1, Revision: 1, Scene: s,
		Services: []string{"logistics-shipment-batches", "gov-service-requests", "hospitality-room-inventory", "factory-production-output"}}
	v.swarm.apply(p, v.now())
	var cookie, version string
	for _, id := range p.Services {
		item, ok := swarm.Lookup(id)
		if !ok {
			t.Fatal("missing publication", id)
		}
		w := fulfillmentHTTP(t, v, cookie, item.Path, "", 200)
		var snapshot struct {
			Simulation struct {
				Simulated bool  `json:"simulated"`
				Version   int   `json:"version"`
				Tick      int64 `json:"tick"`
			} `json:"simulation"`
		}
		if json.Unmarshal(w.Body.Bytes(), &snapshot) != nil || !snapshot.Simulation.Simulated || snapshot.Simulation.Version != s.Active.Version {
			t.Fatal("scenario missing from snapshot", id)
		}
		if cookie == "" {
			if len(w.Result().Cookies()) != 1 {
				t.Fatal("session missing")
			}
			cookie = w.Result().Cookies()[0].String()
		}
		rows := businessHTTP(t, v, cookie, item.Path+"?action=list", "", 200)
		if len(rows.Records) == 0 || rows.Tick != 3 || rows.Tick != snapshot.Simulation.Tick ||
			rows.Version == "" || version != "" && version != rows.Version {
			t.Fatal("mismatched clock or isolated session per resource", id)
		}
		version = rows.Version
	}
}

func TestSwarmBusinessWorkspace(t *testing.T) {
	cfg := simulationConfig(t)
	item, _ := swarm.Lookup("hospitality-room-inventory")
	desk, _ := swarm.Lookup("gov-service-requests")
	setup := func() (*sensorFixture, string, string) {
		f := newSensorFixture(t, false, 120)
		v := f.runtime
		var err error
		v.simFlow, err = openSimFlow(cfg)
		if err != nil {
			t.Fatal(err)
		}
		v.swarm.apply(&swarm.Program{Generation: 1, Revision: 1, Services: []string{item.ID, desk.ID}}, v.now())
		w := fulfillmentHTTP(t, v, "", item.Path+"?action=list", "", 200)
		var start businessReply
		if json.Unmarshal(w.Body.Bytes(), &start) != nil || start.Version == "" || !start.Enabled || len(w.Result().Cookies()) != 1 {
			t.Fatal("workspace disabled")
		}
		return f, w.Result().Cookies()[0].String(), start.Version
	}
	a, cookie, version := setup()
	b, other, initial := setup()
	post := func(version, args string) string {
		return `{"workspace_version":"` + version + `",` + args + `}`
	}
	issued := businessHTTP(t, a.runtime, cookie, item.Path, post(version, `"action":"workspace_create"`), 200)
	if !issued.Shared || !simflow.ValidLedgerCode(issued.Resume) || issued.Version == version {
		t.Fatal("missing workspace")
	}
	const stay = `"action":"create","quantity":2,"request_id":"private-marker","fields":{"room_type":"suite"}`
	if businessHTTP(t, a.runtime, cookie, item.Path, post(version, stay), 409).Code != "workspace_changed" {
		t.Fatal("stale tab accepted")
	}
	created := businessHTTP(t, a.runtime, cookie, item.Path, post(issued.Version, stay), 200)
	if created.Record == nil || created.Record.State != "reserved" || created.Resume != "" {
		t.Fatal("reservation failed")
	}
	if len(businessHTTP(t, b.runtime, other, item.Path+"?action=list", "", 200).Records) != 0 {
		t.Fatal("workspace leaked to unattached session")
	}
	resumed := businessHTTP(t, b.runtime, other, desk.Path, post(initial, `"action":"workspace_open","resume_code":"`+issued.Resume+`"`), 200)
	if !resumed.Shared || resumed.Resume != "" || !businessHTTP(t, b.runtime, other, item.Path, post(resumed.Version, stay), 200).Replayed {
		t.Fatal("cross-runtime resumption failed")
	}
	assign := post(resumed.Version, `"action":"assign","id":"`+created.Record.ID+`","revision":1,"request_id":"assign"`)
	for i, mode := range []string{"paused", "observe"} {
		if _, _, err := b.database.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 2 + i, Mode: mode, SamplePercent: 100, TTLSeconds: 300}, ""); err != nil {
			t.Fatal(err)
		}
		if mode == "paused" {
			fulfillmentHTTP(t, b.runtime, other, item.Path, assign, 503)
			if len(businessHTTP(t, a.runtime, cookie, item.Path+"?action=history", "", 200).History) != 1 {
				t.Fatal("paused center allowed commit")
			}
		}
	}
	if businessHTTP(t, b.runtime, other, item.Path, assign, 200).Replayed {
		t.Fatal("failed admission consumed a receipt")
	}
	rows := businessHTTP(t, a.runtime, cookie, item.Path+"?action=list", "", 200).Records
	if len(rows) != 1 || rows[0].State != "assigned" || rows[0].Revision != 2 {
		t.Fatal("other runtime cannot see committed assignment")
	}
	left := businessHTTP(t, b.runtime, other, desk.Path, post(resumed.Version, `"action":"workspace_leave"`), 200)
	if left.Shared || len(businessHTTP(t, b.runtime, other, item.Path+"?action=list", "", 200).Records) != 0 {
		t.Fatal("shared rows copied into local session")
	}
}
