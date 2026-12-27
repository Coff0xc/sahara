"""Use separate browser contexts for the requester and reviewer."""
import asyncio
import os

from playwright.async_api import async_playwright, expect


async def verify(url: str, password: str, actor: str, approver: str) -> None:
    async with async_playwright() as runner:
        browser = await runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
        try:
            errors = []

            async def login(key, width):
                page = await browser.new_page(viewport={"width": width, "height": 880})
                page.set_default_timeout(6000)
                page.on("pageerror", lambda error: errors.append(str(error)))
                await page.goto(url)
                await page.locator("#token").fill(key)
                await page.locator("#operator-password").fill(password)
                async with page.expect_response(
                    lambda r: r.request.method == "POST" and r.url == url.rstrip("/") + "/api/v1/operator/session",
                    timeout=15_000,
                ) as request:
                    await page.locator("#login-form button").click()
                response = await request.value
                assert response.ok, response.status
                await expect(page.locator("#workspace")).to_be_visible()
                return page

            requester = await login(actor, 1440)
            await requester.locator('[data-tab="agents"]').click()
            read = requester.locator("#agent-event-rows button").first
            await read.click()
            await expect(requester.locator("#evidence-request")).to_be_visible()
            await requester.locator("#access-submit").click()
            await expect(requester.locator("#notice")).to_contain_text("等待审批")
            await expect(requester.locator("#agent-evidence-content")).to_have_text("")
            reviewer = await login(approver, 390)
            reviewer.on("dialog", lambda dialog: dialog.accept())
            await expect(reviewer.locator("#evidence-approval-rows")).to_contain_text("test-evidence")
            await reviewer.locator('[data-decision="approve"]').click()
            await expect(reviewer.locator('[data-decision="revoke"]')).to_be_visible()
            assert await reviewer.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await requester.locator('[data-tab="evidence-access"]').click()
            await expect(requester.locator("#access-rows")).to_contain_text("已批准")
            await requester.locator('[data-tab="agents"]').click()
            await read.click()
            await expect(requester.locator("#agent-evidence-content")).to_contain_text("fixture-observer")
            await requester.locator("#close-agent-evidence").click()
            await reviewer.locator('[data-decision="revoke"]').click()
            await expect(reviewer.locator("#evidence-approval-rows tr")).to_have_count(0)
            await read.click()
            await expect(requester.locator("#evidence-request")).to_be_visible()
            await expect(requester.locator("#agent-evidence-content")).to_have_text("")
            assert not errors, errors
        finally:
            await browser.close()


if __name__ == "__main__":
    asyncio.run(asyncio.wait_for(verify(input(), input(), input(), input()), timeout=60))
