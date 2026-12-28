"""One real loopback investigation. No browser profile, mock responses or secret diagnostics."""
import json
import os
import re
import sys
from urllib.parse import urlsplit
from uuid import UUID

from playwright.sync_api import expect, sync_playwright


step = 0


def exercise(data):
    global step
    origin = data["url"]
    assert re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", origin)
    event = str(UUID(data["event"]))
    blocked, page_errors, private_reads, opens = [], [], [], []
    evidence_status = []
    expect.set_options(timeout=12000)

    def only_center(route):
        # Pass through the real local service. Never synthesize any reply.
        if route.request.url.startswith(origin + "/"):
            route.continue_()
        else:
            blocked.append(True)
            route.abort()

    def observe(role, request):
        path = urlsplit(request.url).path
        if path.startswith("/api/v1/sessions/") and path.endswith(("/source-identity", "/evidence", "/report")):
            private_reads.append((role, path.rsplit("/", 1)[1]))
        if request.method == "POST" and path == "/api/v1/cases":
            opens.append(role)

    def response_status(role, response):
        path = urlsplit(response.url).path
        if path.startswith("/api/v1/sessions/") and path.endswith("/evidence"):
            evidence_status.append((role, path, response.status))

    def login(role, width=1440):
        context = browser.new_context(locale="zh-CN", viewport={"width": width, "height": 900},
                                      service_workers="block", accept_downloads=False)
        context.route("**/*", only_center)
        page = context.new_page()
        page.set_default_timeout(12000)
        page.on("pageerror", lambda _: page_errors.append(True))
        page.on("request", lambda req: observe(role, req))
        page.on("response", lambda res: response_status(role, res))
        page.goto(origin + "/")
        if role == "admin":
            page.locator("#token").fill(data["admin"])
        else:
            user = data["users"][role]
            page.locator("#token").fill(user["key"])
            page.locator("#operator-password").fill(user["password"])
        page.locator("#login-form button").click()
        first = {"admin": "overview", "analyst": "alerts", "evidence": "sessions", "approver": "approvals"}
        expect(page.locator("#" + first[role] + "-panel")).to_be_visible()
        if role != "admin":
            expect(page.locator("#operator-identity")).to_contain_text("desk-" + role)
        return page

    def logout(page):
        page.locator("#logout").click()
        expect(page.locator("#login-form")).to_be_visible()
        page.context.close()

    def tab(page, name):
        page.locator('[data-tab="' + name + '"]').click()
        expect(page.locator("#" + name + "-panel")).to_be_visible()

    def button(scope, label):
        return scope.get_by_role("button", name=label, exact=True)

    def exact(page, walkthrough=False):
        if walkthrough:
            page.locator("#local-walkthrough summary").click()
            page.locator("#walkthrough-event").fill(event)
            page.locator("#walkthrough-form button").click()
        else:
            tab(page, "event-search")
            page.locator("#search-event_id").fill(event)
            button(page.locator("#event-search-form"), "检索").click()
        expect(page.locator("#search-event_id")).to_have_value(event)
        expect(page.locator("#event-search-summary")).to_contain_text("完整事件 ID")
        item = page.locator("#event-search-results article")
        expect(item).to_have_count(1)
        expect(item).to_contain_text(event)
        expect(item).to_contain_text("HTTP")
        return item

    def open_queue(page, item):
        button(item, "打开或新建案件").click()
        expect(page.locator("#case-status")).to_contain_text("案件修订 1")
        expect(page.locator("#case-content")).to_contain_text(event)
        button(page.locator("#case-content"), "查看案件队列").click()
        card = page.locator("#queue-list [data-case-id]")
        expect(card).to_have_count(1)
        expect(card).to_contain_text("未分配")
        expect(card).to_contain_text("分派版本 0")
        return str(UUID(card.get_attribute("data-case-id")))

    def owned(page, case, closed=False):
        tab(page, "case-queue")
        page.locator("#queue-owner").select_option("@mine")
        expect(page.locator("#queue-owner")).to_have_value("@mine")
        if closed:
            page.locator("#queue-status").select_option("closed")
            expect(page.locator("#queue-status")).to_have_value("closed")
        card = page.locator("#queue-list [data-case-id]")
        expect(card).to_have_count(1)
        expect(card).to_have_attribute("data-case-id", case)
        summary = card.locator("p").first
        expect(summary).to_contain_text("已结案" if closed else "待处理")
        expect(summary).to_contain_text("desk-analyst")
        expect(summary).to_contain_text("分派版本 2" if closed else "分派版本 1")
        expect(summary).to_contain_text("证据修订 1")
        return card

    def history(card, closed):
        button(card, "变更历史").click()
        expect(card).to_contain_text("本地管理员")
        expect(card).to_contain_text("版本 1")
        if closed:
            expect(card).to_contain_text("版本 2")
            expect(card).to_contain_text("desk-analyst · 结案")

    def no_evidence(page):
        for selector in ["#reveal-evidence", "#source-read", "#export-report", "#evidence-content"]:
            expect(page.locator(selector)).to_be_hidden()
        expect(page.locator("#evidence-content")).to_be_empty()
        assert not private_reads

    def approval(session):
        global step
        step = 30
        reader = login("evidence")
        expect(reader.locator('[data-tab="case-queue"]')).to_be_hidden()
        expect(reader.locator('[data-tab="approvals"]')).to_be_hidden()

        def select_session():
            row = reader.locator("#session-rows tr")
            expect(row).to_have_count(1)
            expect(row).to_have_attribute("data-session-id", session)
            row.locator("button").click()
            expect(reader.locator("#detail-id")).to_contain_text(session)

        step = 31
        select_session()
        reader.locator("#reveal-evidence").click()
        expect(reader.locator("#evidence-request")).to_be_visible()
        expect(reader.locator("#access-object")).to_contain_text(session)
        reader.locator("#access-purpose").select_option("case_review")
        reader.locator("#access-submit").click()
        expect(reader.locator("#notice")).to_contain_text("等待审批")
        expect(reader.locator("#evidence-content")).to_be_empty()
        step = 32
        reviewer = login("approver", 390)
        expect(reviewer.locator('[data-tab="sessions"]')).to_be_hidden()
        expect(reviewer.locator('[data-tab="case-queue"]')).to_be_hidden()
        row = reviewer.locator("#evidence-approval-rows tr")
        expect(row).to_have_count(1)
        expect(row).to_contain_text("desk-evidence")
        expect(row).to_contain_text(session)
        expect(row).to_contain_text("案件复核")

        def confirm(dialog):
            if dialog.type == "confirm" and session in dialog.message and "desk-evidence" in dialog.message:
                dialog.accept()
            else:
                page_errors.append(True)
                dialog.dismiss()

        reviewer.on("dialog", confirm)
        step = 33
        row.locator('[data-decision="approve"]').click()
        expect(row.locator('[data-decision="revoke"]')).to_be_visible()
        reader.bring_to_front()
        tab(reader, "evidence-access")
        expect(reader.locator("#access-rows")).to_contain_text("已批准")
        expect(reader.locator("#evidence-content")).to_be_empty()
        step = 34
        tab(reader, "sessions")
        select_session()
        reader.locator("#reveal-evidence").click()
        expect(reader.locator("#evidence-content")).to_be_visible()
        expect(reader.locator("#evidence-page")).to_contain_text("已读取 1 / 1")
        reader.locator("#hide-evidence").click()
        expect(reader.locator("#evidence-content")).to_be_empty()
        step = 35
        reviewer.bring_to_front()
        row.locator('[data-decision="revoke"]').click()
        expect(reviewer.locator("#notice")).to_contain_text("审批决定已记录")
        expect(row).to_have_count(0)
        step = 36
        reader.bring_to_front()
        reader.locator("#reveal-evidence").click()
        expect(reader.locator("#evidence-request")).to_be_visible()
        expect(reader.locator("#evidence-content")).to_be_empty()
        reader.locator("#access-cancel").click()
        step = 37
        tab(reader, "evidence-access")
        expect(reader.locator("#access-rows")).to_contain_text("已撤销")
        step = 38
        assert private_reads == [("evidence", "evidence")] * 3
        assert evidence_status == [("evidence", "/api/v1/sessions/" + session + "/evidence", status)
                                   for status in (403, 200, 403)]
        logout(reader)
        logout(reviewer)

    step = 1
    with sync_playwright() as runner:
        browser = runner.chromium.launch(
            executable_path=os.getenv("SAHARA_UI_CHROMIUM") or None,
            args=["--disable-background-networking", "--disable-component-update",
                  "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
        try:
            if "case" in data:
                step = 40
                case = str(UUID(data["case"]))
                analyst = login("analyst", 390)
                card = owned(analyst, case, closed=True)
                step = 41
                history(card, True)
                button(card, "查看案件").click()
                expect(analyst.locator("#case-status")).to_contain_text(case)
                expect(analyst.locator("#case-content")).to_contain_text(event)
                no_evidence(analyst)
                assert not opens
                logout(analyst)
            else:
                step = 10
                admin = login("admin")
                step = 11
                item = exact(admin, walkthrough=True)
                assert not opens
                step = 12
                case = open_queue(admin, item)
                step = 13
                reopened = open_queue(admin, exact(admin))
                assert reopened == case
                assert opens == ["admin", "admin"]
                step = 14
                card = admin.locator("#queue-list [data-case-id]")
                card.locator("select").select_option("desk-analyst")
                button(card, "转派").click()
                expect(card.locator("p").first).to_contain_text("desk-analyst")
                expect(card).to_contain_text("分派版本 1")
                step = 15
                button(exact(admin), "查看会话").click()
                expect(admin.locator("#detail")).to_be_visible()
                session = str(UUID(admin.locator("#detail-id").inner_text().split()[-1]))
                no_evidence(admin)
                logout(admin)
                step = 20
                analyst = login("analyst", 390)
                card = owned(analyst, case)
                history(card, False)
                button(card, "查看案件").click()
                expect(analyst.locator("#case-status")).to_contain_text(case)
                expect(analyst.locator("#case-content")).to_contain_text(event)
                step = 21
                button(exact(analyst), "查看会话").click()
                expect(analyst.locator("#detail-id")).to_contain_text(session)
                no_evidence(analyst)
                expect(analyst.locator('[data-tab="evidence-access"]')).to_be_hidden()
                step = 22
                card = owned(analyst, case)
                button(card, "结案").click()
                expect(card).to_contain_text("已结案")
                history(card, True)
                logout(analyst)
                approval(session)
            step = 50
            assert not blocked and not page_errors
            return case
        finally:
            browser.close()


if __name__ == "__main__":
    try:
        case = exercise(json.load(sys.stdin))
    except Exception:
        # Playwright tracebacks, assertion diffs and browser error strings
        # can include input or evidence. Emit only a fixed numeric stage.
        print(json.dumps({"ok": False, "step": step}))
        sys.exit(1)
    print(json.dumps({"ok": True, "case": case, "step": step}))
