package control

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
)

func TestModelAccessBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for model workspace checks")
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"steps\":[\"site-health\"]}"}}]}`)
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/chat", "local-review"
	})
	automationRequest(t, f, "POST", "/api/v1/assistant/reason", f.admin, llm.AssistantRequest{
		Phase: "plan", Language: "en", Question: "Check site health", Skills: []string{"site-health"},
	}, 200)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, modelAccessConsole, []string{hub.URL, f.admin,
		provisionTestOperator(t, f, operator.Auditor), provisionTestOperator(t, f, operator.Analyst), testOperatorPass})
}

const modelAccessConsole = `
import os
from playwright.sync_api import expect, sync_playwright
url,admin,auditor,analyst,password = [input() for _ in range(5)]
with sync_playwright() as p:
    b = p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=[
        "--disable-background-networking","--disable-sync","--no-proxy-server",
        "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    errors=[]
    for key in (admin,auditor,analyst):
        seen=[]
        page=b.new_page(viewport={"width":375,"height":812},has_touch=True,reduced_motion="reduce")
        page.set_default_timeout(8000)
        page.on("pageerror",lambda e: errors.append(str(e)))
        page.on("request",lambda r:seen.append(r.url))
        page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
        page.goto(url+"/#work/model-access")
        page.fill("#token",key)
        if key!=admin: page.fill("#operator-password",password)
        page.click("#login-form button")
        page.wait_for_selector("#workspace")
        nav=page.locator('[data-tab="model-access"]')
        if key==analyst:
            expect(nav).to_be_hidden()
            expect(page.locator("#alerts-panel")).to_be_visible()
            page.click("#workspace-search")
            page.fill("#workspace-query","model-access")
            expect(page.locator(".workspace-result")).to_have_count(0)
            assert not any(s.endswith("/model-audit") for s in seen)
            page.close()
            continue
        status=page.locator("#model-access-status")
        expect(status).to_contain_text("已有交换回执")
        expect(status).to_contain_text("助手规划")
        expect(page.locator("#model-access-audit")).to_contain_text("assistant_plan")
        expect(page.locator("#model-access-panel :is(input,textarea)")).to_have_count(0)
        rules=page.locator('[data-destination="automation"]')
        if key==auditor:
            expect(rules).to_have_count(0)
            assert not any(s.endswith("/overview") for s in seen)
            page.close()
            continue
        expect(rules).to_be_visible()
        page.tap("#model-access-jump")
        expect(page.locator("#model-audit-title")).to_be_focused()
        page.tap('[data-destination="assistant"]')
        expect(page.locator("#assistant-panel")).to_be_visible()
        expect(status).to_be_empty()
        page.go_back()
        expect(status).to_contain_text("已有交换回执")
        rules.tap()
        expect(page.locator("#automation-panel")).to_be_visible()
        page.tap('#workspace-groups [aria-controls="nav-ai-trials"]')
        expect(page.locator("#trial-catalog tbody tr").first).to_be_visible()
        page.tap("#trial-model-access")
        expect(status).to_contain_text("已有交换回执")
        page.route("**/api/v1/assistant/model",lambda r:r.fulfill(json={"configured":True,"model":"different","skills":[]}),times=1)
        page.click("#refresh")
        expect(status).to_contain_text("最近一页未见")
        page.route("**/api/v1/assistant/model",lambda r:r.fulfill(json={"configured":False,"model":"","skills":[]}),times=1)
        page.click("#refresh")
        expect(status).to_contain_text("尚未配置")
        expect(page.locator("#model-access-setup ol")).to_be_visible()
        for width,height in [(375,812),(390,844),(768,1024),(1366,768),(1440,900),(1920,1080)]:
            page.set_viewport_size(dict(width=width,height=height))
            assert page.evaluate("document.documentElement.scrollWidth<=innerWidth")
            assert page.locator("#workspace-groups").evaluate("el=>el.scrollWidth<=el.clientWidth+1")
        page.click("#console-language")
        expect(status).to_contain_text("Not configured")
        page.click("#workspace-search")
        page.fill("#workspace-query","model setup")
        expect(page.locator(".workspace-result").first).to_contain_text("Model setup")
        page.keyboard.press("Escape")
        page.evaluate("signOut()")
        expect(page.locator("#model-access-audit")).to_be_empty()
        page.close()
    b.close()
    assert not errors,errors
`
