package control

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
)

func TestEnterpriseInventoryBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for the inventory console")
	}
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.EnterpriseSite = "tenant-a/asia/site-a/local" })
	if err := f.server.commitSwarm(t.Context(), swarmChange{Cards: []swarmCard{{Node: "edge-01", Generation: 1, Services: []string{"wiki"}}}}); err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os,json
from playwright.sync_api import sync_playwright,expect
url,token=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1366,height=900))
 pg.set_default_timeout(6000)
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 errors=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 pg.goto(url)
 pg.fill("#token",token)
 pg.click("#login-form button")
 pg.wait_for_selector("#workspace")
 pg.click("[data-tab=nodes]")
 root=pg.locator("#enterprise-directory")
 root.locator(":scope > summary").click()
 field=root.locator("[data-node='edge-01']")
 expect(field).to_be_visible()
 field.fill("office")
 pg.select_option("#directory-rows [data-service=wiki]","public")
 pg.fill("#directory-approval","lab-approval")
 pg.click("#directory-preview")
 expect(pg.locator("#directory-diff")).to_contain_text("office")
 field.fill("dmz")
 expect(pg.locator("#directory-apply")).to_be_disabled()
 pg.click("#directory-preview")
 pg.click("#directory-apply")
 expect(pg.locator("#directory-status")).to_contain_text("已保存版本 1")
 pg.click("#directory-reload")
 expect(pg.locator("#directory-edges tr")).to_have_count(1)
 expect(pg.locator("#directory-edges")).to_contain_text("对外")
 pg.select_option("#directory-filter",index=1)
 selected=pg.input_value("#directory-filter")
 for layer in ["dependencies","observations","placements"]:
  pg.select_option("#directory-layer",layer)
  expect(pg.locator("#directory-filter")).to_have_value(selected)
  expect(pg.locator("#directory-edges tr")).to_have_count(int(layer=="placements"))
 pg.click("#directory-plan summary")
 req=dict(format="sahara-placement-v1",source="synthetic",tenant_id="tenant-a",region_id="asia",site_id="site-a",owner_region="local",directory_revision=1,plan_revision=1,
  profile=dict(revision=1,approval_ref="approved",valid_from="2020-01-01T00:00:00Z",expires_at="2090-01-01T00:00:00Z",minimum_cpus=1,minimum_free_mib=1,
   positions=[dict(zone_id="dmz",position_id="slot",approval_ref="location",node_id="edge-01",generation=1,slots=4,services=["wiki","crm"],capabilities=["wiki","crm"])]),
  targets=[dict(asset_id="customer",zone_id="dmz",service="crm")],withdraw=[])
 def check():
  pg.set_input_files("#directory-profile",dict(name="profile.json",mimeType="application/json",buffer=json.dumps(req).encode()))
  pg.click("#directory-check")
 check()
 expect(pg.locator("#directory-report")).to_contain_text("计划摘要")
 expect(pg.locator("#directory-changes tr")).to_have_count(2)
 req["profile"]["positions"][0]["generation"]=2
 check()
 expect(pg.locator("#directory-report")).to_contain_text("预检受阻")
 expect(pg.locator("#directory-changes tr")).to_have_count(0)
 pg.click("#directory-plan summary")
 for lang in ["zh-CN","en"]:
  if lang=="en":
   pg.click("#console-language")
   expect(root.locator(":scope > summary")).to_contain_text("Site inventory")
   root.locator(":scope > summary").click()
  expect(field).to_have_value("dmz")
  for width in [375,768,1366]:
   pg.set_viewport_size(dict(width=width,height=900))
   expect(pg.locator("#directory-reload")).to_be_visible()
   assert pg.evaluate("document.documentElement.scrollWidth <= innerWidth+1"),(lang,width)
 pg.click("#logout")
 assert pg.locator("#directory-rows tr,#directory-edges tr,#directory-changes tr").count()==0
 assert pg.input_value("#directory-profile")==""
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin})
}
