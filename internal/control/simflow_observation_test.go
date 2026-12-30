package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/google/uuid"
)

func TestSimFlowEvidenceBinding(t *testing.T) {
	f := newControlFixture(t)
	identity, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok {
		t.Fatal("registration", err)
	}
	for _, entry := range []string{"ssh", "mcp"} {
		o := model.Observation{SensorID: identity.ID + "-http", SessionKey: strings.Repeat("1", 64), PeerRef: strings.Repeat("2", 24),
			Transport: "http", Method: "POST", Target: "simflow", SimFlow: model.NewSimFlow(entry, "confirm", "ok", 200, false)}
		var terminal *model.TerminalCapture
		if entry == "ssh" {
			o.SensorID, o.Transport, o.Method = identity.ID+"-ssh", "ssh", "SSH"
			terminal = &model.TerminalCapture{Action: "command", MetadataOnly: true}
		}
		send := func(raw string, want int) {
			t.Helper()
			o.EventID = uuid.New()
			o.Evidence, err = evidence.Capture(identity.EvidenceKey, "192.0.2.1", o.Transport, o.SimFlow.Summary(), raw, o.EventID, o.SensorID, terminal)
			if err != nil {
				t.Fatal(err)
			}
			resp := f.request(t, "POST", "/internal/v1/interact", f.node, o)
			if resp.Code != want || strings.Contains(resp.Body.String(), "simflow") {
				t.Fatalf("%s admission %d, want %d", entry, resp.Code, want)
			}
		}
		send("unrelated", 400)
		if terminal != nil {
			terminal.CWD = "synthetic"
			send(o.SimFlow.Summary(), 400)
			terminal.CWD = ""
			terminal.ExitStatus = 3
			send(o.SimFlow.Summary(), 400)
			terminal.ExitStatus = 0
		}
		send(o.SimFlow.Summary(), 200)
		o.SimFlow.Replayed = true
		if r := f.request(t, "POST", "/internal/v1/interact", f.node, o); r.Code != 400 {
			t.Fatal("accepted unbound replay flag", r.Code)
		}
		o.SimFlow = &model.SimFlow{Entry: entry, Action: "receive", Kind: "stock", Code: "ok", Status: 200, ReceiptState: "partially_received"}
		send(o.SimFlow.Summary(), 200)
		o.SimFlow.ReceiptState = "received"
		if r := f.request(t, "POST", "/internal/v1/interact", f.node, o); r.Code != 400 {
			t.Fatal("accepted unbound receipt state", r.Code)
		}
		o.SimFlow = model.NewSimFlow(entry, "workspace_open", "workspace_opened", 200, false)
		send(o.SimFlow.Summary(), 200)
		o.SimFlow = model.NewSimFlow(entry, "workspace_leave", "workspace_left", 200, false)
		if r := f.request(t, "POST", "/internal/v1/interact", f.node, o); r.Code != 400 {
			t.Fatal("accepted unbound workspace action", r.Code)
		}
	}
}

func TestSimFlowSessionTimeline(t *testing.T) {
	f := newControlFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	identity, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok {
		t.Fatal("registration", err)
	}
	cfg := config.Defaults()
	cfg.StateDir, cfg.ControlURL = t.TempDir(), hub.URL
	cfg.NodeID, cfg.SensorID = identity.ID, identity.ID+"-http"
	cfg.PrivacyKey, cfg.SensorToken = strings.Repeat("p", 48), f.node
	cfg.PersonaSeed, cfg.EvidenceKey = identity.PersonaSeed, identity.EvidenceKey
	cfg.SimFlowEnabled, cfg.SimFlowSite, cfg.SimFlowGeneration = true, "lab-a", "run-1"
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.SimFlowDir, err = privatefile.MkdirTemp(dir, "simflow-")
	if err != nil {
		t.Fatal(err)
	}
	v, err := sensor.NewHTTP(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", X: 25, Y: 160, Services: []string{"fulfillment-orders"}}
	if r := f.request(t, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}}); r.Code != 200 {
		t.Fatal("fixture plan", r.Code)
	}
	if err := v.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	const path = "/fulfillment/v1/orders"
	var issued string
	visit := func(cookie, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest("GET", path+"?action=list", nil)
		if body != "" {
			r = httptest.NewRequest("POST", path, strings.NewReader(body))
			r.Header.Set("Origin", "http://"+r.Host)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Cookie", cookie)
		}
		w := httptest.NewRecorder()
		v.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("order response %d, want %d", w.Code, want)
		}
		if body == `{"action":"workspace_create"}` {
			var reply struct {
				Resume string `json:"resume_code"`
			}
			if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Resume == "" {
				t.Fatal("missing workspace response")
			}
			issued = reply.Resume
		} else if issued != "" && strings.Contains(w.Body.String(), issued) {
			t.Fatal("repeated workspace code")
		}
		value, _, _ := strings.Cut(w.Header().Get("Set-Cookie"), ";")
		return value
	}
	a := visit("", "", 200)
	const create = `{"action":"create","item":"MNT-1001","quantity":1,"request_id":"private-request"}`
	visit(a, create, 200)
	visit(a, create, 200)
	visit(a, `{"action":"confirm","id":"ORD-0001","request_id":"r2"}`, 200)
	visit(a, `{"action":"cancel","id":"ORD-0001","request_id":"r3"}`, 409)
	visit(a, `{"action":"start","id":"ORD-0001","revision":2,"request_id":"r4"}`, 200)
	visit(a, `{"action":"complete","id":"ORD-0001","revision":3,"request_id":"r5"}`, 200)
	visit(a, `{"action":"workspace_create"}`, 200)
	visit(a, `{"action":"create","item":"SKU-1001","quantity":3,"request_id":"s1"}`, 200)
	visit(a, `{"action":"confirm","id":"ORD-0001","request_id":"s2"}`, 200)
	visit(a, `{"action":"dispatch","id":"ORD-0001","revision":2,"request_id":"s3"}`, 200)
	visit(a, `{"action":"receive","id":"ORD-0001","revision":3,"quantity":1,"request_id":"s4"}`, 200)
	const excess = `{"action":"receive","id":"ORD-0001","revision":4,"quantity":3,"request_id":"s5"}`
	visit(a, excess, 409)
	visit(a, excess, 409)
	visit(a, `{"action":"workspace_leave"}`, 200)
	b := visit("", "", 200)
	if a == "" || b == "" || a == b {
		t.Fatal("expected two independent sessions")
	}
	visit(b, `{"action":"workspace_open","resume_code":"`+issued+`"}`, 200)
	visit(b, `{"action":"return","id":"ORD-0001","revision":4,"request_id":"s6"}`, 200)
	visit(b, `{"action":"settle","id":"ORD-0001","revision":5,"request_id":"s7"}`, 200)
	visit(b, `{"action":"workspace_leave"}`, 200)
	var first, second string
	db := f.server.Store.DB
	if err := db.QueryRow("SELECT session_id FROM events WHERE target='simflow' GROUP BY session_id HAVING COUNT(*)=15").Scan(&first); err != nil {
		t.Fatal("missing order timeline", err)
	}
	if err := db.QueryRow("SELECT session_id FROM events WHERE target='simflow' AND session_id<>?", first).Scan(&second); err != nil {
		t.Fatal("missing independent session", err)
	}
	var low int
	if err := db.QueryRow(`SELECT COUNT(*) FROM events e JOIN event_risk r ON e.id=r.event_id
		WHERE e.target='simflow' AND json_extract(r.decision,'$.level')='low'`).Scan(&low); err != nil || low != 20 {
		t.Fatal("unexpected simulated write risk", err, low)
	}
	key := provisionTestOperator(t, f, operator.Analyst)
	analyst := loginTestOperator(t, f, key)
	if r := f.request(t, "POST", "/api/v1/sessions/"+first+"/evidence", analyst, nil); r.Code != 403 {
		t.Fatal("unexpected analyst access to sealed evidence", r.Code)
	}
	read := func(id string) []model.SimFlow {
		t.Helper()
		r := f.request(t, "GET", "/api/v1/sessions/"+id, analyst, nil)
		var page struct {
			Events []struct {
				Seq      int
				Response struct{ SimFlow *model.SimFlow }
			}
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &page) != nil {
			t.Fatal("session page", r.Code)
		}
		for _, forbidden := range []string{issued, "resume_code", "request_id", "private-request", "MNT-1001", "SKU-1001", "ORD-0001", "192.0.2.1", "session_key", "input_sha256"} {
			if strings.Contains(r.Body.String(), forbidden) {
				t.Fatal("session disclosed raw data")
			}
		}
		var flows []model.SimFlow
		for i, event := range page.Events {
			if event.Seq != i+1 {
				t.Fatal("event order")
			}
			if s := event.Response.SimFlow; s != nil {
				flows = append(flows, *s)
			}
		}
		return flows
	}
	if got := read(first); len(got) != 15 || got[0].Action != "list" || got[1].Kind != "maintenance" ||
		got[1].Replayed || !got[2].Replayed || got[3].Action != "confirm" || got[4].Code != "state_conflict" ||
		got[5].Action != "start" || got[6].Action != "complete" || got[7].Code != "workspace_created" ||
		got[10].Action != "dispatch" || got[11].ReceiptState != "partially_received" ||
		got[12].Code != "insufficient_transit" || got[12].Replayed || !got[13].Replayed || got[14].Code != "workspace_left" {
		t.Fatal("unexpected results", got)
	}
	if got := read(second); len(got) != 5 || got[0].Action != "list" || got[1].Code != "workspace_opened" ||
		got[2].Action != "return" || got[3].Action != "settle" || got[4].Code != "workspace_left" {
		t.Fatal("cross-session results", got)
	}
	if python := os.Getenv("SAHARA_UI_PYTHON"); python != "" {
		runOpsConsole(t, python, simFlowTimelineBrowser, []string{hub.URL, key, testOperatorPass, first, second})
	}
}

const simFlowTimelineBrowser = `
import os
from playwright.sync_api import expect, sync_playwright
url, key, password, first, second = input(), input(), input(), input(), input()
assert url.startswith("http://127.0.0.1:")
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    pg = browser.new_page(viewport={"width":390,"height":844})
    pg.goto(url)
    pg.fill("#token", key)
    pg.fill("#operator-password", password)
    pg.click("#login-form button")
    pg.wait_for_selector("#workspace")
    if not pg.locator('[data-tab="sessions"].nav-button').is_visible():
        pg.click('#workspace-groups button[aria-controls="nav-investigation"]')
    pg.click('[data-tab="sessions"].nav-button')
    def select(sid):
        pg.locator('#session-rows tr[data-session-id="'+sid+'"] button').first.click()
        expect(pg.locator("#detail-id")).to_contain_text(sid)
    select(first)
    timeline = pg.locator("#event-list")
    for label in ["模拟维护预约", "重复提交", "确认订单", "订单状态冲突", "409", "维护完工", "新建空账本",
                  "全量发运", "部分签收", "签收量超过在途余量", "预检通过", "无法据此确认最终状态"]:
        expect(timeline).to_contain_text(label)
    expect(timeline).not_to_contain_text("resume_code")
    expect(timeline).not_to_contain_text("sf1.")
    assert pg.evaluate("document.documentElement.scrollWidth <= innerWidth")
    pg.click("#back-to-sessions")
    select(second)
    expect(timeline).to_contain_text("查看可用资源和订单")
    for label in ["续办已有账本", "退回在途余量", "按实收结算", "解除本会话绑定"]:
        expect(timeline).to_contain_text(label)
    expect(timeline).not_to_contain_text("重复提交")
    browser.close()
`
