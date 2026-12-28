"""Exercise the actual embedded operator console with disposable synthetic users."""

import asyncio
import os

from playwright.async_api import async_playwright, expect


async def verify(url: str, password: str, keys: list[str]) -> None:
    async with async_playwright() as runner:
        browser = await runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"), args=[
            "--disable-background-networking", "--disable-component-update", "--disable-sync",
            "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            await page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(url + "/") else r.abort())
            page.set_default_timeout(6000)
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            page.on("response", lambda r: errors.append((r.status,r.url)) if r.status >= 400 and "/api/" in r.url else None)
            await page.goto(url)
            for key, tabs in zip(keys, [
                ["audit", "operators", "ops-report", "queue-review", "defense", "ai-trials", "external-observations"], ["alerts", "sessions", "workflow", "case-queue", "event-search", "defense", "external-observations"],
                ["sessions", "workflow", "aidecoy", "agents", "evidence-access"], ["approvals", "queue-review", "defense"], ["scenarios"]
            ], strict=True):
                await page.locator("#token").fill(key)
                await page.locator("#operator-password").fill(password)
                # Match the UI's 15s session deadline. Password verification under
                # race instrumentation can outlive a 5s DOM assertion. A failed
                # login must fail this test immediately without a second attempt.
                async with page.expect_response(
                    lambda r: r.request.method == "POST" and r.url == url.rstrip("/") + "/api/v1/operator/session",
                    timeout=15_000,
                ) as pending:
                    await page.locator("#login-form button").click()
                reply = await pending.value
                assert reply.ok, (tabs[0], reply.status)
                await expect(page.locator("#workspace")).to_be_visible()
                await expect(page.locator("#token")).to_have_value("")
                await expect(page.locator("#operator-password")).to_have_value("")
                await expect(page.locator("#export")).to_be_hidden()
                await expect(page.locator(".nav-button:visible")).to_have_count(len(tabs))
                # Workbench search follows the same role matrix as the sidebar.
                await page.locator("#workspace-search").click()
                await expect(page.locator("#workspace-search-dialog")).to_be_visible()
                await page.locator("#workspace-query").fill("nodes")
                await expect(page.locator("#workspace-search-status")).to_contain_text("没有符合")
                await page.locator("#workspace-query").fill(tabs[0])
                await expect(page.locator("#workspace-results button").first).to_be_visible()
                await page.keyboard.press("Escape")
                await expect(page.locator("#workspace-search-dialog")).to_be_hidden()
                assert await page.locator(".nav-region:visible").evaluate_all(
                    "(regions) => regions.every(r => [...r.querySelectorAll('.nav-button')].some(b => !b.hidden))"
                )

                assert await page.evaluate("!localStorage.length && !sessionStorage.length")
                await page.locator("#my-logins").click()
                dialog = page.locator("#operator-logins")
                await expect(dialog).to_be_visible()
                await expect(page.locator("#login-list")).to_contain_text("本次登录")
                if "operators" in tabs:
                    await expect(page.locator("#login-list li")).to_have_count(3)
                    await page.set_viewport_size({"width": 390, "height": 844})
                    assert await dialog.evaluate("d => d.scrollWidth <= d.clientWidth")
                    page.once("dialog", lambda d: d.accept())
                    await page.locator("#login-list-end").click()
                    await expect(page.locator("#login-list-info")).to_contain_text("已结束 2 次登录")
                    await page.set_viewport_size({"width": 1440, "height": 1000})
                await expect(page.locator("#login-list li")).to_have_count(1)
                await expect(page.locator("#login-list button")).to_have_count(0)
                await page.locator("#login-list-close").click()
                await expect(page.locator("#login-list li")).to_have_count(0)
                for tab in tabs:
                    await page.locator(f'[data-tab="{tab}"]').click()
                    await expect(page.locator(f"#{tab}-panel")).to_be_visible()
                    if tab == "operators":
                        await expect(page.locator("#operator-rows tr")).to_have_count(5)
                        await page.locator("#operator-rows button").first.click()
                        await expect(page.locator("#operator-changes")).to_contain_text("创建")
                        await page.locator("#operator-rows tr").filter(has_text="test-auditor").get_by_text("有效登录").click()
                        await expect(page.locator("#login-list-info")).to_contain_text("只读权限")
                        await expect(page.locator("#login-list button")).to_have_count(0)
                        await page.keyboard.press("Escape")
                        await expect(dialog).to_be_hidden()
                    if tab == "ai-trials":
                        await expect(page.locator("#trial-register")).to_be_hidden()
                        await expect(page.locator("#trial-catalog")).to_contain_text("读取工单")
                        await page.locator("#trial-score").click()
                        await expect(page.locator("#trial-catalog tbody tr")).to_have_count(8)
                        await expect(page.locator("#trial-catalog .page-controls")).to_contain_text("200 条")
                        tasks = 200
                        await expect(page.locator("#trial-scores")).to_contain_text(f"未解决 {tasks}")
                    if tab == "approvals":
                        await expect(page.locator("#approval-summary")).to_contain_text("待审批连接器")
                    for width, height in [(390, 844), (1440, 1000)]:
                        await page.set_viewport_size({"width":width,"height":height})
                        assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth"), (tab,width)
                    await expect(page.locator("#notice")).to_be_hidden()
                async with page.expect_navigation():
                    await page.locator("#logout").click()
                await expect(page.locator("#login")).to_be_visible()
            assert not errors, errors
        finally:
            await browser.close()


if __name__ == "__main__":
    asyncio.run(asyncio.wait_for(verify(input(), input(), [input() for _ in range(5)]), timeout=110))
