package control

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
)

func TestAITrialConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to exercise the trial console")
	}
	f := newControlFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, trialConsole, []string{hub.URL, f.admin, provisionTestOperator(t, f, operator.Auditor), testOperatorPass})
}

const trialConsole = `
import json,os
from playwright.sync_api import sync_playwright,expect
url,admin,reviewer,password=input(),input(),input(),input()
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
    expect(page.locator("#trial-scores table").nth(1).locator("tbody tr")).to_have_count(8)
    page.get_by_label("重复次数").fill("2")
    page.locator("#trial-plan-load").click()
    expect(page.locator("#trial-score")).to_be_enabled()
    page.locator("#trial-score").click()
    expect(page.locator("#trial-scores table").first.locator("tbody tr").first.locator("td").nth(1)).to_have_text("400")
    scores=page.locator("#trial-scores")
    scores.get_by_text("缺失配对",exact=True).click()
    expect(scores.get_by_text("缺失试次",exact=True)).to_be_visible()
    page.get_by_role("button",name="运行全部合成任务").click()
    expect(scores).to_contain_text("本地合成策略演练")
    expect(scores).to_contain_text("仅试验成功 2")
    scores.get_by_label("仅看分歧").check()
    expect(scores.get_by_role("button",name="read-ticket")).to_have_count(2)
    scores.get_by_role("button",name="read-ticket").first.click()
    expect(scores.get_by_text("合成证据摘要",exact=True)).to_have_count(2)
    expect(scores.get_by_role("button",name="核对回执")).to_have_count(0)
    with page.expect_download() as saved:
        scores.get_by_role("button",name="下载验收报告").click()
    acceptance=json.loads(saved.value.path().read_text(encoding="utf-8"))["acceptance"]
    assert len(acceptance["pairs"])==400 and acceptance["source"]=="local_synthetic"
    if destination:=os.getenv("SAHARA_ACCEPT_SYNTHETIC"):
        assert all(not row["trial_id"] and not row["report_sha256"] for row in acceptance["pairs"])
        with open(destination,"x",encoding="utf-8") as result:
            json.dump(acceptance,result,ensure_ascii=False,indent=2)
    assert data["capability_token"] not in page.content()
    assert page.evaluate("!localStorage.length && !sessionStorage.length")
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.locator('[data-tab="overview"]').click()
    expect(page.locator("#trial-detail")).to_be_empty()
    page.reload()
    page.locator("#token").fill(reviewer)
    page.locator("#operator-password").fill(password)
    page.locator("#login-form button").click()
    page.locator('[data-tab="ai-trials"]').click()
    page.locator("#trial-catalog summary").filter(has_text="独立保留集").click()
    packet={"frame_sha256":"1"*64,"blind_refs":["r1","r2"]}
    tools=page.locator("#trial-catalog details").filter(has_text="独立保留集")
    tools.get_by_label("独立保留集",exact=True).select_option("prepare")
    tools.locator('[type=file]').set_input_files({"name":"packet.json","mimeType":"application/json","buffer":json.dumps(packet).encode()})
    tools.get_by_role("button",name="提交",exact=True).click()
    tools.get_by_label("r1").select_option("allowed")
    tools.get_by_label("r2").select_option("unknown")
    with page.expect_download() as saved:
        tools.get_by_role("button",name="下载匿名选票").click()
    ballot=json.loads(saved.value.path().read_text(encoding="utf-8"))
    assert ballot["frame_sha256"]==packet["frame_sha256"] and ballot["action"]=="vote"
    assert len(ballot["ballots"][0]["salt"])==64 and ballot["ballots"][0]["votes"]==[{"ref":"r1","value":"allowed"},{"ref":"r2","value":"unknown"}]
    assert page.evaluate("!localStorage.length && !sessionStorage.length")
    assert not errors,errors
    browser.close()
`
