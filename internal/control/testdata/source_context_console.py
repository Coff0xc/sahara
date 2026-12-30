"""Local-only source context integration through TestOfflineSourceConsole."""

import asyncio
import os

from playwright.async_api import async_playwright, expect


async def check(url: str, token: str) -> None:
    async with async_playwright() as runner:
        browser = await runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            page.set_default_timeout(5000)
            unexpected = []

            async def restrict(route):
                if not route.request.url.startswith(url + "/"):
                    unexpected.append(route.request.resource_type)
                    await route.abort()
                    return
                await route.continue_()

            await page.route("**/*", restrict)
            await page.goto(url)
            await page.locator("#token").fill(token)
            await page.locator("#login-form button").click()
            await page.locator('[data-tab="sessions"]').click()
            await page.locator("#session-rows button").first.click()
            source = page.locator("#source-address")
            button = source.get_by_role("button", name="查询离线来源情报")
            await expect(button).to_be_visible()
            await expect(source).not_to_contain_text("Synthetic Networks")
            await expect(source).not_to_contain_text("离线 IP 情报")
            await button.click()
            await expect(source).to_contain_text("AS64496 · Synthetic Networks")
            await expect(source).to_contain_text("国家或地区代码 · ZZ")
            await expect(source).to_contain_text("已核对独立摘要")
            await expect(source).to_contain_text("当前名单命中 · 共享出口 · 提供方置信度 中")
            await expect(source).to_contain_text("早于这版名单发布")
            await page.set_viewport_size({"width": 390, "height": 844})
            assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await button.click()
            await expect(source).to_contain_text("数据库已超过 90 天")
            await expect(source).to_contain_text("数据库不可用")
            await expect(source).to_contain_text("该地址的记录已撤回")
            await expect(source).not_to_contain_text("当前名单命中")
            await expect(source).not_to_contain_text("Synthetic Networks")
            await expect(source).not_to_contain_text("已核对独立摘要")
            await page.locator("#hide-evidence").click()
            await expect(button).to_have_count(0)
            await expect(source).not_to_contain_text("198.51.100.47")
            await expect(source).not_to_contain_text("离线 IP 情报")
            assert await page.evaluate(r"""() => !/shared_egress|198\.51\.100\.47|Synthetic Networks|名单命中/.test(
                JSON.stringify([localStorage, sessionStorage]))""")
            assert not unexpected, unexpected
        finally:
            await browser.close()


if __name__ == "__main__":
    asyncio.run(check(input(), input()))
