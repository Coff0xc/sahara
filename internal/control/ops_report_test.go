package control

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/opsreport"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/traffic"
)

func TestOpsReportAccessAuditAndFailure(t *testing.T) {
	f := newControlFixture(t)
	const endpoint = "/api/v1/reports/operations"
	for _, role := range []string{operator.Analyst, operator.Evidence, operator.Approver, operator.Publisher} {
		if permits(role, "GET", "GET "+endpoint) {
			t.Fatal("unexpected authorization", role)
		}
	}
	if w := f.request(t, "GET", endpoint, f.node, nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	w := f.request(t, "GET", endpoint+"?timezone=Asia%2FShanghai&days=2", auditor, nil)
	var r opsreport.Report
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &r) != nil ||
		r.Window.Timezone != "Asia/Shanghai" || len(r.Daily) != 2 || r.Earliest != nil || strings.Contains(w.Body.String(), auditor) {
		t.Fatal("auditor JSON response", w.Code, w.Body.String())
	}
	admin := f.request(t, "GET", endpoint+"?format=html", f.admin, nil)
	if admin.Code != 200 || !strings.Contains(admin.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(admin.Body.String(), "生成时快照") {
		t.Fatal(admin.Code)
	}
	for _, q := range []string{"?timezone=Local", "?timezone=UTC&timezone=UTC", "?days=99", "?days=7&query=private-fixture", "?format=pdf", "?end=4000-02-07"} {
		if w := f.request(t, "GET", endpoint+q, f.admin, nil); w.Code != 422 || strings.Contains(w.Body.String(), "private-fixture") {
			t.Fatal(w.Code)
		}
	}
	var n int
	var detail string
	if err := f.server.Store.DB.QueryRow("SELECT count(*),group_concat(detail) FROM audit WHERE action='operations_report_read'").Scan(&n, &detail); err != nil ||
		n != 2 || !strings.Contains(detail, "operator:test-auditor") || !strings.Contains(detail, "legacy:admin") || strings.Contains(detail, auditor) {
		t.Fatal("missing report audit attribution", n, err)
	}
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER report_test_fail BEFORE INSERT ON audit WHEN new.action='operations_report_read' BEGIN SELECT RAISE(ABORT,'private-fixture'); END`); err != nil {
		t.Fatal(err)
	}
	if w := f.request(t, "GET", endpoint+"?format=html", f.admin, nil); w.Code < 500 || strings.Contains(w.Body.String(), "运营报告") || strings.Contains(w.Body.String(), "private-fixture") {
		t.Fatal("disclosed without audit", w.Code)
	}
}

func TestOpsReportConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to test local report console")
	}
	f := newControlFixture(t)
	mcp := model.MCPHealth{Enabled: true, ProtocolVersion: "2025-11-25", ReadonlyVersion: "2026-07-28",
		Resources: true, Prompts: true, Subscriptions: true, Tools: true, Counters: map[string]uint64{
			"session_limit": 8192, "feed_limit": 8, "read_limit": 16, "read_limit_per_session": 4,
			"subscription_limit_per_session": 3, "readonly_feeds_per_source": 2, "sessions": 5,
			"resources_list": 42, "templates_list": 12, "resources_read": 11,
			"recorded": 82, "queued": 7, "record_errors": 2, "readonly_reads_active": 1, "reads_active": 3,
		}}
	mcp.VisitCounts(func(name string, n uint64) { mcp.Counters[name] = n })
	services := model.EmptyProtocolServices()
	for i := range services {
		s := &services[i]
		switch s.Protocol {
		case "redis":
			s.Enabled, s.LoginRecords = true, true
			s.Accepted, s.Commands, s.Recorded, s.Queued, s.RecordErrors = 13, 16, 8, 2, 1
		case "status":
			s.Enabled, s.Catalog, s.Navigation = true, true, true
			s.Accepted, s.Commands, s.Refused, s.Phase, s.Next, s.Prev, s.Boundary = 1, 23, 3, 7, 9, 4, 2
		}
	}
	var localModels []model.LocalModelHealth
	for i, name := range model.LocalModelNames() {
		localModels = append(localModels, model.LocalModelHealth{Protocol: name, Enabled: i != model.LocalPostgres})
	}
	localModels[model.LocalDNS].Served = 327
	protocols, err := json.Marshal(model.ProtocolHealth{Version: 1, MCP: mcp, Services: services, LocalModels: localModels})
	if err != nil {
		t.Fatal(err)
	}
	sample := heartbeatInput{SensorID: "edge-01-http", Protocols: protocols, Traffic: traffic.Snapshot{
		{Protocol: "http", Accepted: 4, Active: 1, Closed: 3, Received: 311, Sent: 112, DurationMS: 66},
		{Protocol: "redis", Accepted: 13, Closed: 13}, {Protocol: "status", Accepted: 1, Closed: 1},
	}}
	if w := f.request(t, "POST", "/internal/v1/heartbeat", f.node, sample); w.Code != 200 {
		t.Fatal(w.Code)
	}
	queue := heartbeatInput{SensorID: "edge-01-agent", AgentDead: &delivery.AgentDeadSummary{
		Total: 11, Limit: 11, Control422: 7, Invalid: 4, UnderHour: 3, Older: 8,
	}}
	if w := f.request(t, "POST", "/internal/v1/heartbeat", f.node, queue); w.Code != 200 {
		t.Fatal(w.Code)
	}
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	lines := []string{hub.URL, provisionTestOperator(t, f, operator.Auditor), testOperatorPass, f.admin, provisionTestOperator(t, f, operator.Evidence)}
	runOpsConsole(t, python, reportConsole, lines)
}

func runOpsConsole(t *testing.T, python, script string, lines []string) {
	t.Helper()
	// Chromium downloads can fail on Windows when the browser artifacts
	// directory is nested inside testing.TempDir. Use a private, shorter path.
	scratch, err := privatefile.MkdirTemp("", "ops-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(scratch); err != nil {
			t.Error("remove private report browser directory", err)
		}
	})
	timeout := 90 * time.Second
	if t.Name() == "TestConsoleViews" {
		timeout = 4 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-B", "-c", script)
	cmd.Env = append(os.Environ(), "TEMP="+scratch, "TMP="+scratch, "TMPDIR="+scratch, "PYTHONUTF8=1")
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	if output, err := cmd.CombinedOutput(); err != nil {
		message := string(output)
		for _, value := range lines[1:] {
			message = strings.ReplaceAll(message, value, "[private]")
		}
		t.Fatalf("%v %s", err, message)
	}
}

const reportConsole = `
import json, os
from playwright.sync_api import sync_playwright, expect
url, key, password, admin, evidence = input(), input(), input(), input(), input()
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"), downloads_path=os.environ["TEMP"], args=[
        "--disable-background-networking", "--disable-component-update", "--disable-sync", "--no-proxy-server",
        "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    page = browser.new_page(viewport={"width": 1440, "height": 960})
    page.context.route("**/*", lambda route: route.continue_() if route.request.url.startswith(url + "/") else route.abort())
    page.set_default_timeout(7000)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    def login(actor):
        page.locator("#token").fill(actor)
        page.locator("#operator-password").fill(password)
        with page.expect_response(lambda r:r.request.method == "POST" and r.url == url + "/api/v1/operator/session",timeout=15000) as reply:
            page.locator("#login-form button").click()
        assert reply.value.ok, reply.value.status
        expect(page.locator("#workspace")).to_be_visible()
    page.goto(url)
    login(key)
    checks = []
    page.on("response", lambda r: checks.append(r) if r.url.endswith("/api/v1/health") else None)
    page.locator('[data-tab="ops-report"]').click()
    expect(page.locator("#ops-telemetry")).to_be_hidden()
    report = page.locator("#ops-report-results")
    expect(report).to_contain_text("每日交互趋势")
    page.locator("#ops-gateway summary").click()
    quarantined = page.locator("#ops-gateway-content")
    expect(quarantined).to_contain_text("校验 422 7")
    expect(quarantined).to_contain_text("至少 24 小时 8")
    expect(quarantined).to_contain_text("11 / 11 已满")
    page.locator("#ops-traffic summary").click()
    traffic = page.locator("#ops-traffic-content")
    expect(traffic).to_contain_text("311 / 112")
    expect(traffic).to_contain_text("22.0")
    expect(traffic).to_contain_text("SSH 未上报")
    page.locator("#ops-protocols > summary").click()
    protocols = page.locator("#ops-protocols-content")
    expect(protocols).to_contain_text("会话入口 2025-11-25")
    expect(protocols).to_contain_text("本机只读模型")
    expect(protocols).to_contain_text("Kubernetes 部署")
    expect(protocols).to_contain_text("edge-01 · 本机已启用")
    expect(protocols.get_by_text("327", exact=True)).to_be_visible()
    expect(protocols).to_contain_text("只读入口 2026-07-28")
    expect(protocols).to_contain_text("未启用 FTP、MySQL、SMTP、Telnet")
    expect(protocols).to_contain_text("8 / 2 / 1")
    expect(protocols.locator(".has-failure strong")).to_have_text("2")
    expect(protocols.get_by_label("选择协议上报节点")).to_have_value("edge-01")
    assert len(checks) == 1, len(checks)
    source = checks[0].json()
    protocols.get_by_text("MCP 调用、存储与传输详情", exact=True).click()
    expect(protocols.get_by_text("42 / 12 / 11",exact=True)).to_be_visible()
    expect(protocols.get_by_text("82 / 7 / 2",exact=True)).to_be_visible()
    protocols.get_by_text("只读模板与导航",exact=True).click()
    expect(protocols.get_by_text("7 / 9 / 4 / 2",exact=True)).to_be_visible()
    for width in (390,1440):
        page.set_viewport_size({"width":width,"height":900})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    nodes = source["readings"]["nodes"]
    nodes["edge-02"] = {"protocol_health":{"state":"unknown"}}
    nodes["edge-03"] = {"protocol_health":{"state":"stale","reported_at":source["checked_at"]-95}}
    nodes["edge-04"] = {"protocol_health":{"state":"fresh","reported_at":source["checked_at"],
                                            "summary":{"version":1,"services":[],"mcp":{"enabled":False}}}}
    page.route("**/api/v1/health", lambda r:r.fulfill(json=source))
    def update_protocols():
        page.get_by_role("button", name="刷新协议状态").click()
    update_protocols()
    expect(protocols).to_contain_text("未上报 edge-02")
    expect(protocols).to_contain_text("已过期 edge-03")
    protocols.get_by_label("选择协议上报节点").select_option("edge-04")
    expect(protocols).to_contain_text("MCP · 未启用")
    expect(protocols).not_to_contain_text("本机只读模型")
    expect(protocols).not_to_contain_text("会话入口 2025-11-25")
    update_protocols()
    expect(protocols.get_by_label("选择协议上报节点")).to_have_value("edge-04")
    nodes["edge-01"]["protocol_health"]["reported_at"] = source["checked_at"]-90
    del nodes["edge-04"]
    update_protocols()
    expect(protocols).to_contain_text("已过期 edge-01")
    expect(protocols.get_by_label("选择协议上报节点")).to_have_count(0)
    page.unroute("**/api/v1/health")
    update_protocols()
    expect(protocols).to_contain_text("2026-07-28")
    page.route("**/api/v1/health", lambda r:r.fulfill(status=503,json={"code":"unavailable"}))
    update_protocols()
    expect(protocols).to_contain_text("暂时无法读取协议状态")
    expect(protocols).not_to_contain_text("2026-07-28")
    page.unroute("**/api/v1/health")
    page.get_by_role("button",name="刷新流量").click()
    expect(traffic).to_contain_text("311 / 112")
    page.locator("#ops-report-zone").fill("Asia/Shanghai")
    page.locator("#ops-report-days").fill("3")
    page.get_by_role("button", name="更新报告").click()
    expect(report).to_contain_text("Asia/Shanghai · 3")
    with page.expect_response(lambda r: "/reports/operations?" in r.url):
        page.locator("#refresh").click()
    expect(report).to_contain_text("Asia/Shanghai · 3")
    expect(page.locator("#ops-report-days")).to_have_value("3")
    for width in (390,1440):
        page.set_viewport_size({"width":width,"height":900})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    for name in ("下载 JSON","下载离线 HTML"):
        with page.expect_download() as saved:
            page.get_by_role("button",name=name).click()
        text = saved.value.path().read_text(encoding="utf8")
        assert key not in text and password not in text and "listener_traffic" not in text and "311 / 112" not in text
        assert "agent_dead" not in text and "11 / 11 已满" not in text
        assert "protocol_health" not in text and "42 / 12 / 11" not in text
        if name.endswith("JSON"):
            assert json.loads(text)["window"]["days"] == 3
        else:
            assert "生成时快照" in text and "<script" not in text
    page.locator('[data-tab="audit"]').click()
    expect(page.locator("#ops-report-content")).to_be_empty()
    expect(quarantined).to_be_empty()
    expect(traffic).to_be_empty()
    expect(protocols).to_be_empty()
    with page.expect_event("load"):
        page.locator("#logout").click()
    page.locator("#token").fill(admin)
    page.locator("#login-form button").click()
    expect(page.locator("#health-warning")).to_contain_text("隔离队列已满")
    page.locator('[data-tab="ops-report"]').click()
    page.locator("#ops-telemetry summary").first.click()
    result = page.locator("#telemetry-result")
    expect(result).to_contain_text("全站请求完成情况")
    expect(result).to_contain_text("窗口内可查记录")
    page.set_viewport_size({"width":390,"height":844})
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.set_viewport_size({"width":1440,"height":920})
    page.locator('[data-tab="agents"]').click()
    expect(result).to_be_empty()
    page.locator("#agent-gateway summary").click()
    banner=page.locator("#agent-gateway-content")
    expect(banner).to_contain_text("11 / 11 已满")
    page.get_by_role("button", name="刷新隔离队列").click()
    expect(banner).to_contain_text("格式或标识异常 4")
    for width in (390,1440):
        page.set_viewport_size({"width":width,"height":900})
        assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    page.route("**/api/v1/health", lambda r:r.fulfill(status=503, json={"code":"unavailable"}))
    page.get_by_role("button", name="刷新隔离队列").click()
    expect(banner).to_contain_text("暂时无法核对")
    expect(banner).not_to_contain_text("11 / 11 已满")
    page.unroute("**/api/v1/health")
    with page.expect_event("load"):
        page.locator("#logout").click()
    expect(banner).to_be_empty()
    login(evidence)
    page.locator('[data-tab="agents"]').click()
    expect(page.locator("#agent-gateway")).to_be_hidden()
    expect(banner).to_be_empty()
    assert not errors, errors
    browser.close()
`
