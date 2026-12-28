"""Two isolated Chromium viewports, ephemeral TLS control and local IdP only."""
import os
import re
import sys
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

origin, provider = input(), input()
assert re.fullmatch(r"https://localhost:[0-9]{1,5}", origin)
assert re.fullmatch(r"https://127\.0\.0\.1:[0-9]{1,5}", provider)
stage = "open"
try:
    with sync_playwright() as runner:
        browser = runner.chromium.launch(
            executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
            args=[
                "--disable-background-networking", "--no-proxy-server",
                "--host-resolver-rules=MAP localhost 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
            ],
        )
        try:
            for width in [1440, 390]:
                # The fixture server certificates are intentionally ephemeral.
                ctx = browser.new_context(
                    viewport={"width": width, "height": 900},
                    ignore_https_errors=True, service_workers="block",
                )
                page = ctx.new_page()
                page.set_default_timeout(7000)
                errors = []

                def guard(route):
                    url = route.request.url
                    if not (url.startswith(origin + "/") or url.startswith(provider + "/authorize?")):
                        errors.append("external")
                        return route.abort()
                    if urlsplit(url).path.endswith(("/evidence", "/source-identity", "/report")):
                        errors.append("evidence")
                        return route.abort()
                    route.continue_()

                ctx.route("**/*", guard)
                page.on("pageerror", lambda _: errors.append("script"))
                page.on("response", lambda r: errors.append("denied") if r.status in [401, 403] else None)
                stage = "before_login"
                page.goto(origin)
                expect(page.locator("#sso-login")).to_be_visible()
                expect(page.locator("#token")).to_be_hidden()
                expect(page.locator("#login-form button[type=submit]")).to_be_disabled()
                expect(page.locator("#login-hint")).to_contain_text("只允许组织账号")
                stage = "sign_in"
                page.locator("#sso-login").click()
                expect(page.locator("#workspace")).to_be_visible()
                expect(page.locator("#operator-identity")).to_contain_text("组织管理员")
                expect(page.locator('[data-tab="approvals"]')).to_be_hidden()
                expect(page.locator('[data-tab="evidence-access"]')).to_be_hidden()
                expect(page.locator("#source-read")).to_be_hidden()
                assert page.url == origin + "/" and not ctx.cookies()
                assert page.evaluate("!localStorage.length && !sessionStorage.length")
                for name in ["nodes", "operators", "operations", "ops-report", "queue-review", "audit"]:
                    stage = name.replace("-", "_")
                    page.locator(f'[data-tab="{name}"]').click()
                    expect(page.locator(f"#{name}-panel")).to_be_visible()
                    if name == "operators":
                        expect(page.locator("#operator-rows")).to_contain_text("组织管理员")
                        expect(page.locator("#operator-rows")).to_contain_text("本地登录已关闭")
                    if name == "operations":
                        expect(page.locator("#approver-status")).to_contain_text("独立审批员")
                        expect(page.locator("#approval-token")).to_be_hidden()
                    if name == "audit":
                        expect(page.locator("#audit-rows")).to_contain_text("组织账号登录")
                    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
                    assert not errors
                stage = "logout"
                with page.expect_navigation():
                    page.locator("#logout").click()
                expect(page.locator("#sso-login")).to_be_visible()
                expect(page.locator("#token")).to_be_hidden()
                expect(page.locator("#workspace")).to_be_hidden()
                assert not errors
                ctx.close()
        finally:
            browser.close()
except Exception:
    print(stage)
    sys.exit(1)
