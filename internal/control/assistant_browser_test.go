package control

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAssistantBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON to check the local assistant")
	}
	f := newControlFixture(t)
	registeredRuntime(t, f, "http")
	for range 23 {
		insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	}
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	out := os.Getenv("SAHARA_CAPTURE")
	if out == "" {
		out = "-"
	}
	runOpsConsole(t, py, assistantBrowser, []string{site.URL, f.admin, out})
}

const assistantBrowser = `
import os
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
url,admin,out=input(),input(),Path(input())
if str(out)!="-":out.mkdir(parents=True,exist_ok=True)
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 pg=b.new_page(viewport=dict(width=1440,height=960))
 pg.set_default_timeout(6500)
 errors,unexpected=[],[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.on('console',lambda m:errors.append(m.text) if m.type=="error" and "NaN" in m.text else None)
 def isolate(r):
  req=r.request
  if not req.url.startswith(url+"/") or (req.method!="GET" and not(req.method=="POST" and req.url==url+"/api/v1/event-search")) or "/source-identity" in req.url or "/evidence" in req.url:
   unexpected.append(req.method+" "+req.url.split("?")[0])
   return r.abort()
  return r.continue_()
 pg.route("**/*",isolate)
 def shot(name):
  assert not errors,errors
  if str(out)!="-":pg.screenshot(path=out/('assistant-'+name+'.png'),animations="disabled")
  assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),name
  assert pg.locator("#assistant").evaluate("el=>el.scrollWidth<=el.clientWidth+1")
 def ask(q,expected):
  i=pg.locator(".ask-reply").count()
  pg.fill('#ask-input',q)
  pg.press('#ask-input','Enter')
  expect(pg.locator('.ask-reply')).to_have_count(i+1)
  msg=pg.locator('.ask-reply').last.inner_text()
  assert expected in msg,(q,msg,errors,unexpected)
 pg.goto(url)
 pg.fill('#token:enabled',admin)
 pg.click('#login-form button')
 pg.wait_for_selector('#workspace')
 pg.click('#ask-sahara')
 shot('welcome')
 pg.click('#ask-library')
 assert pg.locator('.ask-skill').count()==18
 assert pg.evaluate("async()=> (await Promise.all(assistantSkills.available().map(s=>assistantSkills.guide(s.id)))).every(t=>t.length>25)")
 shot('skills')
 pg.click('#ask-library')
 ask('帮我做一次全站巡检','普通事件')
 ask('哪些节点心跳异常','edge-01')
 ask('分析最新会话，有 Agent 参与吗','sensitive_path')
 ask('再查它的关联来源','匿名来源引用')
 shot('review')
 ask('有0day线索吗','不能证明')
 ask('核对当前会话的封禁范围','完整会话编号')
 ask('最近有哪些告警','优先级')
 ask('检索事件','本页核对')
 ask('最近 24 小时高风险 HTTP 事件','http · high')
 ask('分析最新会话，然后追踪它的关联来源','匿名来源引用')
 pg.fill('#ask-input','检索事件，然后核对节点心跳，然后追踪任务')
 pg.press('#ask-input','Enter')
 run=pg.locator('.ask-reply').last.locator('[data-kind="run-plan"]')
 expect(run).to_be_visible()
 with pg.expect_response(lambda r:r.url.endswith('/event-search') and r.request.method=='POST') as event:
  run.click()
 target=event.value.json()['items'][0]['session_id']
 pg.wait_for_function("id=>[...document.querySelectorAll('.ask-reply')].at(-1).innerText.includes(id)",arg=target)
 assert '/api/v1/sessions/'+target+'/analysis' in pg.evaluate("performance.getEntriesByType('resource').map(x=>new URL(x.name).pathname)")
 ask('查看回归测试','防御验证')
 ask('还有多少未分配的案件','未结案件')
 ask('校验审计链','校验通过')
 ask('检查积压','死信')
 ask('汇总最近 7 天的运营报告','本期与上期')
 ask('查看当前默认策略','中心默认')
 ask('把 edge-01 调成观察模式 1 小时','60 分钟')
 pg.locator('.ask-reply').last.locator('[data-kind=policy]').click()
 pg.wait_for_selector('#policy-form input[value=observe]:checked')
 expect(pg.locator('#ttl')).to_have_value('3600')
 expect(pg.locator('#policy-node')).to_have_value('edge-01')
 pg.click('#ask-sahara')
 ask('查看部署回执','新鲜回执')
 pg.click('#ask-new')
 ask('为金融和云资产规划三台节点共十八项服务','3 台节点')
 assert "链高度" not in pg.locator('.ask-reply').last.inner_text()
 ask('改成一台，用日语','语言 ja')
 shot('plan')
 pg.locator('.ask-reply').last.locator('[data-kind=stage]').last.click()
 pg.wait_for_selector('#sw-publish:disabled')
 pg.keyboard.press('Escape')
 assert pg.input_value('#sw-language')=='ja'
 assert '/finance/' in pg.inner_text('.sw-inventory') and '/cloud/' in pg.inner_text('.sw-inventory')
 assert '/web3/' not in pg.inner_text('.sw-inventory') and '/aiasset/' not in pg.inner_text('.sw-inventory')
 assert pg.locator('.sw-inventory .sw-service').count()==18
 pg.click('#console-language')
 pg.press('body','Alt+j')
 pg.wait_for_selector('#assistant[open]')
 pg.set_viewport_size(dict(width=375,height=812))
 ask('Check the current deployment status','Fresh receipts')
 ask('Plan 8 services on two nodes for K8s and Docker','2 nodes')
 shot('mobile')
 pg.click('#ask-new')
 ask('Show open alerts','Open alerts returned')
 ask('Analyze the latest session','sensitive_path')
 pg.fill('#ask-input','Find HTTP events in the last 24 hours then summarize it')
 pg.press('#ask-input','Enter')
 plan=pg.locator('.ask-reply').last.locator('[data-kind="run-plan"]')
 expect(plan).to_be_visible()
 with pg.expect_response(lambda r:r.url.endswith('/event-search') and r.request.post_data_json.get('cursor')) as page2:
  plan.click()
 assert page2.value.ok and page2.value.request.post_data_json["protocol"]=="http"
 assert len(page2.value.json()["items"])==3
 expect(pg.locator('.ask-reply').last).to_contain_text("Investigation summary")
 expect(pg.locator('.ask-reply').last).to_contain_text("Matches 23")
 pg.click('#ask-library')
 assert pg.evaluate("async()=> (await Promise.all(assistantSkills.available().map(s=>assistantSkills.guide(s.id)))).every(t=>t.length>25&&!/[一-龥]/.test(t))")
 pg.keyboard.press('Escape')
 assert not errors and not unexpected,(errors,unexpected)
 assert not pg.evaluate("Object.values(localStorage).join().includes('K8s')")
 pg.click('#logout')
 assert pg.inner_text('#ask-log')==''
 assert not errors,errors
 b.close()
`
