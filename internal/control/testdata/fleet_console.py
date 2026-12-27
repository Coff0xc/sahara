"""Run the embedded fleet view against only the disposable loopback hub."""
import asyncio
import base64
import json
import os
from pathlib import Path
import sys

from playwright.async_api import async_playwright, expect


async def main(spec):
    plan = spec["plan"]
    root = Path(spec["directory"])
    assert plan["origin"].startswith("https://127.0.0.1:")
    async with async_playwright() as pw:
        browser = await pw.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
        try:
            page = await browser.new_page(ignore_https_errors=True, viewport={"width": 1480, "height": 920})
            page.set_default_timeout(6500)
            errors = []
            page.on("pageerror", lambda e: errors.append(str(e)))
            page.on("response", lambda r: errors.append((r.status, r.url)) if r.status >= 400 and "/api/" in r.url else None)
            await page.goto(plan["origin"])
            await page.locator("#token").fill(spec["token"])
            await page.locator("#login-form button[type=submit]").click()
            await page.locator('[data-tab="nodes"]').click()
            await page.locator("#fleet-panel summary").click()
            await expect(page.locator("#fleet-console")).to_be_visible()
            await page.locator("#fleet-root").set_input_files({
                "name": "control.pem", "mimeType": "application/x-pem-file", "buffer": base64.b64decode(plan["ca"])
            })
            await page.locator("#fleet-minutes").select_option("60")
            plan["minutes"] = 60
            await page.locator("#fleet-add").click()
            for index, item in enumerate(plan["nodes"]):
                group = page.locator("#fleet-inventory fieldset").nth(index)
                for field, value in item.items():
                    await group.locator(f"input[name={field}]").fill(value)
            async with page.expect_download() as saving:
                await page.locator("#fleet-prepare").click()
            batch = await saving.value
            await batch.save_as(root / "batch.fleet.json")
            await expect(page.locator("#fleet-activate")).to_be_hidden()
            await page.locator("#fleet-saved").set_input_files(root / "batch.fleet.json")
            await page.locator("#fleet-review").click()
            await expect(page.locator("#fleet-state")).to_contain_text("待激活")
            await expect(page.locator("#fleet-devices button")).to_have_count(0)
            page.once("dialog", lambda d: d.accept())
            await page.locator("#fleet-activate").click()
            await expect(page.locator("#fleet-state")).to_contain_text("已注册")
            await expect(page.locator("#node-rows tr")).to_have_count(3)
            for width, height in [(390, 844), (1480, 920)]:
                await page.set_viewport_size({"width":width, "height":height})
                assert await page.evaluate("document.documentElement.scrollWidth <= innerWidth"), width
                assert await page.locator("#fleet-panel").evaluate("p => p.scrollWidth <= p.clientWidth"), width
            for item in plan["nodes"]:
                async with page.expect_download() as saving:
                    await page.get_by_role("button", name="下载 " + item["id"] + " 的配置").click()
                download = await saving.value
                assert download.suggested_filename == "node-" + item["id"] + ".fleet.age"
                await download.save_as(root / download.suggested_filename)
            await page.locator('[data-tab="overview"]').click()
            await expect(page.locator("#fleet-devices")).to_be_empty()
            await expect(page.locator("#fleet-saved")).to_have_value("")
            assert await page.evaluate("!localStorage.length && !sessionStorage.length")
            assert not errors, errors
        finally:
            await browser.close()


if __name__ == "__main__":
    asyncio.run(asyncio.wait_for(main(json.load(sys.stdin.buffer)), timeout=60))
