package control

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
)

// This test deliberately intercepts the overview response. Signing and scope
// enforcement are covered by the server tests. The login and page are real.
func TestEnterpriseOverviewBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for the regional overview console")
	}
	f, policy := policyFixture(t)
	for i, grant := range policy.Grants {
		if grant.Role == operator.Auditor {
			policy.Grants[i].Permissions = []enterprise.Permission{scopedPermission(overviewRoute)}
		}
	}
	installSitePolicy(t, f, policy)
	viewer := provisionTestOperator(t, f, operator.Auditor)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,password,key=input(),input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1366,height=900))
 pg.set_default_timeout(6000)
 errors=[]; calls=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 def totals(c,m,s,x,r,n):
  return dict(current=c,missing=m,stale=s,conflict=x,requests=r,rejected=n)
 def snapshot(tenant,level,counts,worst,regions):
  return {"tenant_id":tenant,"level":level,"from":"2026-01-01T00:00:00Z","until":"2026-01-02T00:00:00Z","totals":counts,"worst_region":worst,"regions":regions}
 hq=snapshot("alpha","headquarters",totals(3,1,1,1,200,2),"asia",[
  dict(region_id="asia",totals=totals(1,1,1,1,1,1),sites=[dict(site_id="excluded-site",status="current")]),
  dict(region_id="eu",totals=totals(1,0,0,0,198,1)),dict(region_id="us",totals=totals(1,0,0,0,1,0))])
 detail=totals(1,1,1,1,1,1)
 region=snapshot("alpha","region",detail,"asia",[dict(region_id="asia",totals=detail,sites=[
  dict(site_id="active",status="current",heartbeat="2026-01-01T13:00:00Z",actual_revision=8,target_revision=9,registered=4,healthy=3,queue_age_seconds=0,requests=1,rejected=1),
  dict(site_id="old",status="stale",requests=8472,rejected=1324,actual_revision=777),
  dict(site_id="lost",status="missing"),dict(site_id="review",status="conflict",healthy=288,registered=300)])])
 empty=totals(0,1,0,0,None,None)
 missing=snapshot("beta","site",empty,None,[dict(region_id="west",totals=empty,sites=[dict(site_id="not-reported",status="missing")])])
 replies=[hq,region,None,missing]
 def intercept(route):
  r=route.request
  if not r.url.startswith(url+"/"): return route.abort()
  if r.url.endswith("/enterprise/overview"):
   calls.append(r.method)
   response=replies.pop(0)
   if response is None:return route.fulfill(status=403,json={"detail":{"code":"enterprise_scope_denied"}})
   return route.fulfill(json=response)
  return route.continue_()
 pg.route("**/*",intercept)
 pg.goto(url)
 def login():
  pg.fill("#token",key)
  pg.fill("#operator-password",password)
  pg.click("#login-form button")
  expect(pg.locator("#regional-overview")).to_be_visible()
 login()
 numbers=pg.locator("#regional-totals")
 panels=pg.locator("#regional-details details")
 expect(numbers).to_contain_text("2 / 200 · 1%")
 expect(numbers).to_contain_text("asia · 1 / 1 · 100%")
 expect(numbers).to_contain_text("3 / 6")
 expect(panels).to_have_count(3)
 panels.first.locator("summary").click()
 expect(panels.first).to_contain_text("总部仅接收")
 assert "excluded-site" not in pg.locator("#regional-overview").text_content()
 expect(pg.locator("#placement-panel")).to_be_hidden()
 pg.click("#console-language")
 expect(pg.locator("#regional-title")).to_have_text("Regional operations")
 expect(panels.first.locator("p").last).to_be_visible()
 expect(panels.first).to_contain_text("Headquarters")
 pg.click("#regional-refresh")
 expect(panels).to_have_count(1)
 panels.first.locator("summary").click()
 rows=pg.locator("#regional-details tbody tr")
 expect(rows).to_have_count(4)
 for text in ["8 / 9","3 / 4 · 75%","0 s","2026-01-01T13:00:00Z"]:
  expect(rows.first).to_contain_text(text)
 for i,status in enumerate(["Stale","Missing","Conflict under review"],start=1):
  expect(rows.nth(i)).to_contain_text(status)
  assert rows.nth(i).locator("td").all_text_contents()[2:]==["Unknown"]*5
 for width in [375,768,1366]:
  pg.set_viewport_size(dict(width=width,height=900))
  assert pg.evaluate("document.documentElement.scrollWidth <= innerWidth+1"),width
 pg.click("#regional-refresh")
 expect(pg.locator("#regional-feedback")).to_contain_text("Totals unavailable")
 expect(pg.locator("#regional-window")).to_be_empty()
 expect(numbers).to_be_empty()
 expect(panels).to_have_count(0)
 pg.click("#console-language")
 expect(pg.locator("#regional-feedback")).to_contain_text("汇总暂不可用")
 pg.click("#logout")
 expect(pg.locator("#regional-feedback")).to_be_empty()
 login()
 expect(pg.locator("#regional-window")).to_contain_text("beta")
 expect(numbers).to_contain_text("未知")
 assert "%" not in numbers.inner_text() and "alpha" not in pg.locator("#regional-overview").text_content()
 pg.click("#logout")
 expect(numbers).to_be_empty()
 assert calls==["GET"]*4 and not errors,(calls,errors)
 b.close()
`, []string{site.URL, testOperatorPass, viewer})
}
