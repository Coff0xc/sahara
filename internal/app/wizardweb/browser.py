"""Optional isolated wizard browser tests. No site services start."""
import json
import os
from pathlib import Path

from playwright.sync_api import expect, sync_playwright


def layout(label):
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    if destination := os.getenv("SAHARA_WIZARD_PREVIEW_DIR"):
        page.screenshot(path=Path(destination) / ("wizard-" + label + ".png"), full_page=True, animations="disabled")


url = input().strip()
personal = os.environ.get("SAHARA_CHECK_PERSONAL") == "yes"
https = os.environ.get("SAHARA_WIZARD_SENSOR_HTTPS") == "yes"
control, http, ssh, busy = input().split()
sensor_url = ("https" if https else "http") + "://127.0.0.1:" + http
console_url = "http://127.0.0.1:" + control
base, key = url.split("#")
assert base.startswith("http://127.0.0.1:") and len(key) == 64

with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"))
    try:
        page = browser.new_page(viewport={"width": 1440, "height": 900}, service_workers="block")
        page.route("**/*", lambda route: route.continue_() if route.request.url.startswith(base) else route.abort())
        page.set_default_timeout(5000)
        errors, requests = [], []
        page.on("pageerror", lambda _: errors.append("script error"))
        page.on("request", lambda r: requests.append((r.url, r.post_data, r.headers)))
        page.goto(base)
        expect(page.locator("#check")).to_be_disabled()
        expect(page.locator("#notice")).to_contain_text("完整片段")
        page.locator("#language").click()
        expect(page.locator("html")).to_have_attribute("lang", "en")
        expect(page.locator("#notice")).to_contain_text("complete local link")
        page.goto("about:blank")
        page.goto(url)
        expect(page.locator("#check")).to_be_enabled()
        expect(page.locator("#configure h1")).to_have_text("Create a local honeypot site")
        layout("desktop-en")
        page.locator("#language").click()
        expect(page.locator("html")).to_have_attribute("lang", "zh-CN")
        expect(page.locator("#sensor-https")).not_to_be_checked()
        expect(page.locator("#https-note")).to_contain_text("控制台仍用 HTTP")
        expect(page.locator("#enable-mcp")).not_to_be_checked()
        expect(page.locator("#mcp-note")).to_contain_text("/mcp/readonly")
        expect(page.locator("#mcp-note")).to_contain_text("交互会留痕")
        assert page.url == base
        layout("desktop")
        page.locator("#node").fill("Invalid")
        page.locator("#check").click()
        expect(page.locator("#notice")).to_contain_text("节点名称")
        page.locator("#language").click()
        expect(page.locator("#notice")).to_contain_text("node name")
        expect(page.locator("#node")).to_have_value("Invalid")
        page.locator("#language").click()
        page.locator("#enable-mcp").check()
        page.locator("#sensor-https").check()
        expect(page.locator("#sensor-label")).to_have_text("HTTPS 蜜罐")
        page.locator("#reset").click()
        expect(page.locator("#sensor-https")).not_to_be_checked()
        expect(page.locator("#sensor-label")).to_have_text("HTTP 蜜罐")
        expect(page.locator("#enable-mcp")).not_to_be_checked()
        page.locator("#node").fill("guest-01")
        page.locator("#control").fill(control)
        page.locator("#http").fill(http)
        page.locator("#ssh").fill(busy)
        page.locator("#check").click()
        expect(page.locator("#notice")).to_contain_text("被占用")
        page.locator("#ssh").fill(ssh)
        page.locator("#check").click()
        expect(page.locator("#preview-node")).to_have_text("guest-01")
        expect(page.locator("#preview-approval")).to_have_text("管理员可读取")
        expect(page.locator("#preview-mcp")).to_have_text("关闭")
        expect(page.locator("#preview-control")).to_have_text(console_url)
        expect(page.locator("#preview-http")).to_have_text("http://127.0.0.1:" + http)
        expect(page.locator("#preview-https")).to_be_hidden()
        layout("confirm")
        page.locator("#back").click()
        page.locator("#sensor-https").check()
        page.locator("#check").click()
        expect(page.locator("#preview-http")).to_have_text("https://127.0.0.1:" + http)
        expect(page.locator("#preview-https")).to_contain_text("90 天")
        expect(page.locator("#preview-https")).to_be_visible()
        expect(page.locator("#preview-control")).to_have_text(console_url)
        page.locator("#back").click()
        if not https:
            page.locator("#sensor-https").uncheck()
        page.locator("#require-approval").check()
        if not personal:
            page.locator("#enable-mcp").check()
        for width in (320, 390):
            page.set_viewport_size({"width": width, "height": 844})
            layout("mobile-" + str(width))
            page.locator("#language").click()
            layout("mobile-en-" + str(width))
            expect(page.locator("#node")).to_have_value("guest-01")
            expect(page.locator("#require-approval")).to_be_checked()
            expect(page.locator("#sensor-https")).to_be_checked(checked=https)
            page.locator("#language").click()
        page.locator("#check").click()
        expect(page.locator("#preview-ssh")).to_have_text("127.0.0.1:" + ssh)
        expect(page.locator("#preview-approval")).to_have_text("需独立审批")
        expect(page.locator("#preview-http")).to_have_text(sensor_url)
        expect(page.locator("#preview-control")).to_have_text(console_url)
        expect(page.locator("#preview-https")).to_be_visible(visible=https)
        protocol = "HTTPS" if https else "HTTP"
        expect(page.locator("#preview-mcp")).to_have_text("关闭" if personal else f"已启用，沿用 {protocol} 端口 {http}")
        page.set_viewport_size({"width": 320, "height": 844})
        layout("confirm-mobile")
        expect(page.locator("#create")).to_have_text("创建并启动" if personal else "创建并预检")
        page.locator("#language").click()
        expect(page.locator("#create")).to_have_text("Create and start" if personal else "Create and check")
        expect(page.locator("#preview-mcp")).to_have_text("Off" if personal else f"Enabled on {protocol} port {http}")
        expect(page.locator("#preview-approval")).to_have_text("Independent approval required")
        layout("confirm-mobile-en")
        page.locator("#create").click()
        expect(page.locator("#result-title")).to_have_text("Preflight passed. Starting services…" if personal else "Site ready")
        expect(page.locator("#address")).to_contain_text(console_url)
        page.locator("#language").click()
        expect(page.locator("#finish")).to_be_visible()
        expect(page.locator("#address")).to_contain_text(console_url)
        expect(page.locator("#sensor-address")).to_have_text(sensor_url)
        expect(page.locator("#https-trust")).to_be_visible(visible=https)
        if https:
            expect(page.locator("#https-trust")).to_contain_text("sensor/sensor-ca.pem")
            expect(page.locator("#https-trust")).to_contain_text("90 天")
        if personal:
            expect(page.locator("#result-title")).to_have_text("预检通过，正在启动")
            expect(page.locator("#commands")).to_be_hidden()
            expect(page.locator("#mcp-access")).to_be_hidden()
            expect(page.locator("#mcp-readonly")).to_be_empty()
        else:
            expect(page.locator("#result-title")).to_have_text("站点已就绪")
            expect(page.locator("#mcp-readonly")).to_have_text(sensor_url + "/mcp/readonly")
            expect(page.locator("#mcp-legacy")).to_have_text(sensor_url + "/mcp")
            binary = r".\sahara.exe" if os.name=="nt" else "./sahara"
            expect(page.locator("#commands code")).to_have_text(
                [f"{binary} {action} --site '站点完整路径'" for action in ("start","status")])
            expect(page.locator("#result-info")).to_contain_text("程序目录")
            for width in (320, 1440):
                page.set_viewport_size({"width": width, "height": 844})
                layout("ready-" + str(width))
        layout("ready")
        assert not errors
        submitted = [json.loads(body) for address, body, _ in requests if address == base + "api/site"]
        assert [(data["action"], data["sensor_https"]) for data in submitted[-3:]] == [
            ("check", True), ("check", https), ("create", https)]
        for request_url, body, headers in requests:
            if request_url != "about:blank":
                assert request_url.startswith(base)
                assert key not in request_url and key not in (body or "") and key not in repr(headers)
    finally:
        browser.close()
