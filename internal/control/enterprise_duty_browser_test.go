package control

import (
	"crypto/tls"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestEnterpriseDutyBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for the local shift handover console")
	}
	hub := httptest.NewUnstartedServer(nil)
	origin := "https://" + strings.Replace(hub.Listener.Addr().String(), "127.0.0.1", "localhost", 1)
	f, _, id, pair := dutyFixtureAt(t, origin)
	// Use the same local OIDC flow as the organization login browser test.
	// No existing operator token or passwords are passed to the browser.
	var config struct{ Issuer string }
	data, err := os.ReadFile(f.config.OperatorOIDCFile)
	if err != nil || json.Unmarshal(data, &config) != nil || config.Issuer == "" {
		t.Fatal("read local test provider")
	}
	hub.Config.Handler = f.server.Handler
	hub.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	hub.StartTLS()
	defer hub.Close()
	runOpsConsole(t, py, `
import os,re,uuid
from playwright.sync_api import sync_playwright,expect
origin,provider,case=input(),input(),input()
assert re.fullmatch(r"https://localhost:[0-9]{1,5}",origin)
assert re.fullmatch(r"https://127\.0\.0\.1:[0-9]{1,5}",provider)
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),args=[
   "--disable-background-networking","--disable-sync","--no-proxy-server",
   "--host-resolver-rules=MAP localhost 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 ctx=b.new_context(ignore_https_errors=True,service_workers="block",viewport=dict(width=1366,height=900))
 pg=ctx.new_page()
 pg.set_default_timeout(7000)
 errors,posts,dialogs=[],[],[]
 endpoint=origin+"/api/v1/enterprise/duty"
 def guard(route):
  req=route.request
  if not (req.url.startswith(origin+"/") or req.url.startswith(provider+"/authorize?")):
   errors.append("unexpected request")
   return route.abort()
  if req.url.startswith(endpoint) and req.method=="POST":
   assert req.url==endpoint
   posts.append(req.post_data_json)
  route.continue_()
 ctx.route("**/*",guard)
 pg.on("pageerror",lambda _:errors.append("script"))
 pg.on("response",lambda r:errors.append(r.status) if r.status>=400 else None)
 pg.goto(origin)
 pg.click("#sso-login")
 expect(pg.locator("#duty-title")).to_have_text("本地值班交接")
 cells=pg.locator("#duty-rows td")
 expect(cells).to_have_text([case,"未结","未分配","0","—","—"])
 expect(pg.locator("#duty-assignee option")).to_have_text(["请选择","test-analyst"])
 for name in ["prev","next"]:expect(pg.locator("#duty-"+name)).to_be_disabled()
 pg.select_option("#duty-case",case)
 pg.select_option("#duty-assignee","test-analyst")
 pg.select_option("#duty-task","verify")
 pg.fill("#duty-until","2020-01-01T12:00")
 pg.click("#duty-submit")
 expect(pg.locator("#duty-message")).to_contain_text("365")
 assert not posts
 deadline=pg.evaluate("()=>{const d=new Date(Date.now()+3600000);return new Date(d.getTime()-d.getTimezoneOffset()*60000).toISOString().slice(0,16)}")
 pg.fill("#duty-until",deadline)
 due=pg.evaluate("s=>new Date(s).getTime()/1000",deadline)
 utc=pg.evaluate("s=>new Date(s).toISOString().replace('.000Z','Z')",deadline)
 pg.once("dialog",lambda d:(dialogs.append(d.message),d.dismiss()))
 pg.click("#duty-submit")
 assert len(dialogs)==1 and case in dialogs[0] and "test-analyst" in dialogs[0] and not posts
 pg.click("#console-language")
 expect(pg.locator("#duty-title")).to_have_text("Local shift handover")
 expect(pg.locator("#duty-case")).to_have_value(case)
 expect(pg.locator("#duty-assignee")).to_have_value("test-analyst")
 pg.once("dialog",lambda d:(dialogs.append(d.message),d.accept()))
 pg.click("#duty-submit")
 expect(pg.locator("#duty-message")).to_contain_text("Handover recorded")
 expect(cells).to_have_text([case,"Open","test-analyst","1","Verify",utc])
 assert len(posts)==1 and "Confirm case handover?" in dialogs[1]
 body=posts[0]
 assert uuid.UUID(body.pop("operation_id")).version==4
 assert body==dict(case_id=case,assignee="test-analyst",task="verify",expected_version=0,due_at=due)
 expect(pg.locator("#duty-until")).to_have_value("")
 for width in [375,768,1366]:
  pg.set_viewport_size(dict(width=width,height=900))
  assert pg.evaluate("document.documentElement.scrollWidth <= innerWidth+1"),width
 pg.fill("#duty-until",deadline)
 pg.click("#logout")
 expect(pg.locator("#enterprise-duty")).to_be_hidden()
 for name in ["rows","page","message","case","assignee"]:expect(pg.locator("#duty-"+name)).to_be_empty()
 for name in ["task","until"]:expect(pg.locator("#duty-"+name)).to_have_value("")
 assert not errors,errors
 b.close()
`, []string{origin, config.Issuer, id})
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("duty audit", err)
	}
}
