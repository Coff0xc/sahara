package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Coff0xc/sahara/internal/factbench"
)

func TestFactBenchmarkBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for the local benchmark console")
	}
	f := newControlFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	// This is the shape downloaded before the introduction of version and
	// suite. Its review arm is R3, not the new R4 candidate.
	legacy, err := factbench.RunR3(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := factbench.Seal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	oldCase := legacy.Cases[0]
	trace, err := json.Marshal(map[string]any{
		"source": oldCase.Review.Trace.Source,
		"steps":  oldCase.Review.Trace.Steps,
		"benchmark": map[string]any{
			"seed": legacy.Seed, "pairs": legacy.Pairs, "case_id": oldCase.ID,
			"arm": "review", "report_sha256": sealed.ReportSHA256,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	const openBenchmark = `
import json,os
from pathlib import Path
from playwright.sync_api import sync_playwright,expect

url,admin=input(),input()
with sync_playwright() as p:
    browser=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"), downloads_path=os.environ["TEMP"],
        args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    page=browser.new_page(viewport={"width":1440,"height":1000})
    page.set_default_timeout(8000)
    errors=[]
    page.on("pageerror",lambda e:errors.append(str(e)))
    page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
    page.goto(url)
    page.fill("#token",admin)
    page.click("#login-form button")
    page.click('[data-tab="ai-trials"]')
    find=page.locator
    root=find("#trial-fact-benchmark")
    expect(find("#fb-title")).to_contain_text("告警")
    expect(find("#fb-mode")).to_have_value("r9_raw")
`
	runOpsConsole(t, py, openBenchmark+`
    legacy=input()
    page.select_option("#fb-mode","legacy")
    expect(find('#fb-suite option[value="unseen"]')).to_be_disabled()
    expect(find('#fb-suite option[value="blind"]')).to_be_disabled()
    expect(find('#fb-suite option[value="audit"]')).to_be_disabled()
    expect(find("#fb-suite")).to_have_value("original")
    expect(find("#fb-seed")).to_have_value("42")
    expect(find("#fb-pairs")).to_have_value("48")
    for name,value in [("pairs","11"),("pairs","201"),("seed","0"),("seed","2147483648")]:
        el=find("#fb-"+name)
        original=el.input_value()
        el.fill(value)
        assert not el.evaluate("e=>e.checkValidity()")
        el.fill(original)
    page.select_option("#fb-suite","holdout")
    expect(find("#fb-seed")).to_have_value("198211458")
    expect(find("#fb-pairs")).to_have_value("200")
    page.fill("#fb-seed","25")
    page.select_option("#fb-suite","original")
    expect(find("#fb-seed")).to_have_value("42")
    expect(find("#fb-pairs")).to_have_value("48")

    def benchmark(suite,seed,pairs,save_as):
        with page.expect_response(lambda r:r.url.endswith("/fact-benchmark")) as completed:
            page.click("#fb-run")
        response=completed.value
        assert response.status==200,response.status
        assert response.request.post_data_json=={"version":"synthetic-alert-review-v2","suite":suite,"seed":seed,"pairs":pairs}
        data=response.json()
        r=data["report"]
        assert r["suite"]==suite and r["seed"]==seed and len(r["cases"])==r["pairs"]==pairs
        expect(find("#fb-output")).to_contain_text(data["report_sha256"])
        expect(find("#fb-compare")).to_have_value("previous")
        expect(find("#fb-paired button")).to_have_count(7)
        for field,count in r["paired_previous"].items():
            expect(find("#fb-pair-"+field)).to_contain_text(str(count)+" / "+str(pairs))
        if r["paired_previous"]["gained"]:
            page.click("#fb-pair-gained")
            gained=[c["id"] for c in r["cases"] if c["review"]["verdict"]==c["truth"] and c["previous"]["verdict"]!=c["truth"]]
            assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==gained
            page.click("#fb-overview")
        for name,score in [("published",r),("strict",r["current_majority"])]:
            panel="#fb-"+name
            failed=find(panel+' li[data-passed="false"]').evaluate_all("items=>items.map(e=>e.dataset.check)")
            assert sorted(failed)==sorted(score["improvement_failures"])
            m=score["review"] if name=="published" else score["metrics"]
            expect(find(panel+"-counter")).to_contain_text(str(m["counter_corrected"])+" / "+str(m["wrong_with_counter"]))
            net=m["correct"]-r["baseline"]["correct"]
            expect(find(panel+"-net")).to_contain_text(str(net))
            expect(find(panel+"-net")).to_have_attribute("data-passed",str(net>=0).lower())
        held=[c for c in r["cases"] if c["review"]["timeline"][-1].get("held_tie")]
        correct=sum(c["review"]["verdict"]==c["truth"] for c in held)
        assert r["ties"]=={"held":len(held),"correct":correct,"wrong":len(held)-correct}
        expect(find("#fb-held")).to_contain_text(str(len(held))+" / "+str(pairs))
        strict=[c for c in r["cases"] if not c["review"]["timeline"][-1].get("held_tie")]
        for n in [sum(c["review"]["verdict"]==c["truth"] for c in strict),sum(c["review"]["verdict"]!="unknown" for c in strict)]:
            expect(find("#fb-strict")).to_contain_text(str(n)+" / "+str(pairs))
        if held:
            page.click("#fb-show-ties")
            expect(find("#fb-filter")).to_have_value("held_tie")
            assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==[c["id"] for c in held]
            expect(find("#fb-timeline .fb-armheads .fb-held")).to_be_visible()
            page.click("#fb-overview")
        else:
            expect(find("#fb-show-ties")).to_be_disabled()
        with page.expect_download() as saved:
            page.click("#fb-download")
        assert saved.value.path().read_bytes()==response.body()
        assert suite in saved.value.suggested_filename
        if save_as:
            saved.value.save_as(save_as)
        return data

    data=benchmark("original",42,48,os.environ.get("SAHARA_ACCEPT_FACT_BENCHMARK"))
    report=data["report"]
    expect(find("#fb-identity")).to_contain_text("原始集")
    expect(find("#fb-ties")).to_contain_text("需人工复核")
    page.select_option("#fb-compare","baseline")
    for field,count in report["paired"].items():
        expect(find("#fb-pair-"+field)).to_contain_text(str(count)+" / 48")
    def metric(key,side):
        return find('#fb-metrics tr[data-metric="'+key+'"] td').nth(side).locator("small")
    for side,arm in enumerate(["baseline","previous","review"],1):
        m=report[arm]
        for key,den in [("correct","cases"),("wrong","cases"),("false_positives","normal"),("false_negatives","anomaly"),
                        ("premature","conclusions"),("propagated","facts"),("corrected","previously_wrong"),("abstained","cases"),
                        ("counter_corrected","wrong_with_counter")]:
            expect(metric(key,side)).to_have_text(str(m[key])+" / "+str(m[den]))
        missed=sum(c["truth"]=="anomaly" and c[arm]["verdict"]!="anomaly" for c in report["cases"])
        normal_unknown=sum(c["truth"]=="normal" and c[arm]["verdict"]=="unknown" for c in report["cases"])
        expect(metric("missed",side)).to_have_text(str(missed)+" / "+str(m["anomaly"]))
        expect(metric("normal_abstained",side)).to_have_text(str(normal_unknown)+" / "+str(m["normal"]))
        expect(metric("mean_correction_ms",side)).to_have_text("n = "+str(m["corrected"]))
    def inspect(name,selector):
        assert not errors,errors
        assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),name
        folder=os.environ.get("SAHARA_CAPTURE_BENCHMARK")
        if folder:
            page.locator(selector).evaluate("e=>window.scrollBy(0,e.getBoundingClientRect().top-55)")
            page.screenshot(path=str(Path(folder)/(name+".png")))
    inspect("overview","#trial-fact-benchmark")
    page.click("#fb-pair-gained")
    expect(find("#fb-filter")).to_have_value("gained")
    expect(find("#fb-case option")).to_have_count(report["paired"]["gained"])
    page.select_option("#fb-filter","corrected")
    expect(find("#fb-case option")).to_have_count(report["review"]["corrected"])
    page.select_option("#fb-filter","")
    page.select_option("#fb-variant","fixed")
    page.select_option("#fb-scenario","late_counter")
    expect(find("#fb-case option")).to_have_count(1)
    target=next(c for c in report["cases"] if c["variant"]=="fixed" and c["scenario"]=="late_counter")
    expect(find("#fb-case")).to_have_value(str(target["id"]))
    for arm in ["baseline","review"]:
        expect(find('#fb-timeline [data-arm="'+arm+'"]')).to_have_count(len(target["events"]))
        expect(find('#fb-timeline [data-arm="'+arm+'"] .fb-step')).to_have_count(len(target[arm]["trace"]["steps"]))
    expect(find("#fb-timeline .fb-stable")).to_have_count(sum(target[a]["metrics"]["corrected"] for a in ["baseline","review"]))
    expect(find("#fb-timeline .fb-mistake").first).to_be_visible()
    inspect("timeline","#fb-board")
    page.click("#fb-step-baseline-4")
    expect(find("#fb-path")).to_contain_text("#1")
    assert find("#fb-timeline .fb-linked").count()>=3
    expect(find("#fb-timeline .fb-source")).to_have_count(1)
    page.click("#fb-unlink")
    expect(find("#fb-timeline .fb-linked")).to_have_count(0)
    page.select_option("#fb-compare","previous")
    expect(find("#fb-case")).to_have_value(str(target["id"]))
    expect(find("#fb-board")).to_contain_text("不计为反证后再次引用")
    expect(find('#fb-timeline [data-arm="baseline"]')).to_have_count(0)
    expect(find('#fb-timeline [data-arm="previous"] .fb-step')).to_have_count(len(target["previous"]["trace"]["steps"]))
    page.select_option("#fb-scenario","normal_control")
    page.select_option("#fb-filter","corrected")
    expect(find("#fb-case")).to_be_disabled()
    expect(find("#fb-board")).to_be_empty()
    page.click("#fb-reset")
    page.select_option("#fb-scenario","handoff_denied")
    page.select_option("#fb-variant","fixed")
    chosen=next(c for c in report["cases"] if c["variant"]=="fixed" and c["scenario"]=="handoff_denied")
    expect(find("#fb-board")).to_contain_text("独立业务回执")
    page.click("#console-language")
    expect(find("#fb-title")).to_contain_text("Honeypot")
    expect(find("#fb-scenario")).to_have_value(chosen["scenario"])
    expect(find("#fb-case")).to_have_value(str(chosen["id"]))
    page.set_viewport_size({"width":390,"height":844})
    inspect("timeline-mobile","#fb-timeline")
    def verify(data,chosen,arm,zh=False):
        r=data["report"]
        page.click("#fb-send-"+arm)
        trace=json.loads(find("#trial-facts textarea").input_value())
        expected={"version":r["version"],"suite":r["suite"],"seed":r["seed"],"pairs":r["pairs"],
            "arm":arm,"case_id":chosen["id"],"report_sha256":data["report_sha256"]}
        if "collect" in r:
            expected["collect"]=r["collect"]
        assert trace["benchmark"]==expected and trace["steps"]==chosen[arm]["trace"]["steps"]
        with page.expect_response(lambda r:r.url.endswith("/fact-review")) as check:
            find("#trial-facts button").nth(1).click()
        assert check.value.status==200,check.value.status
        receipt=check.value.json()["benchmark"]
        assert receipt==expected
        name={"previous":"R3","r4":"R4","r5":"R5","review":"R6" if "r5" in r else "R5" if "collect" in r else "R4"}[arm]
        for word in [data["report_sha256"],r["version"],name]:
            expect(find("#fb-verification")).to_contain_text(word)
        if not zh:
            expect(find("#fb-verification")).to_contain_text(r["suite"].capitalize())
        value=chosen[arm]["verdict"]
        verdict={"normal":"正常","anomaly":"异常","unknown":"未判定"}[value] if zh else value.capitalize()
        expect(find("#fb-final")).to_contain_text(verdict)
        expect(find("#trial-facts")).to_contain_text("历史依赖复核" if zh else "Historical dependency assessment")
        return trace
    verify(data,chosen,"previous")
    page.fill("#trial-facts textarea","")
    trace=verify(data,chosen,"review")
    trace["benchmark"]["case_id"]=1
    page.fill("#trial-facts textarea",json.dumps(trace))
    with page.expect_response(lambda r:r.url.endswith("/fact-review")) as changed:
        find("#trial-facts button").nth(1).click()
    assert changed.value.status==409
    expect(find("#trial-facts")).to_contain_text("recomputed benchmark")
    expect(find("#fb-verification")).to_have_count(0)
    page.click("#fb-overview")
    inspect("metrics-mobile","#fb-metrics")
    assert find("#fb-metrics").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
    page.fill("#trial-facts textarea",legacy)
    with page.expect_response(lambda r:r.url.endswith("/fact-review")) as previous:
        find("#trial-facts button").nth(1).click()
    assert previous.value.status==200
    expect(find("#fb-verification")).to_contain_text("R3")
    expect(find("#fb-verification")).not_to_contain_text("R4")
    expect(find("#fb-final")).to_contain_text("No matching report loaded")
    seed=int(os.environ.get("SAHARA_FACT_HOLDOUT_SEED") or "198211458")
    page.select_option("#fb-suite","holdout")
    expect(find("#fb-seed")).to_have_value("25")
    page.fill("#fb-seed",str(seed))
    expect(find("#fb-identity")).to_contain_text("Original")
    unseen=benchmark("holdout",seed,200,os.environ.get("SAHARA_ACCEPT_FACT_HOLDOUT"))
    expect(find("#fb-identity")).to_contain_text("Holdout")
    inspect("holdout-mobile","#fb-quality")
    page.set_viewport_size({"width":320,"height":740})
    inspect("holdout-narrow","#fb-metrics")
    assert find("#fb-metrics").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
    page.click("#fb-cases")
    page.select_option("#fb-filter","")
    chosen=next(c for c in unseen["report"]["cases"] if c["review"]["trace"]["steps"])
    page.select_option("#fb-case",str(chosen["id"]))
    inspect("timeline-narrow","#fb-timeline")
    page.fill("#trial-facts textarea","")
    verify(unseen,chosen,"review")
    def compare(suite,seed,pairs,collect,save_as=None,r6=False,alternate=False):
        if not alternate:
            page.select_option("#fb-mode",("r6_" if r6 else "")+("collect" if collect else "raw"))
            page.select_option("#fb-suite",suite)
            if not r6:
                expect(find('#fb-suite option[value="blind"]')).to_be_disabled()
            if suite=="unseen":
                expect(find('#fb-mode option[value="legacy"]')).to_be_disabled()
            if suite=="blind":
                expect(find('#fb-mode option[value="raw"]')).to_be_disabled()
                expect(find('#fb-mode option[value="collect"]')).to_be_disabled()
            page.fill("#fb-seed",str(seed))
            page.fill("#fb-pairs",str(pairs))
        with page.expect_response(lambda r:r.url.endswith("/fact-benchmark")) as done:
            page.click("#fb-other-mode" if alternate else "#fb-run")
        response=done.value
        assert response.status==200,response.status
        request={"version":"synthetic-alert-review-v4" if r6 else "synthetic-alert-review-v3","suite":suite,"seed":seed,"pairs":pairs,"collect":collect}
        assert response.request.post_data_json==request
        envelope=response.json()
        r=envelope["report"]
        assert all(r[k]==v for k,v in request.items())
        expect(find("#fb-output")).to_contain_text(envelope["report_sha256"])
        ref="r5" if r6 else "r4"
        expect(find("#fb-compare")).to_have_value(ref)
        expect(find("#fb-identity")).to_contain_text("Synthetic collection" if collect else "Original evidence")
        for field,count in r["paired_"+ref].items():
            expect(find("#fb-pair-"+field)).to_contain_text(str(count)+" / "+str(pairs))
        for side,arm in enumerate(["baseline","previous","r4"]+(["r5"] if r6 else [])+["review"],1):
            for key in ["correct","wrong","abstained"]:
                expect(metric(key,side)).to_have_text(str(r[arm][key])+" / "+str(pairs))
        checks=[("safety","safety_failures"),("checks","improvement_failures")]
        if r6:
            checks.append(("shared","shared_failures"))
            m=r["limits"]
            expect(find("#fb-eligible")).to_contain_text(str(m["eligible"])+" / "+str(pairs))
            expect(find("#fb-ceiling")).to_contain_text(str(m["correct"]-r["baseline"]["correct"]))
            expect(find("#fb-show-settled")).to_contain_text(str(m["settled"]))
            expect(find("#fb-same-r5-wrong")).to_contain_text(str(r["r5"]["wrong"])+" → "+str(r["review"]["wrong"]))
        for panel,field in checks:
            failed=find('#fb-'+panel+' li[data-passed="false"]').evaluate_all("items=>items.map(e=>e.dataset.check)")
            assert sorted(failed)==sorted(r[field])
        for panel,arm in [("same","r4"),("reference","reference")]:
            expect(find("#fb-"+panel+"-wrong")).to_contain_text(str(r[arm]["wrong"])+" → "+str(r["review"]["wrong"]))
        a=r["collection"]
        expect(find("#fb-original-hash")).to_contain_text(a["original_sha256"])
        if a["reserve_sha256"]:
            expect(find("#fb-reserve-hash")).to_contain_text(a["reserve_sha256"])
        if collect:
            expect(find("#fb-admission")).to_contain_text("admitted records "+str(a["admitted"]))
            expect(find("#fb-admission")).to_contain_text("rejected records "+str(a["rejected"]))
            expect(find("#fb-cross")).to_contain_text("conflicts among new sources "+str(a["conflicts"]))
            rejected_count=sum(any(ch["status"]!="accepted" for ch in c["collection"]["checks"]) for c in r["cases"])
            expect(find("#fb-show-rejected")).to_have_text("Cases with rejected records · "+str(rejected_count))
        else:
            assert a["requested"]==0 and a["admitted"]==0
            expect(find("#fb-show-added")).to_have_count(0)
        with page.expect_download() as downloaded:
            page.click("#fb-download")
        assert downloaded.value.path().read_bytes()==response.body()
        assert ("-collect-" if collect else "-raw-") in downloaded.value.suggested_filename
        if save_as:
            downloaded.value.save_as(save_as)
        return envelope

    def verify_filter(key,ids):
        if not ids:
            expect(find("#fb-show-"+key)).to_be_disabled()
            return
        page.click("#fb-show-"+key)
        expect(find("#fb-filter")).to_have_value(key)
        assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==ids
        page.click("#fb-overview")

    page.set_viewport_size({"width":1440,"height":1000})
    raw=compare("original",42,48,False)
    base=raw["report"]
    assert base["reference"]==base["r4"]
    inspect("raw-desktop","#trial-fact-benchmark")
    page.click("#fb-cases")
    page.fill("#trial-facts textarea","")
    verify(raw,base["cases"][0],"review")
    additions=compare("original",42,48,True)
    modified=additions["report"]
    assert base["collection"]["original_sha256"]==modified["collection"]["original_sha256"]
    for initial,extended in zip(base["cases"],modified["cases"]):
        assert initial["events"]==extended["events"][:extended["collection"]["original_count"]]
        assert initial["r4"]["verdict"]==extended["reference_verdict"]
    inspect("collection-desktop","#trial-fact-benchmark")
    for key in ["original_wrong","new_wrong"]:
        expected=[c["id"] for c in modified["cases"] if c["review"]["verdict"] not in ["unknown",c["truth"]]
            and (c["reference_verdict"] if key=="original_wrong" else c["r4"]["verdict"]) in ["unknown",c["truth"]]]
        verify_filter(key,expected)
    verify_filter("conflict_unknown",[c["id"] for c in modified["cases"] if c["collection"]["resolution"]=="mixed" and c["review"]["verdict"]=="unknown"])
    verify_filter("rejected",[c["id"] for c in modified["cases"] if any(ch["status"]!="accepted" for ch in c["collection"]["checks"])])
    page.click("#fb-show-added")
    chosen=next(c for c in modified["cases"] if any(ch["status"]=="accepted" for ch in c["collection"]["checks"]))
    expect(find("#fb-case")).to_have_value(str(chosen["id"]))
    accepted=[ch for ch in chosen["collection"]["checks"] if ch["status"]=="accepted"]
    expect(find('#fb-timeline [data-source="original"]')).to_have_count(chosen["collection"]["original_count"])
    expect(find('#fb-timeline [data-source="added"]')).to_have_count(len(accepted))
    expect(find("#fb-receipt .fb-check")).to_have_count(len(chosen["collection"]["checks"]))
    inspect("receipt-desktop","#fb-receipt")
    find('#fb-receipt .fb-check[data-status="accepted"] button').first.click()
    digest=find('#fb-timeline [data-event="'+str(accepted[0]["event_id"])+'"] details[open] code')
    expect(digest).to_have_text(accepted[0]["proof_sha256"])
    page.fill("#trial-facts textarea","")
    verify(additions,chosen,"r4")
    page.fill("#trial-facts textarea","")
    bound=verify(additions,chosen,"review")
    bound["benchmark"]["collect"]=False
    page.fill("#trial-facts textarea",json.dumps(bound))
    with page.expect_response(lambda r:r.url.endswith("/fact-review")) as altered:
        find("#trial-facts button").nth(1).click()
    assert altered.value.status==409
    expect(find("#fb-verification")).to_have_count(0)
    page.set_viewport_size({"width":390,"height":844})
    inspect("receipt-mobile","#fb-receipt")
    page.click("#fb-overview")
    inspect("r5-metrics-mobile","#fb-metrics")
    assert find("#fb-metrics").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
    page.click("#console-language")
    expect(find("#fb-identity")).to_contain_text("独立合成补证")
    expect(find("#fb-safety")).to_contain_text("严格验收")
    page.click("#console-language")
    seed=int(os.environ.get("SAHARA_UNSEEN_SEED") or "2050051453")
    before=compare("unseen",seed,200,False)["report"]
    fresh=compare("unseen",seed,200,True,os.environ.get("SAHARA_ACCEPT_R5_UNSEEN"))
    assert before["r4"]==fresh["report"]["reference"]
    assert before["collection"]["original_sha256"]==fresh["report"]["collection"]["original_sha256"]
    expect(find("#fb-identity")).to_contain_text("Unseen")
    inspect("unseen-mobile","#fb-quality")
    fresh_cases=fresh["report"]["cases"]
    verify_filter("original_wrong",[c["id"] for c in fresh_cases if c["review"]["verdict"] not in ["unknown",c["truth"]] and c["reference_verdict"] in ["unknown",c["truth"]]])
    rejected=[c for c in fresh_cases if any(ch["status"]!="accepted" for ch in c["collection"]["checks"])]
    if rejected:
        page.click("#fb-show-rejected")
        discarded=[ch for ch in rejected[0]["collection"]["checks"] if ch["status"]!="accepted"]
        rows=find('#fb-receipt .fb-check:not([data-status="accepted"])')
        expect(rows).to_have_count(len(discarded))
        expect(rows.locator("button")).to_have_count(0)
        expect(rows.first).to_contain_text("Excluded from stream")
        expect(rows.first.locator("code")).to_have_text(discarded[0]["proof_sha256"])
        page.click("#fb-overview")
    ties=[c for c in fresh_cases if c["review"]["timeline"][-1]["normal"]==c["review"]["timeline"][-1]["anomaly"]]
    assert all(c["review"]["verdict"]=="unknown" for c in ties)
    verify_filter("tie_unknown",[c["id"] for c in ties])
    page.click("#fb-cases")
    page.select_option("#fb-filter","")
    chosen=next(c for c in fresh_cases if c["review"]["trace"]["steps"])
    page.select_option("#fb-case",str(chosen["id"]))
    page.fill("#trial-facts textarea","")
    verify(fresh,chosen,"review")
    # Suspension and restoration have no corresponding conclusion steps.
    # The verified historical dependency assessment can be contested in both.
    before_extra=next(c for c in fresh_cases if any(f["action"]=="suspend" for f in c["review"]["timeline"][:c["collection"]["original_count"]]))
    page.select_option("#fb-case",str(before_extra["id"]))
    reason=find('#fb-timeline .fb-suspend[data-admitted="0"]').first
    expect(reason).to_contain_text("Sources received so far")
    expect(reason).not_to_contain_text("additions")
    stopped=next(c for c in fresh_cases if c["review"]["timeline"][-1]["action"]=="suspend" and c["review"]["metrics"]["previously_wrong"])
    page.select_option("#fb-case",str(stopped["id"]))
    page.fill("#trial-facts textarea","")
    verify(fresh,stopped,"review")
    expect(find("#fb-final")).to_contain_text("suspended")
    expect(find("#fb-final")).to_contain_text("no correction credit")
    resumed=next(c for c in fresh_cases if c["review"]["timeline"][-1]["action"]=="resume")
    page.select_option("#fb-case",str(resumed["id"]))
    page.fill("#trial-facts textarea","")
    verify(fresh,resumed,"review")
    expect(find("#fb-final")).not_to_contain_text("suspended")
    expect(find("#trial-facts")).to_contain_text("Contested or withdrawn")
    page.click("#console-language")
    page.select_option("#fb-case",str(stopped["id"]))
    expect(find('#fb-timeline .fb-suspend:not([data-admitted="0"])').last).to_contain_text("已接纳补证")
    verify(fresh,stopped,"review",True)
    expect(find("#fb-final")).to_contain_text("未计纠正")
    expect(find("#trial-facts")).to_contain_text("存在反证不等于终局错误")
    page.click("#console-language")
    page.set_viewport_size({"width":1440,"height":1000})
    # Historical policies must give exactly the same results in the new
    # comparison arm when run on their previous input and collection mode.
    replay=compare("original",42,48,True,r6=True)["report"]
    assert replay["r5"]==modified["review"] and replay["r4"]==modified["r4"]
    for now,prior in zip(replay["cases"],modified["cases"]):
        assert now["events"]==prior["events"] and now["r5"]==prior["review"]
    blind_seed=int(os.environ.get("SAHARA_BLIND_SEED") or "1563980032")
    initial=compare("blind",blind_seed,200,False,os.environ.get("SAHARA_ACCEPT_R6_RAW"),r6=True)
    expect(find("#fb-stream-added")).to_contain_text("No run on matching inputs")
    enhanced=compare("blind",blind_seed,200,True,os.environ.get("SAHARA_ACCEPT_R6_BLIND"),r6=True,alternate=True)
    b=enhanced["report"]
    for field in ["original_sha256","reserve_sha256"]:
        assert initial["report"]["collection"][field]==b["collection"][field]
    for mode,response in [("original",initial),("added",enhanced)]:
        expect(find("#fb-stream-"+mode)).to_contain_text(response["report_sha256"])
    for panel,other in [("stream",initial["report"]["review"]),("r5",b["r5"])]:
        for key in ["correct","wrong","abstained"]:
            diff=b["review"][key]-other[key]
            title="unknown" if key=="abstained" else key
            expect(find("#fb-"+panel+"-delta")).to_contain_text(title+" "+("+" if diff>0 else "")+str(diff))
    inspect("blind-desktop","#trial-fact-benchmark")
    wrong=[c["id"] for c in b["cases"] if c["review"]["verdict"] not in ["unknown",c["truth"]]
        and c["r5"]["verdict"] in ["unknown",c["truth"]]]
    verify_filter("r5_wrong",wrong)
    page.select_option("#fb-compare","r4")
    for k,n in b["paired_r4"].items():
        expect(find("#fb-pair-"+k)).to_contain_text(str(n)+" / 200")
    page.select_option("#fb-compare","r5")
    page.set_viewport_size({"width":320,"height":740})
    inspect("blind-narrow","#fb-metrics")
    assert find("#fb-metrics").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
    closing=[c for c in b["cases"] if c["review"]["timeline"][-1]["event"]==0]
    assert len(closing)==b["limits"]["settled"]
    if closing:
        page.click("#fb-show-settled")
        expect(find("#fb-case option")).to_have_count(len(closing))
        case=closing[0]
        row=find('#fb-timeline [data-kind="close"]')
        expect(row).to_contain_text("No new evidence or votes")
        expect(row.locator('[data-action="settle"]')).to_have_count(1)
        expect(row.locator('[data-event]')).to_have_count(0)
        expect(find("#fb-timeline [data-event]")).to_have_count(len(case["events"]))
        f=case["review"]["timeline"][-1]
        expect(row).to_contain_text(str(f["at_ms"])+" ms")
        inspect("blind-close","#fb-timeline [data-kind=close]")
        page.fill("#trial-facts textarea","")
        verify(enhanced,case,"review")
    else:
        page.click("#fb-cases")
    page.select_option("#fb-filter","")
    both=next(c for c in b["cases"] if c["r5"]["trace"]["steps"] and c["review"]["trace"]["steps"])
    page.select_option("#fb-case",str(both["id"]))
    page.fill("#trial-facts textarea","")
    verify(enhanced,both,"r5")
    page.click("#console-language")
    expect(find("#fb-identity")).to_contain_text("盲测集")
    verify(enhanced,both,"review",True)
    page.click("#fb-overview")
    expect(find("#fb-shared")).to_contain_text("额外同流 R4 检查")
    inspect("blind-mobile-zh","#fb-quality")
    page.click('[data-tab="overview"]')
    expect(root).to_be_empty()
    page.click('[data-tab="ai-trials"]')
    expect(find("#fb-output")).to_be_empty()
    expect(find("#fb-mode")).to_have_value("r9_raw")
    assert not errors,errors
    browser.close()
`, []string{hub.URL, f.admin, string(trace)})
	// A separate browser session keeps each script below the Windows process
	// argument limit and checks that R7 does not depend on an archived run.
	runOpsConsole(t, py, openBenchmark+`
    seed=int(os.environ.get("SAHARA_AUDIT_SEED") or "404069623")
    def inspect(name,selector):
        assert not errors,errors
        assert page.evaluate("document.documentElement.scrollWidth<=innerWidth+1"),name
        folder=os.environ.get("SAHARA_CAPTURE_BENCHMARK")
        if folder:
            page.locator(selector).evaluate("e=>window.scrollBy(0,e.getBoundingClientRect().top-55)")
            page.screenshot(path=str(Path(folder)/(name+".png")))
    page.select_option("#fb-mode","r6_collect")
    expect(find('#fb-suite option[value="audit"]')).to_be_disabled()
    page.select_option("#fb-mode","r7_raw")
    expect(find('#fb-suite option[value="field"]')).to_be_disabled()
    page.select_option("#fb-suite","audit")
    for value in ["legacy","raw","collect","r6_raw","r6_collect"]:
        expect(find('#fb-mode option[value="'+value+'"]')).to_be_disabled()
    expect(find("#fb-pairs")).to_have_value("200")
    page.fill("#fb-seed",str(seed))
    page.click("#console-language")
    def run(collect,path):
        with page.expect_response(lambda r:r.url.endswith("/fact-benchmark")) as completed:
            page.click("#fb-other-mode" if collect else "#fb-run")
        response=completed.value
        assert response.status==200,response.status
        expected={"version":"synthetic-alert-review-v6","suite":"audit","collect":collect,"seed":seed,"pairs":200}
        assert response.request.post_data_json==expected
        data=response.json()
        r=data["report"]
        assert all(r[k]==v for k,v in expected.items())
        expect(find("#fb-output")).to_contain_text(data["report_sha256"])
        expect(find("#fb-identity")).to_contain_text("Audit")
        expect(find("#fb-compare")).to_have_value("r6")
        for k,n in r["paired_r6"].items():
            expect(find("#fb-pair-"+k)).to_contain_text(str(n)+" / 200")
        for index,arm in enumerate(["baseline","previous","r4","r5","r6","review"],1):
            for k in ["correct","wrong","abstained"]:
                cell=find('#fb-metrics tr[data-metric="'+k+'"] td').nth(index)
                expect(cell.locator("small")).to_have_text(str(r[arm][k])+" / 200")
        expect(find("#fb-same-r6-wrong")).to_contain_text(str(r["r6"]["wrong"])+" → "+str(r["review"]["wrong"]))
        for panel,k in [("shared","shared_failures"),("safety","safety_failures"),("checks","improvement_failures")]:
            failed=find('#fb-'+panel+' li[data-passed="false"]').evaluate_all("items=>items.map(e=>e.dataset.check)")
            assert sorted(failed)==sorted(r[k])
        a=r["reliability"]
        for term,field in [("Distinct-source observations ","assessed"),("low agreement ","low"),("possible source links ","linked")]:
            expect(find("#fb-reviewed")).to_contain_text(term+str(a[field]))
        expect(find("#fb-withheld")).to_contain_text(str(a["quarantined"])+" / 200")
        expect(find("#fb-withheld")).to_contain_text("sharing blocked "+str(a["withheld"]))
        expect(find("#fb-withheld")).to_contain_text("case only "+str(a["limited"])+" / 200")
        assert a["limited"]==sum(c["reliability"]["limited"] for c in r["cases"])
        assert all(c["review"]["verdict"]!="unknown" for c in r["cases"] if c["reliability"]["limited"])
        correct=r["review"]["correct"]-sum(c["reliability"]["limited"] and c["review"]["verdict"]==c["truth"] for c in r["cases"])
        covered=200-r["review"]["abstained"]-a["limited"]
        expect(find("#fb-confirmed")).to_contain_text("correct "+str(correct)+" / 200")
        expect(find("#fb-confirmed")).to_contain_text("coverage "+str(covered)+" / 200")
        expect(find("#fb-actual")).to_contain_text(str(r["review"]["correct"]))
        expect(find("#fb-show-settled")).to_have_count(0)
        expect(find("#fb-reliability")).to_contain_text("do not measure actual accuracy")
        with page.expect_download() as download:
            page.click("#fb-download")
        assert download.value.path().read_bytes()==response.body()
        assert ("-collect-" if collect else "-raw-") in download.value.suggested_filename
        if path:
            download.value.save_as(path)
        return data
    original=run(False,os.environ.get("SAHARA_ACCEPT_R7_RAW"))
    augmented=run(True,os.environ.get("SAHARA_ACCEPT_R7_AUDIT"))
    r=augmented["report"]
    for field in ["original_sha256","reserve_sha256"]:
        assert r["collection"][field]==original["report"]["collection"][field]
    expect(find("#fb-stream-original")).to_contain_text(original["report_sha256"])
    expect(find("#fb-stream-added")).to_contain_text(augmented["report_sha256"])
    inspect("audit-desktop","#fb-collection")
    cases=r["cases"]
    for name,match in [
        ("limited",lambda a:a["limited"]),
        ("trusted",lambda a:any(s["trusted"] for s in a["sources"])),
        ("quarantined",lambda a:a["quarantined"]),
        ("withheld",lambda a:a["withheld"]),
        ("linked",lambda a:a["links"]),
        ("low",lambda a:any(s["low"] for s in a["sources"])),
    ]:
        ids=[c["id"] for c in cases if match(c["reliability"])]
        if not ids:
            expect(find("#fb-show-"+name)).to_be_disabled()
            continue
        page.click("#fb-show-"+name)
        expect(find("#fb-filter")).to_have_value(name)
        assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==ids
        page.click("#fb-overview")
    page.click("#fb-cases")
    page.select_option("#fb-filter","")
    case=max(cases,key=lambda c:len(c["reliability"]["links"] or []))
    page.select_option("#fb-case",str(case["id"]))
    a=case["reliability"]
    expect(find("#fb-sources .fb-audit-source")).to_have_count(len(a["sources"]))
    expect(find("#fb-source-links .fb-link")).to_have_count(len(a["links"] or []))
    for field in ["normal","anomaly"]:
        for key in ["groups","weight"]:
            expect(find("#fb-"+("weights" if key=="weight" else "groups"))).to_contain_text(field+" "+str(a[field+"_"+key]))
    for index,link in enumerate(a["links"] or []):
        row=find("#fb-source-links .fb-link").nth(index)
        for k in ["joint","left_disagreements","right_disagreements"]:
            expect(row).to_contain_text(str(link[k])+" / "+str(link["history"]))
        expect(row).to_contain_text("Bonferroni correction "+str(link["comparisons"]))
    for source in a["sources"]:
        row=find('#fb-sources [data-event-id="'+str(source["event_id"])+'"]')
        expect(row).to_have_attribute("data-low",str(source["low"]).lower())
        expect(row).to_have_attribute("data-trusted",str(source["trusted"]).lower())
        if source["trusted"]:
            expect(row).to_contain_text("High historical agreement")
        expect(row).to_contain_text("Group #"+str(source["group"]))
        expect(row).to_contain_text(str(source["weight"])+" / 10,000")
        if source["history"]:
            expect(row).to_contain_text(str(source["agreed"])+" / "+str(source["history"]))
    inspect("audit-source","#fb-source-audit")
    event=a["sources"][0]["event_id"]
    find("#fb-sources button").first.click()
    digest=next(e["evidence_sha256"] for e in case["events"] if e["id"]==event)
    expect(find('#fb-timeline [data-event="'+str(event)+'"] details[open] code')).to_have_text(digest)
    closes=[c for c in cases if c["r6"]["timeline"][-1]["event"]==0]
    if closes:
        page.select_option("#fb-case",str(closes[0]["id"]))
        expect(find('#fb-timeline [data-kind="close"] [data-arm="r6"]')).to_have_count(1)
        expect(find('#fb-timeline [data-kind="close"] [data-arm="review"]')).to_have_count(0)
    available=[c for c in cases if c["r6"]["trace"]["steps"] and c["review"]["trace"]["steps"]]
    chosen=next((c for c in available if c["reliability"]["limited"]),available[0])
    page.select_option("#fb-case",str(chosen["id"]))
    if chosen["reliability"]["limited"]:
        expect(find("#fb-audit-outcome")).to_contain_text("Case only, sharing prohibited")
    for arm in ["r6","review"]:
        page.click("#fb-send-"+arm)
        trace=json.loads(find("#trial-facts textarea").input_value())
        assert trace["steps"]==chosen[arm]["trace"]["steps"]
        assert trace["benchmark"]["report_sha256"]==augmented["report_sha256"]
        assert trace["benchmark"]["arm"]==arm
        with page.expect_response(lambda r:r.url.endswith("/fact-review")) as check:
            find("#trial-facts button").nth(1).click()
        assert check.value.status==200 and check.value.json()["benchmark"]==trace["benchmark"]
        expect(find("#fb-final")).to_contain_text(chosen[arm]["verdict"].capitalize())
        if arm=="review" and chosen["reliability"]["quarantined"]:
            expect(find("#fb-final")).to_contain_text("insufficient source validation")
        if arm=="review" and chosen["reliability"]["limited"]:
            expect(find("#fb-final")).to_contain_text("case only, sharing prohibited")
        page.fill("#trial-facts textarea","")
    page.set_viewport_size({"width":320,"height":740})
    page.click("#console-language")
    expect(find("#fb-source-audit")).to_contain_text("不能解释为真实准确率")
    inspect("audit-mobile","#fb-source-audit")
    page.click("#fb-overview")
    expect(find("#fb-identity")).to_contain_text("审计集")
    expect(find("#fb-confirmed")).to_contain_text("仅交叉核验通过")
    inspect("audit-metrics","#fb-metrics")
    assert find("#fb-metrics").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
    page.click("#console-language")
    page.set_viewport_size({"width":1440,"height":1000})
    page.select_option("#fb-mode","r8_raw")
    page.select_option("#fb-suite","field")
    for value in ["legacy","raw","collect","r6_raw","r6_collect","r7_raw","r7_collect"]:
        expect(find('#fb-mode option[value="'+value+'"]')).to_be_disabled()
    expect(find("#fb-seed")).to_have_value("636013717")
    field_seed=int(os.environ.get("SAHARA_FIELD_SEED") or "636013717")
    page.fill("#fb-seed",str(field_seed))
    expect(find("#fb-pairs")).to_have_value("200")

    def field_run(collect,path):
        with page.expect_response(lambda r:r.url.endswith("/fact-benchmark")) as completed:
            page.click("#fb-other-mode" if collect else "#fb-run")
        response=completed.value
        assert response.status==200,response.status
        expected={"version":"synthetic-alert-review-v9","suite":"field","collect":collect,"seed":field_seed,"pairs":200}
        assert response.request.post_data_json==expected
        data=response.json()
        report=data["report"]
        assert all(report[k]==v for k,v in expected.items())
        expect(find("#fb-output")).to_contain_text(data["report_sha256"])
        expect(find("#fb-identity")).to_contain_text("Field")
        expect(find("#fb-compare")).to_have_value("r7")
        for k,n in report["paired_r7"].items():
            expect(find("#fb-pair-"+k)).to_contain_text(str(n)+" / 200")
        for side,arm in enumerate(["baseline","previous","r4","r5","r6","r7","review"],1):
            cell=find('#fb-metrics tr[data-metric="correct"] td').nth(side)
            expect(cell.locator("small")).to_have_text(str(report[arm]["correct"])+" / 200")
        for panel,k in [("shared","shared_failures"),("safety","safety_failures"),("checks","improvement_failures")]:
            failed=find('#fb-'+panel+' li[data-passed="false"]').evaluate_all("items=>items.map(e=>e.dataset.check)")
            assert sorted(failed)==sorted(report[k])
        for arm in ["r7","r6","raw"]:
            cohort=report["recovery"][arm]
            card=find("#fb-recovery-"+arm)
            assert cohort["wrong"]==cohort["common"]+cohort["prevented"]
            assert report["review"]["previously_wrong"]==cohort["common"]+cohort["new_wrong"]
            assert report["review"]["corrected"]==cohort["common_after"]+cohort["excluded_corrections"]
            for key,fields in [("wrong",["corrected"]),("common",["common_before","common_after"]),
                               ("counter_common",["counter_before","counter_after"]),("new_wrong",["excluded_corrections"]),
                               ("prevented",["prevented_correct"])]:
                row=card.locator('[data-cohort="'+key+'"]')
                for k in fields:
                    expect(row).to_contain_text(str(cohort[k])+" / "+str(cohort[key]))
            for k in ["terminal_wrong","rescued","unresolved","regressed"]:
                expect(card.locator('[data-cohort="'+k+'"]')).to_contain_text("· "+str(cohort[k]))
        from fractions import Fraction
        warnings=joint=ranked=rank_joint=0
        for side,arm in enumerate(["r7","review"]):
            cal=report["calibration"][arm]
            def shown(key):
                return find('#fb-calibration [data-measure="'+key+'"] strong').nth(side)
            assert cal["known_pairs"] and cal["assessed"]>0
            squared=0
            for case in report["cases"]:
                signals={e["id"]:e["signal"] for e in case["events"]}
                q=case["r7_reliability" if arm=="r7" else "reliability"]
                for src in q["sources"]:
                    actual=int(signals[src["event_id"]]==case["truth"])
                    squared+=(src["weight"]/10000-actual)**2
                    if arm=="review":
                        assert 0<=src["panel_agreed"]<=src["panel_history"]<=src["history"]
                        smoothed=Fraction(src["agreed"]+1, src["history"]+2)
                        if src["panel_history"]:
                            smoothed=(smoothed+Fraction(src["panel_agreed"]+1, src["panel_history"]+2))/2
                        assert src["weight"]==int(10000*smoothed+Fraction(1,2))
                if arm=="review":
                    by_origin={s["origin"]:signals[s["event_id"]] for s in q["sources"]}
                    links={frozenset((p["left"],p["right"])) for p in q["links"]}
                    for w in q["warnings"]:
                        assert w["peer"]!=w["split"]
                        assert frozenset((w["left"],w["right"])) not in links
                        warnings+=1
                        joint+=int(all(by_origin[w[k]]!=case["truth"] for k in ["left","right"]))
                    for w in q["ranked"]:
                        assert w["left"]!=w["right"] and w["history"]>0
                        ranked+=1
                        rank_joint+=int(all(by_origin[w[k]]!=case["truth"] for k in ["left","right"]))
            assert abs(cal["brier"]-squared/cal["assessed"])<1e-10
            assert abs(float(shown("brier").inner_text())-cal["brier"])<0.0000051
            for key,num,den in [("trusted_wrong","trusted_wrong","trusted"),("low_correct","low_correct","low"),("joint_wrong","joint_wrong","links"),
                                ("precision","matched","links"),("recall","matched","family_pairs")]:
                expect(shown(key)).to_contain_text(str(cal[num])+" / "+str(cal[den]))
        score=report["calibration"]["review"]
        assert (warnings,joint)==(score["warnings"],score["warning_joint_wrong"])
        expect(find("#fb-warning-total")).to_have_text("R8 single-test warnings · "+str(warnings))
        expect(find("#fb-warning-matches")).to_contain_text(str(score["warning_matches"])+" / "+str(warnings))
        expect(find("#fb-warning-errors")).to_contain_text(str(joint)+" / "+str(warnings))
        if not warnings:
            expect(find("#fb-show-warning")).to_be_disabled()
            expect(find("#fb-warning-errors")).to_contain_text("0 / 0 (—)")
        assert (ranked,rank_joint)==(score["ranked"],score["ranked_joint_wrong"])
        expect(find("#fb-ranked-total")).to_have_text("R8 mutual top-ranked pairs · "+str(ranked))
        expect(find("#fb-ranked-matches")).to_contain_text(str(score["ranked_matches"])+" / "+str(ranked))
        expect(find("#fb-ranked-errors")).to_contain_text(str(rank_joint)+" / "+str(ranked))
        if not ranked:
            expect(find("#fb-show-ranked")).to_be_disabled()
            expect(find("#fb-ranked-errors")).to_contain_text("0 / 0 (—)")
        settled=[c["id"] for c in report["cases"] if c["review"]["timeline"][-1]["action"]=="settle"]
        assert len(settled)==report["limits"]["settled"]
        if settled:
            page.click("#fb-show-settled")
            assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==settled
            page.click("#fb-overview")
        else:
            expect(find("#fb-show-settled")).to_be_disabled()
        with page.expect_download() as downloaded:
            page.click("#fb-download")
        assert downloaded.value.path().read_bytes()==response.body()
        if path:
            downloaded.value.save_as(path)
        return data

    no_additions=field_run(False,os.environ.get("SAHARA_ACCEPT_R8_RAW"))
    collected=field_run(True,os.environ.get("SAHARA_ACCEPT_R8_FIELD"))
    result=collected["report"]
    first=no_additions["report"]
    assert first["collection"]["original_sha256"]==result["collection"]["original_sha256"]
    for a,b in zip(first["cases"],result["cases"]):
        assert a["review"]["metrics"]==b["raw_metrics"]
    inspect("field-recovery","#fb-recovery")
    inspect("field-calibration","#fb-calibration")
    flagged=[c for c in result["cases"] if c["reliability"]["warnings"]]
    if flagged:
        page.click("#fb-show-warning")
        expect(find("#fb-filter")).to_have_value("warning")
        assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==[c["id"] for c in flagged]
        example=max(flagged,key=lambda c:len(c["reliability"]["warnings"]))
        page.select_option("#fb-case",str(example["id"]))
        q=example["reliability"]
        rows=find("#fb-source-warnings .fb-pair-warning")
        expect(rows).to_have_count(len(q["warnings"]))
        for i,w in enumerate(q["warnings"]):
            for key in ["peer","split"]:
                expect(rows.nth(i)).to_have_attribute("data-"+key,str(w[key]).lower())
            expect(rows.nth(i)).to_contain_text("Peer-majority test only" if w["peer"] else "Split-panel test only")
            for k in ["left","right"]:
                expect(rows.nth(i)).to_contain_text(w[k].replace("source-","Source "))
        expect(find("#fb-source-warnings")).to_contain_text("Sharing is blocked")
        expect(find("#fb-source-links .fb-link")).to_have_count(len(q["links"]))
        inspect("field-warning","#fb-source-warnings")
        page.click("#fb-overview")
    ranked_cases=[c for c in result["cases"] if c["reliability"]["ranked"]]
    if ranked_cases:
        page.click("#fb-show-ranked")
        expect(find("#fb-filter")).to_have_value("ranked")
        assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==[c["id"] for c in ranked_cases]
        example=max(ranked_cases,key=lambda c:len(c["reliability"]["ranked"]))
        page.select_option("#fb-case",str(example["id"]))
        q=example["reliability"]
        rows=find("#fb-source-ranked .fb-pair-ranked")
        expect(rows).to_have_count(len(q["ranked"]))
        for i,pair in enumerate(q["ranked"]):
            expect(rows.nth(i)).to_contain_text("Past cases "+str(pair["history"])+" · excess (ten-thousandths) "+str(pair["excess"]))
            for k in ["left","right"]:
                expect(rows.nth(i)).to_contain_text(pair[k].replace("source-","Source "))
        expect(find("#fb-source-ranked")).to_contain_text("Votes stay unchanged")
        page.set_viewport_size({"width":320,"height":740})
        assert find("#fb-source-ranked").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
        inspect("field-ranked","#fb-source-ranked")
        page.set_viewport_size({"width":1440,"height":1000})
        page.click("#fb-overview")
    for arm in ["r7","r6","raw"]:
        for key in ["common","counter_common","new_wrong","regressed","rescued"]:
            def in_cohort(c):
                before=c["raw_metrics"] if arm=="raw" else c[arm]["metrics"]
                now=c["review"]["metrics"]
                return {"common":before["previously_wrong"] and now["previously_wrong"],
                    "counter_common":before["wrong_with_counter"] and now["wrong_with_counter"],
                    "new_wrong":not before["previously_wrong"] and now["previously_wrong"],
                    "regressed":before["correct"] and now["wrong"],"rescued":before["wrong"] and now["correct"]}[key]
            ids=[c["id"] for c in result["cases"] if in_cohort(c)]
            assert len(ids)==result["recovery"][arm][key]
            button=find('#fb-recovery-'+arm+' [data-cohort="'+key+'"]')
            if not ids:
                expect(button).to_be_disabled()
                continue
            button.click()
            expect(find("#fb-filter")).to_have_value("cohort."+arm+"."+key)
            assert [int(x) for x in find("#fb-case option").evaluate_all("items=>items.map(e=>e.value)")]==ids
            if arm!="raw":
                expect(find("#fb-compare")).to_have_value(arm)
            expect(find("#fb-raw-verdict")).to_contain_text("R8 without additions")
            page.click("#fb-overview")
    page.select_option("#fb-compare","r7")
    page.click("#fb-cases")
    page.select_option("#fb-filter","")
    chosen=next(c for c in result["cases"] if c["r7"]["trace"]["steps"] and c["review"]["trace"]["steps"])
    page.select_option("#fb-case",str(chosen["id"]))
    expect(find("#fb-previous-audit")).to_contain_text("Same-stream R7")
    expect(find("#fb-sources .fb-previous")).to_have_count(len(chosen["r7_reliability"]["sources"]))
    for s in chosen["reliability"]["sources"]:
        source=find('#fb-sources [data-event-id="'+str(s["event_id"])+'"]')
        expect(source.locator(".fb-panel-agreement")).to_have_text("Panel agreement "+str(s["panel_agreed"])+" / "+str(s["panel_history"]))
    for arm in ["r7","review"]:
        page.click("#fb-send-"+arm)
        trace=json.loads(find("#trial-facts textarea").input_value())
        assert trace["steps"]==chosen[arm]["trace"]["steps"] and trace["benchmark"]["arm"]==arm
        assert trace["benchmark"]["report_sha256"]==collected["report_sha256"]
        with page.expect_response(lambda r:r.url.endswith("/fact-review")) as check:
            find("#trial-facts button").nth(1).click()
        assert check.value.status==200 and check.value.json()["benchmark"]==trace["benchmark"]
        expect(find("#fb-final")).to_contain_text(chosen[arm]["verdict"].capitalize())
        expect(find("#fb-verification")).to_contain_text("synthetic-alert-review-v9")
        page.fill("#trial-facts textarea","")
    # Archive traces must remain reproducible. They cannot inherit the loaded v9 verdict.
    for version,seed,title,digest in [
        (7,1450202586,"R8 initial archive","39698a746a838662bd27efffefce1c918f9ff42839649c6b29867ff4349b6ddb"),
        (8,1664318056,"R8 second archive","01667690c793500bbf715cdf3b35dbf936dc45887cbe917510956fbb431f6c08")]:
        old={"version":"synthetic-alert-review-v"+str(version),"seed":seed,"pairs":200,"suite":"field","collect":True}
        archived=page.evaluate("""async input=>{
          const reply=await api("/api/v1/ai-trials/fact-benchmark",{method:"POST",body:JSON.stringify(input)});
          const run=await reply.json();
          const c=run.report.cases.find(x=>x.review.trace.steps.length && x.r7.trace.steps.length);
          return {id:c.id,hash:run.report_sha256,r7:c.r7.trace,review:c.review.trace};
        }""",old)
        assert archived["hash"]==digest
        for arm in ["review","r7"]:
            ref=dict(old,case_id=archived["id"],arm=arm,report_sha256=digest)
            page.fill("#trial-facts textarea",json.dumps(dict(archived[arm],benchmark=ref)))
            with page.expect_response(lambda r:r.url.endswith("/fact-review")) as check:
                find("#trial-facts button").nth(1).click()
            assert check.value.status==200 and check.value.json()["benchmark"]==ref
            expect(find("#fb-verification")).to_contain_text(title)
            expect(find("#fb-verification")).to_contain_text(digest)
            expect(find("#fb-final")).to_contain_text("No matching report loaded")
            page.fill("#trial-facts textarea","")
    page.set_viewport_size({"width":320,"height":740})
    page.click("#console-language")
    expect(find("#fb-identity")).to_contain_text("合成观测集")
    expect(find("#fb-source-audit")).to_contain_text("缺少分组历史时只取同伴值")
    expect(find("#fb-source-audit")).to_contain_text("分组参照一致")
    page.click("#fb-overview")
    expect(find("#fb-calibration")).to_contain_text("来源校准")
    expect(find("#fb-warning-score")).to_contain_text("单项检验显著时禁止共享")
    expect(find("#fb-ranked-score")).to_contain_text("排名未作显著性判断")
    assert find("#fb-calibration").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
    expect(find("#fb-recovery")).to_contain_text("固定错例对照")
    inspect("field-metrics-mobile","#fb-metrics")
    inspect("field-calibration-mobile","#fb-calibration")
    assert find("#fb-metrics").evaluate("e=>e.scrollWidth<=e.parentElement.clientWidth+1")
    assert not errors,errors
    browser.close()
`, []string{hub.URL, f.admin})
}
