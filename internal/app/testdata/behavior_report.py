"""Open the generated aggregate report offline with scripting disabled."""
import json
import os
from pathlib import Path
import sys

from playwright.sync_api import sync_playwright


def check(path, state):
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
                                    args=["--disable-background-networking", "--disable-sync"])
        try:
            for width in (320, 390, 1440):
                state["step"] = width
                context = browser.new_context(offline=True, java_script_enabled=False, service_workers="block",
                                              viewport={"width": width, "height": 850})
                page = context.new_page()
                page.set_default_timeout(5000)
                seen = []
                page.on("request", lambda req: seen.append(req.url))
                url = Path(path).resolve().as_uri()
                page.goto(url)
                assert page.title() == "离线行为评测 · Sahara"
                assert page.locator("a,script,link,form,img,iframe,object").count() == 0
                warning = page.locator("aside").inner_text()
                assert "合成样例" in warning
                assert "实际效果未经独立校准验证" in warning
                policy = page.locator('meta[http-equiv="Content-Security-Policy"]').get_attribute("content")
                assert "default-src 'none'" in policy
                assert page.locator("table").count() == 3
                assert page.locator("table").first.locator("tbody b").all_text_contents() == [
                    "50.0%", "50.0%", "25.0%", "25.0%", "37.5%"]
                assert page.locator("table.wide tbody tr").count() == 7
                assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
                assert page.locator("div.scroll").first.evaluate("e=>e.scrollWidth<=e.clientWidth")
                if width < 400:
                    scroll = page.get_by_role("region", name="混淆矩阵与未观察项目")
                    scroll.focus()
                    assert scroll.evaluate("e=>e.scrollWidth>e.clientWidth")
                    scroll.press("End")
                page.emulate_media(media="print")
                assert page.locator("section").last.is_visible()
                assert seen == [url]
                context.close()
        finally:
            browser.close()


if __name__ == "__main__":
    state = {"step": 0, "ok": False}
    try:
        check(sys.argv[1], state)
        state["ok"] = True
    finally:
        print(json.dumps(state))
