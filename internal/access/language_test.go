package access

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestEntryLanguageAsset(t *testing.T) {
	g, upstream := fixture(t)
	page := request(g, http.MethodGet, "/_access/login", nil)
	if !strings.Contains(page.Body.String(), `src="/_access/language.js"`) || !strings.Contains(page.Body.String(), `id="language"`) {
		t.Fatal("entry page missing language toggle")
	}
	asset := request(g, http.MethodGet, "/_access/language.js", nil)
	if asset.Code != http.StatusOK || !strings.HasPrefix(asset.Header().Get("Content-Type"), "text/javascript") || upstream.Load() != 0 {
		t.Fatal("expected a public, local language asset")
	}
	for _, word := range []string{"sahara", "蜜罐", "TRAP_", "/api/v1/", "honeypot"} {
		if strings.Contains(strings.ToLower(asset.Body.String()), strings.ToLower(word)) {
			t.Errorf("language asset disclosed %q", word)
		}
	}
}

func TestEntryLanguageBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to run Chrome checks")
	}
	g, _ := fixture(t)
	hub := httptest.NewServer(g.Handler())
	defer hub.Close()
	command := exec.CommandContext(t.Context(), python, "-c", entryLanguageBrowser, hub.URL)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("language browser: %v %s", err, out)
	}
}

const entryLanguageBrowser = `
import os, sys
from playwright.sync_api import expect, sync_playwright
base=sys.argv[1]
with sync_playwright() as p:
    browser=p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking", "--disable-sync", "--no-proxy-server",
              "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    try:
        page=browser.new_page(viewport=dict(width=320,height=740), service_workers="block")
        page.route("**/*",lambda r: r.continue_() if r.request.url.startswith(base+"/") else r.abort())
        page.set_default_timeout(5000)
        page.goto(base+"/_access/login")
        expect(page.locator("html")).to_have_attribute("lang","zh-CN")
        page.fill("#username","example")
        page.fill("#password","synthetic input")
        csrf=page.input_value("input[name=csrf]")
        page.click("#language")
        expect(page.locator("html")).to_have_attribute("lang","en")
        expect(page.locator("#entry-title")).to_have_text("Sign in")
        expect(page.locator("label[for=password]")).to_have_text("Password")
        assert page.input_value("input[name=csrf]")==csrf
        assert page.input_value("#username")=="example" and page.input_value("#password")=="synthetic input"
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
        assert page.evaluate("Object.keys(localStorage)")==["ui.language"]
        page.reload()
        expect(page.locator("#entry-title")).to_have_text("Sign in")
        page.click("#language")
        expect(page.locator("#entry-title")).to_have_text("访问验证")
    finally:
        browser.close()
`
