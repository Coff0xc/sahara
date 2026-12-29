"""Browser regression against a temporary local center with synthetic facts."""
import os

from playwright.sync_api import expect, sync_playwright

url, admin, key, password, anchor, related = (input().strip() for _ in range(6))
assert url.startswith("http://127.0.0.1:")

with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
    try:
        page = browser.new_page(viewport={"width": 1440, "height": 920}, locale="zh-CN")
        page.set_default_timeout(6500)
        errors, identity = [], []
        page.on("pageerror", lambda err: errors.append(str(err)))
        page.on("request", lambda r: identity.append(True) if "/source-identity" in r.url else None)
        page.goto(url)
        page.locator("#token").fill(admin)
        page.locator("#login-form button").click()
        expect(page.locator("#overview-panel")).to_be_visible()
        tab = page.locator('[data-tab="event-search"]')
        sample = page.locator("#local-walkthrough")
        expect(sample).to_be_visible()
        sample.locator("summary").click()
        page.locator("#walkthrough-event").fill("bad-input")
        page.locator("#walkthrough-form button").click()
        expect(page.locator("#walkthrough-error")).to_contain_text("36 位")
        expect(page.locator("#walkthrough-event")).to_have_value("")
        page.locator("#walkthrough-event").fill(anchor)
        page.locator("#walkthrough-form button").click()
        expect(page.locator("#search-event_id")).to_have_value(anchor)
        expect(page.locator("#event-search-results article")).to_have_count(1)
        expect(page.locator("#event-search-results")).to_contain_text(anchor)
        expect(page.locator("#event-search-summary")).to_contain_text("完整事件 ID")
        # The search is read-only until the explicit action. Reusing the
        # existing anchor must preserve its review and create no duplicates.
        requests = []
        page.on("request", lambda r: requests.append(True) if r.method == "POST" and r.url.endswith("/cases") else None)
        open_case = page.locator("#event-search-results").get_by_role("button", name="打开或新建案件")
        expect(open_case).to_be_visible()
        assert not requests
        # Exercise the authorized fact projection without persisting business data.
        def with_business(route):
            response = route.fetch()
            data = response.json()
            data["facts"][0].update(
                scenario_version="artifact-search@2",
                business={"asset": "asset-catalog", "business_revision": 7,
                          "inventory_sha256": "ab" * 32, "source_event": "private-field-not-for-display"},
            )
            route.fulfill(response=response, json=data)

        page.route("**/api/v1/cases/*", with_business, times=1)
        open_case.click()
        expect(page.locator("#case-status")).to_contain_text("案件修订 2")
        fact = page.locator("#case-content .case-reference-list").first.locator("li").first
        fact.locator("xpath=../..").locator("summary").click()
        expect(fact).to_contain_text("场景版本 artifact-search@2")
        expect(fact).to_contain_text("资产 asset-catalog")
        expect(fact).to_contain_text("业务修订 7")
        expect(fact.locator("code")).to_have_text("ab" * 32)
        expect(fact).not_to_contain_text("private-field-not-for-display")
        page.set_viewport_size({"width": 360, "height": 780})
        assert fact.evaluate("(el) => el.scrollWidth <= el.clientWidth + 1")
        page.set_viewport_size({"width": 1440, "height": 920})
        expect(page.locator("#case-graph")).to_contain_text("人工关联证据 1")
        page.locator("#case-content").get_by_role("button", name="查看案件队列").click()
        expect(page.locator("#queue-list [data-case-id]")).to_have_count(1)
        assert len(requests) == 1
        tab.click()
        # An unavailable session cannot silently turn a search into a write.
        page.locator("#search-event_id").fill(anchor)
        page.locator("#event-search-form").get_by_role("button", name="检索", exact=True).click()
        expect(page.locator("#event-search-results article")).to_have_count(1)
        page.route("**/api/v1/sessions/*/analysis", lambda route: route.fulfill(
            status=503, json={"detail": {"code": "storage_unavailable"}}), times=1)
        open_case.click()
        expect(page.locator("#workflow-reload")).to_be_visible()
        expect(page.locator("#case-panel")).to_be_hidden()
        assert len(requests) == 1
        tab.click()
        page.locator("#event-search-form").get_by_role("button", name="重置").click()
        expect(page.locator("#event-search-results article")).to_have_count(20)
        tab.click()
        results = page.locator("#event-search-results")
        rows = results.locator("article")
        expect(rows).to_have_count(20)
        expect(page.locator("#event-technique-scope")).to_contain_text("sahara-techniques-v1")
        expect(rows.first).to_contain_text("待复核 · T1552.001")
        page.locator("#search-technique").select_option("T1552.001")
        page.locator("#search-tactic").select_option("TA0007")
        expect(page.locator("#search-technique")).to_have_value("")
        expect(page.locator('#search-technique option[value="T1552.001"]')).to_be_disabled()
        page.locator("#event-search-form").get_by_role("button", name="检索", exact=True).click()
        expect(results).to_contain_text("无匹配")
        page.locator("#search-tactic").select_option("TA0006")
        page.locator("#search-technique").select_option("T1552.001")
        page.locator("#search-keyword").fill("HTTP 配置")
        page.locator("#search-node_id").fill("edge-01")
        page.locator("#search-signal").select_option("sensitive_path")
        page.locator("#search-protocol").select_option("http")
        page.locator("#event-search-form").get_by_role("button", name="检索", exact=True).click()
        expect(rows).to_have_count(20)
        pages = page.locator("#event-search-pages")
        pages.get_by_role("button", name="继续检索").click()
        expect(rows).to_have_count(2)
        expect(results).to_contain_text(anchor)
        pages.get_by_role("button", name="上一页").click()
        expect(rows).to_have_count(20)
        rows.first.get_by_role("button", name="查看会话").click()
        expect(page.locator("#detail")).to_be_visible()
        expect(page.locator("#event-search-content")).to_be_empty()
        review = page.locator("#analysis-summary .technique-review")
        review.locator(":scope > summary").click()
        expect(review).to_contain_text("TA0006")
        expect(review).to_contain_text("其他解释")
        expect(review).to_contain_text("复核建议")
        review.locator(".technique-row summary").first.click()
        page.set_viewport_size({"width": 390, "height": 844})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        review.get_by_role("button", name="核对第").first.click()
        expect(page.locator("#search-event_id")).to_have_value(related)
        expect(rows).to_have_count(1)
        expect(rows).to_contain_text(related)
        page.set_viewport_size({"width": 1440, "height": 920})
        assert not identity
        page.locator("#logout").click()
        page.locator("#token").fill(key)
        page.locator("#operator-password").fill(password)
        with page.expect_response(
            lambda r: r.request.method == "POST" and r.url == url.rstrip("/") + "/api/v1/operator/session",
            timeout=15_000,
        ) as request:
            page.locator("#login-form button").click()
        response = request.value
        assert response.ok, response.status
        expect(page.locator("#alerts-panel")).to_be_visible(timeout=15_000)
        page.set_viewport_size({"width": 390, "height": 844})
        tab.click()
        expect(rows).to_have_count(20)
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        page.route("**/api/v1/event-search", lambda route: route.fulfill(
            status=409, json={"detail": {"code": "search_cursor_mismatch"}}), times=1)
        pages.get_by_role("button", name="继续检索").click()
        expect(page.locator("#event-search-summary")).to_contain_text("重新开始")
        pages.get_by_role("button", name="重新检索").click()
        expect(rows).to_have_count(20)
        rows.first.get_by_role("button", name="调查时间线").click()
        expect(page.locator("#workflow-detail")).to_be_visible()
        page.locator('[data-tab="case-queue"]').click()
        page.locator("#queue-list").get_by_role("button", name="查看案件").click()
        graph = page.locator("#case-graph")
        expect(graph).to_be_visible()
        diagram = graph.locator("svg")
        expect(diagram).to_have_role("group")
        expect(graph).to_contain_text("人工关联证据 1")
        expect(graph).to_contain_text("已验证交接 0")
        graph.locator("select").select_option("manual")
        endpoint = diagram.get_by_role("button", name=related)
        endpoint.press("Enter")
        detail = graph.locator(":scope > [role=status]")
        expect(detail).to_contain_text(related)
        search = graph.get_by_role("searchbox")
        search.fill(anchor)
        expect(diagram.get_by_role("button")).to_have_count(0)
        expect(detail).to_be_empty()
        search.fill(related)
        expect(endpoint).to_be_visible()
        search.clear()
        graph.locator("summary").click()
        expect(graph.locator("ol")).to_contain_text(related)
        expect(graph.locator("svg line")).to_have_attribute("stroke-dasharray", "8 5")
        graph.locator("select").select_option("gap")
        expect(graph.locator("ol")).to_contain_text("证据缺口")
        graph.locator("select").select_option("fact")
        expect(graph.locator("ol li")).to_have_count(6)
        graph.get_by_role("button", name="下一页").click()
        expect(graph).to_contain_text("7–12 / 21")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        page.set_viewport_size({"width": 1440, "height": 920})
        expect(graph).to_be_visible()
        # Isolated drawing contract only. A synthetic directed edge is drawn
        # once, and a dangling reference cannot create an extra arrow.
        assert page.evaluate("""() => {
            const root = document.createElement("div");
            renderCaseGraph(root, {
                case: {case_id: "example", anchor_event_id: "left"},
                facts: [
                    {event_id:"left", session_id:"A", protocol:"http", sequence:1, action:"entry"},
                    {event_id:"right", session_id:"B", protocol:"ssh", sequence:2, action:"review"}
                ],
                verified_handoffs: [
                    {origin_event_id:"left", destination_event_id:"right"},
                    {origin_event_id:"left", destination_event_id:"absent"}
                ],
                reviewed_related_facts: [], gaps:[]
            });
            return root.querySelectorAll("svg path").length === 1 &&
                   root.querySelector("ol").textContent.includes("left") &&
                   root.querySelector("ol").textContent.includes("right");
        }""")
        assert not identity
        assert not errors, errors
    finally:
        browser.close()
