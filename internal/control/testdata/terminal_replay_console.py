"""Synthetic, loopback-only regression for the approved SSH evidence viewer."""

import asyncio
import json
import os
from pathlib import Path

from playwright.async_api import async_playwright, expect


async def verify(url, session, second, admin_key, password, evidence_key, reviewer_key):
    async with async_playwright() as runner:
        browser = await runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
        try:
            errors = []

            async def login(key, width=1400):
                page = await browser.new_page(viewport={"width": width, "height": 880})
                page.set_default_timeout(8000)
                page.on("pageerror", lambda error: errors.append(str(error)))
                if key == admin_key:
                    await page.clock.install()
                await page.goto(url)
                await page.locator("#token").fill(key)
                if key != admin_key:
                    await page.locator("#operator-password").fill(password)
                    async with page.expect_response(
                        lambda r: r.request.method == "POST" and r.url == url.rstrip("/") + "/api/v1/operator/session",
                        timeout=15_000,
                    ) as request:
                        await page.locator("#login-form button").click()
                    response = await request.value
                    assert response.ok, response.status
                else:
                    await page.locator("#login-form button").click()
                await expect(page.locator("#workspace")).to_be_visible()
                return page

            async def choose(page, sid):
                await page.locator('[data-tab="sessions"]').click()
                await page.locator('[data-session-id="' + sid + '"]').click()
                await expect(page.locator("#detail-id")).to_contain_text(sid)

            async def cleared(page):
                await expect(page.locator("#terminal-replay")).to_be_hidden()
                await expect(page.locator("#replay-screen")).to_have_text("")
                await expect(page.locator("#evidence-content")).to_have_text("")
                assert await page.evaluate("state.recordings.length===0 && state.replayTimer===null")

            page = await login(admin_key)
            await choose(page, session)
            await page.locator("#reveal-evidence").click()
            screen = page.locator("#replay-screen")
            await expect(screen).to_contain_text("synthetic first")
            await expect(page.locator("#replay-coverage")).to_contain_text("5 / 5")
            await expect(page.locator("#replay-warning")).to_contain_text("1 条已截断")
            await expect(page.locator("#replay-warning")).to_contain_text("1 份已读证据没有回放记录")
            await page.locator("#replay-play").click()
            await expect(screen).to_contain_text("<img src=x>")
            await page.locator("#replay-play").click()
            await expect(page.locator("#replay-play")).to_have_text("播放")
            await expect(page.locator("#replay-pause-note")).to_contain_text("按 10 秒播放")
            await expect(screen).to_contain_text("U+001B")
            await expect(screen).to_contain_text("U+202E")
            await expect(screen.locator("img")).to_have_count(0)
            await page.locator("#replay-channel").select_option("a" * 32)
            await expect(page.locator("#replay-count")).to_contain_text("2 条")
            await page.locator("#replay-next").click()
            await expect(page.locator("#replay-meta")).to_contain_text("输出已截断")
            await page.locator("#replay-kind").select_option("metadata")
            await expect(page.locator("#replay-empty")).to_be_visible()
            await expect(screen).to_have_text("")
            await page.locator("#replay-channel").select_option("all")
            await expect(screen).to_contain_text("只保留阶段和状态")
            await page.locator("#replay-kind").select_option("failed")
            await expect(screen).to_contain_text("diagnostic")
            await page.locator("#replay-kind").select_option("all")
            await page.locator("#replay-timeline button").nth(2).click()
            await expect(page.locator("#replay-meta")).to_contain_text("事件 3")
            await page.locator("#replay-position").fill("0")
            await expect(screen).to_contain_text("synthetic first")
            await page.locator("#replay-skip").uncheck()
            await page.locator("#replay-speed").select_option("8")
            await page.set_viewport_size({"width": 390, "height": 844})
            assert await page.evaluate("document.documentElement.scrollWidth <= innerWidth")
            async with page.expect_download() as received:
                await page.locator("#export-report").click()
            download = await received.value
            report = json.loads(Path(await download.path()).read_text(encoding="utf-8"))
            assert report["signature"] and report["payload"]["page"]["through"] == 5
            await page.locator("#hide-evidence").click()
            await cleared(page)
            await page.locator("#reveal-evidence").click()
            await expect(screen).to_contain_text("synthetic first")
            await page.clock.fast_forward("05:01")
            await cleared(page)
            await page.locator("#reveal-evidence").click()
            await expect(screen).to_contain_text("synthetic first")
            pending, release, returned = asyncio.Event(), asyncio.Event(), asyncio.Event()

            async def late(route):
                response = await route.fetch()
                pending.set()
                await release.wait()
                await route.fulfill(response=response)
                returned.set()

            await page.route("**/sessions/" + session + "/evidence?*", late)
            await page.locator("#reveal-evidence").click()
            await asyncio.wait_for(pending.wait(), timeout=5)
            await page.locator('[data-session-id="' + second + '"]').click()
            await expect(page.locator("#detail-id")).to_contain_text(second)
            await cleared(page)
            await page.locator("#reveal-evidence").click()
            await expect(screen).to_contain_text("different session")
            release.set()
            await asyncio.wait_for(returned.wait(), timeout=5)
            await page.evaluate("() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))")
            await expect(screen).to_have_text("$ different session")
            await expect(page.locator("#evidence-content")).not_to_contain_text("synthetic first")
            await page.locator("#logout").click()
            await cleared(page)

            actor = await login(evidence_key)
            await choose(actor, session)
            await expect(actor.locator("#export-report")).to_be_hidden()
            await actor.locator("#reveal-evidence").click()
            await expect(actor.locator("#evidence-request")).to_be_visible()
            await actor.locator("#access-submit").click()
            await expect(actor.locator("#notice")).to_contain_text("等待审批")
            await cleared(actor)
            reviewer = await login(reviewer_key)
            reviewer.on("dialog", lambda dialog: dialog.accept())
            await reviewer.locator('[data-decision="approve"]').click()
            await expect(reviewer.locator('[data-decision="revoke"]')).to_be_visible()
            await actor.locator("#reveal-evidence").click()
            await expect(actor.locator("#replay-screen")).to_contain_text("synthetic first")
            await actor.locator("#replay-play").click()
            await reviewer.locator('[data-decision="revoke"]').click()
            await expect(actor.locator("#terminal-replay")).to_be_hidden(timeout=9500)
            await cleared(actor)
            assert not errors, errors
        finally:
            await browser.close()


if __name__ == "__main__":
    asyncio.run(asyncio.wait_for(verify(*(input() for _ in range(7))), timeout=60))
