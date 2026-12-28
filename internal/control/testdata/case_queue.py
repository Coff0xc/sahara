"""Isolated control fixture, synthetic credentials provided via stdin."""
import os

from playwright.sync_api import expect, sync_playwright

url, admin, key, password, case_id = (input().strip() for _ in range(5))
assert url.startswith("http://127.0.0.1:")

with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
    try:
        page = browser.new_page(viewport={"width": 1440, "height": 920})
        page.set_default_timeout(6000)
        errors = []
        page.on("pageerror", lambda err: errors.append(str(err)))
        page.goto(url)
        page.locator("#token").fill(admin)
        page.locator("#login-form button").click()
        expect(page.locator("#overview-panel")).to_be_visible()
        nav = page.locator('[data-tab="case-queue"]')
        nav.click()
        card = page.locator('[data-case-id="' + case_id + '"]')
        expect(card).to_contain_text("未分配")
        card.get_by_role("button", name="领取", exact=True).click()
        expect(card).to_contain_text("本地管理员")
        card.locator("select").select_option("test-analyst")
        card.get_by_role("button", name="转派", exact=True).click()
        expect(card.locator("p").first).to_contain_text("test-analyst")
        page.locator("#logout").click()
        expect(page.locator("#case-queue-content")).to_be_empty()
        page.locator("#token").fill(key)
        page.locator("#operator-password").fill(password)
        with page.expect_response(
            lambda r: r.request.method == "POST" and r.url == url.rstrip("/") + "/api/v1/operator/session",
            timeout=15_000,
        ) as request:
            page.locator("#login-form button").click()
        response = request.value
        assert response.ok, response.status
        expect(page.locator("#alerts-panel")).to_be_visible()
        nav.click()
        page.locator("#queue-owner").select_option("@mine")
        expect(card).to_contain_text("分派版本 2")
        card.get_by_role("button", name="变更历史").click()
        expect(card).to_contain_text("版本 1")
        card.get_by_role("button", name="结案").click()
        expect(card).to_contain_text("已结案")
        card.get_by_role("button", name="重开").click()
        expect(page.locator("#queue-list")).to_contain_text("没有符合条件")
        page.locator("#queue-owner").select_option("@unassigned")
        expect(card).to_contain_text("分派版本 4")
        page.set_viewport_size({"width": 390, "height": 844})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        card.get_by_role("button", name="查看案件").click()
        expect(page.locator("#case-panel")).to_be_visible()
        expect(page.locator("#case-status")).to_contain_text("案件修订")
        panel = page.locator("#case-panel")
        panel.get_by_role("button", name="证据覆盖").click()
        expect(panel).to_contain_text("仅统计当前案卷")
        panel.get_by_role("button", name="防御验证").click()
        expect(page.locator("#defense-create [name=case_id]")).to_have_value(case_id)
        page.locator("#defense-create button").click()
        detail = page.locator("#defense-detail")
        expect(detail).to_contain_text("证据不足")
        expect(detail.get_by_role("button", name="批准运行")).to_have_count(0)
        expect(detail.get_by_role("button", name="下载冻结案卷")).to_have_count(0)
        expect(page.locator("#defense-list .defense-item")).to_have_count(1)
        page.locator("#defense-filter").fill("absent")
        expect(page.locator("#defense-list")).to_contain_text("没有匹配")
        page.locator("#defense-filter").fill("")
        page.locator("#defense-list button").press("Enter")
        expect(detail).to_contain_text("缺少业务检查点")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        expect(page.locator("#case-queue-content")).to_be_empty()
        nav.click()
        card.get_by_role("button", name="调查时间线").click()
        expect(page.locator("#workflow-detail")).to_be_visible()
        assert not errors, errors
    finally:
        browser.close()
