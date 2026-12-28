package control

import (
	"net/http/httptest"
	"os"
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
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, consoleViews, []string{hub.URL, f.admin, output})
}

const consoleViews = `
import os
from pathlib import Path
from playwright.sync_api import sync_playwright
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
   pg.hover('#login-form h1')
   pg.wait_for_function("document.querySelector('#login-form').style.getPropertyValue('--glint') !== ''")
   pg.click('#motion')
   assert pg.locator('html.motion-off').count()
  pg.fill('#token',admin)
  pg.click('#login-form button')
  pg.wait_for_selector('#workspace')
  assert pg.locator('#workspace-groups').evaluate("el=>el.scrollWidth<=el.clientWidth+1")
  pg.focus('#workspace-search')
  pg.keyboard.press('Control+k')
  pg.wait_for_selector('#workspace-search-dialog[open]')
  pg.keyboard.press('Escape')
  assert pg.locator('#workspace-search:focus').count()
  pg.wait_for_selector('#activity rect',state="attached")
  pg.locator('#activity-range').select_option('6')
  assert pg.locator('#activity rect').count()==6
  pg.locator('#activity-range').select_option('24')
  pg.click('#workspace-groups button[aria-controls="nav-ai-trials"]')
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
