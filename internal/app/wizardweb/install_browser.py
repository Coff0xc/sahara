"""Real executable and Chromium. Use only the supplied loopback origin."""

import json
import os
from pathlib import Path
import sys

from playwright.sync_api import expect, sync_playwright


def step():
    # Never emit raw assertions, the launch link or local profile data.
    print(".", end="", flush=True)


def layouts():
    for width in (1440, 390, 320):
        page.set_viewport_size({"width": width, "height": 844})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        assert page.evaluate("""Array.from(document.querySelectorAll("button,dd,code"))
          .filter(el => el.offsetWidth).every(el => el.scrollWidth <= el.clientWidth + 1)""")


case = json.load(sys.stdin)
base, key = case["url"].split("#")
assert base.startswith("http://127.0.0.1:") and len(key) == 64
target = Path(case["target"])
outcome = case["outcome"]
assert outcome in ("install", "cancel", "conflict")
with sync_playwright() as p:
    step()
    browser = p.chromium.launch(
        executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking", "--disable-sync", "--no-first-run",
              "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"],
    )
    try:
        page = browser.new_page(service_workers="block", accept_downloads=False)
        page.set_default_timeout(10000)
        page.route("**/*", lambda route: route.continue_() if route.request.url.startswith(base) else route.abort())
        errors, requests = [], []
        page.on("pageerror", lambda _: errors.append("script error"))
        page.on("request", lambda r: requests.append((r.url, r.post_data, r.headers)))
        step()
        page.goto(base)
        expect(page.locator("#check")).to_be_disabled()
        expect(page.locator("#notice")).to_contain_text("完整链接")
        assert case["pin"] not in page.content()
        page.locator("#language").click()
        expect(page.locator("#notice")).to_contain_text("Web Crypto")
        page.goto("about:blank")
        page.goto(case["url"])
        expect(page.locator("#check")).to_be_enabled()
        assert page.url == base
        assert page.locator("input:not([type=checkbox]),textarea,select").count() == 0
        step()
        layouts()
        expect(page.locator("#intro h1")).to_have_text("Install Sahara locally")
        page.locator("#check").click()
        expect(page.locator("#review")).to_be_visible()
        expect(page.locator("#review h1")).to_have_text("Review installation")
        layouts()
        page.locator("#language").click()
        expect(page.locator("html")).to_have_attribute("lang", "zh-CN")
        step()
        expect(page.locator("#target")).to_have_text(str(target))
        expect(page.locator("#digest")).to_have_text(case["pin"])
        expect(page.locator("#version")).to_contain_text(case["version"])
        expect(page.locator("#platform")).to_have_text(case["platform"])
        expect(page.locator("#approve")).not_to_be_checked()
        expect(page.locator("#install")).to_be_disabled()
        layouts()
        step()
        assert not target.parent.exists()
        if outcome == "cancel":
            page.locator("#review .cancel").click()
            expect(page.locator("#title")).to_have_text("安装已取消")
            expect(page.locator("#message")).to_contain_text("没有创建目录")
            assert not target.parent.exists()
        else:
            page.locator("#approve").check()
            expect(page.locator("#install")).to_be_enabled()
            page.locator("#language").click()
            expect(page.locator("#approve")).to_be_checked()
            expect(page.locator("#install")).to_be_enabled()
            expect(page.locator("#digest")).to_have_text(case["pin"])
            page.locator("#language").click()
            page.locator("#approve").uncheck()
            expect(page.locator("#install")).to_be_disabled()
            if outcome == "conflict":
                # This fresh fixture path belongs to this test. Simulate an
                # unrelated writer appearing after the preview.
                target.parent.mkdir()
                (target.parent / "preserve.txt").write_bytes(b"preserve")
            page.locator("#approve").check()
            page.locator("#install").click()
            if outcome == "conflict":
                expect(page.locator("#title")).to_have_text("未能完成安装")
                expect(page.locator("#message")).to_contain_text("安装目标已存在")
                assert not target.exists() and (target.parent / "preserve.txt").read_bytes() == b"preserve"
            else:
                expect(page.locator("#title")).to_have_text("程序已安装并核验", timeout=30000)
                expect(page.locator("#message")).to_contain_text("尚未创建站点")
                expect(page.locator("#installed")).to_have_text(str(target))
                expect(page.locator("#command")).to_contain_text("wizard --site")
                assert target.is_file()
        step()
        if outcome != "install":
            expect(page.locator("#next")).to_be_hidden()
        layouts()
        step()
        page.locator("#language").click()
        expect(page.locator("#title")).to_have_text({
            "install": "Program installed and verified", "cancel": "Installation canceled",
            "conflict": "Installation failed"}[outcome])
        if outcome == "conflict":
            expect(page.locator("#message")).to_contain_text("destination already exists")
        layouts()
        assert not errors
        sent = []
        for url, body, headers in requests:
            if url == "about:blank":
                continue
            assert url.startswith(base) and key not in url and key not in repr(headers)
            if body:
                assert url == base + "api/install" and key not in body
                sent.append(json.loads(body))
        assert len(sent) == 2
        check, final = sent
        assert set(check) == {"action", "nonce"} and check["action"] == "check"
        if outcome == "cancel":
            assert set(final) == {"action", "nonce"} and final["action"] == "cancel"
        else:
            assert set(final) == {"action", "nonce", "checked_nonce", "approved"}
            assert final["checked_nonce"] == check["nonce"] and final["approved"] is True
            assert final["action"] == "install"
    finally:
        browser.close()
