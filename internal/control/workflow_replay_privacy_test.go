package control

import (
	"net/http/httptest"
	"os"
	"testing"
)

func TestWorkflowReplayPrivacyBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the replay privacy test")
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
 pg.click("#wf-replay-inspect")
 panel=pg.locator("#workflow-replay")
 evidence=pg.locator("#wf-replay-events input")
 expect(panel).to_contain_text("Receipt traces to entry")
 evidence.nth(1).check()
 expect(panel).to_contain_text("After exclusion")
 pg.select_option("#workflow-language","zh")
 expect(panel).to_contain_text("假设排除后")
 expect(evidence.nth(1)).to_be_checked()
 pg.select_option("#workflow-language","en")
 expect(panel).to_contain_text("After exclusion")
 path=url+"/api/v1/sessions/*/workflow-replay"
 pg.route(path,lambda r:r.fulfill(status=409,json={"detail":{"code":"workflow_snapshot_changed"}}),times=1)
 pg.click("#wf-replay-reset")
 expect(pg.locator("#workflow-status")).to_contain_text("Evidence changed")
 expect(panel).to_be_empty()
 expect(pg.locator("#workflow-trace")).to_be_empty()
 pg.click("#workflow-reload")
 pg.click("#wf-replay-inspect")
 expect(panel).to_contain_text("Receipt traces to entry")
 # Stall JSON resolution after a real response has arrived. This covers
 # pending UI work even if the transport aborts requests on navigation.
 pg.evaluate("""() => {
   const parse = Response.prototype.json;
   Response.prototype.json = async function() {
     const data = await parse.call(this);
     if (this.url.endsWith('/workflow-replay') && data.scan) {
       await new Promise(resolve => { window.resumeScan = resolve; });
     }
     return data;
   };
 }""")
 for leave in ["back", "logout"]:
  pg.click("#wf-replay-scan")
  pg.wait_for_function("() => typeof window.resumeScan === 'function'")
  if leave == "back":
   pg.click("#workflow-back")
  else:
   # Exercise sign-out cleanup without the admin button's full page reload,
   # so the delayed callback runs in the same document.
   pg.evaluate("() => signOut()")
   expect(pg.locator("#login")).to_be_visible()
  expect(panel).to_be_empty()
  pg.evaluate("""() => {
    window.resumeScan();
    delete window.resumeScan;
    return new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)));
  }""")
  expect(panel).to_be_empty()
  expect(pg.locator("#workflow-trace")).to_be_empty()
  if leave=="back":
   pg.locator("#workflow-index article button").first.click()
   pg.click("#wf-replay-inspect")
   expect(panel).to_contain_text("Receipt traces to entry")
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin})
}
