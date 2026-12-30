package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestScenarioWorkflowCatalogAndPreview(t *testing.T) {
	f := newControlFixture(t)
	publisher := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Publisher))
	other := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	const preview = "/api/v1/scenario-workflow-preview"
	const catalog = "/api/v1/scenario-workflow-releases"
	call := func(method, url, who string, input any, expected int, output any) string {
		t.Helper()
		r := f.request(t, method, url, who, input)
		if r.Code != expected {
			t.Fatalf("%s %s: want %d, got %d", method, url, expected, r.Code)
		}
		if expected == 200 && method == "GET" && r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("response cacheable")
		}
		if output != nil {
			if err := json.Unmarshal(r.Body.Bytes(), output); err != nil {
				t.Fatal(err)
			}
		}
		return r.Body.String()
	}
	call("POST", preview, other, nil, 403, nil)
	call("GET", catalog, other, nil, 403, nil)
	call("GET", catalog, f.node, nil, 401, nil)
	const templates = "/api/v1/scenario-templates"
	call("GET", templates, other, nil, 403, nil)
	call("GET", templates, f.node, nil, 401, nil)
	call("GET", templates+"?unknown=1", publisher, nil, 422, nil)
	var templateCatalog struct {
		Items      []scenarioTemplateEntry `json:"items"`
		Permission string                  `json:"permission"`
	}
	call("GET", templates, publisher, nil, 200, &templateCatalog)
	templatesWanted := []string{
		"artifact-search", "data-catalog", "device-handoff", "purchase-review", "shipment-review", "training-review",
		"stock-transfer", "returns-review", "invoice-match", "quality-release", "model-evaluation", "inference-capacity",
	}
	if len(templateCatalog.Items) != len(templatesWanted) || templateCatalog.Permission != "preview_only" {
		t.Fatalf("unexpected catalog: %+v", templateCatalog)
	}
	for i, item := range templateCatalog.Items {
		if item.Name != templatesWanted[i] || item.Version != 1 || len(item.Roles) != 3 || len(item.Tasks) != 3 || len(item.TasksEN) != 3 || item.LabelEN == "" {
			t.Fatalf("incomplete catalog entry: %+v", item)
		}
	}

	for _, query := range []string{"?limit=101", "?revision=3", "?offset=-1", "?scenario_id=a&revision=0", "?limit=1&limit=2", "?unknown=1"} {
		call("GET", catalog+query, publisher, nil, 422, nil)
	}
	for _, bad := range []any{map[string]any{}, map[string]any{"spec": map[string]string{"credentials": "unused"}}, map[string]any{"template": map[string]any{"name": "unsupported"}}} {
		call("POST", preview, publisher, bad, 422, nil)
	}
	for _, template := range templatesWanted {
		firstID := ""
		for rev := 1; rev <= 2; rev++ {
			var generated struct {
				ID         string          `json:"scenario_id"`
				Digest     string          `json:"workflow_sha256"`
				SpecDigest string          `json:"spec_sha256"`
				Spec       json.RawMessage `json:"spec"`
			}
			input := map[string]any{"template": syntheticScenarioTemplate{Name: template, Site: "demo", Language: "zh-CN", Revision: rev, Seed: 1, StartDate: time.Now().UTC().Format(time.DateOnly)}}
			raw := call("POST", preview, publisher, input, 200, &generated)
			if strings.Contains(raw, "sk-sahara-") || strings.Contains(raw, "credentials") || strings.Contains(raw, "artifacts") {
				t.Fatal("preview generated a bundle")
			}
			spec, err := scenario.DecodeSpec(generated.Spec)
			if err != nil || generated.Digest != scenario.WorkflowDigest(spec.Workflow) || spec.ID != generated.ID || spec.Revision != rev {
				t.Fatal("invalid preview", err)
			}
			if firstID == "" {
				firstID = spec.ID
			} else if firstID != spec.ID {
				t.Fatal("template changed identity across revisions")
			}
			if raw := call("POST", preview, f.admin, map[string]any{"spec": generated.Spec}, 200, nil); strings.Contains(raw, "placements\": [") || strings.Contains(raw, "project_name") {
				t.Fatal("reflected spec")
			}
			var before store.WorkflowCatalog
			call("GET", catalog+"?scenario_id="+spec.ID, publisher, nil, 200, &before)
			if before.Total != rev-1 {
				t.Fatal("preview wrote a release")
			}
			release := map[string]any{"spec": generated.Spec, "bundle_sha256": strings.Repeat("a", 64), "spec_sha256": generated.SpecDigest}
			changed := spec.Clone()
			changed.ProjectName = "Revised synthetic project"
			release["spec"] = changed
			call("POST", catalog, publisher, release, 409, nil)
			release["spec"] = generated.Spec
			release["spec_sha256"] = nil
			call("POST", catalog, publisher, release, 422, nil)
			release["spec_sha256"] = generated.SpecDigest
			call("POST", catalog, publisher, release, 200, nil)
			call("POST", catalog, publisher, release, 200, nil)
			release["bundle_sha256"] = strings.Repeat("b", 64)
			call("POST", catalog, publisher, release, 409, nil)
		}
		var result store.WorkflowCatalog
		if raw := call("GET", catalog+"?scenario_id="+firstID+"&limit=1", f.admin, nil, 200, &result); strings.Contains(raw, `"workflow":`) || result.Total != 2 || len(result.Items) != 1 || result.Items[0].Revision != 2 {
			t.Fatal("version listing")
		}
		call("GET", catalog+"?scenario_id="+firstID+"&offset=1&limit=1", publisher, nil, 200, &result)
		if result.Items[0].Revision != 1 {
			t.Fatal("pagination")
		}
		call("GET", catalog+"?scenario_id="+firstID+"&revision=1", publisher, nil, 200, &result)
		if result.Total != 1 || result.Items[0].BundleSHA256 != strings.Repeat("a", 64) {
			t.Fatal("lookup")
		}
	}
}

func TestScenarioTemplatePickerBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright")
	}
	f := newControlFixture(t)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, python, `
import os
from playwright.sync_api import sync_playwright, expect
url, key = input(), input()
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking", "--disable-sync", "--no-proxy-server",
              "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    page = browser.new_page(locale="zh-CN", viewport={"width": 390, "height": 850})
    page.set_default_timeout(7000)
    page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(url + "/") else r.abort())
    page.goto(url)
    page.fill("#token", key)
    page.click("#login-form button")
    page.click("[data-tab=scenarios]")
    page.click("#scenario-publish > summary")
    expect(page.locator("#scenario-source option")).to_have_count(13)
    for template, metric in [("invoice-match", "开账金额"), ("model-evaluation", "评测用例")]:
        page.select_option("#scenario-source", template)
        with page.expect_response("**/api/v1/scenario-workflow-preview") as pending:
            page.click("#scenario-preview-button")
        response = pending.value
        assert response.status == 200 and response.json()["calendar_input"]["template"] == template
        expect(page.locator("#scenario-projections article")).to_have_count(3)
        expect(page.locator("#scenario-projections")).to_contain_text(metric)
        assert page.locator("#scenario-preview").evaluate("e => e.scrollWidth <= e.clientWidth + 1")
    page.select_option("#scenario-source", "spec")
    expect(page.locator("#scenario-spec")).to_be_visible()
    expect(page.locator("#scenario-preview")).to_be_hidden()
    browser.close()
`, []string{site.URL, f.admin})
}

func TestScenarioManagementBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright")
	}
	f := newControlFixture(t)
	node, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok {
		t.Fatal("local fixture registration failed")
	}
	key := provisionTestOperator(t, f, operator.Publisher)
	baseline, _ := impactPair(t, f)
	// Only the public digest crosses into the browser fixture. The local
	// bundle stays in memory. Check it against the actual registered workflow.
	now := time.Now().UTC()
	device := syntheticScenarioTemplate{Name: "device-handoff", Site: "local", StartDate: now.Format(time.DateOnly), Language: "zh-CN", Revision: 1, Seed: 1}
	spec, err := device.synthesize()
	if err != nil {
		t.Fatal(err)
	}
	b, err := scenario.Generate(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := scenario.BundleDigest(b)
	if err != nil {
		t.Fatal(err)
	}
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "testdata/scenario_management.py")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n", hub.URL, f.admin, key, testOperatorPass, node.ID, device.StartDate, digest, baseline.ScenarioID))
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.NewReplacer(f.admin, "[private]", key, "[private]", testOperatorPass, "[private]").Replace(string(out))
		t.Fatalf("scenario browser: %v\n%s", err, msg)
	}
	items, err := f.server.Store.ScenarioAssignments(t.Context(), "")
	if err != nil || len(items) != 1 || items[0].Version != 5 || items[0].State != "cleanup_requested" ||
		items[0].DesiredRevision != 1 || items[0].Applied || items[0].Verified {
		t.Fatalf("unexpected final assignment: %+v %v", items, err)
	}
	if verified, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !verified {
		t.Fatal("bad audit chain")
	}
	releases, err := f.server.Store.WorkflowCatalog(t.Context(), spec.ID, 1, 0, 1)
	if err != nil || len(releases.Items) != 1 || releases.Items[0].BundleSHA256 != digest ||
		releases.Items[0].WorkflowSHA256 != scenario.WorkflowDigest(spec.Workflow) {
		t.Fatal("browser and local device workflow disagree")
	}
}
