"""Check actual local reports in a private browser with scripts and networking disabled."""
import json
import os
from pathlib import Path
import sys

from playwright.sync_api import sync_playwright


def check(files, result):
    assert len(files) == 4
    with sync_playwright() as runner:
        browser = runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
                                         args=["--disable-background-networking", "--disable-component-update",
                                               "--disable-sync", "--no-proxy-server",
                                               "--host-resolver-rules=MAP * ~NOTFOUND"])
        try:
            for width in (1440, 390, 320):
                context = browser.new_context(offline=True, java_script_enabled=False,
                                              service_workers="block", viewport={"width": width, "height": 840})
                for i, path in enumerate(files):
                    result["step"] = width * 10 + i
                    page = context.new_page()
                    page.set_default_timeout(4000)
                    requests = []
                    page.on("request", lambda request: requests.append(request.url))
                    url = Path(path).resolve().as_uri()
                    page.goto(url)
                    assert page.title().startswith("Sahara · 样本检疫")
                    assert page.locator("a,script,link,img,form,iframe,object").count() == 0
                    assert page.locator("meta[http-equiv='Content-Security-Policy']").count() == 1
                    assert page.locator(".metric strong").all_text_contents() == (
                        ["0"] * 4 if not i else ["1", "1", "1", "0"])
                    assert page.locator("article").count() == (i in (1, 2))
                    if i == 1:
                        assert "开始留置" in page.locator("#review").inner_text()
                    if i == 2:
                        assert "另有限定" in page.locator("#selection").inner_text()
                    if i == 3:
                        assert "没有可显示" in page.locator("#selection").inner_text()
                    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
                    page.emulate_media(media="print")
                    assert page.locator("footer").is_visible()
                    assert requests == [url]
                    page.close()
                context.close()
        finally:
            browser.close()


if __name__ == "__main__":
    result = {"step": 0, "ok": False}
    try:
        check(sys.argv[1:], result)
        result["ok"] = True
    finally:
        print(json.dumps(result))
    sys.exit(0 if result["ok"] else 1)
