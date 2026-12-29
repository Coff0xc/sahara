package control

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestConsoleViews(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	output := os.Getenv("SAHARA_CAPTURE")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to check the responsive console")
	}
	if output == "" {
		output = "-"
	}
	f := newControlFixture(t)
	// Use the same local observations as the search, alert and case fixtures.
	// Exercise non-empty charts and rows without relying on an existing site.
	queueCase(t, f)
	for i, key := range []string{"c", "d", "e"} {
		for range i + 1 {
			insertSyntheticSearchEvent(t, f, strings.Repeat(key, 64))
		}
	}
	sourceRuleIngest(t, f, "http", "192.0.2.15")
	sourceRuleIngest(t, f, "ssh", "192.0.2.16")
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, consoleViews, []string{hub.URL, f.admin, output})
}

const consoleViews = `
import os
from pathlib import Path
from playwright.sync_api import expect, sync_playwright
url,admin,out=input(),input(),Path(input())
if str(out)!="-": out.mkdir(parents=True,exist_ok=True)
errors=[]
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 for w,h in [(1440,900),(375,812),(390,844),(768,1024),(1366,768),(1920,1080)]:
  pg=b.new_page(viewport=dict(width=w,height=h),has_touch=w<1000,reduced_motion='reduce')
  pg.set_default_timeout(5000)
  pg.on('pageerror',lambda e:errors.append(str(e)))
  pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
  pg.goto(url)
  pg.locator('#token:enabled').wait_for()
  def capture(name):
   pg.evaluate('window.scrollTo(0,0)')
   if str(out)!="-": pg.screenshot(path=out/f'{w}-{name}.jpg',quality=82,full_page=True,animations='disabled')
   if pg.evaluate('document.documentElement.scrollWidth>innerWidth'): errors.append((w,name,pg.evaluate('document.documentElement.scrollWidth')))
  capture('login')
  if w==1440:
   assert pg.locator('html.motion-off').count()
   pg.click('#motion')
   pg.focus('#token')
   expect(pg.locator('.landscape')).not_to_have_css("transform","none")
   pg.click('#motion')
   assert pg.locator('html.motion-off').count()
  if w==1366: pg.emulate_media(reduced_motion="no-preference")
  pg.fill('#token',admin)
  pg.click('#login-form button')
  pg.wait_for_selector('#workspace')
  assert pg.locator('#workspace-groups').evaluate("el=>el.scrollWidth<=el.clientWidth+1")
  pg.wait_for_selector('#task-line[aria-busy=true]',state='detached')
  if str(out)!="-": pg.screenshot(path=out/f'{w}-dashboard.png',animations='disabled')
  if w==1366:
   # Pause a real export in the browser. It must show indeterminate activity,
   # keep the button's dimensions, and unwind on failure as well as success.
   blocked=[]
   pg.route("**/api/v1/events/export?*",lambda r:blocked.append(r),times=1)
   width=pg.locator('#export').bounding_box()['width']
   pg.click('#export')
   pg.wait_for_selector('#export:disabled[aria-busy=true]')
   expect(pg.locator('#task-line')).to_have_css("opacity","1")
   assert pg.locator('#export').bounding_box()['width']==width
   assert pg.locator('#task-line').evaluate("el=>getComputedStyle(el,'::before').animationName==='working'")
   pg.click('#workspace-motion')
   assert pg.locator('html.motion-off').count()
   assert pg.locator('#task-line').evaluate("el=>getComputedStyle(el,'::before').animationName==='none'")
   pg.click('#workspace-motion')
   blocked[0].fulfill(status=500,body='{}',content_type='application/json')
   pg.wait_for_selector('#notice.error')
   assert pg.locator('#export:enabled:not([aria-busy])').count()
   assert not pg.locator('#task-line[aria-busy=true]').count()
   with pg.expect_download():
    pg.click('#export')
   pg.wait_for_selector('#notice.success')
   assert pg.locator('#export:enabled:not([aria-busy])').count()
   assert not pg.locator('#task-line[aria-busy=true]').count()
   pg.click('#home')
  pg.focus('#workspace-search')
  pg.keyboard.press('Control+k')
  pg.wait_for_selector('#workspace-search-dialog[open]')
  pg.keyboard.press('Escape')
  assert pg.locator('#workspace-search:focus').count()
  pg.wait_for_selector('#activity rect',state="attached")
  pg.locator('#activity-range').select_option('6')
  assert pg.locator('#activity rect').count()==6
  pg.locator('#activity-range').select_option('24')
  assert pg.locator('#activity rect.peak').count() > 0
  assert pg.locator('#stage-chart circle[class]').count() > 0
  assert pg.locator('#stage-count').inner_text() == pg.locator('#sessions-count').inner_text()
  pg.click('#funnel .observed')
  assert pg.locator('#stage-count').inner_text().endswith('%')
  assert pg.locator('#funnel .observed[aria-pressed=true]').count()
  pg.click('#funnel .observed')
  assert pg.locator('#stage-count').inner_text() == pg.locator('#sessions-count').inner_text()
  assert pg.locator('.scale span').evaluate_all("ticks=>ticks.every(t=>t.clientHeight<=12)")
  if w in (375,1440):
   pg.hover('#activity')
   pg.wait_for_selector('#hour-detail')
   pg.focus('#activity')
   pg.keyboard.press('End')
   assert pg.locator('#activity .picked').count()==1
   pg.click('#hour-open')
   pg.wait_for_selector('#search-from')
   assert pg.input_value('#search-from') and pg.input_value('#search-until')
   pg.click('#home')
   pg.wait_for_selector('#overview-panel')
   pg.click('#recent-filter button:has-text("SSH")')
   assert pg.locator('#recent-rows tr').count()>0
   assert all(x=="SSH" for x in pg.locator('#recent-rows tr td:nth-child(3)').all_text_contents())
   pg.locator('#recent-filter button').first.click()
   for dest in ('sessions','event-search','alerts','aidecoy'):
    pg.click(f'[data-jump="{dest}"]')
    pg.wait_for_selector(f'#{dest}-panel')
    if dest == 'alerts':
     pg.wait_for_selector('#alert-rows tr')
     assert pg.input_value('#alert-filter') == 'open'
     assert pg.input_value('#alert-source-filter') == 'all'
     assert pg.locator('#alert-rows tr').count() == int(pg.locator('#alerts-open-count').text_content())
    if dest == 'sessions' and w == 375:
     expect(pg.locator('#session-preview')).to_be_visible()
     pg.fill('#session-query','no-such-peer')
     expect(pg.locator('#session-query-empty')).to_be_visible()
     pg.fill('#session-query','')
     pg.press('#session-query','ArrowDown')
     expect(pg.locator('#session-rows button').first).to_be_focused()
     pg.locator('#session-rows button').first.click()
     pg.wait_for_selector('#back-to-sessions')
     pg.click('#back-to-sessions')
     assert pg.locator('#session-rows .selected button:focus').count()
    pg.click('#home')
    pg.wait_for_selector('#overview-panel')
   pg.click('#workspace-search')
   pg.fill('#workspace-query','aidecoy')
   with pg.expect_response(lambda r:r.url.endswith('/api/v1/ai-decoy')):
    pg.press('#workspace-query','Enter')
   pg.wait_for_selector('#aidecoy-panel')
  if w < 1000:
   pg.click('#workspace-groups button[aria-controls="nav-ai-trials"]')
  else:
   pg.click('#collapse')
   pg.click('[data-tab="ai-trials"]')
   pg.click('#collapse')
  pg.wait_for_selector('#ai-trials-panel')
  pg.wait_for_selector('#trial-catalog tbody tr')
  if str(out)!="-":
   timing=pg.locator('#trial-catalog input[type=search]').evaluate("""el=>{
    const times=[];
    for(let i=0;i<30;i++) {
     el.value=['订单','tickets',''][i%3];
     const start=performance.now();
     el.dispatchEvent(new Event('input'));
     const n=document.querySelectorAll('#trial-catalog tbody tr').length;
     if (!n || n>8) throw new Error("catalog page size "+n);
     el.getBoundingClientRect();
     times.push(performance.now()-start);
    }
    return times;
   }""")
   (out/f'{w}-catalog-ms.txt').write_text(' '.join(map(str,timing)))
  for tab in pg.locator('.nav-button:enabled:visible').evaluate_all('items=>items.map(i=>i.dataset.tab)'):
   btn=pg.locator('[data-tab="'+tab+'"]')
   if w<1000: btn.tap()
   else: btn.click()
   pg.locator('#'+tab+'-panel').wait_for()
   pg.wait_for_timeout(115)
   capture(tab)
   assert btn.evaluate("""b=>{
    const r=b.getBoundingClientRect(), parent=b.closest('.page-deck').getBoundingClientRect()
    return b.matches('.active') && r.left>=parent.left-1 && r.right<=parent.right+1
   }"""), (w,tab,btn.bounding_box())
  pg.close()
 b.close()
assert not errors,errors
`
