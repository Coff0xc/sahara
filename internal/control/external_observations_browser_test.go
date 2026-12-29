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
    form.locator('[name="format"]').select_option("cowrie-v1")
    sample=dict(batch,events=[dict(event_id=event,sequence=1,timestamp="2026-12-10T09:00:00Z",protocol="ssh",eventid="unknown")])
    def preview():
        form.locator('[name="file"]').set_input_files({"name":"cowrie.json","mimeType":"application/json","buffer":json.dumps(sample).encode()})
        with page.expect_response(lambda r:"preview=true" in r.url) as result:
            page.locator("#projection-check").click()
        return result.value.json()
    assert preview()["mapping"]["invalid_field"]=="eventid"
    sample["events"][0]["eventid"]="cowrie.session.connect"
    assert preview()["unknown"]==1
    form.locator('[name="format"]').select_option("")
    form.locator('[name="file"]').set_input_files({"name":"synthetic.json","mimeType":"application/json","buffer":json.dumps(batch).encode()})
    form.locator('[type="submit"]').click()
    expect(page.locator("#external-import-status")).to_contain_text("接纳成功")
    page.locator("#external-sources button").click()
    page.locator("#external-records button").click()
    expect(page.locator("#external-reference")).to_contain_text("批次摘要核对通过")
    expect(page.locator("#external-reference input")).to_have_value(__import__("re").compile(event))
    receiver=page.locator("#receiver-reconcile")
    stages={"receiver_sha256":"a"*64,"authorization_sha256":"b"*64,"as_of_ms":5000,
        "deadlines_ms":{"received":100,"queryable":200,"ticket":300,"signed":400},
        "records":[{"event_id":event,"stage":stage,"at_ms":1000+50*i,"proof_sha256":str(i+1)*64}
                   for i,stage in enumerate(["sent","received","queryable"])]}
    receiver.locator("input[type=file]").set_input_files({"name":"receipt.json","mimeType":"application/json","buffer":json.dumps(stages).encode()})
    receiver.locator("button").first.click()
    expect(receiver.locator("table").first.locator("tbody td").nth(5)).to_have_text("100")
    expect(receiver.locator("table").first.locator("tbody td").last).to_have_text("0.00%")
    early=dict(stages,as_of_ms=1020,records=stages['records'][:1])
    late=dict(stages,records=stages["records"][1:])
    receiver.locator("input[type=file]").set_input_files([{"name":str(i)+".json","mimeType":"application/json","buffer":json.dumps(data).encode()} for i,data in enumerate((late,early))])
    with page.expect_response(lambda r:"reconcile?series=true" in r.url) as verified:
        receiver.locator("button").first.click()
    assert verified.value.json()["files"]==2 and verified.value.json()["query_p95_ms"]==100
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.locator('[data-tab="overview"]').click()
    expect(page.locator("#external-reference")).to_be_empty()
    expect(receiver).to_be_empty()
    assert not errors,errors
    browser.close()
`
