package control

import (
	"github.com/Coff0xc/sahara/internal/operator"
	"net/http/httptest"
	"os"
	"testing"
)

func TestEnterprisePolicyBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for the regional access console")
	}
	f, _ := policyFixture(t)
	pushApprovalFixture(t, f)
	auditor := provisionTestOperator(t, f, operator.Auditor)
	approver := provisionTestOperator(t, f, operator.Approver)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os,json
from playwright.sync_api import sync_playwright,expect
url,password,auditor,approver,event=input(),input(),input(),input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1366,height=900))
 pg.set_default_timeout(6000)
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 errors=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 pg.on("response",lambda r:errors.append(r.url) if r.status>=400 else None)
 pg.goto(url)
 def login(actor):
  pg.fill("#token",actor)
  pg.fill("#operator-password",password)
  pg.click("#login-form button")
  expect(pg.locator("#enterprise-panel")).to_be_visible()
 login(auditor)
 expect(pg.locator("#enterprise-scope")).to_contain_text("tenant-a")
 expect(pg.locator("#enterprise-hold")).to_be_hidden()
 expect(pg.locator("[data-tab=audit]")).to_be_hidden()
 with pg.expect_download() as action:pg.click("#enterprise-export")
 data=json.loads(action.value.path().read_text("utf-8"))
 assert data["registered_nodes"]==1 and "edge-01" not in str(data)
 pg.click("#console-language")
 expect(pg.locator("#enterprise-counts")).to_contain_text("Registered nodes")
 for width in [375,768,1366]:
  pg.set_viewport_size(dict(width=width,height=900))
  assert pg.evaluate("document.documentElement.scrollWidth <= innerWidth+1"),width
 pg.click("#logout")
 expect(pg.locator("#enterprise-scope")).to_be_empty()
 login(approver)
 expect(pg.locator("#enterprise-summary")).to_be_hidden()
 pg.select_option("#enterprise-resource","agent")
 pg.fill("#enterprise-object",event)
 deadline=pg.evaluate("()=>{const d=new Date(Date.now()+3600000);return new Date(d.getTime()-d.getTimezoneOffset()*60000).toISOString().slice(0,16)}")
 pg.fill("#enterprise-until",deadline)
 pg.once("dialog",lambda d:d.accept())
 pg.click("#enterprise-hold button")
 expect(pg.locator("#enterprise-feedback")).to_contain_text("Hold recorded")
 expect(pg.locator("#enterprise-object")).to_have_value("")
 pg.click("#logout")
 assert not errors,errors
 b.close()
`, []string{site.URL, testOperatorPass, auditor, approver, testApprovalEvent})
}
