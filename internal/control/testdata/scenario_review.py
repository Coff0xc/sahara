"""Only a temporary loopback HTTP sensor is reachable from this page."""
import os

from playwright.sync_api import expect, sync_playwright

base = input().strip()
template = input().strip()
title = {
    "artifact-search": "构建制品复核",
    "data-catalog": "数据目录复核",
    "device-handoff": "设备检修交接",
    "purchase-review": "采购订单复核",
    "shipment-review": "配送批次复核",
    "training-review": "培训计划复核",
}[template]
assert base.startswith("http://127.0.0.1:")

with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
    try:
        page = browser.new_page(viewport={"width": 1440, "height": 900}, locale="zh-CN")
        page.set_default_timeout(6000)
        issues = []
        page.on("pageerror", lambda e: issues.append(str(e)))
        page.on("console", lambda msg: issues.append(msg.text) if "Content Security Policy" in msg.text else None)
        page.route("**/*", lambda route: route.continue_() if route.request.url.startswith(base + "/") else route.abort())
        page.goto(base + "/status/reviews")
        expect(page.locator("h1")).to_have_text(title)
        expect(page.locator("li")).to_have_count(5)
        expect(page.locator("script,form,input,iframe")).to_have_count(0)
        for width, height in [(375,812), (390,844), (768,1024), (1366,768), (1440,900), (1920,1080), (320,840)]:
            page.set_viewport_size({"width": width, "height": height})
            assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            expect(page.locator("main")).to_have_css("max-width", "760px")
        page.get_by_role("link", name="刷新状态").click()
        expect(page.locator("li")).to_have_count(5)
        with page.expect_response(base + "/api/v2/reviews/status") as response:
            page.get_by_role("link", name="查看 JSON").click()
        result = response.value.json()
        assert result["template"] == template
        assert set(result) == {"template", "language", "observed_at", "current", "previous"}
        assert all(set(item) == {"status", "revision", "edition", "effective_at"}
                   for item in [result["current"], *result["previous"]])
        assert len(result["previous"]) == 5
        assert not issues, issues
    finally:
        browser.close()
