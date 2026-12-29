package control

import (
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestEnterpriseReleaseBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for staged release tests")
	}
	for _, action := range []string{"rollback", "promote"} {
		t.Run(action, func(t *testing.T) {
			f, p := policyFixture(t)
			for i, g := range p.Grants {
				if g.Role == operator.Approver {
					p.Grants[i].Permissions = append(g.Permissions, scopedPermission(reviewPlacementRoute))
				}
			}
			p.Grants = append(p.Grants, enterprise.SiteGrant{Operator: "test-publisher", Role: operator.Publisher, Level: "site", Revision: 1, Permissions: []enterprise.Permission{scopedPermission(publishPlacementRoute)}})
			installSitePolicy(t, f, p)
			reviewer := provisionTestOperator(t, f, operator.Approver)
			publisher := provisionTestOperator(t, f, operator.Publisher)
			handler := f.server.Handler
			if action == "promote" {
				rt := registeredRuntime(t, f, "http")
				rt.WorkflowBuild = Version
				rt.SetListening(true)
				// Synchronize the actual lab sensor before sending the trial response.
				handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					f.server.Handler.ServeHTTP(w, r)
					if r.URL.Path != "/api/v1/enterprise/releases" {
						return
					}
					f.server.swarm.mu.RLock()
					active := f.server.swarm.trial != nil
					f.server.swarm.mu.RUnlock()
					if active {
						for range 2 {
							if err := rt.Synchronize(t.Context()); err != nil {
								t.Error(err)
								return
							}
						}
					}
				})
			}
			site := httptest.NewServer(handler)
			defer site.Close()
			runOpsConsole(t, py, `
import os,json,re
from playwright.sync_api import sync_playwright,expect
url,password,reviewer,publisher,action=[input() for i in range(5)]
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1366,height=900))
 pg.set_default_timeout(6000)
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 errors=[]; sent=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 pg.on("request",lambda r:sent.append(json.loads(r.post_data)["action"]) if "/enterprise/releases" in r.url else None)
 pg.goto(url)
 def login(actor):
  pg.fill("#token",actor)
  pg.fill("#operator-password",password)
  pg.click("#login-form button")
  expect(pg.locator("#placement-panel")).to_be_visible()
 def click(name,accept=True):
  pg.once("dialog",lambda d:d.accept() if accept else d.dismiss())
  pg.click("#placement-"+name)
 def upload(text):
  pg.set_input_files("#placement-file",dict(name="request.json",mimeType="application/json",buffer=text.encode()))
 req=json.dumps(dict(format="sahara-placement-v1",source="synthetic",tenant_id="tenant-a",region_id="asia",site_id="site-a",owner_region="local",directory_revision=1,plan_revision=0,
  profile=dict(revision=1,approval_ref="sample",valid_from="2020-01-01T00:00:00Z",expires_at="2090-01-01T00:00:00Z",minimum_cpus=1,minimum_free_mib=1,
   positions=[dict(zone_id="office",position_id="slot",approval_ref="location",node_id="edge-01",generation=1,slots=4,services=["wiki"],capabilities=["wiki"])]),
  targets=[dict(asset_id="docs",zone_id="office",service="wiki")],withdraw=[]))
 login(reviewer)
 expect(pg.locator("#placement-publisher")).to_be_hidden()
 upload('{"source":"synthetic",'+req[1:])
 assert not sent
 pg.click("#placement-preview")
 expect(pg.locator("#placement-message")).to_contain_text("重复键")
 expect(pg.locator("#placement-review")).to_be_disabled()
 upload(req)
 pg.click("#placement-preview")
 expect(pg.locator("#placement-scope")).to_contain_text("edge-01")
 expect(pg.locator("#placement-changes")).to_contain_text("wiki")
 click("review",False)
 assert sent==["preview","preview"],sent
 click("review")
 receipt=pg.locator("#placement-receipt")
 expect(receipt).to_contain_text("已批准")
 result=receipt.inner_text()
 rid=re.search(r"[0-9a-f-]{36}",result).group()
 digest=re.search(r"[0-9a-f]{64}",result).group()
 pg.click("#console-language")
 expect(receipt).to_contain_text("Approved")
 for width in [375,768,1366]:
  pg.set_viewport_size(dict(width=width,height=900))
  assert pg.evaluate("document.documentElement.scrollWidth <= innerWidth+1"),width
 pg.click("#logout")
 expect(receipt).to_be_empty()
 assert pg.input_value("#placement-file")==""
 login(publisher)
 expect(pg.locator("#placement-review")).to_be_hidden()
 expect(pg.locator("#placement-trial")).to_be_disabled()
 upload(req)
 pg.click("#placement-preview")
 expect(pg.locator("#placement-fingerprint")).to_contain_text(digest)
 pg.fill("#placement-id",rid)
 pg.fill("#placement-digest","0"*64)
 expect(pg.locator("#placement-trial")).to_be_disabled()
 pg.fill("#placement-digest",digest)
 click("trial",False)
 assert "trial" not in sent
 click("trial")
 expect(receipt).to_contain_text("Trial submitted")
 expect(receipt).to_contain_text(rid)
 if action=="rollback":
  pg.click("#placement-clear")
  expect(receipt).to_be_empty()
  expect(pg.locator("#placement-rollback")).to_be_disabled()
  pg.fill("#placement-id",rid)
  expect(pg.locator("#placement-rollback")).to_be_disabled()
  pg.fill("#placement-digest",digest)
 click(action,False)
 assert action not in sent
 click(action)
 expect(receipt).to_contain_text("Rolled back" if action=="rollback" else "Promoted")
 expect(receipt).to_contain_text("Revision 2")
 pg.click("#logout")
 assert pg.input_value("#placement-id")==pg.input_value("#placement-digest")==""
 expect(receipt).to_be_empty()
 assert sent==["preview","preview","review","preview","trial",action],sent
 assert not errors,errors
 b.close()
`, []string{site.URL, testOperatorPass, reviewer, publisher, action})
			f.server.swarm.mu.RLock()
			defer f.server.swarm.mu.RUnlock()
			if f.server.swarm.current.Revision != 2 || f.server.swarm.trial != nil || (len(f.server.swarm.current.Cards) > 0) != (action == "promote") {
				t.Fatal("release state")
			}
		})
	}
}
