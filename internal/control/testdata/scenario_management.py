"""Synthetic admin and publisher against one local control fixture."""
import json
import os
from datetime import date, timedelta

from playwright.sync_api import expect, sync_playwright

url, admin, key, password, node, start_date, device_digest, inventory_id = (input().strip() for _ in range(8))
assert url.startswith("http://127.0.0.1:")


def publish(revision, digest):
    field("scenario-new-revision").fill(str(revision))
    field("scenario-preview-button").click()
    expect(field("scenario-facts")).to_contain_text("修订 " + str(revision))
    field("scenario-publish-digest").fill(digest)
    field("scenario-publish-button").click()
    expect(field("scenario-review")).to_be_visible()
    field("scenario-confirm").click()
    expect(field("scenario-operation")).to_contain_text("中心已确认工作流版本")
    expect(field("scenario-revision")).to_have_value(str(revision))
    expect(field("scenario-digest")).to_have_value(digest)


def assign(version):
    field("scenario-node").select_option(node)
    field("scenario-review-assignment").click()
    expect(field("scenario-review")).to_be_visible()
    expect(field("scenario-assignment-impact")).to_contain_text("缺少独立现场验证")
    expect(field("scenario-assignment-impact")).to_contain_text("仅影响节点 " + node)
    with page.expect_request("**/api/v1/scenarios/*/nodes/*/deployment") as sent:
        field("scenario-confirm").click()
    assert len(sent.value.post_data_json["preview_sha256"]) == 64
    expect(field("scenario-operation")).to_contain_text("分配版本 " + str(version))
    expect(field("scenario-rows")).to_contain_text("活动 · 等待版本确认")


def compare_versions():
    releases = page.locator("#scenario-releases article")
    releases.last.get_by_role("button", name="设为基准").click()
    releases.first.get_by_role("button", name="设为目标").click()
    expect(field("scenario-compare-from")).to_have_value("1")
    expect(field("scenario-compare-to")).to_have_value("2")
    field("scenario-compare-button").click()
    result = field("scenario-compare-result")
    expect(result).to_contain_text("时间窗或排班")
    expect(result).to_contain_text("快照间隔")
    expect(result).to_contain_text("期望基准 1")
    expect(result.locator(".impact-node")).to_contain_text("尚未报告")
    expect(result.locator("article").first).to_contain_text("5 分钟")
    expect(result.locator("article").last).to_contain_text("9 分钟")
    assert result.locator(".impact-different").count() >= 4
    field("scenario-comparison-lang").select_option("en")
    expect(result).to_contain_text("Registered releases")
    expect(result).to_contain_text("Awaiting report 1")
    expect(result).to_contain_text("independent on-site verification")
    expect(result.locator(".impact-node")).to_contain_text(node)
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    result.get_by_role("button", name="Select this node").click()
    expect(field("scenario-revision")).to_have_value("2")
    expect(field("scenario-node")).to_have_value(node)
    expect(field("scenario-current")).to_contain_text("Desired revision 1")
    field("scenario-review-assignment").click()
    expect(field("scenario-review-title")).to_contain_text("Upgrade")
    expect(field("scenario-assignment-impact")).to_contain_text("Assignment version 1 → 2")
    # A refresh returning partial legacy data must cancel the previous
    # review, even if the assignment version is unchanged.
    def old_report(route):
        data = route.fetch().json()
        item = data["items"][0]
        item.pop("reported_revision")
        item["applied"] = True
        route.fulfill(json=data)

    route = url + "/api/v1/scenario-deployments"
    page.route(route, old_report)
    field("refresh").click()
    expect(field("scenario-review")).to_be_hidden()
    expect(field("scenario-assignment-impact")).to_be_empty()
    expect(result).to_be_empty()
    expect(field("scenario-rows")).to_contain_text("报告信息不完整")
    assert "已报告匹配" not in field("scenario-rows").text_content()
    page.unroute(route, old_report)
    field("scenario-comparison-lang").select_option("zh")
    field("refresh").click()
    expect(field("scenario-rows")).to_contain_text("活动 · 等待版本确认")


def check_inspection_timeline():
    # One old snapshot and one later live view. Keep this interface fixture
    # separate from the actual hub publication and assignment tests below.
    key = "synthetic-shift"
    version = "device-handoff-fixture@1"
    summary = dict(session_id=key, entry="ssh", scenario_version=version, risk_level="low",
                   gap_count=0, last_event_at=1804845600)

    def event(name, status, revision, allowed, minute, cutoff):
        order = dict(number="never-render-order", equipment="never-render-device",
                     preview_until=cutoff, review_deadline="2027-03-12T12:07:00Z")
        view = dict(status=status, source="backup_snapshot", preview_allowed=allowed,
                    snapshot_at=minute, effective_at=minute, record={"maintenance": order})
        return dict(event_id=name, session_id=key, protocol="ssh", stages=["use"],
                    received_at=1804845600 if allowed else 1804842240, business={"revision": revision, "view": view})

    records = [
        event("expired-shift", "handoff_open", 3, False, "2027-03-12T09:00:00Z", "2027-03-12T09:04:00Z"),
        event("refreshed-shift", "handoff_ready", 5, True, "2027-03-12T10:00:00Z", "2027-03-12T12:07:00Z"),
    ]
    old = dict(event_id="legacy", session_id=key, protocol="http", stages=["use"],
               received_at=1804845600, business=dict(revision=1, view=dict(status="approved", source="live")))
    task = dict(entry="ssh", scenario_version=version, risk_level="low", definition_version="fixture",
                gaps=[], edges=[], events=records)
    legacy = dict(task, entry="http", scenario_version="artifact-fixture@1", events=[old])
    index = dict(versions=[version], items=[summary], has_more=False)
    detail = dict(session_id=key, workflow_tasks=[task, legacy], related_sessions=[])
    page.route(url + "/api/v1/workflow-timeline*", lambda r: r.fulfill(json=index))
    page.route(url + "/api/v1/sessions/" + key + "/analysis", lambda r: r.fulfill(json=detail))
    page.locator('[data-tab="workflow"]').click()
    field("workflow-language").select_option("zh")
    field("workflow-index").get_by_role("button").first.click()
    trace = field("workflow-trace")
    cards = trace.locator(".workflow-event")
    expect(cards).to_have_count(3)
    expect(cards.nth(0)).to_contain_text("读取时不可复核")
    expect(cards.nth(0)).to_contain_text("09:04:00")
    expect(cards.nth(1)).to_contain_text("读取时可复核")
    expect(cards.nth(1)).to_contain_text("12:07:00")
    expect(cards.nth(2)).to_contain_text("已批准")
    assert "检修单" not in cards.nth(2).text_content()
    assert "never-render" not in trace.inner_html()
    field("workflow-language").select_option("en")
    expect(cards.nth(0)).to_contain_text("Order ineligible at observation")
    expect(cards.nth(1)).to_contain_text("Ready after recheck")
    expect(cards.nth(1)).to_contain_text("Order deadline")
    assert "never-render" not in trace.inner_html()
    page.set_viewport_size({"width": 390, "height": 844})
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.set_viewport_size({"width": 1440, "height": 920})
    field("workflow-language").select_option("zh")


with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
    try:
        page = browser.new_page(viewport={"width": 1440, "height": 920})
        page.set_default_timeout(6000)
        page.route("**/*", lambda r: r.continue_() if r.request.url.startswith(url + "/") else r.abort())
        errors = []
        page.on("pageerror", lambda err: errors.append(str(err)))
        field = lambda name: page.locator("#" + name)
        page.goto(url)
        field("token").fill(admin)
        page.locator("#login-form button").click()
        expect(field("overview-panel")).to_be_visible()
        # Exercise the actual shared management presentation function. The
        # independent control test performs real registration rotation.
        report = dict(state="active", registration_version=1, registration_revoked=False,
                      desired_revision=2, desired_sha256="a"*64,
                      reported_revision=2, reported_sha256="a"*64, reported_at=10,
                      applied_revision=2, applied_sha256="a"*64, applied_at=10, applied=True)
        assert page.evaluate("item => scenarioReportState(item)", report) == "matched"
        rotated = dict(report, registration_version=2)
        assert page.evaluate("item => scenarioReportState(item)", rotated) == "unknown"
        assert page.evaluate("item => scenarioReportState(item)", dict(rotated, reported_revision=1)) == "unknown"
        waiting = dict(rotated, reported_revision=0, reported_sha256="", reported_at=0,
                       applied_revision=0, applied_sha256="", applied_at=0, applied=False)
        assert page.evaluate("item => scenarioReportState(item)", waiting) == "waiting"
        check_inspection_timeline()
        page.locator('[data-tab="scenarios"]').click()
        page.locator("#scenario-publish > summary").click()
        field("scenario-source").select_option("purchase-review")
        page.locator("#scenario-graph summary").click()
        flow = json.loads(field("scenario-steps").input_value())
        flow["steps"][0]["after"] = ["oa"]
        field("scenario-steps").fill(json.dumps(flow))
        with page.expect_response("**/api/v1/scenario-workflow-preview") as preview:
            field("scenario-preview-button").click()
        assert preview.value.status == 422
        assert preview.value.json()["field"].endswith("steps[0].after[0]")
        page.locator("#scenario-conflict summary").click()
        with page.expect_response("**/api/v1/scenario-workflow-preview") as reduced:
            field("scenario-reproduce").click()
        assert reduced.value.status == 422
        assert len(reduced.value.request.post_data_json["template"]["steps"]) == 1
        assert reduced.value.json()["field"] == preview.value.json()["field"]
        del flow["steps"][0]["after"]
        flow["purchase"]["units"] = 7
        field("scenario-steps").fill(json.dumps(flow))
        with page.expect_response("**/api/v1/scenario-workflow-preview") as preview:
            field("scenario-preview-button").click()
        withdrawn = next(p for p in preview.value.json()["business_calendar"][0]["points"] if p["kind"] == "withdrawn")
        assert withdrawn["ssh"]["purchase"]["allocated_units"] == 7
        assert withdrawn["mcp"]["purchase"]["allocated_units"] == 0
        expect(page.locator("#scenario-projections details")).to_have_count(3)
        field("scenario-source").select_option("artifact-search")
        original = field("scenario-start").input_value()
        closed = (date.fromisoformat(original) + timedelta(days=1)).isoformat()
        field("scenario-closed-dates").fill(closed)
        with page.expect_response("**/api/v1/scenario-workflow-preview") as holiday:
            field("scenario-preview-button").click()
        assert holiday.value.status == 200
        assert holiday.value.json()["business_calendar"][1] == {"date": closed, "closed": True, "points": []}
        expect(field("scenario-calendar-date").locator("option").nth(1)).to_contain_text("停业日")
        field("scenario-closed-dates").fill("")
        expect(field("scenario-calendar")).to_be_empty()
        field("scenario-start").fill("2020-01-01")
        field("scenario-preview-button").click()
        expect(field("scenario-operation")).to_contain_text("365")
        expect(field("scenario-preview")).to_be_hidden()
        field("scenario-start").fill(original)
        field("scenario-zone").select_option("America/New_York")
        field("scenario-interval").fill("5")
        field("scenario-days").fill("14")
        field("scenario-preview-button").click()
        expect(field("scenario-calendar")).to_contain_text("America/New_York")
        expect(field("scenario-calendar-date").locator("option")).to_have_count(14)
        expect(field("scenario-projections").locator("article")).to_have_count(3)
        expect(field("scenario-projections").locator("article").nth(0)).to_contain_text("已撤回")
        expect(field("scenario-projections").locator("article").nth(1)).to_contain_text("已批准")
        expect(field("scenario-projections").locator("article").nth(2)).to_contain_text("已撤回")
        field("scenario-calendar-event").select_option("4")
        expect(field("scenario-projections").locator("article").first).to_contain_text("再次批准")
        field("scenario-publish-digest").fill("a" * 64)
        field("scenario-publish-button").click()
        expect(field("scenario-review")).to_be_visible()
        field("scenario-interval").fill("6")
        expect(field("scenario-review")).to_be_hidden()
        expect(field("scenario-preview")).to_be_hidden()
        expect(field("scenario-calendar")).to_be_empty()
        expect(field("scenario-publish-digest")).to_have_value("")
        field("scenario-zone").select_option("UTC")
        field("scenario-interval").fill("5")
        field("scenario-days").fill("7")
        publish(1, "a" * 64)
        with page.expect_download() as download:
            field("scenario-download").click()
        assert download.value.suggested_filename == "scenario.json"
        page.route("**/api/v1/scenarios/*/nodes/*/deployment",
                   lambda route: route.fulfill(status=409, json={"detail":{"code":"scenario_assignment_conflict"}}), times=1)
        field("scenario-node").select_option(node)
        field("scenario-review-assignment").click()
        field("scenario-confirm").click()
        expect(field("scenario-operation")).to_contain_text("冲突")
        expect(field("scenario-review")).to_be_hidden()
        assign(1)
        field("logout").click()
        expect(field("scenario-releases")).to_be_empty()
        field("token").fill(key)
        field("operator-password").fill(password)
        with page.expect_response(
            lambda r: r.request.method == "POST" and r.url == url.rstrip("/") + "/api/v1/operator/session",
            timeout=15_000,
        ) as request:
            page.locator("#login-form button").click()
        response = request.value
        assert response.ok, response.status
        expect(field("scenarios-panel")).to_be_visible()
        page.locator("#scenario-publish > summary").click()
        field("scenario-days").fill("3")
        field("scenario-interval").fill("9")
        publish(2, "b" * 64)
        compare_versions()
        assign(2)
        page.set_viewport_size({"width": 390, "height": 844})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        page.locator("#scenario-releases article").last.get_by_role("button", name="选择此版本").click()
        expect(field("scenario-revision")).to_have_value("1")
        field("scenario-node").select_option(node)
        field("scenario-digest").fill("c" * 64)
        field("scenario-review-assignment").click()
        expect(field("scenario-operation")).to_contain_text("不匹配")
        expect(field("scenario-review")).to_be_hidden()
        field("scenario-digest").fill("a" * 64)
        field("scenario-review-assignment").click()
        expect(field("scenario-rollback")).to_be_visible()
        expect(field("scenario-confirm")).to_be_disabled()
        field("scenario-rollback").check()
        field("scenario-comparison-lang").select_option("en")
        expect(field("scenario-review-title")).to_contain_text("Rollback")
        expect(field("scenario-rollback")).not_to_be_checked()
        expect(field("scenario-confirm")).to_be_disabled()
        impact = field("scenario-assignment-impact")
        expect(impact.locator("article").first).to_contain_text("Baseline · #2")
        expect(impact.locator("article").last).to_contain_text("Target · #1")
        expect(impact).to_contain_text("Load the bundle separately")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        field("scenario-comparison-lang").select_option("zh")
        expect(impact).to_contain_text("节点须另行加载并再次报告")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        field("scenario-rollback").check()
        with page.expect_request("**/api/v1/scenarios/*/nodes/*/deployment") as sent:
            field("scenario-confirm").click()
        body = sent.value.post_data_json
        assert body["rollback"] and body["expected_version"] == 2 and len(body["preview_sha256"]) == 64
        expect(field("scenario-operation")).to_contain_text("分配版本 3")
        field("scenario-rows").get_by_role("button", name="撤销").click()
        field("scenario-cancel").click()
        expect(field("scenario-review")).to_be_hidden()
        field("scenario-rows").get_by_role("button", name="撤销").click()
        field("scenario-confirm").click()
        expect(field("scenario-rows")).to_contain_text("中心已撤销")
        field("scenario-rows").get_by_role("button", name="请求清理").click()
        field("scenario-confirm").click()
        expect(field("scenario-rows")).to_contain_text("等待节点清理报告")
        expect(field("scenario-operation")).to_contain_text("尚未确认节点执行")

        # A publisher can inspect and register a distinct device workflow
        # without changing the existing assignment or sending the local bundle.
        field("scenario-days").fill("7")
        field("scenario-interval").fill("5")
        field("scenario-source").select_option("device-handoff")
        expect(field("scenario-device-help")).to_be_visible()
        expect(field("scenario-preview")).to_be_hidden()
        field("scenario-start").fill(start_date)
        field("scenario-new-revision").fill("1")
        field("scenario-preview-button").click()
        expect(field("scenario-device-order")).to_contain_text("12:07")
        cards = field("scenario-projections").locator("article")
        expect(cards.nth(0)).to_contain_text("等待复检")
        expect(cards.nth(1)).to_contain_text("可交接复核")
        expect(cards.nth(1)).to_contain_text("此刻不可复核")
        expect(cards.nth(2)).to_contain_text("此刻不可复核")
        field("scenario-calendar-event").select_option("4")
        expect(cards.first).to_contain_text("可只读复核")
        expect(cards.nth(2)).to_contain_text("可凭有效引用读取回执")
        field("scenario-calendar-event").select_option("5")
        expect(cards.nth(1)).to_contain_text("复检后可复核")
        expect(cards.nth(1)).to_contain_text("此刻不可复核")
        field("scenario-calendar-date").select_option("4")
        expect(field("scenario-device-order")).to_contain_text("缺少检修报告")
        field("scenario-calendar-event").select_option("5")
        expect(cards.nth(0)).to_contain_text("交接逾期")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        with page.expect_download() as download:
            field("scenario-download").click()
        spec = json.loads(download.value.path().read_bytes())
        assert spec["workflow"]["object_kind"] == "maintenance_order"
        assert spec["workflow"]["enterprise"]["input"]["template"] == "device-handoff"
        assert not {"credentials", "artifacts"}.intersection(spec)
        field("scenario-source").select_option("spec")
        expect(field("scenario-device-help")).to_be_hidden()
        expect(field("scenario-calendar")).to_be_empty()
        field("scenario-spec").fill(json.dumps(spec, ensure_ascii=False))
        field("scenario-preview-button").click()
        expect(field("scenario-preview")).to_be_visible()
        expect(field("scenario-calendar")).to_be_visible()
        expect(field("scenario-download")).to_be_visible()
        expect(field("scenario-device-order")).to_be_hidden()
        inventory = json.loads((__import__("pathlib").Path(__file__).resolve().parents[3] / "docs/scenarios/enterprise-device-inventory.json").read_text(encoding="utf-8"))
        inventory["site"] = "local"
        page.locator("#scenario-inventory-panel summary").click()
        field("scenario-inventory").fill(json.dumps(inventory))
        expect(field("scenario-publish-button")).to_be_disabled()
        field("scenario-inventory-review").click()
        expect(field("scenario-inventory-diff")).to_be_visible()
        approval = json.loads(field("scenario-inventory-diff").text_content())["approval"]["sha256"]
        field("scenario-inventory-approval").fill(approval)
        field("scenario-inventory-import").click()
        expect(field("scenario-facts")).to_contain_text("清单修订 1")
        expect(field("scenario-facts")).to_contain_text("已绑定")
        expect(field("scenario-calendar")).to_be_visible()
        expect(field("scenario-projections")).to_contain_text("清单授权")
        field("scenario-source").select_option("device-handoff")
        publish(1, device_digest)
        expect(field("scenario-id")).to_have_value(spec["id"])
        for label in ("设为基准", "设为目标"):
            field("scenario-releases").get_by_role("button", name=label).click()
        field("scenario-compare-button").click()
        check = field("scenario-compare-result")
        expect(check).to_contain_text("设备检修单")
        expect(check).to_contain_text("09:00–09:04 · 10:00–12:07")
        expect(check).to_contain_text("同场景分配 0")
        assert spec["workflow"]["enterprise"]["object_id"] not in check.text_content()
        field("scenario-comparison-lang").select_option("en")
        expect(check).to_contain_text("Inspection order")
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        field("scenario-compare-id").fill(inventory_id)
        expect(check).to_be_empty()
        field("scenario-compare-from").fill("3")
        field("scenario-compare-to").fill("2")
        field("scenario-compare-button").click()
        expect(check).to_contain_text("Existing roles · grants 1")
        expect(check).to_contain_text("Check the access scope")
        field("scenario-comparison-lang").select_option("zh")
        expect(check).to_contain_text("原有角色新增权限 1")
        field("scenario-compare-from").fill("2")
        field("scenario-compare-to").fill("3")
        field("scenario-compare-button").click()
        expect(check).to_contain_text("原有角色撤销权限 1")
        expect(check).to_contain_text("目标缺少业务授权")
        assert not any(label in check.text_content() for label in ("asset-orders", "inspection-register", "shift-review"))
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        field("logout").click()
        expect(check).to_be_empty()
        expect(field("scenario-compare-id")).to_have_value("")
        assert not errors, errors
    finally:
        browser.close()
