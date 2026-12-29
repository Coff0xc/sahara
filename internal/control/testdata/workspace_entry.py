"""Local E40 navigation and cold console checks. No credentials or response logs."""
import json
import math
import os
import re
import sys
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

profiles = json.loads(input())
mode = os.environ.get("SAHARA_E40_COMPARE", "")
N = 30 if mode == "full" else 1
tabs = {"hq": "enterprise", "region": "event-search", "site": "scenarios", "lab": "ai-trials"}
controls = {
    "hq": "#regional-refresh",
    "region": '#event-search-form button[type="submit"]',
    "site": "#refresh",
    "lab": "#trial-score",
}
stage = "launch"
samples = []
# Only the signed federation summary is replaced by a fixed synthetic response.
# Account, grants, search, deployments, audit and trials use the local fixtures.
snapshot = {
    "level": "headquarters", "tenant_id": "synthetic", "regions": [],
    "from": "2026-01-01T00:00:00Z", "until": "2026-01-01T01:00:00Z",
    "totals": {"current": 0, "missing": 1, "stale": 0, "conflict": 0},
}


def start(browser, role, lang, side):
    profile = profiles[role]
    origin = profile[side]
    assert re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", origin)
    ctx = browser.new_context(viewport={"width": 1440, "height": 900},
                              service_workers="block", reduced_motion="reduce")
    ctx.add_init_script("localStorage.setItem('ui.language'," + json.dumps(lang) + ")")
    page = ctx.new_page()
    page.set_default_timeout(8000)
    errors = []
    page.on("pageerror", lambda error: errors.append("script"))
    def response(r):
        if r.status >= 400:
            path = urlsplit(r.url).path
            code = path if re.fullmatch(r"/[a-z./-]{1,90}", path) else "other"
            errors.append("response-" + str(r.status) + "-" + code)

    page.on("response", response)

    def guard(route):
        url = route.request.url
        if not url.startswith(origin + "/"):
            errors.append("outside")
            return route.abort()
        if url == origin + "/api/v1/enterprise/overview":
            return route.fulfill(json=snapshot)
        route.continue_()

    ctx.route("**/*", guard)
    return ctx, page, origin, errors


def login(page, role):
    page.evaluate("(auth) => enterOperatorWorkspace(auth)", profiles[role]["session"])


def visit(browser, role, lang, side, index):
    global stage
    stage = f"{side}-{role}-{lang}-{index}-open"
    ctx, pg, origin, errors = start(browser, role, lang, side)
    try:
        pg.goto(origin)
        stage = f"{side}-{role}-{lang}-{index}-core"
        result = pg.evaluate("""async ([auth, tab, selector]) => {
          await enterOperatorWorkspace(auth);
          if (state.tab !== tab) await openTab(tab);
          const end = performance.now() + 6500;
          function available() {
            const b = document.querySelector(selector);
            return state.tab === tab && b && !b.disabled && b.getClientRects().length &&
              !document.querySelector("#task-line").hasAttribute("aria-busy") &&
              (tab !== "enterprise" || document.getElementById("regional-totals").textContent.length);
          }
          while (!available() && performance.now() < end) await new Promise(requestAnimationFrame);
          await new Promise(requestAnimationFrame);
          const ready = performance.now();
          const entries = [...performance.getEntriesByType("navigation"), ...performance.getEntriesByType("resource")];
          return {ready,ok:Boolean(available()),lang:document.documentElement.lang,
            transfer:entries.reduce((n,r)=>n+r.transferSize,0),
            encoded:entries.reduce((n,r)=>n+r.encodedBodySize,0),
            decoded:entries.reduce((n,r)=>n+r.decodedBodySize,0), requests:entries.length,
            benchmark:entries.some(r=>r.name.endsWith("/fact-benchmark.js"))};
        }""", [profiles[role]["session"], tabs[role], controls[role]])
        if errors:
            stage += "-" + errors[0]
        assert result["lang"] == lang and result["ok"] and not errors
        assert result["transfer"] > 0 and result["encoded"] > 0
        if side == "after":
            assert result["benchmark"] == (role == "lab")
        result.update(index=index, role=role, language=lang, side=side)
        samples.append(result)
        print("E40 sample " + json.dumps(result, separators=(",", ":")), flush=True)
    finally:
        ctx.close()


def navigation(browser, lang):
    global stage
    for role, tab in tabs.items():
        stage = "nav-" + lang + "-" + role
        ctx, pg, origin, errors = start(browser, role, lang, "after")
        try:
            pg.goto(origin + "/#work/" + tab)
            login(pg, role)
            expect(pg.locator("#" + tab + "-panel")).to_be_visible()
            expect(pg.locator(controls[role])).to_be_enabled()
            entry = pg.locator("#workspace-role-entry")
            expect(entry).to_be_visible()
            assert entry.evaluate("(el,tab)=>[...el.options].some(x=>x.value===tab)", tab)
            assert entry.get_attribute("aria-label") == ("Open by task" if lang == "en" else "按职责进入")
            pg.reload()
            login(pg, role)
            expect(pg.locator("#" + tab + "-panel")).to_be_visible()
            pg.click("#console-language")
            expect(entry).to_have_attribute("aria-label", "按职责进入" if lang == "en" else "Open by task")
            if role == "region":
                stage += "-history"
                pg.click('[data-tab="enterprise"]')
                pg.go_back()
                expect(pg.locator("#event-search-panel")).to_be_visible()
                pg.go_forward()
                expect(pg.locator("#enterprise-panel")).to_be_visible()
                entry.select_option("event-search")
                expect(pg.locator("#event-search-panel")).to_be_visible()
                pg.evaluate("location.hash='#work/ai-trials'")
                expect(pg).to_have_url(origin + "/#work/event-search")
                assert not pg.evaluate("performance.getEntriesByType('resource').some(e=>e.name.endsWith('/fact-benchmark.js'))")
                stage += "-cancel"
                # The first read watches abort. The second completes late despite
                # the abort. Neither may deliver a previous view's payload.
                assert pg.evaluate("""async () => {
                  const original=window.fetch; let stopped=false,finish;
                  window.fetch=(url,opts)=>new Promise((resolve,reject)=>{
                    if(url.endsWith("/pending")){
                       opts.signal.addEventListener("abort",()=>{stopped=true;reject(new DOMException("cancelled","AbortError"))});
                    } else finish=()=>resolve(new Response('{"old":"zone-one"}'));
                  });
                  try{
                    const result=promise=>promise.then(()=>"leaked",e=>e.name);
                    const waiting=result(json("/pending")), late=result(json("/late"));
                    await openTab("enterprise"); finish();
                    return stopped && (await waiting)==="WorkspaceReadCancelled" &&
                      (await late)==="WorkspaceReadCancelled" && !document.body.innerText.includes("zone-one");
                  }finally{window.fetch=original}
                }""")
                stage += "-body"
                # Deliver headers first, then finish parsing in a different
                # view. Only the read-only POST should receive an abort.
                assert pg.evaluate("""async () => {
                  await openTab("event-search");
                  const original=window.fetch;
                  const signals=[], release=[];
                  window.fetch=(url,opts)=>{
                    signals.push(opts.signal);
                    return Promise.resolve({ok:true,json:()=>new Promise(resolve=>release.push(resolve))});
                  };
                  try{
                    const result=promise=>promise.then(()=>"leaked",e=>e.name);
                    const search=result(json("/api/v1/event-search",{method:"POST",body:"{}"}));
                    const mutation=result(json("/synthetic-write",{method:"POST",body:"{}"}));
                    await new Promise(resolve=>setTimeout(resolve,0));
                    await openTab("enterprise");
                    if(release.length!==2) return false;
                    for(const done of release)done({previous:"other-scope"});
                    const dropped=(await search)==="WorkspaceReadCancelled" && (await mutation)==="WorkspaceReadCancelled";
                    return dropped && !signals[1].aborted && (!AbortSignal.any || signals[0].aborted);
                  }finally{window.fetch=original}
                }""")
                stage += "-scope"
                # A fresh immutable permission snapshot invalidates data even
                # when the role, page and token have stayed the same.
                assert pg.evaluate("""async () => {
                  const original=window.fetch, prior=state.enterprise;
                  let finish;
                  window.fetch=()=>new Promise(resolve=>finish=()=>resolve(new Response('{"old":true}')));
                  try{
                    const old=json("/synthetic-snapshot").then(()=>"leaked",e=>e.name);
                    state.enterprise={...prior};
                    finish();
                    return (await old)==="WorkspaceReadCancelled";
                  }finally{window.fetch=original; state.enterprise=prior}
                }""")
            if role == "lab":
                stage += "-once"
                pg.click('[data-tab="audit"]')
                entry.select_option("ai-trials")
                expect(pg.locator("#fb-title")).to_be_visible()
                assert pg.evaluate("document.head.querySelectorAll('script[src=\"/assets/fact-review.js\"]').length") == 1
            if errors:
                stage += "-" + errors[0]
            assert not errors
        finally:
            ctx.close()
    stage = "module-retry-" + lang
    ctx, pg, origin, errors = start(browser, "lab", lang, "after")
    try:
        pg.goto(origin)
        login(pg, "lab")
        pg.route("**/assets/fact-benchmark.js",lambda r:r.abort(),times=1)
        pg.click('[data-tab="ai-trials"]')
        expect(pg.locator("#notice")).to_be_visible()
        expect(pg.locator("#audit-panel")).to_be_visible()
        pg.click('[data-tab="ai-trials"]')
        expect(pg.locator("#fb-title")).to_be_visible()
        assert not errors
    finally:
        ctx.close()
    stage = "individual-" + lang
    ctx, pg, origin, errors = start(browser, "region", lang, "after")
    try:
        pg.goto(origin + "/?assets=individual#work/event-search")
        login(pg, "region")
        expect(pg.locator("#event-search-form")).to_be_visible()
        assert pg.evaluate("performance.getEntriesByType('resource').some(r=>r.name.endsWith('/app.js'))")
        assert not errors
    finally:
        ctx.close()
    print("E40 navigation " + lang + " PASS",flush=True)


try:
    with sync_playwright() as p:
        b = p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"), args=[
            "--disable-background-networking","--disable-sync","--no-proxy-server",
            "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
        print("E40 Chromium " + b.version,flush=True)
        try:
            if mode:
                for n in range(N):
                    for lang in ["zh-CN","en"]:
                        for role in tabs:
                            order = ["before","after"] if n%2 == 0 else ["after","before"]
                            for side in order:
                                visit(b, role, lang, side, n)
                for lang in ["zh-CN","en"]:
                    for role in tabs:
                        for side in ["before","after"]:
                            group = [s for s in samples if (s["role"],s["language"],s["side"]) == (role,lang,side)]
                            assert len(group) == N
                            info = {"role":role,"language":lang,"side":side,"n":N}
                            for metric in ["ready","transfer","encoded","decoded","requests"]:
                                info[metric] = sorted(s[metric] for s in group)[math.ceil(N*.75)-1]
                            print("E40 p75 " + json.dumps(info,separators=(",",":")),flush=True)
            for lang in ["zh-CN","en"]:
                navigation(b, lang)
        finally:
            b.close()
except Exception as e:
    print("E40 FAILED " + stage + " " + type(e).__name__,flush=True)
    sys.exit(1)
