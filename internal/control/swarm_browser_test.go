package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestSwarmBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON to check the swarm console")
	}
	f := newControlFixture(t)
	runtime := registeredRuntime(t, f, "http")
	runtime.SetListening(true)
	ctx, cancel := context.WithCancel(t.Context())
	done := runtime.Start(ctx)
	defer func() { cancel(); <-done }()
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	out := os.Getenv("SAHARA_CAPTURE")
	if out == "" {
		out = "-"
	}
	session := replayFixture(t, f, "e", &model.TerminalCapture{ChannelID: strings.Repeat("a", 32), ChannelMode: "exec", Action: "command", CWD: "/srv", Stdin: "pwd", Stdout: "/srv\n"})
	seedExpiredInvestigation(t, f, session)
	// Drain the real read before returning to the browser. The assertions
	// should not depend on the timing of the next scheduled heartbeat.
	handler := runtime.Handler()
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if err := runtime.Synchronize(r.Context()); err != nil {
			t.Errorf("probe synchronize: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	defer probe.Close()
	runOpsConsole(t, py, swarmBrowser, []string{site.URL, f.admin, out, session, probe.URL})
}

const swarmBrowser = `
import os, re, json
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
url,admin,out=input(),input(),Path(input())
training_session=input()
probe=input()
if str(out)!="-":out.mkdir(parents=True,exist_ok=True)
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 pg=b.new_page(viewport=dict(width=1440,height=960))
 pg.set_default_timeout(5000)
 errors=[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 def shot(name):
  assert not errors,errors
  if str(out)!="-":pg.screenshot(path=out/('swarm-'+name+'.png'),animations="disabled")
  assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),name
 pg.goto(url)
 pg.wait_for_selector('#token:enabled')
 pg.click('#login-language')
 expect(pg.locator('#login-form h1')).to_have_text('Sign in')
 shot('login-en')
 pg.fill('#token',admin)
 pg.click('#login-form button')
 pg.wait_for_selector('#workspace')
 expect(pg.locator('#page-title')).to_have_text("Overview")
 shot('overview-en')
 pg.click('[data-tab=swarm]')
 pg.wait_for_selector('#sw-list button')
 assert int(pg.inner_text('#sw-total').split()[-1])>=1045
 for group in ['vm','ics','kernel','scheduler','memory','streaming']:
  pg.select_option('#sw-group',group)
  assert pg.locator('#sw-list [data-service]').count()==12,group
 pg.select_option('#sw-group','')
 pg.fill('#sw-search','/erp/api/purchase-orders')
 pg.drag_and_drop('[data-service=erp]','#sw-map', target_position=dict(x=245,y=221))
 pg.wait_for_selector('#sw-card-0')
 assert pg.input_value('#sw-target')=='edge-01'
 before=pg.locator('#sw-card-0').bounding_box()
 grip=pg.locator('#sw-card-0 button').first
 grip.hover()
 pg.mouse.down()
 pg.mouse.move(before['x']+175,before['y']+66,steps=6)
 pg.mouse.up()
 expect(pg.locator('#sw-card-0')).to_be_visible()
 assert pg.locator('#sw-card-0').bounding_box()['x']>before['x']+10
 pg.click('#sw-undo')
 pg.fill('#sw-search','/api/v4/projects')
 pg.click('#sw-list [data-service=git]')
 expect(pg.locator('.sw-inventory')).to_contain_text('artifact-search')
 pg.check('#sw-require-artifact')
 expect(pg.locator('#sw-require-purchase')).to_be_disabled()
 pg.click('#sw-review')
 expect(pg.locator('#sw-preflight')).to_contain_text('Missing bundle')
 pg.check('#sw-approve')
 expect(pg.locator('#sw-publish')).to_be_disabled()
 pg.select_option('#sw-scope','edge-01')
 pg.check('#sw-approve')
 expect(pg.locator('#sw-publish')).to_be_enabled()
 pg.keyboard.press('Escape')
 pg.uncheck('#sw-require-artifact')
 pg.locator('.sw-inventory .sw-service').filter(has_text='artifact-search').locator('button').click()
 expect(pg.locator('#sw-require-artifact')).to_have_count(0)
 pg.fill('#sw-search','')
 pg.select_option('#sw-language','fr')
 pg.click('#sw-ai')
 pg.click('#sw-preview-ai')
 expect(pg.locator('.sw-dialog [role=alert]')).to_contain_text("not configured")
 pg.click('#sw-manual')
 pg.fill('#sw-prompt','Purchase review')
 pg.fill('#sw-count','1')
 pg.fill('#sw-limit','12')
 pg.select_option('#sw-strategy','min')
 pg.fill('#sw-maintenance','4')
 pg.click('#sw-compare')
 expect(pg.locator('#sw-comparison')).to_contain_text("Services 5")
 expect(pg.locator('#sw-comparison')).to_contain_text("Services 12")
 pg.click('#sw-generate')
 expect(pg.locator('.sw-dialog [role=alert]')).to_contain_text("exceed")
 pg.fill('#sw-maintenance','5')
 pg.click('#sw-generate')
 assert pg.locator('.sw-inventory .sw-service').count()==5
 assert '/erp/api/purchase-orders' in pg.inner_text('.sw-inventory')
 pg.click('#sw-versions')
 pg.click('#sw-save')
 expect(pg.locator('.sw-dialog .sw-diff section')).to_have_count(1)
 pg.keyboard.press('Escape')
 pg.click('#sw-ai')
 pg.click('#sw-manual')
 pg.fill('#sw-prompt','金融 支付 银行 客户')
 pg.fill('#sw-count','1')
 pg.fill('#sw-limit','6')
 pg.select_option('#sw-response','ja')
 pg.click('#sw-generate')
 assert pg.locator('.sw-inventory .sw-service').count()==6
 assert '/finance/' in pg.inner_text('.sw-inventory')
 pg.click('#console-language')
 expect(pg.locator('#page-title')).to_have_text("蜜罐群")
 assert pg.input_value('#sw-language')=='ja'
 pg.click('#sw-ai')
 pg.click('#sw-manual')
 pg.fill('#sw-prompt','政府、能源算力集群、Kubernetes 和 Docker 云资产')
 pg.fill('#sw-count','3')
 pg.fill('#sw-limit','18')
 pg.click('#sw-generate')
 assert pg.locator('.sw-card').count()==3
 assert pg.evaluate("""() => {
  const groups=["gov","energy","compute","k8s","docker","cloud"];
  const catalog=groups.flatMap(g=>Array.from({length:12},(_,i)=>({id:g+"-"+i,group:g,zh:g,en:g})));
  const p=swarmPlanner.plan("政府、能源算力集群、Kubernetes 和 Docker 云资产",catalog,[],3,18);
  const nodes=[{id:"edge-a",registration_version:1},{id:"edge-b",registration_version:2}];
  const previous=[{node:"edge-a",generation:1,services:["docker-5","docker-3"]},{node:"edge-b",generation:2,services:["gov-5"]}];
  const fixed=swarmPlanner.plan("cloud",catalog,nodes,2,18,{},previous,false,0);
  return fixed.retained===3&&fixed.changes===0&&fixed.removed===0&&groups.every(g=>p.cards.some(c=>c.services.includes(g+"-0")));
 }""")
 pg.evaluate('window.scrollTo(0,0)')
 shot('builder')
 pg.click('#sw-review')
 assert not pg.locator('#sw-feedback').is_hidden()
 pg.click('#sw-undo')
 pg.click('#sw-review')
 expect(pg.locator('#sw-publish')).to_be_disabled()
 pg.check('#sw-approve')
 pg.click('#sw-publish')
 pg.wait_for_selector('.sw-stage.live')
 expect(pg.locator('#sw-progress')).to_have_js_property('value',1,timeout=22000)
 shot('live')
 pg.click('#sw-investigations')
 revisions=pg.locator('.sw-dialog .sw-diff section')
 expect(revisions).to_have_count(2)
 expect(revisions.first).to_contain_text('交接已过期')
 revisions.last.get_by_text('查看当时依据',exact=True).click()
 expect(revisions.last.locator('div p')).to_have_count(1)
 expect(revisions.last.locator('div p')).to_contain_text('缺少接收原件')
 revisions.last.locator('input[type=datetime-local]').fill('2000-01-01T12:00:00')
 revisions.last.get_by_text('按有效时点复核',exact=True).click()
 expect(revisions.last).to_contain_text('该时点未保留可确认的调查决定')
 revisions.first.get_by_text('查看当时依据',exact=True).click()
 expect(revisions.first.locator('div p')).to_have_count(2)
 revisions.first.locator('input[type=datetime-local]').fill('2090-01-01T12:00:00')
 revisions.first.get_by_text('按有效时点复核',exact=True).click()
 expect(revisions.first).to_contain_text('知识水位')
 expect(revisions.first.locator('div p').last).to_contain_text('交接已过期')
 assert 'synthetic-private' not in pg.inner_text('.sw-dialog')
 pg.keyboard.press('Escape')
 pg.click('#sw-read-history')
 expect(pg.locator('.sw-dialog .sw-diff')).to_contain_text('暂无已保存记录')
 pg.keyboard.press('Escape')
 path=pg.locator('.sw-inventory .sw-service code').first.inner_text().split()[1]
 assert path.startswith('/') and not path.startswith('//')
 assert pg.request.get(probe+path,max_redirects=0).status==200
 pg.click('#sw-read-history')
 expect(pg.locator('.sw-dialog')).to_contain_text('累计保存 1')
 expect(pg.locator('.sw-dialog .sw-diff section')).to_contain_text('已写出，接收未知')
 expect(pg.locator('.sw-dialog .sw-diff section')).to_contain_text('receipt_unknown')
 pg.keyboard.press('Escape')
 pg.click('#sw-value')
 pg.select_option('#sw-days','1')
 pg.keyboard.press('Escape')
 pg.click('#sw-validation')
 pg.select_option('#sw-protocol','ssh')
 sample=dict(Time='2026-01-01T12:00:00Z',Action='skip',Package='github.com/Coff0xc/sahara/internal/terminal',Test='TestSSHParamikoLoopback')
 pg.set_input_files('#sw-proof-file',dict(name='fixture.jsonl',mimeType='application/json',buffer=json.dumps(sample).encode()))
 pg.select_option('#sw-result','0')
 expect(pg.locator('#sw-outcome')).to_have_value('unknown')
 expect(pg.locator('.sw-dialog input[pattern="[0-9a-f]{64}"]')).to_have_value(re.compile('^[0-9a-f]{64}$'))
 pg.select_option('#sw-mode','exec')
 pg.fill('#sw-replay-session',training_session)
 pg.fill('#sw-authorization','training')
 pg.click('#sw-read-replay')
 pg.select_option('#sw-replay-result','0')
 expect(pg.locator('#sw-evidence-task')).to_have_value('pwd')
 expect(pg.locator('#sw-evidence-exit_code')).to_have_value('0')
 assert len(pg.input_value('#sw-evidence-state_sha256'))==64
 pg.fill('#sw-client','training-fixture')
 with pg.expect_response(lambda response: response.request.method=='PUT' and response.url.endswith('/api/v1/swarm')) as submitted:
  pg.click('#sw-record')
 assert submitted.value.status==200, submitted.value.text()
 recorded=submitted.value.json()
 assert recorded["replay_event"] and recorded["outcome"]=="unknown" and "/srv" not in submitted.value.text()
 pg.wait_for_selector('.sw-dialog details')
 pg.select_option('#sw-mode','pool')
 expect(pg.locator('#sw-evidence-cleanup')).to_have_value('unknown')
 pg.keyboard.press('Escape')
 pg.click('#sw-edit')
 pg.click('#sw-versions')
 pg.locator('.sw-dialog .sw-diff section').first.locator('button').click()
 pg.check('#sw-require-purchase')
 pg.click('#sw-review')
 pg.select_option('#sw-scope','edge-01')
 pg.check('#sw-approve')
 pg.click('#sw-publish')
 pg.wait_for_selector('#sw-promote')
 expect(pg.locator('#sw-progress')).to_have_js_property('value',1,timeout=22000)
 expect(pg.locator('#sw-promote')).to_be_disabled()
 pg.click('#sw-purchase-journal')
 expect(pg.locator('.sw-dialog')).to_contain_text("当前没有可读取的动态采购单")
 pg.keyboard.press('Escape')
 pg.click('#sw-rollback')
 pg.check('#sw-approve')
 pg.click('#sw-publish')
 expect(pg.locator('#sw-trial')).to_be_hidden()
 expect(pg.locator('#sw-progress')).to_have_js_property('value',1,timeout=22000)
 assert pg.locator('.sw-inventory .sw-service').count()==6
 pg.click('#console-language')
 pg.set_viewport_size(dict(width=375,height=812))
 expect(pg.locator('.sw-hub')).to_be_in_viewport()
 shot('mobile')
 pg.click('#sw-edit')
 assert pg.locator('.sw-inventory .sw-service').count()==6
 pg.click('#sw-remove')
 pg.click('#sw-review')
 pg.check('#sw-approve')
 pg.click('#sw-publish')
 pg.wait_for_selector('.sw-stage.live')
 pg.click('#sw-previous')
 assert pg.locator('.sw-inventory .sw-service').count()==6
 pg.click('#home')
 pg.wait_for_selector('#overview-panel')
 shot('mobile-overview-en')
 if str(out)!="-":
  pg.set_viewport_size(dict(width=1440,height=900))
  pages={}
  for tab in pg.locator('.nav-button:enabled:visible').evaluate_all("bs=>bs.map(b=>b.dataset.tab)"):
   pg.click('[data-tab="'+tab+'"]')
   pg.wait_for_selector('#'+tab+'-panel')
   pg.wait_for_timeout(170)
   assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),tab
   pages[tab]=pg.locator('#'+tab+'-panel').inner_text()
  (out/'ui-labels.json').write_text(json.dumps(pages,ensure_ascii=False),encoding="utf-8")
 pg.click('#console-language')
 expect(pg.locator('[data-tab=overview] span')).to_have_text("总览")
 pg.click('#console-language')
 pg.reload()
 pg.wait_for_selector('#token:enabled')
 expect(pg.locator('#login-form h1')).to_have_text('Sign in')
 assert not pg.input_value('#token')
 assert not errors,errors
 b.close()
`
