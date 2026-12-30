"""Actual named-administrator account lifecycle via local ephemeral TLS and IdP."""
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
            args=["--disable-background-networking", "--no-proxy-server",
                  "--host-resolver-rules=MAP localhost 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"],
        )
        try:
            for width in [1440, 390]:
                ctx = browser.new_context(viewport={"width": width, "height": 900},
                                          ignore_https_errors=True, service_workers="block")
                page = ctx.new_page()
                page.set_default_timeout(7000)
                errors, lifecycle = [], []

                def guard(route):
                    url = route.request.url
                    if not (url.startswith(origin + "/") or url.startswith(provider + "/authorize?")):
                        errors.append("external")
                        return route.abort()
                    if urlsplit(url).path.endswith(("/evidence", "/source-identity", "/report")):
                        errors.append("evidence")
                        return route.abort()
                    route.continue_()

                def capture(response):
                    if response.url.endswith("/test-analyst/change"):
                        lifecycle.append((response.status, response.request.post_data_json))
                    elif response.status in [401, 403]:
                        errors.append("denied")

                ctx.route("**/*", guard)
                page.on("pageerror", lambda _: errors.append("script"))
                page.on("response", capture)
                stage = "signin"
                page.goto(origin)
                page.locator("#sso-login").click()
                expect(page.locator("#operator-identity")).to_contain_text("组织管理员")
                page.locator('[data-tab="operators"]').click()
                target = page.locator("#operator-rows tr").filter(has_text="test-analyst")
                manager = page.locator("#operator-rows tr").filter(has_text="staff-auditor")
                stage = "scope"
                expect(target).to_be_visible()
                expect(manager.get_by_role("button", name="停用", exact=True)).to_have_count(0)
                expect(manager.get_by_role("button", name="撤销", exact=True)).to_have_count(0)
                expect(target.get_by_role("combobox").locator('option[value="administrator"]')).to_have_count(0)
                assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")

                def change(label, action, revision, text, role=None):
                    button = target.get_by_role("button", name=label, exact=True)
                    if role:
                        target.get_by_role("combobox").select_option(role)
                    page.once("dialog", lambda dialog: dialog.accept())
                    with page.expect_response(lambda res: res.url.endswith("/test-analyst/change")) as pending:
                        button.click()
                    assert pending.value.status == 202
                    expect(target).to_contain_text("审计待对账")
                    expect(page.locator("#notice")).to_contain_text("控制审计待对账")
                    expect(target).to_contain_text(text)
                    expect(target.locator("td").nth(5)).to_have_text(str(revision + 1))
                    with page.expect_response(lambda res: res.url.endswith("/test-analyst/change")) as confirmed:
                        target.get_by_role("button", name="核对同一请求").click()
                    assert confirmed.value.status == 200
                    expect(target.get_by_role("button", name="核对同一请求")).to_have_count(0)
                    expect(target.locator("td").nth(5)).to_have_text(str(revision + 1))
                    assert lifecycle[-2][0] == 202 and lifecycle[-1][0] == 200
                    assert lifecycle[-2][1] == lifecycle[-1][1]
                    assert lifecycle[-1][1]["expected_revision"] == revision
                    assert lifecycle[-1][1]["action"] == action

                if width == 1440:
                    stage = "cancel_confirmation"
                    page.once("dialog", lambda dialog: dialog.dismiss())
                    target.get_by_role("button", name="停用", exact=True).click()
                    expect(target.locator("td").nth(5)).to_have_text("1")
                    assert not lifecycle
                    stage = "suspend"
                    change("停用", "suspend", 1, "已停用")
                    stage = "resume"
                    change("恢复使用", "resume", 2, "有效")
                    stage = "role"
                    change("变更角色", "role", 3, "审计员", "auditor")
                    change("变更角色", "role", 4, "调查员", "analyst")
                else:
                    stage = "revoke"
                    change("撤销", "revoke", 5, "已撤销")
                    expect(target.get_by_role("button", name="撤销", exact=True)).to_have_count(0)
                stage = "history"
                target.get_by_role("button", name="查看历史").click()
                expect(page.locator("#operator-history")).to_be_visible()
                expect(page.locator("#operator-changes")).to_contain_text("staff-auditor · r2")
                assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
                assert not errors
                ctx.close()
        finally:
            browser.close()
except Exception:
    print(stage)
    sys.exit(1)
