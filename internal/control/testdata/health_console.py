"""Run via TestHealthConsole against its private loopback test server."""

import asyncio
import os

from playwright.async_api import async_playwright, expect


async def check(url: str, token: str) -> None:
    async with async_playwright() as runner:
        browser = await runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"), args=[
            "--disable-background-networking", "--disable-component-update", "--disable-sync",
            "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            await page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(url + "/") else r.abort())
            page.set_default_timeout(5000)
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            await page.goto(url)
            await page.locator("#token").fill(token)
            await page.locator("#login-form button").click()
            await expect(page.locator("#health-ready")).to_have_text("存储就绪")
            # Use the keyboard to find a real management surface and return.
            await page.keyboard.press("Control+k")
            search = page.locator("#workspace-search-dialog")
            await expect(search).to_be_visible()
            await expect(page.locator("#workspace-query")).to_be_focused()
            await page.locator("#workspace-query").fill("不匹配的入口")
            await expect(page.locator("#workspace-search-status")).to_have_text("没有符合条件的入口")
            await page.locator("#workspace-query").fill("报告")
            await page.keyboard.press("ArrowDown")
            await expect(page.locator("#workspace-results button").first).to_be_focused()
            await page.keyboard.press("Enter")
            await expect(page.locator("#ops-report-panel")).to_be_visible()
            await expect(page.locator("#page-title")).to_be_focused()
            await expect(page.locator("#crumb")).to_contain_text("运营管理")
            await page.locator('[data-tab="overview"]').click()
            await expect(page.locator("#health-ready")).to_have_text("存储就绪")

            await expect(page.locator("#health-coverage")).to_contain_text("最近一次中心备份试恢复")
            await expect(page.locator("#health-capacity progress")).to_have_count(3)
            await expect(page.locator("#health-warning")).to_contain_text("53 条通知进入死信")
            await expect(page.locator("#health-warning")).to_contain_text("中心自动清理已停用")
            await expect(page.locator("#health-warning")).to_contain_text("普通事件已使用 80%")
            await expect(page.locator("#health-queues")).to_contain_text("积压未知")
            await expect(page.locator("#effective-policy-rows")).to_contain_text("未收到容量上报")
            await page.set_viewport_size({"width": 390, "height": 844})
            assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await page.locator("#workspace-search").click()
            await expect(search).to_be_visible()
            assert await search.evaluate("d => d.scrollWidth <= d.clientWidth")
            await page.keyboard.press("Escape")
            await expect(search).to_be_hidden()
            await page.locator("#health-nodes").click()
            await expect(page.locator("#node-rows")).to_contain_text("edge-01")
            await page.locator('[data-tab="overview"]').click()
            await page.locator("#health-dead").click()
            await expect(page.locator("#delivery-filter")).to_have_value("dead_letter")
            await expect(page.locator("#delivery-rows tr")).to_have_count(50)
            assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await page.locator("#delivery-next").click()
            await expect(page.locator("#delivery-rows tr")).to_have_count(3)
            await expect(page.locator("#delivery-rows")).to_contain_text("event-053")
            await page.locator("#delivery-prev").click()
            await expect(page.locator("#delivery-rows tr")).to_have_count(50)
            await page.locator("#delivery-filter").select_option("delivered")
            await expect(page.locator("#delivery-empty")).to_be_visible()
            await expect(page.locator("#delivery-rows tr")).to_have_count(0)
            await page.route(
                "**/api/v1/overview",
                lambda route: route.fulfill(
                    status=503, json={"detail": {"code": "storage_unavailable"}}
                ),
            )
            await page.locator('[data-tab="overview"]').click()
            await expect(page.locator("#brief-status")).to_contain_text("同步失败")
            await expect(page.locator("#runtime-status")).to_be_hidden()
            await expect(page.locator("#control-health")).to_be_visible()
            await page.unroute("**/api/v1/overview")
            await page.locator("#refresh").click()
            await expect(page.locator("#runtime-status")).to_be_visible()
            await expect(page.locator("#notice")).to_be_hidden()
            assert not errors, errors
        finally:
            await browser.close()


if __name__ == "__main__":
    asyncio.run(check(input(), input()))
