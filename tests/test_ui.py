import asyncio
import json
import os
import re
from pathlib import Path

import asyncssh
import httpx
import pytest
from playwright.async_api import async_playwright, expect

from sahara.evidence import verify_report

pytestmark = pytest.mark.skipif(
    not os.environ.get("BROWSER_DEPLOYMENT"),
    reason="Set BROWSER_DEPLOYMENT to a retained Compose test result.json",
)


WORKSPACE_TABS = (
    "enterprise", "overview", "model-access", "assistant", "automation", "alerts", "event-search",
    "aidecoy", "external-observations", "case-queue",
    "sessions", "workflow", "evidence-access", "swarm", "scenarios", "operations",
    "defense", "ai-trials", "nodes", "agents", "policy", "sources", "ops-report", "queue-review",
    "audit", "operators", "approvals",
)


async def assert_workspace_navigation(page):
    buttons = page.locator(".nav-button")
    await expect(buttons).to_have_count(len(WORKSPACE_TABS))
    actual = await buttons.evaluate_all(
        """items => items.map(button => [
            button.dataset.tab, button.getAttribute('aria-controls')
        ])"""
    )
    assert actual == [[tab, f"{tab}-panel"] for tab in WORKSPACE_TABS]


async def logout_while_pending(page):
    """Exercise the local logout handler without destroying its JavaScript context.

    The ordinary logout button is exercised separately. Here the real pending
    reader must finish in the same document after the local logout reset.
    """
    await page.evaluate("() => { signOut(); resetOperatorView(); }")
    await expect(page.locator("#workspace")).to_be_hidden()
    await expect(page.locator("#login-form")).to_be_visible()
    await expect(page.locator("#token")).to_be_disabled()


async def resume_local_login(page, token):
    # The real logout reloads the document. Repeat its login initialization
    # in place so the outstanding read can still finish in the original page.
    await page.evaluate("initializeSSO()")
    await expect(page.locator("#token")).to_be_enabled()
    await page.locator("#token").fill(token)
    await page.locator('#login-form button[type="submit"]').click()
    await expect(page.locator("#workspace")).to_be_visible()


def delayed_response(started, release, finished, *, bundle_member=None):
    async def handler(route):
        response = await route.fetch(timeout=10000)
        if bundle_member and f"/* {bundle_member} */".encode() not in await response.body():
            await route.fulfill(response=response)
            return
        started.set()
        await asyncio.wait_for(release.wait(), timeout=15)
        await asyncio.wait_for(route.fulfill(response=response), timeout=10)
        finished.set()

    return handler


async def test_policy_scope_ignores_delayed_response_and_disables_pending_writes():
    result_file = Path(os.environ["BROWSER_DEPLOYMENT"])
    deployment = json.loads(await asyncio.to_thread(result_file.read_text, encoding="utf-8"))
    environment_text = await asyncio.to_thread(
        (result_file.parent / "hub.env").read_text, encoding="utf-8"
    )
    env = dict(
        line.split("=", 1)
        for line in environment_text.splitlines()
        if line and not line.startswith("#")
    )
    first_node, second_node = (item["id"] for item in deployment["nodes"][:2])
    policies = {
        first_node: {
            "version": 7101,
            "mode": "paused",
            "challenge_enabled": False,
            "sample_percent": 10,
            "expires_at": None,
        },
        second_node: {
            "version": 7102,
            "mode": "adaptive",
            "challenge_enabled": True,
            "sample_percent": 35,
            "expires_at": None,
        },
    }
    errors, writes = [], []
    started, release, finished = asyncio.Event(), asyncio.Event(), asyncio.Event()

    async def policy_response(route):
        node_id = route.request.url.split("/nodes/", 1)[1].split("/", 1)[0]
        if route.request.method != "GET":
            writes.append((node_id, route.request.method, route.request.post_data_json))
        elif node_id == first_node:
            started.set()
            await asyncio.wait_for(release.wait(), timeout=15)
        await route.fulfill(json=policies[node_id])
        if node_id == first_node:
            finished.set()

    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch()
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            page.on("pageerror", lambda error: errors.append(str(error)))
            await page.goto(deployment["admin_url"])
            await page.locator("#token").fill(env["TRAP_ADMIN_TOKEN"])
            await page.locator("#login-form button").click()
            await expect(page.locator("#workspace")).to_be_visible()
            await page.locator('[data-tab="policy"]').click()
            save = page.locator('#policy-form button[type="submit"]')
            await expect(save).to_be_enabled()
            await page.route("**/api/v1/nodes/*/policy**", policy_response)
            await page.evaluate(
                """() => {
                    window.originalPolicyLoad = loadPolicy;
                    window.pendingPolicyLoads = [];
                    loadPolicy = (...args) => {
                        const pending = window.originalPolicyLoad(...args);
                        window.pendingPolicyLoads.push(pending);
                        return pending;
                    };
                }"""
            )
            await page.locator("#policy-node").select_option(first_node)
            await asyncio.wait_for(started.wait(), timeout=10)
            await expect(save).to_be_disabled()
            await expect(page.locator("#reset-node-policy")).to_be_disabled()
            # Programmatic submission must be guarded as well as the visible controls.
            await page.locator("#policy-form").dispatch_event("submit")
            await page.locator("#policy-node").select_option(second_node)
            await expect(page.locator("#policy-version")).to_have_text("版本 7102")
            await expect(save).to_be_enabled()
            await expect(page.locator("#expiry")).to_contain_text("未设置到期时间")
            release.set()
            await asyncio.wait_for(finished.wait(), timeout=10)
            await page.evaluate("Promise.allSettled(window.pendingPolicyLoads)")
            await expect(page.locator("#policy-node")).to_have_value(second_node)
            await expect(page.locator("#policy-version")).to_have_text("版本 7102")
            await expect(page.locator("#sample-percent")).to_have_value("35")
            await expect(page.locator('input[name="mode"][value="adaptive"]')).to_be_checked()
            assert not writes

            await save.click()
            await expect(save).to_be_enabled()
            assert len(writes) == 1
            assert writes[0][0:2] == (second_node, "PUT")
            assert writes[0][2]["expected_version"] == 7102

            started, release, finished = asyncio.Event(), asyncio.Event(), asyncio.Event()
            await page.locator("#policy-node").select_option(first_node)
            await asyncio.wait_for(started.wait(), timeout=10)
            await logout_while_pending(page)
            await resume_local_login(page, env["TRAP_ADMIN_TOKEN"])
            await page.locator('[data-tab="policy"]').click()
            await page.locator("#policy-node").select_option(second_node)
            await expect(page.locator("#policy-version")).to_have_text("版本 7102")
            release.set()
            await asyncio.wait_for(finished.wait(), timeout=10)
            await page.evaluate("Promise.allSettled(window.pendingPolicyLoads)")
            await expect(page.locator("#policy-version")).to_have_text("版本 7102")
            await expect(page.locator("#sample-percent")).to_have_value("35")
            await page.set_viewport_size({"width": 390, "height": 844})
            assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await page.screenshot(
                path=str(result_file.parent / "policy-scope-mobile.png"), full_page=True
            )
            await page.locator("#logout").click()
            await expect(page.locator("#workspace")).to_be_hidden()
            await expect(page.locator("#login-form")).to_be_visible()
            assert not errors
        finally:
            release.set()
            await browser.close()


async def test_runtime_readiness_and_activity_grouping(tmp_path):
    result_file = Path(os.environ["BROWSER_DEPLOYMENT"])
    deployment = json.loads(await asyncio.to_thread(result_file.read_text, encoding="utf-8"))
    environment_text = await asyncio.to_thread(
        (result_file.parent / "hub.env").read_text, encoding="utf-8"
    )
    env = dict(
        line.split("=", 1)
        for line in environment_text.splitlines()
        if line and not line.startswith("#")
    )
    async with asyncssh.connect(
        "127.0.0.1",
        deployment["nodes"][0]["ssh_port"],
        username="root",
        password="synthetic-browser-password",
        known_hosts=None,
        connect_timeout=5,
    ) as connection:
        for _ in range(2):
            assert (await connection.run("pwd", timeout=5)).exit_status == 0
    errors = []
    async with httpx.AsyncClient(
        base_url=deployment["admin_url"],
        headers={"Authorization": "Bearer " + env["TRAP_ADMIN_TOKEN"]},
        trust_env=False,
    ) as admin, async_playwright() as playwright:
        response = await admin.get("/api/v1/overview")
        response.raise_for_status()
        runtime = response.json()["runtime_status"]
        assert runtime["node_summary"]["registered"] == len(deployment["nodes"])
        browser = await playwright.chromium.launch()
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            page.on("pageerror", lambda error: errors.append(str(error)))
            await page.goto(deployment["admin_url"])
            await page.locator("#token").fill(env["TRAP_ADMIN_TOKEN"])
            await page.locator("#login-form button").click()
            await expect(page.locator("#workspace")).to_be_visible()
            await expect(page.locator("#runtime-status")).to_be_visible()
            await expect(page.locator("#effective-policy-rows tr")).to_have_count(
                len(deployment["nodes"])
            )
            await expect(page.locator("#runtime-agent")).to_contain_text("条基线")
            await expect(page.locator("#runtime-decoys")).to_contain_text("有效 HTTP 诱饵")
            await expect(page.locator("#runtime-notifications")).to_contain_text("已送达")
            await page.screenshot(
                path=str(result_file.parent / "runtime-overview-desktop.png"), full_page=True
            )
            await page.set_viewport_size({"width": 390, "height": 844})
            assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await page.screenshot(
                path=str(result_file.parent / "runtime-overview-mobile.png"), full_page=True
            )
            await page.set_viewport_size({"width": 1440, "height": 1000})
            await page.locator('[data-tab="nodes"]').click()
            await expect(page.locator("#node-rows")).not_to_contain_text("三个传感器在线")
            await expect(page.locator("#node-rows")).to_contain_text("Agent（可选）")
            await page.locator('[data-tab="sessions"]').click()
            await page.locator("#source-filter").select_option("all")
            await page.locator("#activity-groups summary").click()
            await expect(page.locator("#activity-source-rows tr").first).to_be_visible()
            await expect(page.locator("#activity-command-rows tr").first).to_be_visible()
            await expect(page.locator("#activity-groups")).to_contain_text("旧数据不回填")
            assert await page.locator("#session-rows tr").count() > 0
            await page.locator("#activity-command-rows tr").first.get_by_role(
                "button", name="调查样本会话"
            ).click()
            await expect(page.locator("#detail")).to_be_visible()
            await page.screenshot(
                path=str(result_file.parent / "activity-groups-desktop.png"), full_page=True
            )
            # A previous node's grouped response cannot reappear after changing scope.
            started, release, finished = asyncio.Event(), asyncio.Event(), asyncio.Event()
            handler = delayed_response(started, release, finished)
            pattern = "**/api/v1/activity-groups?node_id=&**"
            await page.route(pattern, handler)
            await page.evaluate(
                "() => { window.pendingActivityGroups = loadActivityGroups(); }"
            )
            await asyncio.wait_for(started.wait(), timeout=10)
            await page.locator("#node-filter").select_option(deployment["nodes"][1]["id"])
            await expect(page.locator("#activity-groups")).to_have_attribute("aria-busy", "false")
            expected_sources = await page.locator("#activity-source-rows").inner_text()
            expected_commands = await page.locator("#activity-command-rows").inner_text()
            release.set()
            await asyncio.wait_for(finished.wait(), timeout=10)
            await page.evaluate("window.pendingActivityGroups")
            assert await page.locator("#activity-source-rows").inner_text() == expected_sources
            assert await page.locator("#activity-command-rows").inner_text() == expected_commands
            await page.unroute(pattern, handler)
            await page.set_viewport_size({"width": 390, "height": 844})
            assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await page.screenshot(
                path=str(result_file.parent / "activity-groups-mobile.png"), full_page=True
            )
            await page.locator("#logout").click()
            await expect(page.locator("#activity-source-rows")).to_have_text("")
            await expect(page.locator("#activity-command-rows")).to_have_text("")
            assert not errors
        finally:
            if "release" in locals():
                release.set()
            await browser.close()


async def test_investigation_node_list_report_and_logout(tmp_path):
    result_file = Path(os.environ["BROWSER_DEPLOYMENT"])
    deployment = json.loads(await asyncio.to_thread(result_file.read_text, encoding="utf-8"))
    environment_text = await asyncio.to_thread(
        (result_file.parent / "hub.env").read_text, encoding="utf-8"
    )
    env = dict(
        line.split("=", 1)
        for line in environment_text.splitlines()
        if line and not line.startswith("#")
    )
    async with asyncssh.connect(
        "127.0.0.1",
        deployment["nodes"][0]["ssh_port"],
        username="root",
        password="synthetic-browser-password",
        known_hosts=None,
        connect_timeout=5,
    ) as connection:
        assert (await connection.run("pwd", timeout=5)).exit_status == 0
        assert (
            await connection.run("echo '<img src=x onerror=window.xss=true>'", timeout=5)
        ).exit_status == 0
    errors = []
    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch()
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            page.on("pageerror", lambda error: errors.append(str(error)))
            await page.goto(deployment["admin_url"])
            await page.locator("#token").fill(env["TRAP_ADMIN_TOKEN"])
            await page.locator("#login-form button").click()
            await expect(page.locator("#workspace")).to_be_visible()
            await page.locator('[data-tab="nodes"]').click()
            await expect(page.locator("#node-rows tr")).to_have_count(2)
            await page.locator('[data-tab="sessions"]').click()
            await page.locator("#classification").select_option("suspected_agent")
            await page.locator("#session-rows tr").filter(has_text="待复核").first.click()
            await expect(page.locator("#analysis-summary")).to_contain_text("观察到的行为链")
            await expect(page.locator("#source-address strong").first).to_be_visible()
            await page.locator("#reveal-evidence").click()
            await expect(page.locator("#evidence-content")).to_contain_text("peer_ip")
            async with page.expect_download() as received:
                await page.locator("#export-report").click()
            download = await received.value
            destination = tmp_path / "report.json"
            await download.save_as(destination)
            report = json.loads(await asyncio.to_thread(destination.read_text, encoding="utf-8"))
            assert verify_report(env["TRAP_AUDIT_KEY"].encode(), report)
            await page.locator("#hide-evidence").click()
            await expect(page.locator("#evidence-content")).to_be_hidden()
            await expect(page.locator("#source-address")).to_have_text("来源地址已隐藏")
            await page.locator("#classification").select_option("")
            await page.locator("#session-rows tr").filter(has_text="SSH").first.click()
            await page.locator("#reveal-evidence").click()
            await expect(page.locator("#terminal-replay")).to_be_visible()
            await expect(page.locator("#replay-screen")).to_contain_text("pwd")
            await page.locator("#replay-next").click()
            await expect(page.locator("#replay-screen")).to_contain_text("<img src=x")
            assert await page.evaluate("window.xss === undefined")
            await page.locator("#replay-previous").click()
            await page.locator("#replay-play").click()
            await expect(page.locator("#replay-screen")).to_contain_text("<img src=x")
            await page.locator("#replay-position").fill("0")
            await expect(page.locator("#replay-screen")).to_contain_text("pwd")
            await page.screenshot(
                path=str(result_file.parent / "investigation-desktop.png"), full_page=True
            )
            await page.set_viewport_size({"width": 390, "height": 844})
            await page.screenshot(
                path=str(result_file.parent / "investigation-mobile.png"), full_page=True
            )
            assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
            await page.locator("#hide-evidence").click()
            await expect(page.locator("#terminal-replay")).to_be_hidden()
            await expect(page.locator("#replay-screen")).to_have_text("")
            await page.locator("#reveal-evidence").click()
            await expect(page.locator("#terminal-replay")).to_be_visible()
            await page.locator("#logout").click()
            await expect(page.locator("#workspace")).to_be_hidden()
            await expect(page.locator("#evidence-content")).to_have_text("")
            await expect(page.locator("#replay-screen")).to_have_text("")
            assert not errors
        finally:
            await browser.close()


async def assert_session_containment(page, admin, session_id):
    block = page.locator("#sessions-panel #contain-source")
    release = page.locator("#sessions-panel #release-source")
    await expect(block).to_have_accessible_name("封禁该来源 15 分钟")
    await expect(block).to_be_visible()
    await expect(block).to_be_enabled()
    await expect(release).to_be_disabled()
    url = str(admin.base_url.join(f"/api/v1/sessions/{session_id}/containment"))
    released = False
    try:
        page.once("dialog", lambda dialog: dialog.accept())
        async with page.expect_response(url) as blocked:
            await block.click()
        response = await blocked.value
        assert response.request.method == "POST" and response.status == 200
        assert response.request.post_data_json["ttl_seconds"] == 900
        assert (await response.json())["session_id"] == session_id
        await expect(page.locator("#containment-state")).to_contain_text("封禁指令有效至")
        await expect(release).to_be_enabled()
        async with page.expect_response(url) as unblocked:
            await release.click()
        response = await unblocked.value
        assert response.request.method == "DELETE" and response.status == 200
        assert (await response.json())["status"] == "released"
        released = True
        await expect(page.locator("#containment-state")).to_contain_text("未设置来源封禁")
        await expect(release).to_be_disabled()
    finally:
        if not released:
            (await admin.delete(url)).raise_for_status()


async def test_source_identity_whitelist_containment_and_delayed_response():
    result_file = Path(os.environ["BROWSER_DEPLOYMENT"])
    deployment = json.loads(await asyncio.to_thread(result_file.read_text, encoding="utf-8"))
    environment_text = await asyncio.to_thread(
        (result_file.parent / "hub.env").read_text, encoding="utf-8"
    )
    env = dict(
        line.split("=", 1)
        for line in environment_text.splitlines()
        if line and not line.startswith("#")
    )
    errors = []
    active_rule = None
    async with httpx.AsyncClient(
        base_url=deployment["admin_url"],
        headers={"Authorization": "Bearer " + env["TRAP_ADMIN_TOKEN"]},
        trust_env=False,
    ) as admin, async_playwright() as playwright:
        browser = await playwright.chromium.launch()
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            page.on("pageerror", lambda error: errors.append(str(error)))
            node_id = deployment["nodes"][0]["id"]

            async def scenario_response(route):
                await route.fulfill(
                    json={
                        "verification_available": False,
                        "items": [
                            {
                                "scenario_id": "ui-fixture",
                                "node_id": node_id,
                                "version": 1,
                                "registration_version": 1,
                                "registration_revoked": False,
                                "desired_revision": 2,
                                "desired_sha256": "a" * 64,
                                "reported_revision": 1,
                                "reported_sha256": "b" * 64,
                                "reported_at": 1780585200,
                                "applied_revision": 0,
                                "applied_sha256": "",
                                "applied_at": 0,
                                "applied": False,
                                "verified": False,
                                "state": "active",
                            },
                            {
                                "scenario_id": "ui-waiting",
                                "node_id": node_id,
                                "version": 1,
                                "registration_version": 1,
                                "registration_revoked": False,
                                "desired_revision": 2,
                                "desired_sha256": "a" * 64,
                                "reported_revision": 0,
                                "reported_sha256": "",
                                "reported_at": 0,
                                "applied_revision": 0,
                                "applied_sha256": "",
                                "applied_at": 0,
                                "applied": False,
                                "state": "active",
                            },
                            {
                                "scenario_id": "ui-incomplete",
                                "node_id": node_id,
                                "registration_version": 1,
                                "registration_revoked": False,
                                "desired_revision": 2,
                                "desired_sha256": "a" * 64,
                                "reported_revision": 1,
                                "reported_sha256": "b" * 64,
                                "applied_revision": 0,
                                "applied_sha256": "",
                                "applied": False,
                                "state": "active",
                            },
                            {
                                "scenario_id": "ui-rotated",
                                "node_id": node_id,
                                "version": 1,
                                "registration_version": 2,
                                "registration_revoked": False,
                                "desired_revision": 2,
                                "desired_sha256": "a" * 64,
                                "reported_revision": 2,
                                "reported_sha256": "a" * 64,
                                "reported_at": 1780585200,
                                "applied_revision": 2,
                                "applied_sha256": "a" * 64,
                                "applied_at": 1780585200,
                                "applied": True,
                                "verified": False,
                                "state": "active",
                            }
                        ],
                    }
                )

            await page.route("**/api/v1/scenario-deployments", scenario_response)
            await page.goto(deployment["admin_url"])
            await page.locator("#token").fill(env["TRAP_ADMIN_TOKEN"])
            await page.locator("#login-form button").click()
            await expect(page.locator("#workspace")).to_be_visible()
            await assert_workspace_navigation(page)
            await expect(page.locator("#capability-list dt")).to_have_text(
                [re.compile(r"^(?:节点)?策略$"), "节点", "待发送"]
            )
            await expect(page.locator("#capability-list dd").first).to_contain_text("交互验证")
            await page.screenshot(path=str(result_file.parent / "overview-desktop.png"))
            # Overview and sessions have dedicated interaction checks below.
            for tab in WORKSPACE_TABS:
                if tab in ("overview", "sessions"):
                    continue
                if tab in ("enterprise", "evidence-access", "approvals"):
                    await expect(page.locator(f'[data-tab="{tab}"]')).to_be_hidden()
                    continue
                await page.locator(f'[data-tab="{tab}"]').click()
                await expect(page.locator(f"#{tab}-panel")).to_be_visible()
                await expect(page.locator(f'[data-tab="{tab}"]')).to_have_attribute(
                    "aria-current", "page"
                )
                if tab == "scenarios":
                    rows = page.locator("#scenario-rows tr")
                    await expect(rows).to_have_count(4)
                    mismatched = rows.filter(has_text="ui-fixture")
                    waiting = rows.filter(has_text="ui-waiting")
                    incomplete = rows.filter(has_text="ui-incomplete")
                    rotated = rows.filter(has_text="ui-rotated")
                    await expect(mismatched).to_contain_text("活动 · 自报告与期望不匹配")
                    await expect(waiting).to_contain_text("活动 · 等待版本确认")
                    await expect(incomplete).to_contain_text("活动 · 报告信息不完整")
                    await expect(rotated).to_contain_text("活动 · 报告信息不完整")
                    await expect(rotated).not_to_contain_text("已报告匹配")
                    await expect(mismatched.get_by_role("button", name="管理")).to_be_visible()
                    await expect(waiting.get_by_role("button", name="管理")).to_be_visible()
                    await expect(page.locator("#scenario-verification-state")).to_have_text(
                        "端到端验证不可用"
                    )
                    scenario_text = await page.locator("#scenarios-panel").inner_text()
                    assert "a" * 64 not in scenario_text
                    assert "b" * 64 not in scenario_text
                    assert await incomplete.get_by_role("button").count() == 0
            await page.locator('[data-tab="overview"]').click()
            await page.locator("#review-signals").click()
            # review-signals now opens the aidecoy tab (app.js), it no longer
            # navigates to sessions nor presets the classification filter.
            await page.locator('[data-tab="sessions"]').click()
            async with page.expect_response(
                lambda response: response.request.method == "GET"
                and "/api/v1/sessions?" in response.url
                and "classification=suspected_agent" in response.url
            ) as filtered_sessions:
                await page.locator("#classification").select_option("suspected_agent")
            filtered_response = await filtered_sessions.value
            assert filtered_response.status == 200
            filtered_items = (await filtered_response.json())["items"]
            assert filtered_items
            await expect(page.locator("#session-rows tr").first).to_have_attribute(
                "data-session-id", filtered_items[0]["id"]
            )
            await page.locator("#session-rows tr").first.locator("button").press("Enter")
            await expect(page.locator("#source-address strong").first).to_be_visible()
            session_id = (await page.locator("#detail-id").inner_text()).split()[-1]
            assert session_id == filtered_items[0]["id"]
            selected = f"/api/v1/sessions/{session_id}"
            original = (await admin.get(selected)).json()
            identity = await admin.post(selected + "/source-identity")
            identity.raise_for_status()
            expected_address = identity.json()["items"][0]["peer_ip"]
            await expect(page.locator("#source-address")).to_contain_text(expected_address)
            assert expected_address not in (await admin.get(selected + "/analysis")).text
            await expect(page.locator("#source-rule-toggle")).to_be_enabled()

            await assert_session_containment(page, admin, session_id)

            await page.locator("#source-rule-toggle").click()
            source_ref = await page.locator("#rule-source").input_value()
            await page.locator("#rule-reason").fill("已核实的浏览器验收来源 <img src=x>")
            await page.locator("#source-rule-form button[type=submit]").click()
            await expect(page.locator("#source-rule-status")).to_contain_text("均在限时白名单")
            rules = (await admin.get(selected + "/source-rules")).json()
            active_rule = next(item for item in rules["items"] if item["source_ref"] == source_ref)
            assert rules["source_suppressed"]
            await expect(page.locator(f'[data-session-id="{session_id}"]')).to_have_count(0)
            await page.locator("#source-filter").select_option("only")
            await expect(page.locator(f'[data-session-id="{session_id}"]')).to_be_visible()
            await expect(page.locator(f'[data-session-id="{session_id}"]')).to_contain_text(
                "白名单来源"
            )
            retained = (await admin.get(selected)).json()
            assert {item["id"] for item in original["events"]} <= {
                item["id"] for item in retained["events"]
            }
            await page.locator('[data-tab="sources"]').click()
            await expect(page.locator("#source-address")).to_have_text("来源地址已隐藏")
            rule_row = page.locator(f'[data-source-ref="{source_ref}"]')
            await expect(rule_row).to_contain_text("已核实的浏览器验收来源 <img src=x>")
            assert await rule_row.locator("img").count() == 0
            await page.screenshot(path=str(result_file.parent / "source-rules-desktop.png"))
            page.once("dialog", lambda dialog: dialog.accept())
            await rule_row.get_by_role("button", name="撤销并恢复显示").click()
            await expect(rule_row).to_have_count(0)
            active_rule = None
            await page.locator("#source-rule-filter").select_option("all")
            await expect(rule_row).to_contain_text("已撤销")
            await page.locator('[data-tab="sessions"]').click()
            await page.locator("#source-filter").select_option("exclude")
            await expect(page.locator(f'[data-session-id="{session_id}"]')).to_be_visible()
            await page.locator(f'[data-session-id="{session_id}"] button').click()
            await expect(page.locator("#source-address")).to_contain_text(expected_address)

            for clear_action in ("hide", "tab", "logout"):
                started, release, finished = asyncio.Event(), asyncio.Event(), asyncio.Event()

                delayed_identity = delayed_response(started, release, finished)
                await page.route("**/source-identity", delayed_identity)
                try:
                    await expect(page.locator("#source-read")).to_be_enabled()
                    await page.evaluate(
                        "() => { window.sourceIdentityRead = readSourceIdentity(); }"
                    )
                    await asyncio.wait_for(started.wait(), timeout=10)
                    if clear_action == "hide":
                        await page.locator("#hide-evidence").click()
                    elif clear_action == "tab":
                        await page.locator('[data-tab="overview"]').click()
                    else:
                        await logout_while_pending(page)
                    release.set()
                    await asyncio.wait_for(finished.wait(), timeout=10)
                    # Logout may reject a response without consuming its body, so wait for
                    # the real reader to finish instead of the network's finished event.
                    await asyncio.wait_for(
                        page.evaluate("window.sourceIdentityRead"), timeout=10
                    )
                    await expect(page.locator("#source-address")).to_have_text("来源地址已隐藏")
                    assert expected_address not in await page.locator("#rule-source").inner_text()
                finally:
                    release.set()
                    await page.unroute("**/source-identity", delayed_identity)
                    await page.evaluate("delete window.sourceIdentityRead")
                if clear_action != "logout":
                    await page.locator('[data-tab="sessions"]').click()
                    await page.locator(f'[data-session-id="{session_id}"] button').click()
                    await expect(page.locator("#source-address")).to_contain_text(expected_address)
            # Also exercise the ordinary navigation-producing logout with
            # loaded source evidence, independently of the in-flight read.
            await resume_local_login(page, env["TRAP_ADMIN_TOKEN"])
            await page.locator('[data-tab="sessions"]').click()
            await page.locator(f'[data-session-id="{session_id}"] button').click()
            await expect(page.locator("#source-address")).to_contain_text(expected_address)
            await page.locator("#logout").click()
            await expect(page.locator("#workspace")).to_be_hidden()
            await expect(page.locator("#login-form")).to_be_visible()
            await expect(page.locator("#source-address")).not_to_contain_text(expected_address)
            await expect(page.locator("#rule-source")).to_have_value("")
            assert await page.evaluate("localStorage.length === 0 && sessionStorage.length === 0")
            assert not errors
        finally:
            if active_rule:
                response = await admin.delete(
                    f"/api/v1/source-rules/{active_rule['source_ref']}",
                    params={"expected_version": active_rule["version"]},
                )
                response.raise_for_status()
            await browser.close()


async def test_session_switch_hides_actions_until_detail_is_loaded():
    result_file = Path(os.environ["BROWSER_DEPLOYMENT"])
    deployment = json.loads(await asyncio.to_thread(result_file.read_text, encoding="utf-8"))
    environment_text = await asyncio.to_thread(
        (result_file.parent / "hub.env").read_text, encoding="utf-8"
    )
    env = dict(
        line.split("=", 1)
        for line in environment_text.splitlines()
        if line and not line.startswith("#")
    )
    errors = []
    async with httpx.AsyncClient(
        base_url=deployment["admin_url"],
        headers={"Authorization": "Bearer " + env["TRAP_ADMIN_TOKEN"]},
        trust_env=False,
    ) as admin, async_playwright() as playwright:
        browser = await playwright.chromium.launch()
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            page.on("pageerror", lambda error: errors.append(str(error)))
            await page.goto(deployment["admin_url"])
            await page.locator("#token").fill(env["TRAP_ADMIN_TOKEN"])
            await page.locator("#login-form button").click()
            await expect(page.locator("#workspace")).to_be_visible()
            await page.locator('[data-tab="sessions"]').click()
            await expect(page.locator("#session-rows tr").nth(1)).to_be_visible()
            first_id = await page.locator("#session-rows tr").nth(0).get_attribute(
                "data-session-id"
            )
            second_id = await page.locator("#session-rows tr").nth(1).get_attribute(
                "data-session-id"
            )
            assert first_id and second_id and first_id != second_id

            def first_page(session_id):
                return f"{deployment['admin_url']}/api/v1/sessions/{session_id}?after=0&limit=25"

            async def assert_detail_cleared(message):
                await expect(page.locator("#detail-empty")).to_be_visible()
                await expect(page.locator("#detail-empty h3")).to_have_text(message)
                await expect(page.locator("#detail")).to_be_hidden()
                await expect(page.locator("#source-address")).to_have_text("来源地址已隐藏")
                await expect(page.locator("#rule-source option")).to_have_count(0)
                await expect(page.locator("#evidence-content")).to_have_text("")
                await expect(page.locator("#replay-screen")).to_have_text("")
                await expect(page.locator("#event-list")).to_be_empty()
                for selector in (
                    "#contain-source", "#release-source", "#reveal-evidence", "#export-report"
                ):
                    await expect(page.locator(selector)).to_be_hidden()
                await expect(page.locator("#contain-source")).to_be_disabled()
                await expect(page.locator("#release-source")).to_be_disabled()

            await page.locator(f'[data-session-id="{first_id}"] button').click()
            await expect(page.locator("#detail-id")).to_have_text(f"记录编号 {first_id}")
            await expect(page.locator("#source-address strong").first).to_be_visible()
            await page.locator("#reveal-evidence").click()
            await expect(page.locator("#evidence-content")).to_contain_text("peer_ip")

            started, release, finished = asyncio.Event(), asyncio.Event(), asyncio.Event()
            detail_url = first_page(second_id)
            handler = delayed_response(started, release, finished)
            await page.route(detail_url, handler)
            try:
                await page.locator(f'[data-session-id="{second_id}"] button').click()
                await asyncio.wait_for(started.wait(), timeout=10)
                await assert_detail_cleared("正在读取访问记录")
                async with page.expect_response(detail_url) as response_event:
                    release.set()
                response = await response_event.value
                await asyncio.wait_for(response.finished(), timeout=10)
                await asyncio.wait_for(finished.wait(), timeout=10)
                assert response.request.method == "GET" and response.status == 200
                detail = await response.json()
                assert detail["id"] == second_id and len(detail["events"]) <= 25
            finally:
                release.set()
                await page.unroute(detail_url, handler)
            await expect(page.locator("#detail-id")).to_have_text(f"记录编号 {second_id}")
            await expect(page.locator("#source-address strong").first).to_be_visible()
            await assert_session_containment(page, admin, second_id)

            failure_url = first_page(first_id)

            async def failed_detail(route):
                await route.fulfill(
                    status=503,
                    content_type="application/json",
                    body=json.dumps({"detail": {"code": "storage_unavailable"}}),
                )

            await page.route(failure_url, failed_detail)
            try:
                async with page.expect_response(failure_url) as failed:
                    await page.locator(f'[data-session-id="{first_id}"] button').click()
                response = await failed.value
                assert response.request.method == "GET" and response.status == 503
                await assert_detail_cleared("访问记录读取失败")
            finally:
                await page.unroute(failure_url, failed_detail)
            async with page.expect_response(failure_url) as retried:
                await page.locator(f'[data-session-id="{first_id}"] button').click()
            response = await retried.value
            assert response.request.method == "GET" and response.status == 200
            assert (await response.json())["id"] == first_id
            await expect(page.locator("#detail-id")).to_have_text(f"记录编号 {first_id}")
            await expect(page.locator("#source-address strong").first).to_be_visible()
            await expect(page.locator("#contain-source")).to_be_visible()
            await expect(page.locator("#contain-source")).to_be_enabled()
            assert not errors
        finally:
            await browser.close()


@pytest.mark.parametrize("bundled", [True, False], ids=["bundled", "individual"])
async def test_login_waits_for_script_before_accepting_credentials(bundled):
    result_file = Path(os.environ["BROWSER_DEPLOYMENT"])
    deployment = json.loads(await asyncio.to_thread(result_file.read_text, encoding="utf-8"))
    environment_text = await asyncio.to_thread(
        (result_file.parent / "hub.env").read_text, encoding="utf-8"
    )
    env = dict(
        line.split("=", 1)
        for line in environment_text.splitlines()
        if line and not line.startswith("#")
    )
    synthetic_token = "synthetic-slow-script-" + "x" * 40
    errors, navigation_requests, credential_requests = [], [], []
    started, release, finished = asyncio.Event(), asyncio.Event(), asyncio.Event()
    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch()
        try:
            page = await browser.new_page()
            page.on("pageerror", lambda error: errors.append(str(error)))

            def record_request(request):
                if request.is_navigation_request():
                    navigation_requests.append(request.url)
                if any(
                    token in request.url or token in (request.post_data or "")
                    for token in (synthetic_token, env["TRAP_ADMIN_TOKEN"])
                ):
                    credential_requests.append(
                        {"method": request.method, "navigation": request.is_navigation_request()}
                    )

            page.on("request", record_request)
            # Bundle names are content hashes. Delay only the bundle containing app.js.
            await page.route(
                "**/assets/workspace-*.js" if bundled else "**/assets/app.js",
                delayed_response(
                    started, release, finished, bundle_member="app.js" if bundled else None
                ),
            )
            url = deployment["admin_url"] + ("" if bundled else "/?assets=individual")
            response = await page.goto(url, wait_until="commit")
            assert response is not None and response.status == 200
            assert "'unsafe-eval'" not in response.headers["content-security-policy"]
            await asyncio.wait_for(started.wait(), timeout=10)
            await expect(page.locator("#login-form")).to_be_visible()
            await expect(page.locator("#token")).to_be_disabled()
            await expect(page.locator("#login-form button")).to_be_disabled()
            await expect(page.locator("#login-form button")).to_have_text("正在加载…")
            await expect(page.locator("#login-form")).to_have_attribute("method", "post")
            await expect(page.locator("#login-form")).to_have_attribute("action", "/")
            await expect(page.locator("#login-form")).to_have_attribute("aria-busy", "true")
            initial_url = page.url
            initial_navigation_count = len(navigation_requests)
            # Emulate a restored/autofilled value while the native controls stay disabled.
            await page.locator("#token").evaluate(
                "(input, value) => input.value = value", synthetic_token
            )
            await page.keyboard.press("Enter")
            button_box = await page.locator("#login-form button").bounding_box()
            assert button_box is not None
            await page.mouse.click(
                button_box["x"] + button_box["width"] / 2,
                button_box["y"] + button_box["height"] / 2,
            )
            await page.keyboard.press("Enter")
            assert page.url == initial_url
            assert len(navigation_requests) == initial_navigation_count
            assert not credential_requests
            assert not release.is_set()

            release.set()
            await asyncio.wait_for(finished.wait(), timeout=10)
            await expect(page.locator("#token")).to_be_enabled()
            await expect(page.locator("#login-form button")).to_be_enabled()
            await expect(page.locator("#login-form button")).to_have_text("连接控制台")
            await expect(page.locator("#login-form")).to_have_attribute("aria-busy", "false")
            await page.locator("#token").fill(env["TRAP_ADMIN_TOKEN"])
            await page.locator("#token").press("Enter")
            await expect(page.locator("#workspace")).to_be_visible()
            await expect(page.locator("#token")).to_have_value("")
            assert page.url == initial_url
            assert len(navigation_requests) == initial_navigation_count
            assert not credential_requests
            assert await page.evaluate("localStorage.length === 0 && sessionStorage.length === 0")
            assert not errors
        finally:
            release.set()
            try:
                if started.is_set():
                    await asyncio.wait_for(finished.wait(), timeout=10)
            finally:
                await browser.close()


async def test_managed_decoy_creation_publication_results_and_mobile_layout():
    from test_capture_completion import (
        capture_decoy,
        capture_environment,
        cleanup_capture_decoys,
        public_capture_request,
    )

    result_file, deployment, environment = await capture_environment()
    node = deployment["nodes"][0]
    created_ids, errors = [], []
    async with httpx.AsyncClient(
        base_url=deployment["admin_url"],
        headers={"Authorization": "Bearer " + environment["TRAP_ADMIN_TOKEN"]},
        trust_env=False, timeout=15,
    ) as admin, httpx.AsyncClient(trust_env=False, timeout=15) as visitor:
        async with async_playwright() as playwright:
            browser = await playwright.chromium.launch()
            try:
                page = await browser.new_page(viewport={"width": 1440, "height": 1000})
                page.on("pageerror", lambda error: errors.append(str(error)))
                await page.goto(deployment["admin_url"])
                await page.locator("#token").fill(environment["TRAP_ADMIN_TOKEN"])
                await page.locator("#login-form button").click()
                await expect(page.locator("#workspace")).to_be_visible()
                await page.locator('[data-tab="operations"]').click()
                await expect(page.locator("#decoy-discoverable")).to_be_disabled()
                await page.locator("#decoy-node").select_option(node["id"])
                await page.locator("#decoy-transport").select_option("http")
                await expect(page.locator("#decoy-discoverable")).to_be_enabled()
                label = "Build <img src=x onerror=window.captureXSS=1>"
                await page.locator("#decoy-label").fill(label)
                await page.locator("#decoy-body").fill("Synthetic browser release note.\n")
                await page.locator("#decoy-discoverable").check()
                async with page.expect_response(
                    lambda response: response.request.method == "POST"
                    and response.url.endswith("/api/v1/decoys")
                ) as created_response:
                    await page.locator("#decoy-form button[type=submit]").click()
                response = await created_response.value
                assert response.status == 201
                decoy = await response.json()
                created_ids.append(decoy["id"])
                row = page.locator(f'[data-decoy-id="{decoy["id"]}"]')
                await expect(row).to_contain_text(label)
                await expect(row).to_contain_text("发现路径已开启")
                assert await row.locator("img").count() == 0
                assert await page.evaluate("window.captureXSS === undefined")
                configuration = await public_capture_request(visitor, node, "/config.json")
                assert configuration.status_code == 200 and decoy["locator"] in configuration.text
                assert (
                    await public_capture_request(visitor, node, decoy["locator"])
                ).status_code == 200
                assert (
                    await public_capture_request(visitor, node, decoy["locator"], "HEAD")
                ).status_code == 200
                await page.locator('[data-tab="overview"]').click()
                await page.locator('[data-tab="operations"]').click()
                for text in ("访问尝试 2", "成功返回 1", "仅响应头 1", "生成链接 1"):
                    await expect(row.get_by_text(text, exact=True)).to_be_visible()
                await row.get_by_role("button", name="命中核查").click()
                await expect(page.locator("#hit-list")).to_contain_text("成功返回内容 · GET")
                await expect(page.locator("#hit-list")).to_contain_text("仅请求响应头 · HEAD")
                await row.get_by_role("button", name="关闭发现路径").click()
                await expect(row).to_contain_text("发现路径未开启")
                assert decoy["locator"] not in (
                    await public_capture_request(visitor, node, "/config.json")
                ).text
                await row.get_by_role("button", name="开启发现路径").click()
                await expect(row).to_contain_text("发现路径已开启")
                current = await capture_decoy(admin, decoy["id"])
                assert current["locator"] == decoy["locator"] and current["version"] == 1
                await page.screenshot(
                    path=str(result_file.parent / "capture-operations-desktop.png"), full_page=True
                )
                await page.set_viewport_size({"width": 390, "height": 844})
                assert await page.evaluate(
                    "document.documentElement.scrollWidth <= window.innerWidth"
                )
                await page.screenshot(
                    path=str(result_file.parent / "capture-operations-mobile.png"), full_page=True
                )
                assert not errors
            finally:
                await cleanup_capture_decoys(admin, created_ids)
                await browser.close()


@pytest.mark.parametrize("clear_action", ("hide", "tab", "collapse", "visibility", "logout"))
async def test_ssh_connection_evidence_clears_loaded_and_late_responses(clear_action):
    from test_capture_completion import (
        capture_environment,
        create_capture_ssh_connection,
    )

    result_file, deployment, environment = await capture_environment()
    node = deployment["nodes"][0]
    errors = []
    async with httpx.AsyncClient(
        base_url=deployment["admin_url"],
        headers={"Authorization": "Bearer " + environment["TRAP_ADMIN_TOKEN"]},
        trust_env=False, timeout=15,
    ) as admin, async_playwright() as playwright:
        connection = await create_capture_ssh_connection(admin, node)
        browser = await playwright.chromium.launch()
        try:
            page = await browser.new_page(viewport={"width": 1440, "height": 1000})
            page.on("pageerror", lambda error: errors.append(str(error)))
            await page.goto(deployment["admin_url"])

            async def open_connection():
                if await page.locator("#login-form").is_visible():
                    await page.locator("#token").fill(environment["TRAP_ADMIN_TOKEN"])
                    await page.locator("#login-form button").click()
                    await expect(page.locator("#workspace")).to_be_visible()
                await page.locator('[data-tab="sessions"]').click()
                await page.locator("#node-filter").select_option(node["id"])
                await page.locator("#source-filter").select_option("all")
                if not await page.locator("#ssh-connections").evaluate("element => element.open"):
                    await page.locator("#ssh-connections > summary").click()
                await page.locator("#ssh-refresh").click()
                row = page.locator(f'[data-connection-id="{connection["id"]}"]')
                await expect(row).to_be_visible()
                await expect(row).to_contain_text("已关闭")
                await expect(row.get_by_role("button", name="查看登录会话")).to_be_visible()
                return row

            async def clear_connection(*, pending=False):
                if clear_action == "hide":
                    await page.locator("#ssh-hide-evidence").click()
                elif clear_action == "tab":
                    await page.locator('[data-tab="overview"]').click()
                elif clear_action == "collapse":
                    await page.locator("#ssh-connections > summary").click()
                elif clear_action == "visibility":
                    try:
                        await page.evaluate(
                            """() => {
                                Object.defineProperty(document, "hidden", {
                                    configurable: true, value: true
                                });
                                document.dispatchEvent(new Event("visibilitychange"));
                            }"""
                        )
                    finally:
                        await page.evaluate("delete document.hidden")
                elif pending:
                    await logout_while_pending(page)
                else:
                    await page.locator("#logout").click()
                await expect(page.locator("#ssh-evidence")).to_be_hidden()
                await expect(page.locator("#ssh-evidence-content")).to_have_text("")

            row = await open_connection()
            await row.get_by_role("button", name="查看来源与证据").click()
            await expect(page.locator("#ssh-evidence")).to_be_visible()
            await expect(page.locator("#ssh-evidence-content")).to_contain_text("peer_ip")
            await expect(page.locator("#ssh-evidence-content")).to_contain_text(connection["id"])
            displayed_connection = json.loads(
                await page.locator("#ssh-evidence-content").inner_text()
            )["connection"]
            assert displayed_connection["stage"] == "closed"
            assert displayed_connection["commands"] == connection["commands"] == 1
            if clear_action == "hide":
                await page.screenshot(
                    path=str(result_file.parent / "capture-connections-desktop.png"), full_page=True
                )
            await clear_connection()
            audit = await admin.get("/api/v1/audit")
            assert audit.status_code == 200 and audit.json()["valid"]
            assert any(
                item["action"] == "ssh_connection_evidence_accessed"
                and json.loads(item["detail"])["connection_id"] == connection["id"]
                for item in audit.json()["items"]
            )

            row = await open_connection()
            started, release, finished = asyncio.Event(), asyncio.Event(), asyncio.Event()
            pattern = f"**/api/v1/ssh-connections/{connection['id']}/evidence"
            handler = delayed_response(started, release, finished)
            await page.route(pattern, handler)
            # The completion barrier runs after the real JSON reader and its caller.
            await page.evaluate(
                """() => {
                    window.captureOriginalJson = json;
                    window.captureEvidenceReadComplete = false;
                    json = async (...args) => {
                        try { return await window.captureOriginalJson(...args); }
                        finally {
                            if (args[0].includes("/ssh-connections/") &&
                                args[0].endsWith("/evidence")) {
                                setTimeout(() => window.captureEvidenceReadComplete = true, 0);
                            }
                        }
                    };
                }"""
            )
            try:
                await row.get_by_role("button", name="查看来源与证据").click()
                await asyncio.wait_for(started.wait(), timeout=10)
                if clear_action == "hide":
                    await page.evaluate("clearSSHConnectionEvidence()")
                    await expect(page.locator("#ssh-evidence-content")).to_have_text("")
                else:
                    await clear_connection(pending=True)
                release.set()
                await asyncio.wait_for(finished.wait(), timeout=10)
                await page.wait_for_function(
                    "() => Boolean(window.captureEvidenceReadComplete)", timeout=10000
                )
                await expect(page.locator("#ssh-evidence")).to_be_hidden()
                await expect(page.locator("#ssh-evidence-content")).to_have_text("")
            finally:
                release.set()
                await page.unroute(pattern, handler)
                await page.evaluate(
                    """() => {
                        json = window.captureOriginalJson;
                        delete window.captureOriginalJson;
                        delete window.captureEvidenceReadComplete;
                    }"""
                )
            if clear_action == "hide":
                await page.set_viewport_size({"width": 390, "height": 844})
                assert await page.evaluate(
                    "document.documentElement.scrollWidth <= window.innerWidth"
                )
                await page.screenshot(
                    path=str(result_file.parent / "capture-connections-mobile.png"), full_page=True
                )
            assert not errors
        finally:
            await browser.close()
