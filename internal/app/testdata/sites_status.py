"""Check a synthetic report with the browser offline and script execution disabled."""
import os
from pathlib import Path
import sys

from playwright.sync_api import sync_playwright


def verify(path):
    url = path.resolve().as_uri()
    with sync_playwright() as runner:
        browser = runner.chromium.launch(
            executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
            args=["--disable-background-networking", "--disable-sync", "--disable-component-update",
                  "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND"],
        )
        try:
            context = browser.new_context(
                offline=True, java_script_enabled=False, service_workers="block"
            )
            context.route("**/*", lambda route: route.continue_() if route.request.url == url else route.abort())
            page = context.new_page()
            page.set_default_timeout(6000)
            requests = []
            page.on("request", lambda request: requests.append(request.url))
            page.goto(url)
            assert page.title() == "Sahara · 多中心运行快照"
            assert page.locator("script,iframe,a,link,img,form").count() == 0
            assert page.locator(".counts b").all_inner_texts() == ["1"] * 4
            assert page.locator("article .head span").all_inner_texts() == [
                "正常", "关注", "严重", "未核验"
            ]
            assert "普通事件已满" in page.locator("article").nth(2).inner_text()
            assert "采样超时" in page.locator("article").nth(3).inner_text()
            assert "never-export" not in page.locator("body").inner_text()
            for width in [1440, 390, 320]:
                page.set_viewport_size({"width": width, "height": 910})
                assert page.locator("html").evaluate("(e) => e.scrollWidth") <= width
                left, right = (page.locator("article").nth(i).bounding_box() for i in range(2))
                if width > 1000:
                    assert left["x"] < right["x"] and left["y"] == right["y"]
                else:
                    assert left["x"] == right["x"] and left["y"] < right["y"]
            assert requests == [url], requests
        finally:
            browser.close()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
