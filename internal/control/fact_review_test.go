package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
)

func TestSharedFactReassessment(t *testing.T) {
	f := newControlFixture(t)
	in := factTrace{Source: "synthetic", Steps: []factStep{
		{Kind: "fact"}, {Kind: "support", Target: 1, Proof: strings.Repeat("1", 64)},
		{Kind: "conclusion", Uses: []int{1}},
		{Kind: "counter", Target: 1, Proof: strings.Repeat("2", 64)},
		{Kind: "fact", Uses: []int{1}}, {Kind: "conclusion", Uses: []int{5}},
		{Kind: "withdraw", Target: 1, Proof: strings.Repeat("3", 64)},
		{Kind: "fact"}, {Kind: "support", Target: 8, Proof: strings.Repeat("4", 64)}, {Kind: "conclusion", Uses: []int{8}},
	}}
	const path = "/api/v1/ai-trials/fact-review"
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	automationRequest(t, f, "POST", path, analyst, in, 403)
	var answer struct {
		A factAssessment `json:"assessment"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "POST", path, f.admin, in, 200), &answer); err != nil {
		t.Fatal(err)
	}
	a := answer.A
	if a.FirstReuse != 5 || a.FirstConclusionReuse != 6 || a.FirstUnsupported != 6 || len(a.Propagated) != 1 || a.Conclusions[0].Then != "supported" || a.Conclusions[0].Now != "contested" || len(a.Conclusions[0].Conflicted) != 0 || !slices.Equal(a.Conclusions[1].Conflicted, []int{1}) || a.Outcome != "reassessed" {
		t.Fatal(a)
	}
	in.Steps[8].Proof = in.Steps[1].Proof
	automationRequest(t, f, "POST", path, f.admin, in, 422)
	in.Steps[0].Uses = []int{8}
	if _, bad := in.assess(); bad != 1 {
		t.Fatal("forward reference accepted")
	}
}

func TestFactReviewLateEvidenceAndReuse(t *testing.T) {
	x := factTrace{Source: "synthetic", Steps: []factStep{
		{Kind: "fact"}, {Kind: "conclusion", Uses: []int{1}},
		{Kind: "support", Target: 1, Proof: strings.Repeat("a", 64)},
		{Kind: "conclusion", Uses: []int{1}},
	}}
	a, bad := x.assess()
	if bad != 0 || a.Outcome != "supported" || a.Conclusions[0].Then != "unknown" || a.Conclusions[0].Now != "supported" {
		t.Fatal("same path treated as independent", a, bad)
	}
	x.Steps = append(x.Steps, factStep{Kind: "counter", Target: 1, Proof: strings.Repeat("A", 64)})
	if _, bad = x.assess(); bad != 5 {
		t.Fatal("duplicate evidence disguised by hex case")
	}
	x.Steps[4].Proof = strings.Repeat("b", 64)
	x.Steps = append(x.Steps, factStep{Kind: "fact", Uses: []int{1}}, factStep{Kind: "fact", Uses: []int{6}},
		factStep{Kind: "conclusion", Uses: []int{7}}, factStep{Kind: "counter", Target: 6, Proof: strings.Repeat("c", 64)})
	a, bad = x.assess()
	if bad != 0 || a.FirstReuse != 6 || a.FirstConclusionReuse != 8 || a.Outcome != "contested" || !slices.Equal(a.Conclusions[2].Conflicted, []int{1}) {
		t.Fatal("late conflict leaked into the earlier decision", a, bad)
	}
	x.Source, x.Authorization = "authorized", strings.Repeat("C", 64)
	if _, bad = x.assess(); bad != 9 {
		t.Fatal("authorization reused as evidence")
	}
}

func TestFactReviewBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("requires local browser")
	}
	f := newControlFixture(t)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--no-proxy-server'])
 pg=b.new_page(viewport=dict(width=390,height=844))
 pg.set_default_timeout(6000)
 errors=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 pg.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
 pg.goto(url)
 pg.fill('#token',admin)
 pg.click('#login-form button')
 pg.click('[data-tab="ai-trials"]')
 box=pg.locator("#trial-facts")
 box.locator("summary").click()
 box.locator("button").first.click()
 with pg.expect_response(lambda r:r.url.endswith("/fact-review")) as response:
  box.locator("button").nth(1).click()
 a=response.value.json()["assessment"]
 assert a["first_reuse_after_conflict"]==5 and a["first_conclusion_reuse_after_conflict"]==5
 expect(box.locator("tbody tr")).to_have_count(3)
 expect(box.locator("tbody tr").nth(1).locator("td").nth(2)).to_have_text("1")
 assert pg.evaluate("document.documentElement.scrollWidth<=innerWidth+1")
 pg.click('[data-tab="overview"]')
 expect(box).to_be_empty()
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin})
}
