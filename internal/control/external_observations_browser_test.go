package control

import (
	"net/http/httptest"
	"os"
	"testing"
)

func TestExternalObservationsConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to exercise the observation console")
	}
	f := newControlFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, externalConsole, []string{hub.URL, f.admin})
}

const externalConsole = `
import json,os
from playwright.sync_api import sync_playwright,expect
url,admin=input(),input()
source="a1000000-0000-4000-8000-000000000001"
authorization="a1000000-0000-4000-8000-000000000002"
event="a1000000-0000-4000-8000-000000000003"
batch={"schema_version":1,"source_id":source,"authorization_id":authorization,"first_sequence":1,"through_sequence":2,"events":[
    {"event_id":event,"sequence":1,"observed_at":"2026-12-10T09:00:00Z","protocol":"http","outcome":"success"}]}
with sync_playwright() as p:
    browser=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),downloads_path=os.environ["TEMP"],
        args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    page=browser.new_page(viewport={"width":390,"height":844})
    page.set_default_timeout(8000)
    errors=[]
    page.on("pageerror",lambda e: errors.append(str(e)))
    page.route("**/*",lambda r: r.continue_() if r.request.url.startswith(url+"/") else r.abort())
    page.goto(url)
    page.locator("#token").fill(admin)
    page.locator("#login-form button").click()
    page.locator('[data-tab="external-observations"]').click()
    form=page.locator("#external-import")
    expect(form).to_be_visible()
    form.locator('[name="source"]').fill(source)
    form.locator('[name="authorization"]').fill(authorization)
    form.locator('[name="approved"]').check()
    form.locator('[name="file"]').set_input_files({"name":"synthetic.json","mimeType":"application/json","buffer":json.dumps(batch).encode()})
    form.locator('[type="submit"]').click()
    expect(page.locator("#external-import-status")).to_contain_text("接纳成功")
    page.locator("#external-sources button").click()
    page.locator("#external-records button").click()
    expect(page.locator("#external-reference")).to_contain_text("批次摘要核对通过")
    expect(page.locator("#external-reference input")).to_have_value(__import__("re").compile(event))
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.locator('[data-tab="overview"]').click()
    expect(page.locator("#external-reference")).to_be_empty()
    assert not errors,errors
    browser.close()
`
