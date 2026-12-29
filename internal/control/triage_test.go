package control

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSessionTriageBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to check session review")
	}
	f := newControlFixture(t)
	insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, triageBrowser, []string{hub.URL, f.admin})
}

const triageBrowser = `
import os
from playwright.sync_api import sync_playwright

url, key = input(), input()
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    pg = browser.new_page(viewport={"width":390,"height":844})
    pg.set_default_timeout(6000)
    errors, external, reads = [], [], []
    pg.on("pageerror", lambda e: errors.append(str(e)))
    def isolate(route):
        if not route.request.url.startswith(url+"/"):
            external.append(route.request.url)
            return route.abort()
        if "/source-identity" in route.request.url or "/evidence" in route.request.url:
            reads.append(route.request.method)
        route.continue_()
    pg.route("**/*", isolate)
    pg.goto(url)
    pg.fill("#token:enabled",key)
    pg.click("#login-form button")
    pg.click('[data-tab="sessions"]')
    pg.locator("#session-rows button").first.click()
    pg.wait_for_selector(".session-triage")
    pg.click(".triage-evidence summary")
    assert "sensitive_path" in pg.inner_text(".triage-evidence")
    pg.click(".triage-feed summary")
    before = len(reads)
    item = b'[{"id":"CVE-2000-0000000","published":"2000-01-01T00:00:00Z","issuer":"Example","product":"Demo","protocol":"http","signals":["sql_probe","sensitive_path"]}]'
    def load(data):
        pg.locator(".triage-feed input").set_input_files(dict(name="demo.json", mimeType="application/json",buffer=data))
    load(item)
    pg.locator(".triage-feed .text-button").wait_for()
    def shared_feed():
        return pg.evaluate("""() => {
          const data = {session_id:state.selected, signal_explanations:["sensitive_path","sql_probe"].map(signal=>({
            signal,events:[{id:"sample",seq:1,created:946684800}]
          }))};
          sessionTriage.track(state.selected,"http");
          return [sessionTriage.review(data),sessionTriage.review({...data, session_id:"other"}),
            sessionTriage.review(data,"ssh")].map(r=>r.matches.length);
        }""")
    assert shared_feed()==[1,0,0]
    load(b"[]")
    pg.wait_for_selector(".triage-error")
    assert pg.inner_text(".triage-feed summary").endswith("1")
    pg.click(".triage-feed .text-button")
    assert shared_feed()==[0,0,0]
    assert pg.inner_text(".triage-feed summary").endswith("0")
    assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth")
    # The next list update should fetch only the selected session's summary.
    pg.focus("#investigation-title")
    with pg.expect_response(lambda response:response.url.endswith("/analysis")):
        pg.evaluate("""() => sessionTriage.watch([{
            id:state.selected, steps:2, transport:"http", signals:[]
        }])""")
    pg.locator(".triage-evidence[open]").wait_for()
    pg.evaluate("""() => {
      document.documentElement.lang="en";
      window.dispatchEvent(new Event("sahara:language"));
    }""")
    assert "Behavior review" in pg.inner_text(".session-triage")
    assert len(reads)==before and not external and not errors
    pg.evaluate("""() => {
      const check=(v,label)=>{ if (!v) throw Error(label); };
      const t=Date.UTC(2025,0,1)/1000;
      const data={session_id:"a", assessment:{evidence_status:{missing_events:0}},
        signal_explanations:[], signals:["agent_trace","scanner"],classification:"suspected_agent"};
      const add=(signal,seq)=>data.signal_explanations.push({signal,events:[{seq,id:"event-"+seq,created:t}]});
      const test=(feed=[],proto="http")=>sessionTriage.assess(data,proto,feed);
      check(test().actor==="unknown","expired historical label");
      add("job_listed",1);add("job_changed",2);add("job_matched",3);
      check(test().actor==="agent"&&test().chain[0]==="behavior_rule_change"&&!test().framework.length,"marker-free behavior");
      data.assessment.evidence_status.missing_events=1;
      check(test().actor!=="agent","partial workflow");
      data.assessment.evidence_status.missing_events=0;
      data.signal_explanations=[];
      add("job_matched",1);add("job_changed",2);add("job_listed",3);
      check(!test().chain.length,"out of order");
      data.signal_explanations=[];
      add("job_listed",1);add("job_changed",1);add("job_matched",2);
      check(!test().chain.length,"single step reused");
      data.signal_explanations=[];
      add("agent_feed_ua_demoagent",1);
      check(test().actor==="automation"&&test().framework.length===1,"dynamic indicator");
      data.signal_explanations=[];
      add("agent_trace",1);
      add("handoff_mcp_joined",1);
      data.workflow_handoffs=[{destination_session:"a"}];
      check(test().actor==="automation","same event double counted");
      add("semantic_followup",2);
      check(test().actor==="agent","verified contact plus context");
      data.assessment.evidence_status.missing_events=1;
      check(test().actor!=="agent","incomplete coverage");
      data.assessment.evidence_status.missing_events=0;
      data.workflow_handoffs=[];
      data.workflow_behavior=[{decisions:[{session_id:"b",arm:"reversal",first_initial:"correct",first_revised:"correct",evidence:["s1","s2"]}]}];
      add("job_changed",3);add("job_matched",4);
      check(test().actor!=="agent","different session evidence");
      data.workflow_behavior[0].decisions[0].session_id="a";
      check(test().actor==="agent","rule reversal");
      const bulletin={id:"CVE-2000-0000000",published:"2025-01-02T00:00:00Z",issuer:"Example",product:"Demo",protocol:"http",signals:["sql_probe","sensitive_path"]};
      const parse=(items)=>sessionTriage.advisories(JSON.stringify(items),Date.UTC(2025,3,1));
      for(const bad of [[bulletin,bulletin],[{...bulletin,unknown:"x"}],[{...bulletin,signals:["scanner"]}],[{...bulletin,published:"2025-02-30T00:00:00Z"}]]){
        let rejected=false;
        try {parse(bad);} catch {rejected=true;}
        check(rejected,"invalid metadata");
      }
      add("sql_probe",5);add("sensitive_path",6);
      const feed=parse([bulletin]);
      check(!test(feed).matches.length,"mixed samples");
      add("sensitive_path",5);
      check(test(feed).matches[0].prior,"pre-disclosure timing");
      check(!test(feed,"ssh").matches.length,"protocol mismatch");
      check(!test(parse([{...bulletin,published:"2025-02-01T00:00:00Z"}])).matches.length,"out of window");
      check(!test(parse([{...bulletin,published:"2024-12-31T00:00:00Z"}])).matches[0].prior,"post-disclosure timing");
      add("shell_probe",5);
      check(test().review==="unexplained","combined anomaly");
    }""")
    pg.evaluate(r"""async () => {
      const check=(v,label)=>{ if (!v) throw Error(label); };
      const original=json, rows=$("session-rows"), saved=operatorTabAllowed;
      const entries = Array.from({length:6},(_,i)=>({id:"test-"+i,steps:1,transport:"http",signals:["sql_probe","shell_probe"]}));
      const renderPage=items=>{
        rows.replaceChildren();
        for(const item of items) {
          const row=rows.insertRow();
          row.dataset.sessionId=item.id;
          sessionTriage.mark(row.insertCell(),item);
        }
        sessionTriage.watch(items);
      };
      let peak=0, calls=0, active=0;
      const tick=()=>new Promise(resolve=>setTimeout(resolve,10));
      const finish=async()=>{
        for(let i=0;i<50&&active;i++) await tick();
        check(!active,"request completion");
      };
      try {
        sessionTriage.clear();
        json=async path=>{
          check(/^\/api\/v1\/sessions\/test-[0-5]\/analysis$/.test(path),"analysis only");
          calls++; peak=Math.max(peak,++active);
          await tick(); active--;
          return {session_id:path.split("/")[4],assessment:{evidence_status:{recorded_steps:1}},
            signal_explanations:["sql_probe","shell_probe"].map(signal=>({signal,events:[{seq:1,id:"sample",created:946684800}]}))};
        };
        operatorTabAllowed=()=>false;
        renderPage(entries);
        check(!calls,"permission gate");
        operatorTabAllowed=saved;
        renderPage(entries);
        await finish();
        check(calls===4 && peak===2 && rows.querySelectorAll('[data-kind="unexplained"]').length===4,"queue limits");
        renderPage(entries);
        await finish();
        renderPage(entries);
        check(calls===6 && rows.querySelectorAll('[data-kind="unexplained"]').length===6,"cache reuse");
        document.documentElement.lang="zh-CN";
        window.dispatchEvent(new Event("sahara:language"));
        check(rows.querySelector(".triage-list").textContent==="复合异常","badge localization");
        sessionTriage.clear();
        renderPage(entries);
        sessionTriage.clear();
        await finish();
        check(calls===8 && rows.querySelectorAll('[data-kind="pending"]').length===6,"discard on logout");
        renderPage(entries);
        renderPage([]);
        await finish();
        check(calls===10,"cancel queued work on navigation");
      } finally {json=original;operatorTabAllowed=saved;sessionTriage.clear();}
    }""")
    assert len(reads)==before and not external and not errors
    browser.close()
`
