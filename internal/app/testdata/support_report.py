"""Inspect generated synthetic HTML in an offline, JavaScript-disabled browser."""
import json
import os
from pathlib import Path
import sys

from playwright.sync_api import sync_playwright


def run(files, result):
    with sync_playwright() as runner:
        browser = runner.chromium.launch(
            executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
            args=[
                "--disable-background-networking", "--disable-sync", "--disable-component-update",
                "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND",
            ],
        )
        try:
            context = browser.new_context(
                offline=True, java_script_enabled=False, service_workers="block"
            )
            for i, path in enumerate(files):
                result["step"] = i * 10 + 1
                page = context.new_page()
                page.set_default_timeout(5000)
                requests = []
                page.on("request", lambda req: requests.append(req.url))
                url = Path(path).resolve().as_uri()
                page.goto(url)
                assert page.title() == "Sahara · 本机排障报告"
                assert page.locator("script,iframe,a,link,img,form,video,object").count() == 0
                assert page.locator(".stats dd").nth(0).inner_text() == "停机检查"
                assert page.locator(".stats dd").nth(2).inner_text() == "已停机"
                result["step"] += 1
                assert page.locator(".row").count() >= 15
                assert page.locator(".headline .pill").inner_text() == ("需处理" if i else "正常")
                body = page.locator("body").inner_text()
                assert "hidden-marker" not in body and "127.0.0.1" not in body
                assert "仅本机生成" in body and "未执行" in body
                assert ".pem" not in body and "PRIVATE KEY" not in body
                brief = page.locator("pre").inner_text()
                assert ("site-recover" in body) == (i == 1)
                assert ("sidecars" in brief) == (i == 1)
                assert ("sensor_tls_invalid" in brief) == (i == 2)
                cert_rows = page.locator(".row")
                control = cert_rows.filter(has_text="控制中心证书").locator(".pill")
                sensor = cert_rows.filter(has_text="Web 采集端证书").locator(".pill")
                assert control.inner_text() == ("正常" if i == 2 else "未启用")
                assert sensor.inner_text() == ("需处理" if i == 2 else "正常")
                result["step"] += 1
                for width in (1440, 768, 390, 320):
                    page.set_viewport_size({"width": width, "height": 900})
                    assert page.locator("html").evaluate("e => e.scrollWidth") <= width
                    a, b = [page.locator(s).bounding_box() for s in ("aside", ".detail")]
                    if width > 1000:
                        assert b["x"] + b["width"] <= a["x"]
                    else:
                        assert a["y"] + a["height"] <= b["y"]
                    assert page.locator(".row").evaluate_all(
                        "items => items.every(e => e.scrollWidth <= e.clientWidth)"
                    )
                    result["step"] += 1
                page.emulate_media(media="print")
                assert page.locator("footer").is_visible()
                assert requests == [url]
                page.close()
        finally:
            browser.close()


if __name__ == "__main__":
    result = {"step": 0, "ok": False}
    try:
        run(sys.argv[1:], result)
        result["ok"] = True
    except Exception:
        pass
    print(json.dumps(result))
    sys.exit(0 if result["ok"] else 1)
