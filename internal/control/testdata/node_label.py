"""Actual local organization TLS login and both node naming controls."""
import os
import re
import sys

from playwright.sync_api import expect, sync_playwright

origin, provider = input(), input()
assert re.fullmatch(r"https://localhost:[0-9]{1,5}", origin)
assert re.fullmatch(r"https://127\.0\.0\.1:[0-9]{1,5}", provider)
stage = "open"
try:
    with sync_playwright() as runner:
        browser = runner.chromium.launch(
            executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
            args=["--disable-background-networking", "--no-proxy-server",
                  "--host-resolver-rules=MAP localhost 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"],
        )
        ctx = browser.new_context(viewport={"width": 1440, "height": 900},
                                  ignore_https_errors=True, service_workers="block")
        page = ctx.new_page()
        page.set_default_timeout(7000)
        errors, posts = [], []
        ctx.route("**/*", lambda route: route.continue_() if route.request.url.startswith(origin + "/") or
                  route.request.url.startswith(provider + "/authorize?") else route.abort())
        page.on("pageerror", lambda _: errors.append("script"))
        page.on("response", lambda response: posts.append(response.status) if response.request.method == "POST" and
                response.url.endswith("/nodes/edge-01/label") else None)
        stage = "signin"
        page.goto(origin)
        page.locator("#sso-login").click()
        expect(page.locator("#operator-identity")).to_contain_text("组织管理员")
        page.locator('[data-tab="nodes"]').click()
        row = page.locator("#node-rows tr").filter(has_text="edge-01")
        expect(row).to_contain_text("Edge fixture")
        stage = "cancel"
        def cancel(dialog):
            dialog.accept("Canceled label") if dialog.type == "prompt" else dialog.dismiss()
        page.on("dialog", cancel)
        row.get_by_role("button", name="更名", exact=True).click()
        expect(row).to_contain_text("Edge fixture")
        assert not posts
        page.remove_listener("dialog", cancel)

        def rename(button, label):
            def answer(dialog):
                dialog.accept(label) if dialog.type == "prompt" else dialog.accept()
            page.on("dialog", answer)
            with page.expect_response(lambda response: response.request.method == "POST" and
                                      response.url.endswith("/nodes/edge-01/label")) as result:
                button.click()
            assert result.value.status == 200
            page.remove_listener("dialog", answer)

        stage = "node_list"
        rename(row.get_by_role("button", name="更名", exact=True), "Node list label")
        expect(row).to_contain_text("Node list label")
        stage = "directory"
        directory = page.locator("#enterprise-directory")
        directory.locator(":scope > summary").click()
        directory_row = page.locator("#directory-rows tr").filter(has_text="edge-01")
        expect(directory_row).to_contain_text("Node list label")
        rename(directory_row.get_by_role("button", name="更名", exact=True), "Directory label")
        expect(directory_row).to_contain_text("Directory label")
        expect(row).to_contain_text("Directory label")
        page.set_viewport_size({"width": 390, "height": 900})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        assert posts == [200, 200] and not errors
        ctx.close()
        browser.close()
except Exception:
    print(stage)
    sys.exit(1)
