package control

import (
	"net/http/httptest"
	"os"
	"testing"
)

func TestAITrialConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to exercise the trial console")
	}
	f := newControlFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, trialConsole, []string{hub.URL, f.admin})
}

const trialConsole = `
import json,os
from playwright.sync_api import sync_playwright,expect
url,admin=input(),input()
with sync_playwright() as p:
    browser=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"), downloads_path=os.environ["TEMP"],
        args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    page=browser.new_page(viewport={"width":390,"height":844})
    page.set_default_timeout(8000)
    errors=[]
    page.on("pageerror",lambda e: errors.append(str(e)))
    page.route("**/*",lambda r: r.continue_() if r.request.url.startswith(url+"/") else r.abort())
    page.goto(url)
    page.locator("#token").fill(admin)
    page.locator("#login-form button").click()
    page.locator('[data-tab="ai-trials"]').click()
    form=page.locator("#trial-register")
    expect(form).to_be_visible()
    options=form.locator("option")
    expect(options).to_have_count(200)
    catalog=page.locator("#trial-catalog")
    expect(catalog.locator("tbody tr")).to_have_count(8)
    catalog.get_by_text("下一页",exact=True).click()
    expect(catalog.locator(".page-controls")).to_contain_text("2 / 25")
    catalog.get_by_label("预期权限",exact=True).select_option("denied")
    catalog.get_by_label("检索合成任务").fill("read-ticket")
    expect(options).to_have_count(0)
    catalog.get_by_text("清除筛选").click()
    catalog.get_by_label("业务域").select_option("tickets")
    expect(options).to_have_count(25)
    catalog.get_by_label("检索合成任务").fill("读取工单")
    expect(options).to_have_count(1)
    form.locator("select").select_option("read-ticket")
    form.locator("[type=checkbox]").check()
    with page.expect_download() as saved:
        form.locator("button").click()
    data=json.loads(saved.value.path().read_text(encoding="utf-8"))
    assert data["capability_token"] and data["trial_id"]
    page.locator("#trial-list button").click()
    expect(page.locator("#trial-detail")).to_contain_text(data["trial_id"])
    expect(page.locator("#trial-audit")).to_contain_text("今日调用")
    page.locator("#trial-score").click()
    catalog=page.request.get(url+"/api/v1/ai-trials/catalog",headers={"Authorization":"Bearer "+admin}).json()
    expect(page.locator("#trial-scores")).to_contain_text("未解决 "+str(len(catalog["catalog"]["tasks"])*catalog["plan"]["repetitions"]))
    assert data["capability_token"] not in page.content()
    assert page.evaluate("!localStorage.length && !sessionStorage.length")
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.locator('[data-tab="overview"]').click()
    expect(page.locator("#trial-detail")).to_be_empty()
    assert not errors,errors
    browser.close()
`
