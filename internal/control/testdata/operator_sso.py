"""Browser integration with two disposable loopback TLS servers."""
import os
from urllib.parse import urlsplit
from playwright.sync_api import expect, sync_playwright

origin = input()
assert urlsplit(origin).hostname == "localhost"
with sync_playwright() as runner:
    browser = runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"), args=[
        "--disable-background-networking", "--disable-component-update", "--disable-sync",
        "--no-proxy-server", "--host-resolver-rules=MAP localhost 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
    ])
    try:
        context = browser.new_context(ignore_https_errors=True, viewport={"width": 390, "height": 844}, service_workers="block")

        def allow_fixture(route):
            target = urlsplit(route.request.url)
            if route.request.url.startswith(origin + "/") or (
                target.scheme == "https" and target.hostname == "127.0.0.1" and target.path == "/authorize"
            ):
                return route.continue_()
            route.abort()

        context.route("**/*", allow_fixture)
        page = context.new_page()
        page.set_default_timeout(8000)
        errors = []
        page.on("pageerror", lambda exc: errors.append(type(exc).__name__))
        page.goto(origin)
        page.locator("#sso-login").click()
        expect(page.locator("#workspace")).to_be_visible()
        expect(page.locator("#operator-identity")).to_contain_text("staff-auditor")
        expect(page.locator("#audit-rows")).to_contain_text("组织账号登录")
        assert page.url == origin + "/"
        assert not context.cookies()
        assert page.evaluate("!localStorage.length && !sessionStorage.length")
        page.locator('[data-tab="operators"]').click()
        expect(page.locator("#operator-rows")).to_contain_text("组织账号")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        with page.expect_navigation():
            page.locator("#logout").click()
        expect(page.locator("#sso-login")).to_be_visible()
        expect(page.locator("#workspace")).to_be_hidden()
        assert not errors, errors
    finally:
        browser.close()
