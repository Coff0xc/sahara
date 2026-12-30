package control

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
)

func TestAITrialConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to exercise the trial console")
	}
	f := newControlFixture(t)
	// A locally observed real provider response reports an explicit zero
	// completion count while leaving prompt and total counts unknown.
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rank" {
			writeReviewAnalysis(w, "[1,0]", "0:other", map[string]int{"prompt_tokens": 2, "completion_tokens": 1, "total_tokens": 3})
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"message\":\"Maintenance in progress.\"}"}}],"usage":{"completion_tokens":0}}`)
	}))
	defer provider.Close()
	f.server.Config.ReviewURL, f.server.Config.ReviewModel = provider.URL+"/rank", "review-synthetic"
	events := []llm.ReviewEvent{{ID: "trial-audit-event", Created: 1}}
	if result, err := f.server.reviewAdvice(t.Context(), events, "http", nil, true, 1, 5); err != nil || result.Source != "model" || result.Analysis == nil || !result.Reserved || result.CallID == "" {
		t.Fatal("review provider fixture", result, err)
	}
	f.server.Config.LLMURL, f.server.Config.LLMModel, f.server.Config.LLMAllowHTTP = provider.URL, "synthetic", true
	f.server.Broker = llm.New(f.server.Config, f.server.Store)
	if result, err := f.server.Broker.Narrative(t.Context(), "audit-fixture", "http"); err != nil || result == "" {
		t.Fatal("provider fixture", result, err)
	}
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
    pick=page.locator("#trial-list input[type=checkbox]")
    expect(pick).to_have_count(1)
    pick.check()
    page.locator("#trial-score").click()
    pending=page.locator("#trial-scores")
    expect(pending).to_contain_text("未解决 200")
    pending.get_by_text("已登记未封存试次",exact=True).click()
    expect(pending.get_by_text("登记状态",exact=True)).to_be_visible()
    expect(pending.get_by_text("进行中",exact=True)).to_be_visible()
    pick.uncheck()
    expect(page.locator("#trial-audit")).to_contain_text("今日调用")
    reconciliation=page.locator("#trial-audit table").first
    expect(reconciliation.locator("tbody tr").first.locator("td").nth(0)).to_have_text("2")
    expect(reconciliation.locator("tbody tr").first.locator("td").nth(1)).to_have_text("2")
    expect(reconciliation.locator("tbody tr").first.locator("td").nth(2)).to_have_text("0")
    expect(page.locator("#trial-audit")).to_contain_text("审核与筛选今日调用 1 / 200")
    expect(page.locator("#trial-audit")).to_contain_text("审核与筛选成功有提供方交换回执 1")
    expect(page.locator("#trial-audit")).to_contain_text("历史成功缺完整交换回执 0")
    expect(page.locator("#trial-audit table").nth(1)).to_contain_text("已关联规则预约")
    expect(page.locator("#trial-audit table").nth(1).locator("tbody tr").first.locator("td").nth(2)).to_have_text("1")
    expect(page.locator("#trial-audit table").last.locator("tbody tr").nth(1)).to_contain_text("review_rank v1")
    audit_row=page.locator("#trial-audit table").last.locator("tbody tr").first
    expect(audit_row.locator("td").nth(6)).to_have_text("部分报告")
    expect(audit_row.locator("td").nth(7)).to_have_text("未知")
    expect(audit_row.locator("td").nth(8)).to_have_text("0")
    expect(audit_row.locator("td").nth(9)).to_have_text("未知")
    page.locator("#console-language").click()
    expect(page.locator("html")).to_have_attribute("lang","en")
    expect(page.locator("#trial-audit")).to_contain_text("Partially reported")
    expect(page.locator("#trial-audit")).to_contain_text("No outcome receipt observed")
    expect(page.locator("#trial-audit")).to_contain_text("Review and screening calls today")
    expect(page.locator("#trial-audit")).to_contain_text("Review and screening successes with provider exchange receipts")
    expect(page.locator("#trial-audit")).to_contain_text("Historical successes without complete exchange receipts")
    expect(page.locator("#trial-audit")).to_contain_text("Linked rule reservations")
    page.locator("#console-language").click()
    expect(page.locator("#trial-audit")).to_contain_text("部分报告")
    assert page.evaluate("Object.keys(localStorage).sort().join(',') === 'sahara.language,ui.language' && localStorage.getItem('ui.language') === 'zh-CN' && localStorage.getItem('sahara.language') === 'zh-CN' && !sessionStorage.length")
    page.evaluate("localStorage.removeItem('ui.language'); localStorage.removeItem('sahara.language')")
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
