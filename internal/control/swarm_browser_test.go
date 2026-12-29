package control

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"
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
	runOpsConsole(t, py, swarmBrowser, []string{site.URL, f.admin, out})
}

const swarmBrowser = `
import os, re, json
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
url,admin,out=input(),input(),Path(input())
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
 pg.fill('#sw-search','')
 pg.select_option('#sw-language','fr')
 pg.click('#sw-ai')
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
 pg.fill('#sw-prompt','政府、能源算力集群、Kubernetes 和 Docker 云资产')
 pg.fill('#sw-count','3')
 pg.fill('#sw-limit','18')
 pg.click('#sw-generate')
 assert pg.locator('.sw-card').count()==3
 assert pg.evaluate("""() => {
  const groups=["gov","energy","compute","k8s","docker","cloud"];
  const catalog=groups.flatMap(g=>Array.from({length:12},(_,i)=>({id:g+"-"+i,group:g,zh:g,en:g})));
  const p=swarmPlanner.plan("政府、能源算力集群、Kubernetes 和 Docker 云资产",catalog,[],3,18);
  return groups.every(g=>p.cards.some(c=>c.services.includes(g+"-0")));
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
