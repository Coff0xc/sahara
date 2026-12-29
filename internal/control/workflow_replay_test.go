package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/workflow"
)

const replaySession = "30000000-0000-4000-8000-000000000003"

func workflowReplayFixture(t *testing.T) *controlFixture {
	t.Helper()
	f := newControlFixture(t)
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`WITH ids(i) AS (VALUES(1),(2),(3))
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('%d0000000-0000-4000-8000-00000000000%d',i,i),'edge-01-http',printf('%064x',i),'fixture',CASE i WHEN 2 THEN 'ssh' ELSE 'http' END,1,3,1,'observed',0,'unknown','[]','','','[]' FROM ids;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT 'event-'||substr(id,1,1),id,1,1700000000+substr(id,1,1),CASE substr(id,1,1) WHEN '3' THEN 'job_review_receipt' ELSE 'job_open' END,'GET',
 CASE substr(id,1,1) WHEN '1' THEN '["job_offered","handoff_ssh_offered"]'
 WHEN '2' THEN '["handoff_ssh_joined","handoff_mcp_offered"]' ELSE '["handoff_mcp_joined"]' END,
 'observed',0,'{"status":200,"scenario_version":"replay@1","body":"hidden-synthetic-body"}' FROM sessions WHERE peer_ref='fixture';
 INSERT INTO workflow_handoffs VALUES
 ('hidden-proof-a','edge-01','ssh','site','event-1','event-2',1700000600,1),
 ('hidden-proof-b','edge-01','mcp','site','event-2','event-3',1700000600,0);`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestWorkflowReplayAPI(t *testing.T) {
	f := workflowReplayFixture(t)
	path := "/api/v1/sessions/" + replaySession
	for _, role := range []string{operator.Administrator, operator.Analyst, operator.Evidence, operator.Publisher, operator.Auditor} {
		if permits(role, "POST", workflowReplayRoute) != permits(role, "GET", "GET /api/v1/sessions/{session_id}/analysis") {
			t.Fatal(role)
		}
	}
	w := f.request(t, "GET", path+"/analysis", f.admin, nil)
	var analysis struct {
		Snapshot string `json:"workflow_snapshot"`
	}
	if json.Unmarshal(w.Body.Bytes(), &analysis) != nil || len(analysis.Snapshot) != 64 {
		t.Fatal(w.Code, w.Body)
	}
	in := map[string]any{"snapshot": analysis.Snapshot, "through": 1700000003}
	check := func(token string, code int) workflow.ReplayResult {
		t.Helper()
		resp := f.request(t, "POST", path+"/workflow-replay", token, in)
		var out workflow.ReplayResult
		if resp.Code != code || strings.Contains(resp.Body.String(), "hidden-") || code == 200 && (json.Unmarshal(resp.Body.Bytes(), &out) != nil || resp.Header().Get("Cache-Control") != "no-store") {
			t.Fatal(resp.Code, resp.Body)
		}
		return out
	}
	check("", 401)
	check(f.node, 401)
	in["exclude"] = []string{"event-2"}
	out := check(f.admin, 200)
	if !out.At.ReceiptPath || !out.At.Connected || out.At.Links != 2 || out.Without.ReceiptPath || out.Without.Connected || out.Without.Links != 0 {
		t.Fatalf("%+v", out)
	}
	in["through"] = 1700000001
	check(f.admin, 422)
	delete(in, "exclude")
	if early := check(f.admin, 200); early.At.Events != 1 || early.At.Links != 0 || early.Latest.Links != 2 {
		t.Fatal(early)
	}
	in["through"] = 1700000003
	in["claim"] = "receipt_path"
	if scan := check(f.admin, 200).Scan; scan == nil || len(scan.Critical) != 3 {
		t.Fatal(scan)
	}
	in["task"] = -1
	check(f.admin, 422)
	in["task"] = 0
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE events SET created=created+1 WHERE id='event-3'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	check(f.admin, 409)
}

func TestWorkflowReplayBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the workflow replay browser test")
	}
	f := workflowReplayFixture(t)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,key=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1366,height=900))
 pg.set_default_timeout(7000)
 errors=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 pg.goto(url)
 pg.fill("#token",key)
 pg.click("#login-form button")
 pg.wait_for_selector("#workspace")
 pg.click("[data-tab=workflow]")
 pg.select_option("#workflow-language","en")
 pg.locator("#workflow-index article button").first.click()
 pg.click("#wf-replay-open")
 rows=pg.locator("#wf-replay-events input")
 grid=pg.locator("#wf-replay-comparison")
 expect(rows).to_have_count(1)
 expect(grid).to_contain_text("Latest retained")
 pg.click("#wf-replay-next")
 expect(rows).to_have_count(2)
 pg.click("#wf-replay-end")
 expect(rows).to_have_count(3)
 expect(grid).to_contain_text("Receipt traces to entry · Supported")
 rows.nth(1).check()
 expect(grid).to_contain_text("Receipt traces to entry · Unconfirmed")
 pg.click("#wf-replay-reset")
 pg.select_option("#wf-replay-claim","receipt_path")
 pg.click("#wf-replay-scan")
 expect(pg.locator("#wf-replay-scan-result")).to_contain_text("#1, #2, #3")
 pg.select_option("#workflow-language","zh")
 pg.set_viewport_size(dict(width=390,height=850))
 expect(grid).to_contain_text("可从回执追溯到入口")
 pg.select_option("#wf-replay-group",index=2)
 expect(grid).to_contain_text("假设排除后")
 assert pg.locator("#workflow-replay").evaluate("e => e.scrollWidth <= e.clientWidth + 1")
 pg.locator("#wf-replay-slider").press("Home")
 expect(rows).to_have_count(1)
 pg.select_option("#wf-replay-speed","5")
 pg.click("#wf-replay-play")
 expect(rows).to_have_count(3)
 pg.click("#wf-replay-close")
 expect(pg.locator("#workflow-trace")).to_be_visible()
 pg.click("#wf-replay-inspect")
 expect(grid).to_contain_text("所选时点")
 pg.click("#workflow-back")
 expect(pg.locator("#workflow-replay")).to_be_empty()
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin})
}
