package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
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

func TestAssistantModelBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON to exercise assistant model calls")
	}
	// Only the loopback provider is synthetic. Exercise the console, site
	// permissions, skill reads, shared call budget and audit together.
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Content string }
		}
		var req llm.AssistantRequest
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 ||
			json.Unmarshal([]byte(body.Messages[1].Content), &req) != nil {
			t.Error("unexpected assistant request")
			http.Error(w, "invalid", 400)
			return
		}
		steps := []string{"site-health", "node-status"}
		if strings.Contains(req.Question, "事件") {
			steps = []string{"event-search", "session-review", "source-correlation"}
		}
		result := map[string]any{"steps": steps}
		if strings.HasPrefix(req.Question, "Only site") {
			if req.Phase == "synthesize" {
				http.Error(w, "private gateway reply", http.StatusTooManyRequests)
				return
			}
			result["steps"] = []string{"site-health"}
		}
		if req.Phase == "synthesize" {
			answer := "请人工复核本轮读数。"
			if req.Language == "en" {
				answer = "Review the readings manually."
			}
			result = map[string]any{"answer": answer, "citations": req.Skills[:1]}
		}
		content, _ := json.Marshal(result)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{
			{"message": map[string]string{"content": string(content)}, "finish_reason": "stop"},
		}})
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL = provider.URL + "/chat"
		c.ReviewModel = "local/fixture"
		c.ReviewAlias = "assistant-local"
	})
	registeredRuntime(t, f, "http")
	insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	analyst := provisionTestOperator(t, f, operator.Analyst)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, assistantModelBrowser, []string{site.URL, f.admin, analyst, testOperatorPass})
}

const assistantModelBrowser = `
import os,re
from playwright.sync_api import sync_playwright,expect
url,admin,analyst,password=input(),input(),input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 pg=b.new_page(viewport=dict(width=1400,height=960))
 pg.set_default_timeout(9000)
 errors,requests,held=[],[],[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 def isolate(r):
  req=r.request
  path=req.url.split('?')[0]
  if not req.url.startswith(url+'/') or (req.method!='GET' and path not in [url+'/api/v1/'+s for s in ['assistant/reason','event-search','operator/session']]):
   errors.append(req.method+' '+path)
   return r.abort()
  if path.endswith('/assistant/reason'):
   requests.append(req.post_data_json)
  return r.continue_()
 pg.route('**/*',isolate)
 def login(key):
  pg.fill('#token:enabled',key)
  if key==analyst:pg.fill('#operator-password',password)
  pg.click('#login-form button')
  pg.wait_for_selector('#workspace')
  pg.click('#ask-sahara')
  expect(pg.locator('#ask-model-status')).to_contain_text('assistant-local')
  expect(pg.locator('#ask-mode')).to_have_value('ai')
 def send(q):
  pg.fill('#ask-input',q)
  pg.press('#ask-input','Enter')
 def ask(q,want):
  before=pg.locator('.ask-reply').count()
  send(q)
  expect(pg.locator('.ask-reply')).to_have_count(before+1)
  expect(pg.locator('.ask-reply').last).to_contain_text(want)
 pg.goto(url)
 login(admin)
 expect(pg.locator('#ask-model-status')).to_contain_text('11 项只读技能')
 expect(pg.locator('#ask-model-status')).to_contain_text('近期可用性未知')
 ask('检查本站和节点','请人工复核本轮读数')
 expect(pg.locator('#ask-model-status')).to_contain_text('近 5 分钟调用成功')
 assert [r['phase'] for r in requests]==['plan','synthesize']
 assert 'facts' not in requests[0] and requests[1]['skills']==['site-health','node-status']
 facts=requests[1]['facts']
 assert 'ready=' in facts[0]['summary'] and 'nodes=1' in facts[1]['summary']
 expect(pg.locator('.ask-provenance')).to_contain_text('未经服务端独立核验')
 expect(pg.locator('.ask-provenance')).to_contain_text('不是服务端原始证据')
 expect(pg.locator('.ask-fact summary').first).to_contain_text('引用 · 本轮页面汇总')
 expect(pg.locator('.ask-fact summary').last).to_contain_text('站内查询')
 pg.click('.ask-model-trace summary')
 ids=[line.split(' · ')[-1] for line in pg.inner_text('.ask-model-trace p').splitlines()]
 assert len(set(ids))==2
 pg.click('.ask-audit')
 for call in ids:expect(pg.locator('#model-access-audit')).to_contain_text(call)
 assert pg.url.endswith('#work/model-access')
 pg.click('#model-access-tasks [data-destination=assistant]')
 expect(pg.locator('#ask-model-status')).to_contain_text('assistant-local')
 pg.click('#console-language')
 pg.set_viewport_size(dict(width=375,height=812))
 expect(pg.locator('.ask-provenance')).to_contain_text('not original server evidence')
 ask('Review again','Review the readings manually.')
 assert requests[-2]['language']=='en' and 'Previous site-health ready=' in requests[-2]['question']
 assert requests[-1]['question']=='Review again'
 assert pg.locator('#assistant').evaluate('el=>el.scrollWidth<=el.clientWidth+1')
 ask('/site-health','Manual query')
 assert len(requests)==4
 # Delay an actual site read, switch chats and let the stale response arrive.
 pg.route('**/api/v1/nodes',lambda r:held.append(r),times=1)
 with pg.expect_request('**/api/v1/nodes'):
  send('Check again')
 pg.click('#ask-new')
 assert len(held)==1
 with pg.expect_response('**/api/v1/nodes'):
  held.pop().continue_()
 ask('Check status','Review the readings manually.')
 assert requests[-2]['question']=='Check status'
 assert [r['phase'] for r in requests[4:]]==['plan','plan','synthesize']
 pg.locator('#ask-history button').nth(1).click()
 expect(pg.locator('.ask-user').last).to_contain_text('Stopped.')
 expect(pg.locator('.ask-reply')).to_have_count(3)
 pg.route('**/api/v1/assistant/reason',lambda r:held.append(r),times=1)
 with pg.expect_request('**/api/v1/assistant/reason'):
  send('Check status')
 pg.click('#ask-send')
 expect(pg.locator('.ask-user').last).to_contain_text('Stopped.')
 held.pop().abort()
 expect(pg.locator('#ask-mode')).to_be_enabled()
 def invalid_source(r):
  if r.request.post_data_json['phase']=='plan':return r.fallback()
  res=r.fetch()
  data=res.json()
  assert data['fact_source']=='client_reported' and data['verified'] is False
  data['verified']=True
  r.fulfill(response=res,json=data)
 pg.route('**/api/v1/assistant/reason',invalid_source)
 ask('Review again','No AI assessment')
 assert not pg.locator('.ask-reply').last.locator('.ask-provenance').count()
 pg.unroute('**/api/v1/assistant/reason',invalid_source)
 n=len(requests)
 ask('Only site','Provider rejected')
 assert len(requests)==n+2
 last=pg.locator('.ask-reply').last
 expect(last.locator('.ask-fact[open]')).to_have_count(1)
 expect(last.locator('.ask-fact small')).to_contain_text('ready=')
 expect(last.locator('.ask-provenance')).to_have_count(0)
 expect(last).not_to_contain_text('private gateway reply')
 expect(pg.locator('#ask-model-status')).to_contain_text('Provider rejected')
 ask('Review the latest readings','Review the readings manually.')
 assert 'Previous site-health ready=' in requests[-2]['question']
 assert 'Previous node-status' not in requests[-2]['question']
 pg.set_viewport_size(dict(width=1400,height=960))
 pg.click('#console-language')
 pg.click('#logout')
 expect(pg.locator('#ask-log')).to_be_empty()
 login(analyst)
 ask('检索事件并核对来源','请人工复核本轮读数')
 assert 'site-health' not in requests[-2]['skills']
 assert requests[-1]['skills']==['event-search','session-review','source-correlation']
 for fact in requests[-1]['facts']:
  assert set(fact)=={'skill','summary'} and re.fullmatch(r'[a-z_]+=\d+( [a-z_]+=\d+)*',fact['summary'])
 assert not pg.locator('.ask-audit').count()
 assert not errors,errors
 b.close()
`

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
 pg.click('.nav-button[data-tab=assistant]')
 expect(pg.locator('#assistant-panel')).to_be_visible()
 assert pg.url.endswith('#work/assistant') and not pg.locator('dialog[open]').count()
 expect(pg.locator('#ask-mode')).to_have_value('ai')
 expect(pg.locator('#ask-model-status')).to_have_text('未配置本机模型')
 with pg.expect_response(lambda r:r.url.endswith('/api/v1/assistant/model')) as settings:
  pg.click('#ask-model-refresh')
 assert settings.value.json()['configured'] is False
 expect(pg.locator('#ask-model-refresh')).to_be_enabled()
 shot('welcome')
 ask('帮我做一次全站巡检','未生成 AI 研判')
 assert '未配置本机模型' in pg.locator('.ask-reply').last.inner_text()
 assert not pg.locator('.ask-sources,.ask-fact,.ask-model-trace').count()
 pg.select_option('#ask-mode','manual')
 pg.click('#ask-library')
 assert pg.locator('.ask-skill').count()==18
 assert pg.evaluate("async()=> (await Promise.all(assistantSkills.available().map(s=>assistantSkills.guide(s.id)))).every(t=>t.length>25)")
 shot('skills')
 pg.uncheck('[data-skill="site-health"]')
 assert pg.evaluate("""async()=>{
  const request=(method,params)=>assistantHarness.rpc({jsonrpc:'2.0',id:4,method,params});
  const list=await request('tools/list',{});
  const rejected=await Promise.all([
   request('tools/call',{name:'site-health'}),
   request('tools/call',{name:'node-status',arguments:{url:'invalid'}}),
   request('tools/call',{name:'operations-report',arguments:{days:91}}),
   request('tools/call',{name:'source-containment'}),
   request('tools/call',{name:'session-review',arguments:{target:'invalid'}}),
   request('tools/call',{name:'node-status',arguments:[]})
  ]);
  return list.id===4&&list.result.tools.length===9&&list.result.tools.every(x=>x.name!=='site-health'&&x.annotations.readOnlyHint)&&
   rejected.every(x=>x.error.code===-32602)&&(await request('exec',{})).error.code===-32601&&
   (await assistantHarness.rpc({})).error.code===-32600;
 }""")
 pg.click('#ask-library')
 ask('帮我做一次全站巡检','已停用')
 ask('/site-health','已停用')
 pg.click('#ask-library')
 pg.check('[data-skill="site-health"]')
 pg.click('#ask-settings')
 pg.uncheck('#ask-tools')
 assert pg.evaluate("async()=> (await assistantHarness.rpc({jsonrpc:'2.0',id:7,method:'tools/list'})).error.code===-32001")
 pg.check('#ask-tools')
 pg.fill('#ask-steps','1')
 pg.fill('#ask-requests','1')
 pg.click('[data-tool="case-queue"]')
 expect(pg.locator('.ask-reply').last).to_contain_text('预算已用完')
 assert pg.locator('.ask-reply').last.locator('.ask-sources p').text_content().count('/api/v1/case-queue')==1
 ask('分析最新会话，然后追踪它的关联来源','步骤上限')
 pg.click('#ask-settings')
 pg.fill('#ask-steps','5')
 pg.fill('#ask-requests','25')
 pg.fill('#ask-days','3')
 with pg.expect_request(lambda r:'/reports/operations?timezone=UTC&days=3' in r.url):
  pg.click('[data-tool="operations-report"]')
 expect(pg.locator('.ask-reply').last).to_contain_text('本期与上期')
 pg.click('#ask-new')
 pg.click('#ask-settings')
 pg.click('[data-tool="session-review"]')
 expect(pg.locator('.ask-reply').last).to_contain_text('sensitive_path')
 linked=pg.locator('#ask-status').inner_text().split()[-1]
 pg.click('#ask-settings')
 with pg.expect_request(lambda r:r.url.endswith('/sessions/'+linked+'/analysis')):
  pg.click('[data-tool="source-correlation"]')
 expect(pg.locator('.ask-reply').last).to_contain_text('匿名来源引用')
 assert linked not in pg.locator('.ask-reply').last.locator('.ask-sources').text_content()
 with pg.expect_response(lambda r:r.url.endswith('/event-search') and r.request.method=='POST') as first:
  ask('检索事件','本页核对')
 second=first.value.json()['items'][1]['session_id']
 with pg.expect_request(lambda r:r.url.endswith('/sessions/'+second+'/analysis')):
  ask('分析第二条',second)
 with pg.expect_request(lambda r:r.url.endswith('/event-search') and r.post_data_json.get('cursor')) as after:
  ask('下一页','本页核对')
 assert after.value.post_data_json['cursor']==first.value.json()['next_cursor']
 pg.click('#ask-new')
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
 pg.wait_for_selector('#assistant-panel:visible')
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
