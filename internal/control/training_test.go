package control

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/study"
)

func TestTrainingIsolatedReplayAndPreregistration(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/training"
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	for _, token := range []string{f.node, ""} {
		if response := f.request(t, "POST", path, token, trainingRequest{Action: "start"}); response.Code != 401 {
			t.Fatal(response.Code)
		}
	}
	post := func(in trainingRequest, status int, dst any) {
		t.Helper()
		response := f.request(t, "POST", path, analyst, in)
		if response.Code != status || dst != nil && json.Unmarshal(response.Body.Bytes(), dst) != nil {
			t.Fatalf("%d %s", response.Code, response.Body)
		}
	}
	var initial, graded practiceResult
	post(trainingRequest{Action: "start"}, 200, &initial)
	if initial.Run == "" || len(initial.Solutions) != 0 || len(initial.Pairs) != 3 {
		t.Fatal(initial)
	}
	post(trainingRequest{Action: "grade", Run: initial.Run, Answers: []string{"linked", "linked", "unknown"}}, 200, &graded)
	if !slices.Equal(graded.Solutions, []string{"separate", "linked", "unknown"}) || len(graded.Tasks) != 3 || graded.Errors != 1 {
		t.Fatal(graded)
	}
	if graded.Case == nil || len(graded.Case.Facts) != 4 || len(graded.Case.Edges) != 1 || len(graded.Case.Gaps) != 1 || graded.Case.Gaps[0].Event != graded.Events[4].ID {
		t.Fatal(graded.Case)
	}
	for _, fact := range graded.Case.Facts {
		if fact.Business == nil || !fact.Business.ValidAt(fact.Received) || fact.ID == graded.Events[2].ID || fact.ID == graded.Events[5].ID {
			t.Fatal(fact)
		}
	}
	repeat := practice(initial.Run, []string{"separate", "linked", "unknown"})
	if repeat.Case.Case != graded.Case.Case || !slices.Equal(repeat.Case.Edges, graded.Case.Edges) || repeat.Errors != 0 {
		t.Fatal(repeat)
	}
	var n int
	if err := f.server.Store.DB.QueryRow("SELECT (SELECT count(*) FROM events)+(SELECT count(*) FROM investigation_cases)").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	files, proofs := study.ProductRehearsal()
	raw := string(files["plan.json"])
	old := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	plan := strings.Replace(raw, "{", `{"goal":{"minimum_pairs":4,"minimum_time_reduction_fraction":0.05,"max_accuracy_drop_fraction":0},`, 1)
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte(plan)))
	in := trainingRequest{Action: "register", Plan: plan, Truth: string(files["truth.json"]), Proofs: proofs}
	score := in
	score.Action, score.Pin = "compare", pin
	score.Register = strings.ReplaceAll(string(files["register.json"]), old, pin)
	score.Responses = strings.ReplaceAll(string(files["responses.json"]), old, pin)
	post(score, 409, nil)
	var report study.ProductComparison
	post(in, 200, &report)
	if report.Gate != "registered" || report.InputSHA256["plan"] != pin {
		t.Fatal(report)
	}
	post(score, 200, &report)
	if report.Pairs != 4 || report.Gate != "synthetic" || report.CandidateOnlyErrors != 1 || report.VerifiedHumans != 0 {
		t.Fatal(report)
	}
	for k := range proofs {
		proofs[k] = []byte("changed")
	}
	post(score, 422, nil)
}

func TestTrainingBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for the training exercise")
	}
	f := newControlFixture(t)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os,json
from playwright.sync_api import sync_playwright,expect
url,admin=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1280,height=920))
 pg.set_default_timeout(7000)
 errors=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 pg.goto(url)
 pg.fill("#token:enabled",admin)
 pg.click("#login-form button")
 root=pg.locator("#training-panel")
 root.locator(".walkthrough > summary").click()
 root.get_by_role("button").first.click()
 root.locator('input[type=search]').fill("S2")
 for i,ans in enumerate(["separate","linked","unknown"]):root.locator("select").nth(i).select_option(ans)
 root.get_by_role("button",name="核对判断").click()
 root.get_by_role("button",name="生成训练案卷").click()
 pg.click("#console-language")
 with pg.expect_download() as info:
  root.get_by_role("button",name="Download handoff").click()
 with open(info.value.path(),encoding="utf8") as f:r=json.load(f)
 assert r["errors"]==0 and len(r["tasks"])==3 and len(r["timings_ms"])==4
 case=r["case_file"]
 assert r["synthetic"] and len(case["facts"])==4 and len(case["verified_handoffs"])==1
 assert {x["event_id"] for x in case["facts"]}=={e["event_id"] for e in r["events"] if e["ref"] in ("H1","H2","S2","S3")}
 assert len({f["business"]["source_event"] for f in case["facts"]})==1 and case["gaps"][0]["event_id"]==r["events"][4]["event_id"]
 root.get_by_role("button",name="Clear practice").click()
 expect(root.locator("select")).to_have_count(0)
 trial=root.locator(".timeline-trial")
 trial.locator("summary").click()
 trial.get_by_role("button",name="Register local trial").click()
 expect(trial.locator("code")).to_be_visible()
 pin=trial.locator("code").inner_text()
 assert len(pin)==64 and pin==trial.locator("input").last.input_value()
 trial.get_by_role("button",name="Start or resume").click()
 trial.get_by_role("button",name="Check upstream H2").click()
 expect(trial.locator(".workflow-event").nth(1)).to_be_focused()
 trial.get_by_role("button",name="Same task",exact=True).click()
 trial.get_by_role("button",name="Start second case").click()
 expect(trial.locator(".auto-caution")).to_be_visible()
 with pg.expect_response(lambda r:r.url.endswith("/training") and r.request.method=="POST") as response:
  trial.get_by_role("button",name="Distinct tasks",exact=True).click()
 assert response.value.json()["done"]
 trial.get_by_role("button",name="View paired results").click()
 expect(trial.locator("table tbody tr")).to_have_count(2)
 with pg.expect_download() as result:
  trial.get_by_role("button",name="Download result").click()
 with open(result.value.path(),encoding="utf8") as f:graded=json.load(f)
 assert graded["verified_human_investigators"]==0 and graded["complete_pairs"]==1 and graded["input_sha256"]["plan"]==pin
 assert graded["paired_median_time_reduction_fraction"] is None and all(m["paired_correct"]["numerator"]==1 and m["paired_median_ms"]>0 for m in graded["by_product"].values())
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin})
}

// The two browser identities exercise opposite orders on the same build.
// A session refresh cannot buy time or submit another account's answer.
func TestTimelineTrialBalancesAndBindsAttempts(t *testing.T) {
	f := newControlFixture(t)
	key := provisionTestOperator(t, f, operator.Analyst)
	analyst := loginTestOperator(t, f, key)
	var pin string
	post := func(token, action, run, answer string, status int) timelineResult {
		t.Helper()
		in := trainingRequest{Action: action, Run: run, Answers: []string{answer}, Pin: pin, Seats: 2}
		r := f.request(t, "POST", "/api/v1/training", token, in)
		var out timelineResult
		if r.Code != status || status == 200 && json.Unmarshal(r.Body.Bytes(), &out) != nil {
			t.Fatalf("%s got %d %s", action, r.Code, r.Body)
		}
		return out
	}
	reg := post(f.admin, "timeline_register", "", "", 200)
	pin = reg.Pin
	if len(pin) != 64 || reg.Report.Gate != "registered" || reg.Report.Goal.MinimumPairs != 2 || reg.Report.InputSHA256["truth"] == "" {
		t.Fatal(reg)
	}
	first := post(f.admin, "timeline_open", "", "", 200)
	resumed := post(f.admin, "timeline_open", "", "", 200)
	if first.Attempt != resumed.Attempt || first.Remaining < resumed.Remaining || first.Order != 1 || first.Card.Build != "timeline" {
		t.Fatal(first, resumed)
	}
	post(analyst, "timeline_answer", first.Attempt, "linked", 409)
	post(f.admin, "timeline_answer", first.Attempt, "linked", 200)
	post(f.admin, "timeline_answer", first.Attempt, "separate", 409)
	second := post(f.admin, "timeline_open", "", "", 200)
	if second.Order != 2 || second.Card.Build != "timeline-guided" || second.Card.Pair == first.Card.Pair {
		t.Fatal(second)
	}
	post(f.admin, "timeline_answer", second.Attempt, "separate", 200)
	if !post(f.admin, "timeline_open", "", "", 200).Done {
		t.Fatal("reopened completed seat")
	}
	if partial := post(analyst, "timeline_report", "", "", 200).Report; partial.Balanced || partial.Reduction != nil || partial.Pairs != 1 {
		t.Fatal(partial)
	}
	a := post(analyst, "timeline_open", "", "", 200)
	if a.Order != 1 || a.Card.Build != "timeline-guided" {
		t.Fatal(a)
	}
	analyst = loginTestOperator(t, f, key)
	post(analyst, "timeline_answer", a.Attempt, "separate", 200)
	b := post(analyst, "timeline_open", "", "", 200)
	post(analyst, "timeline_answer", b.Attempt, "unknown", 200)
	final := post(f.admin, "timeline_report", "", "", 200).Report
	if !final.Balanced || final.Reduction == nil || final.Pairs != 2 || final.VerifiedHumans != 0 || final.CandidateOnlyErrors != 1 ||
		final.Results["timeline"].PairedUnknown.Numerator != 1 || final.Gate != "synthetic" {
		t.Fatal(final)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	pin = strings.Repeat("0", 64)
	post(f.admin, "timeline_open", "", "", 409)
}
