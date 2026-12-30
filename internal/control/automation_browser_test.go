package control

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestDutyAndPairedReviewBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("requires Chrome")
	}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[3,2,1,0]"},"finish_reason":"stop"}]}`)
	}))
	defer local.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = local.URL + "/v1/chat/completions"; c.ReviewModel = "test" })
	record := queueCase(t, f)
	feed := []llm.ReviewAdvisory{{ID: "CVE-2024-0000000", Issuer: "Example", Product: "Demo", Protocol: "http", Published: time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), Signals: []string{"sql_probe", "sensitive_path"}}}
	cfg := reviewRule{Enabled: true, Assist: true, Triggers: []string{"anomaly"}}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": cfg, "confirm": true, "advisories": feed}, 200)
	for _, key := range []string{"c", "d"} {
		automationObservation(t, f, f.node, "edge-01-http", key, model.SignalSQLProbe, model.SignalSensitivePath)
	}
	runs := automationTick(t, f).Runs
	if len(runs) != 2 || runs[1].Result.Source != "model" {
		t.Fatal("fixture rankings", runs)
	}
	f.server.flow.pending.From = time.Now().Add(-time.Minute).Unix()
	if err := f.server.sampleCapacity(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin,cid=input(),input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--no-proxy-server'])
 pg=b.new_page(viewport=dict(width=390,height=844))
 pg.set_default_timeout(7000)
 errors=[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 pg.goto(url)
 pg.fill('#token:enabled',admin)
 pg.click('#login-form button')
 pg.click('#capacity-trend summary')
 expect(pg.locator('#capacity-trend')).to_contain_text("3/3")
 with pg.expect_response(lambda r:"/cases/"+cid+"?" in r.url) as case:
  pg.click('#duty-watch button')
 assert case.value.json()['case']['case_id']==cid
 pg.click('[data-tab=automation].nav-button')
 pg.click('#auto-quality summary')
 pg.click('#auto-quality button')
 panel=pg.locator('dialog.auto-confirm[open]')
 panel.locator("button").first.click()
 for i in range(3):
  panel.locator("button").first.click()
 with pg.expect_response(lambda r:r.url.endswith("/automation/compare")) as pair:
  panel.locator("button").first.click()
 report=pair.value.json()
 assert pair.value.status==200 and report["pairs"]==2 and report["model_first"]==1 and report["cost_per_minute_saved"] is None,report
 assert report["cost_source"]=="provider_exchange_receipt" and report["priced"]==0,report
 expect(panel).to_contain_text("有签名提供方报价 0")
 assert min(report["elapsed_ms"])>0
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin, record.ID})
}

func TestAutomationBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON to exercise the review worker in the browser")
	}
	f := newControlFixture(t)
	if os.Getenv("SAHARA_TEST_PUBLIC_INDICATORS") != "1" {
		serveIndicators(t, f, strings.Repeat("a", 40), testCommunity)
	}
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go f.server.reviewLoop(ctx, done)
	defer func() { cancel(); <-done }()
	out := os.Getenv("SAHARA_CAPTURE")
	if out == "" {
		out = "-"
	}
	obs := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("e", 24),
		Transport: "http", Method: "GET", Target: "config", Respond: true, Signals: []model.Signal{model.SignalSensitivePath, model.SignalSQLProbe, "agent_ua_artex", "agent_header_artex", "agent_probe_artex"}}
	raw, err := json.Marshal(obs)
	if err != nil {
		t.Fatal(err)
	}
	runOpsConsole(t, py, automationBrowser, []string{site.URL, f.admin, out, f.node, string(raw)})
}

const automationBrowser = `
import json, datetime
import os
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
url,admin,out=input(),input(),Path(input())
ingest,obs=input(),json.loads(input())
if str(out)!="-":out.mkdir(parents=True,exist_ok=True)
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 pg=b.new_page(viewport=dict(width=1440,height=960))
 pg.set_default_timeout(6500)
 errors,unexpected=[],[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.on('console',lambda m:errors.append(m.text) if m.type=="error" and "NaN" in m.text else None)
 pg.on("request",lambda r:unexpected.append(r.method) if not r.url.startswith(url+"/") or "/source-identity" in r.url else None)
 pg.goto(url)
 pg.fill('#token:enabled',admin)
 pg.click('#login-form button')
 pg.wait_for_selector('#workspace')
 pg.click('[data-tab="automation"].nav-button')
 pg.click('#auto-library > summary')
 expect(pg.locator('#auto-lib-families')).to_contain_text('39')
 pg.click('#auto-lib-config')
 pg.check('#auto-lib-enable')
 if os.environ.get("SAHARA_TEST_PUBLIC_INDICATORS")=="1":pg.check("#auto-lib-discover")
 pg.select_option('#auto-lib-hours','12')
 pg.click('#auto-lib-confirm')
 expect(pg.locator('#auto-lib-status')).to_contain_text('定时同步')
 pg.click('#auto-lib-sync')
 pg.click('#auto-lib-confirm')
 expect(pg.locator('#auto-lib-info')).to_contain_text('更新完成',timeout=26000)
 if os.environ.get("SAHARA_TEST_PUBLIC_INDICATORS")=="1":
  expect(pg.locator('#auto-discovery')).to_contain_text("待佐证")
  pg.click('#auto-issuer-filter [data-group="pending"]')
  pg.fill('#auto-issuer-filter input','nonmatchingfixture')
  expect(pg.locator('#auto-discovery .learn-empty')).to_be_visible()
  pg.fill('#auto-issuer-filter input','')
  pg.click('#auto-issuer-filter [data-group="feeds"]')
  expect(pg.locator('#auto-discovery')).to_contain_text("aof-ua-tracker")
  pg.evaluate("window.scrollTo(0,0)")
  pg.wait_for_timeout(300)
  if str(out)!="-":pg.screenshot(path=out/'discovery.png',animations="disabled",full_page=True)
  pg.click("#auto-discovery summary")
 pg.click('#auto-library .lib-body > details > summary')
 assert pg.locator('#auto-lib-items>div').count()>0
 pg.evaluate("window.scrollTo(0,0)")
 pg.wait_for_timeout(300)
 if str(out)!="-":pg.screenshot(path=out/'indicator-library.png',animations="disabled",full_page=True)
 pg.click('#auto-lib-rollback')
 pg.click('#auto-lib-confirm')
 expect(pg.locator('#auto-lib-info')).to_contain_text('已回滚并暂停')
 pg.click('#auto-library > summary')
 pg.select_option('#auto-preset','behavior')
 assert pg.is_checked('#auto-behavior')
 pg.select_option('#auto-preset','links')
 assert pg.input_value('#auto-action')=='trace_origin' and pg.is_checked('#auto-workflow')
 assert not pg.is_checked('#auto-enabled')
 pg.select_option('#auto-preset','exposure')
 pg.select_option('#auto-preset','framework')
 assert pg.is_checked('#auto-framework') and not pg.is_checked('#auto-agent')
 pg.check('#auto-enabled')
 expect(pg.locator('#auto-assist')).to_be_checked()
 pg.uncheck('#auto-assist')
 pg.click('#auto-feed-count')
 day=(datetime.datetime.now(datetime.timezone.utc)-datetime.timedelta(days=1)).strftime('%Y-%m-%dT%H:%M:%SZ')
 rows=[dict(id='CVE-2000-0000000',issuer='Example',product='Demo',protocol='http',published=day,signals=['sensitive_path','sql_probe'])]
 pg.locator('#auto-file').set_input_files(dict(name="example.json",mimeType="application/json",buffer=json.dumps(rows).encode()))
 expect(pg.locator('#auto-feed-count')).to_contain_text('待保存')
 pg.click('#auto-save')
 pg.click('#auto-confirm')
 expect(pg.locator('#auto-state')).to_contain_text('v1')
 response=pg.request.post(url+'/internal/v1/interact',data=obs,headers={'Authorization':'Bearer '+ingest})
 assert response.status==200,response.status
 expect(pg.locator('.auto-run')).to_contain_text('CVE-2000-0000000',timeout=18000)
 expect(pg.locator('.auto-run')).to_contain_text('1day')
 expect(pg.locator('.auto-run .agent-indicators')).to_contain_text('ARTEX')
 pg.click('.auto-matches summary')
 expect(pg.locator('.auto-matches')).to_contain_text('披露于')
 pg.locator('.auto-matches input').first.fill("Demo")
 pg.locator('.auto-matches select').select_option("included")
 pg.locator('.auto-matches input[pattern]').first.fill("d"*64)
 with pg.expect_response(lambda r:r.url.endswith('/automation/advisory')) as scope:
  pg.locator('.auto-matches button').last.click()
 assert scope.value.json()["status"]=="in_scope"
 pg.evaluate("window.scrollTo(0,0)")
 pg.wait_for_timeout(300)
 if str(out)!="-":pg.screenshot(path=out/'automation.png',animations="disabled",full_page=True)
 pg.click('#console-language')
 expect(pg.locator('.auto-run')).to_contain_text('post-disclosure')
 for width in [375,320,1280]:
  pg.set_viewport_size(dict(width=width,height=910))
  pg.locator("#auto-library").evaluate("el=>el.open=true")
  assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),width
  if width==375 and str(out)!="-":pg.screenshot(path=out/'automation-mobile.png',animations="disabled",full_page=True)
 pg.click('#auto-list .auto-buttons button')
 with pg.expect_response(lambda r:r.url.endswith('/review')) as manual:
  pg.click('#auto-manual')
 first=manual.value.json()
 confirmation=manual.value.request.post_data_json['request_id']
 assert first['review_request']['request_id']==confirmation==first['review_receipt']['request_id']
 assert first['review_request']['state']=='completed'
 expect(pg.locator('.auto-manual .auto-result')).to_contain_text('CVE-2000-0000000')
 expect(pg.locator('.auto-manual .agent-indicators')).to_contain_text('ARTEX')
 expect(pg.locator('.auto-manual .auto-review-receipt')).to_contain_text('Signed review receipt')
 pg.locator('.auto-manual .auto-review-receipt summary').click()
 expect(pg.locator('.auto-manual .auto-review-receipt')).to_contain_text('Source material digest')
 expect(pg.locator('.auto-manual .auto-review-receipt')).to_contain_text('Model not requested')
 expect(pg.locator('.auto-manual')).to_contain_text('Confirmation ID')
 expect(pg.locator('.agent-marker').first).to_contain_text('ARTEX')
 # Simulate losing the actual completed HTTP response. The next click must
 # use the same human confirmation, retrieve signed status and avoid a new run.
 lost={}
 def discard_completed(route):
  if lost:
   route.continue_()
   return
  actual=route.fetch()
  body=actual.json()
  assert actual.status==200 and body['review_request']['state']=='completed'
  lost.update(request=route.request.post_data_json['request_id'],audit=body['review_request']['audit_hash'])
  route.abort()
 pg.route('**/review',discard_completed)
 pg.click('#auto-manual')
 expect(pg.locator('#auto-manual')).to_be_enabled()
 expect(pg.locator('#auto-manual')).to_have_text('Check confirmed review request')
 expect(pg.locator('#auto-manual-cancel')).to_be_visible()
 with pg.expect_response(lambda r:r.url.endswith('/review')) as replay:
  pg.click('#auto-manual')
 recovered=replay.value.json()
 assert replay.value.request.post_data_json['request_id']==lost['request']
 assert replay.value.request.post_data_json['status'] is True and 'confirm' not in replay.value.request.post_data_json
 assert recovered['review_request']['state']=='completed' and recovered['review_request']['audit_hash']==lost['audit']
 assert 'review_receipt' not in recovered and 'session' not in recovered
 expect(pg.locator('.auto-manual')).to_contain_text('Signed review completed')
 expect(pg.locator('#auto-manual-cancel')).to_be_hidden()
 pg.unroute('**/review',discard_completed)
 pg.click('#ask-sahara')
 pg.select_option('#ask-mode','manual')
 pg.fill('#ask-input','找最近 24 小时的 ARTEX 事件')
 pg.press('#ask-input','Enter')
 expect(pg.locator('.ask-reply').last).to_contain_text('ARTEX')
 pg.click('#ask-close')
 pg.click('[data-tab="event-search"].nav-button')
 pg.wait_for_selector('#search-signal option[value="agent_ua_artex"]',state='attached')
 expect(pg.locator('.workflow-event .agent-indicators').first).to_contain_text('Header name')
 pg.evaluate("window.scrollTo(0,0)")
 pg.wait_for_timeout(300)
 if str(out)!="-":pg.screenshot(path=out/'framework-events.png',animations="disabled",full_page=True)
 assert not errors and not unexpected,(errors,unexpected)
 b.close()
`

func TestLearningBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON to test learned sequences")
	}
	f := newControlFixture(t)
	learningExamples(t, f, false)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	out := os.Getenv("SAHARA_CAPTURE")
	if out == "" {
		out = "-"
	}
	runOpsConsole(t, py, learningBrowser, []string{site.URL, f.admin, out})
}

const learningBrowser = `
import os
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
url,admin,out=input(),input(),Path(input())
if str(out)!="-":out.mkdir(parents=True,exist_ok=True)
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 pg=b.new_page(viewport=dict(width=1440,height=960))
 pg.set_default_timeout(7500)
 errors=[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.on('request',lambda r:errors.append(r.method) if not r.url.startswith(url+"/") or "/source-identity" in r.url else None)
 pg.goto(url)
 pg.fill('#token:enabled',admin)
 pg.click('#login-form button')
 pg.wait_for_selector('#workspace')
 pg.click('[data-tab="automation"].nav-button')
 pg.click('#auto-learning > summary')
 pg.click('#auto-learn-config')
 pg.check('#auto-learn-enable')
 pg.select_option('#auto-learn-minutes','60')
 pg.click('#auto-learn-confirm')
 expect(pg.locator('#auto-learn-status')).to_contain_text('定时学习')
 pg.click('#auto-learn-scan')
 pg.click('#auto-learn-confirm')
 expect(pg.locator('#auto-learn-count')).to_contain_text("4 次留存命中")
 expect(pg.locator('#auto-learn-list')).to_contain_text("跨协议")
 expect(pg.locator('#auto-learn-list .learn-route li')).to_have_count(3)
 pg.click('#auto-pattern-filter [data-group="nodes"]')
 pg.fill('#auto-pattern-filter input','lab-east')
 expect(pg.locator('#auto-learn-list article')).to_be_visible()
 pg.fill('#auto-pattern-filter input','')
 pg.evaluate('window.scrollTo(0,0)')
 if str(out)!="-":pg.screenshot(path=out/'learning.png',animations="disabled",full_page=True)
 pg.click('#console-language')
 pg.locator('#auto-learning').evaluate('e=>e.open=true')
 expect(pg.locator('#auto-learn-list')).to_contain_text("Cross-node")
 for w in [375,320,1280]:
  pg.set_viewport_size(dict(width=w,height=900))
  assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),w
  if w==375 and str(out)!="-":pg.screenshot(path=out/'learning-mobile.png',animations="disabled",full_page=True)
 pg.locator('#auto-learn-list .learn-route button').first.click()
 expect(pg.locator('#learned-session')).to_contain_text('Learned sequence match')
 expect(pg.locator('#learned-session')).to_contain_text('REDIS')
 expect(pg.locator('#session-rows')).to_contain_text('Learned sequence')
 pg.locator('#learned-session .learn-route button').last.click()
 expect(pg.locator('#detail-meta')).to_contain_text('REDIS')
 pg.click('#console-language')
 expect(pg.locator('#learned-session')).to_contain_text('跨协议')
 pg.click('[data-tab="automation"].nav-button')
 pg.click('#auto-learning > summary')
 pg.click('#auto-learn-clear')
 pg.click('#auto-learn-confirm')
 expect(pg.locator('#auto-learn-count')).to_contain_text("0 条")
 assert not errors,errors
 b.close()
`
