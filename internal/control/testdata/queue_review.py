"""Synthetic loopback only. Never allow a notification change or external request."""
from urllib.parse import urlsplit
from playwright.sync_api import expect, sync_playwright

url, admin, password, auditor, approver = [input() for _ in range(5)]
with sync_playwright() as p:
    import os
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"), args=[
        "--disable-background-networking", "--disable-component-update", "--disable-sync",
        "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    for mobile in (False, True):
        context = browser.new_context(viewport={"width": 390 if mobile else 1440, "height": 940},
                                      is_mobile=mobile, has_touch=mobile, service_workers="block")
        page = context.new_page()
        page.set_default_timeout(9500)
        errors, calls = [], []
        page.on("pageerror", lambda e: errors.append(str(e)))
        broken = ""

        def guard(route):
            req = route.request
            path = urlsplit(req.url).path
            if not req.url.startswith(url + "/") or (req.method != "GET" and path != "/api/v1/operator/session"):
                errors.append("unexpected request")
                return route.abort()
            if path.startswith("/api/"):
                calls.append(path)
            if broken == "denied" and path == "/api/v1/deliveries":
                return route.fulfill(status=403, json={"detail": {"code": "forbidden"}})
            if broken in ("stale", "partial", "invalid", "aging") and path == "/api/v1/health":
                # The local server is the only allowed URL. Inject a failed,
                # stale or inconsistent reading without editing its database.
                res = route.fetch(max_redirects=0)
                data = res.json()
                if broken == "partial":
                    data["readings"] = None
                else:
                    entry = data["readings"]["nodes"]["edge-01"]["agent_dead"]
                    if broken == "aging":
                        entry["reported_at"] = data["checked_at"] - 87
                    elif broken == "stale":
                        entry["reported_at"] = data["checked_at"] - 91
                    else:
                        entry["summary"]["invalid"] += 5
                return route.fulfill(response=res, json=data)
            if broken == "moved" and path == "/api/v1/deliveries":
                res = route.fetch(max_redirects=0)
                data = res.json()
                data["items"][0]["updated"] += 5
                return route.fulfill(response=res, json=data)
            return route.continue_()

        context.route("**/*", guard)
        page.goto(url)
        panel = page.locator("#queue-review-panel")
        items = page.locator("#qr-items")
        tab = page.locator('[data-tab="queue-review"]')
        select = page.locator("#qr-filters select")

        def click(locator):
            locator.tap() if mobile else locator.click()

        def layout():
            assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            assert panel.evaluate("p => p.scrollWidth <= p.clientWidth")
            assert items.locator("article").evaluate_all(
                "list => list.every(row => row.scrollWidth <= row.clientWidth)")
            html = panel.inner_html()
            for marker in ("hidden-secret", "hidden-payload", "hidden-route", "hidden-free-text", admin,
                           "example.invalid", "deadbeef-3100", "delivery-001", "01234567-1111"):
                assert marker not in html
            assert page.evaluate("!localStorage.length && !sessionStorage.length")
            expect(page.locator("#export")).to_be_hidden()

        def enter(key):
            page.locator("#token").fill(key)
            if key != admin:
                page.locator("#operator-password").fill(password)
            click(page.locator("#login-form button"))
            expect(page.locator("#workspace")).to_be_visible(timeout=15000)
            if key == auditor:
                expect(page.locator("#audit-rows tr").first).to_be_visible()
            if key == approver:
                expect(page.locator("#approval-summary")).to_contain_text("待审批连接器")

        def logout():
            with page.expect_navigation():
                click(page.locator("#logout"))
            expect(items).to_be_empty()
            expect(page.locator("#login")).to_be_visible()

        enter(admin)
        click(page.locator("#health-review"))
        expect(items.locator("article")).to_have_count(50)
        expect(page.locator("#qr-notifications")).to_contain_text("52 条死信")
        expect(page.locator("#qr-isolated")).to_contain_text("10 条")
        expect(page.locator("#qr-collectors")).to_contain_text("已知 13 条")
        expect(items).to_contain_text("邮件接收结果不明")
        expect(items).to_contain_text("企业微信回执不明")
        expect(items).to_contain_text("交接签收未确认")
        expect(items).to_contain_text("其他异常")
        layout()
        click(page.locator("#qr-isolated"))
        expect(items).to_contain_text("至少 24 小时 6")
        expect(items).to_contain_text("已满")
        expect(items).to_contain_text("冲突 409")
        click(page.locator("#qr-notes summary"))
        expect(page.locator("#qr-notes")).to_contain_text("agent-deadletter list")
        layout()
        click(page.locator("#qr-collectors"))
        expect(items).to_contain_text("普通 3")
        expect(items).to_contain_text("生命周期 10")
        expect(items).to_contain_text("未上报")
        expect(items).to_contain_text("重传失败 5")
        layout()
        click(page.locator("#qr-notifications"))
        select.select_option("retraction_failed")
        expect(items.locator("article")).to_have_count(1)
        click(items.get_by_text("查找更正死信", exact=True))
        expect(items).to_contain_text("更正通知")
        expect(items.locator("article")).to_have_count(1)
        click(panel.get_by_text("显示全部死信", exact=True))
        expect(items.locator("article")).to_have_count(50)
        click(panel.get_by_text("下一页", exact=True))
        expect(items.locator("article")).to_have_count(2)
        layout()
        click(items.get_by_text("定位投递记录", exact=True).last)
        matched = page.locator("#delivery-rows tr.qr-selected")
        expect(matched).to_have_count(1)
        expect(matched).to_contain_text("000000000052")
        expect(page.locator("#delivery-page")).to_contain_text("2")
        expect(items).to_be_empty()
        click(tab)
        expect(items.locator("article")).to_have_count(50)
        broken = "moved"
        click(items.get_by_text("定位投递记录", exact=True).first)
        expect(page.locator("#notice")).to_contain_text("原记录已变化")
        expect(matched).to_have_count(0)
        broken = "partial"
        click(tab)
        expect(items.locator("article")).to_have_count(50)
        expect(page.locator("#qr-isolated")).to_contain_text("未核验")
        click(page.locator("#qr-isolated"))
        expect(items).to_be_empty()
        expect(page.locator("#qr-status")).to_contain_text("无法核验")
        if not mobile:
            broken = "aging"
            click(page.locator("#refresh"))
            expect(items).to_contain_text("至少 24 小时 6")
            reads = calls.count("/api/v1/health")
            expect(items).to_contain_text("已过期")
            expect(items).not_to_contain_text("至少 24 小时 6")
            assert calls.count("/api/v1/health") == reads
        for broken, label in [("stale","已过期"),("invalid","未核验"),("denied","至少 24 小时 6")]:
            click(page.locator("#refresh"))
            expect(items).to_contain_text(label)
        click(page.locator("#qr-notifications"))
        expect(items).to_be_empty()
        expect(page.locator("#qr-status")).to_contain_text("无法核验")
        broken = ""
        click(page.locator("#refresh"))
        expect(items.locator("article")).to_have_count(50)
        page.evaluate("window.dispatchEvent(new Event('pagehide'))")
        expect(items).to_be_empty()
        expect(page.locator("#qr-permissions")).to_contain_text("手动刷新")
        logout()

        enter(auditor)
        calls.clear()
        click(tab)
        expect(page.locator("#qr-notifications")).to_contain_text("52 条死信")
        expect(page.locator("#qr-status")).to_contain_text("不能查看原投递")
        expect(select).to_have_count(0)
        click(page.locator("#qr-isolated"))
        expect(items).to_contain_text("隔离上限")
        expect(items.locator("button")).to_have_count(0)
        layout()
        assert calls == ["/api/v1/health"], calls
        logout()

        enter(approver)
        calls.clear()
        click(tab)
        expect(page.locator("#qr-notifications")).to_contain_text("1 条申请")
        expect(page.locator("#qr-isolated")).to_be_hidden()
        expect(page.locator("#qr-collectors")).to_be_hidden()
        expect(items.locator("article")).to_have_count(1)
        expect(items).to_contain_text("接收端 HTTP 429")
        layout()
        assert calls == ["/api/v1/approvals"], calls
        click(items.get_by_text("定位审批申请", exact=True))
        expect(page.locator("#approval-rows tr.qr-selected")).to_have_count(1)
        logout()
        assert not errors, errors
        context.close()
    browser.close()
