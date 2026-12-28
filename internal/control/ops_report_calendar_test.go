package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/opsreport"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

const reportEndpoint = "/api/v1/reports/operations?"

func TestOpsReportCalendarQuery(t *testing.T) {
	now := time.Date(2024, 3, 3, 16, 0, 0, 0, time.UTC)
	for _, test := range []struct{ raw, start string }{
		{"timezone=Asia%2FShanghai&period=day", "2024-03-03"},
		{"timezone=Asia%2FShanghai&period=week&week_start=monday", "2024-02-26"},
		{"timezone=Asia%2FShanghai&period=month", "2024-02-01"},
		{"timezone=UTC&period=week&week_start=monday", "2024-02-19"},
	} {
		options, ok := parseReportOptions(test.raw, now)
		if !ok || options.window.Calendar == nil || options.window.Calendar.StartDate != test.start ||
			options.window.Partial || options.window.End.After(now) {
			t.Fatal("wrong local period for", test.raw)
		}
	}
	if options, ok := parseReportOptions("", now); !ok || options.window.Days != 7 || !options.window.Partial ||
		options.window.Timezone != "UTC" || options.window.Calendar != nil || options.language != "zh" {
		t.Fatal("changed default rolling window")
	}
}

func TestOpsReportCalendarAPI(t *testing.T) {
	f := newControlFixture(t)
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	evidence := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Evidence))
	const week = reportEndpoint + "timezone=America%2FNew_York&period=week&week_start=sunday&period_start=2024-03-10&language=en"
	if w := f.request(t, "GET", week, f.node, nil); w.Code != 401 {
		t.Fatal("node accepted", w.Code)
	}
	if w := f.request(t, "GET", week, evidence, nil); w.Code != 403 {
		t.Fatal("non-auditor accepted", w.Code)
	}
	registry := serviceaccount.Registry{StateDir: f.config.StateDir, AuditKey: f.config.AuditKey}
	for _, role := range []string{serviceaccount.Monitor, serviceaccount.SIEM} {
		path := filepath.Join(t.TempDir(), "client.key")
		if _, err := registry.Issue("report-"+role, role, path, time.Hour, time.Now()); err != nil {
			t.Fatal(err)
		}
		token, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if w := f.request(t, "GET", week, strings.TrimSpace(string(token)), nil); w.Code != 401 {
			t.Fatal("service account accepted", role, w.Code)
		}
	}
	for _, query := range []string{
		"period=day", "timezone=UTC&period=day&days=1", "timezone=UTC&period=day&end=2024-02-01", "period_start=2024-03-01",
		"timezone=UTC&period=day&week_start=monday", "week_start=monday", "timezone=UTC&period=week",
		"timezone=UTC&period=week&week_start=Sunday", "timezone=UTC&period=week&week_start=monday&period_start=2024-02-01",
		"timezone=UTC&period=month&period_start=2024-02-02", "timezone=UTC&period=month&period_start=2999-01-01",
		"timezone=UTC&period=quarter", "timezone=Local&period=day", "timezone=Pacific%2FApia&period=day&period_start=2011-12-30",
		"timezone=UTC&period=day&period=day", "timezone=UTC&period=day&period_start=", "timezone=UTC&period=day&follow=true",
		"timezone=UTC&period=day&language=en&language=zh", "language=invalid", "language=", "days=%zz", "days=7&" + strings.Repeat("x", 520),
	} {
		w := f.request(t, "GET", reportEndpoint+query, f.admin, nil)
		if w.Code != 422 || !strings.Contains(w.Body.String(), "invalid_report_options") || strings.Contains(w.Body.String(), "generated_at") {
			t.Fatalf("accepted invalid selection %q (%d)", query, w.Code)
		}
	}
	read := func(path, token, language string) string {
		t.Helper()
		w := f.request(t, "GET", path, token, nil)
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Language") != language {
			t.Fatal("response status or missing language", w.Code)
		}
		for _, secret := range []string{f.node, f.admin, auditor, evidence, f.config.AuditKey, "edge-01", "operator:test-auditor", "https://", "<script"} {
			if strings.Contains(body, secret) {
				t.Fatal("non-aggregate data or resource in response")
			}
		}
		if language == "en" && strings.IndexFunc(body, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
			t.Fatal("unexpected Chinese labels in English response")
		}
		return body
	}
	var r opsreport.Report
	raw := read(week, auditor, "en")
	if json.Unmarshal([]byte(raw), &r) != nil || r.Comparison == nil || r.Comparison.DurationSeconds != 167*3600 ||
		r.Comparison.PreviousDurationSeconds != 168*3600 || len(r.Comparison.NoEventDates) != 7 ||
		len(r.Comparison.PreviousNoEventDates) != 7 || r.Comparison.PreviousDaysWithEvents != 0 || r.Window.Partial ||
		r.Sections[0].Rows[0].CountDelta == nil || r.Sections[0].Rows[0].Label != "Interactions" ||
		r.Sections[len(r.Sections)-1].Rows[0].CountDelta != nil || r.AdmissionRefusals != nil {
		t.Fatal("weekly comparison or coverage mismatch")
	}
	html := read(week+"&format=html", f.admin, "en")
	for _, label := range []string{`lang="en"`, "Weekly report", "167 / 168", "Count change", "Previous dates with no visible interactions", "0 / 0 (unknown)"} {
		if !strings.Contains(html, label) {
			t.Fatal("offline report missing", label)
		}
	}
	month := read(reportEndpoint+"timezone=UTC&period=month&period_start=2024-02-01&format=html", auditor, "zh")
	if !strings.Contains(month, "数量差") || !strings.Contains(month, "自然月报") || !strings.Contains(month, "696 / 744") {
		t.Fatal("Chinese monthly report")
	}
	rolling := read(reportEndpoint+"days=3&language=en", auditor, "en")
	if strings.Contains(rolling, `"comparison":`) || strings.Contains(rolling, `"count_delta":`) || strings.Contains(rolling, `"calendar":`) {
		t.Fatal("calendar metadata in rolling API")
	}
	var n int
	var detail string
	if err := f.server.Store.DB.QueryRow("SELECT count(*), group_concat(detail) FROM audit WHERE action='operations_report_read'").Scan(&n, &detail); err != nil ||
		n != 4 || !strings.Contains(detail, "operator:test-auditor") || !strings.Contains(detail, "legacy:admin") ||
		!strings.Contains(detail, `"period_start":"2024-03-10"`) || !strings.Contains(detail, `"week_start":"sunday"`) ||
		!strings.Contains(detail, `"language":"en"`) || strings.Contains(detail, auditor) {
		t.Fatal("report audit attribution or rejected query generated a read", n, err)
	}
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER rejected_read BEFORE INSERT ON audit WHEN new.action='operations_report_read' BEGIN SELECT RAISE(ABORT,'private-fixture'); END`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{week, week + "&format=html"} {
		w := f.request(t, "GET", path, f.admin, nil)
		if w.Code < 500 || strings.Contains(w.Body.String(), "generated_at") || strings.Contains(w.Body.String(), "Weekly report") ||
			strings.Contains(w.Body.String(), "private-fixture") || w.Header().Get("Content-Disposition") != "" {
			t.Fatal("report disclosed when audit failed", w.Code)
		}
	}
}

func TestOpsReportCalendarConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to test the calendar console")
	}
	f := newControlFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	lines := []string{hub.URL, provisionTestOperator(t, f, operator.Auditor), testOperatorPass, f.admin, provisionTestOperator(t, f, operator.Evidence)}
	runOpsConsole(t, python, calendarConsole, lines)
}

const calendarConsole = `
import json, os
from urllib.parse import urlsplit, parse_qs
from playwright.sync_api import sync_playwright, expect
url, key, password, admin, evidence = input(), input(), input(), input(), input()
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"), downloads_path=os.environ["TEMP"], args=[
        "--disable-background-networking", "--disable-component-update", "--disable-sync", "--no-proxy-server",
        "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    for mobile in (False, True):
        width = 390 if mobile else 1440
        context = browser.new_context(viewport={"width":width,"height":900},is_mobile=mobile,has_touch=mobile,
                                      accept_downloads=True,timezone_id="Pacific/Honolulu",service_workers="block")
        context.route("**/*", lambda route: route.continue_() if route.request.url.startswith(url + "/") else route.abort())
        page = context.new_page()
        page.set_default_timeout(7000)
        errors, reads, downloads = [], [], []
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("download", lambda d: downloads.append(d))
        endpoint = "/api/v1/reports/operations"
        page.on("response", lambda r: reads.append(r) if urlsplit(r.url).path == endpoint else None)
        page.goto(url)
        def login(actor):
            page.locator("#token").fill(actor)
            page.locator("#operator-password").fill(password)
            with page.expect_response(lambda r:r.url.endswith("/api/v1/operator/session")) as reply:
                page.locator("#login-form button").click()
            assert reply.value.ok
            expect(page.locator("#workspace")).to_be_visible()
        login(key)
        tab = page.locator('[data-tab="ops-report"]')
        tab.tap() if mobile else tab.click()
        def field(name):
            return page.locator("#ops-report-" + name)
        report, zone, period, start = field("results"), field("zone"), field("period"), field("start")
        expect(report).to_contain_text("每日交互趋势")
        def check_width():
            assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth"), width
            assert page.locator("#ops-report-content").evaluate("""root => Array.from(root.querySelectorAll("input,select,button,summary"))
                .every(el => !el.offsetWidth || (el.getBoundingClientRect().left >= 0 && el.getBoundingClientRect().right <= window.innerWidth+1))""")
        def update(status=200):
            with page.expect_response(lambda r:urlsplit(r.url).path == endpoint) as reply:
                field("content").locator('button[type="submit"]').click()
            assert reply.value.status == status
            expect(report).to_have_attribute("aria-busy", "false")
            return reply.value
        def save(kind):
            with page.expect_download() as saved:
                field(kind).click()
            result = saved.value
            text = result.path().read_text(encoding="utf8")
            for secret in [key, password, admin, evidence, "listener_traffic", "agent_dead", "protocol_health", "edge-01", "<script"]:
                assert secret not in text
            expect(field(kind)).to_be_enabled()
            return text, result.suggested_filename
        check_width()
        period.select_option("week")
        expect(field("days")).to_be_hidden()
        expect(field("end")).to_be_hidden()
        expect(field("week")).to_be_visible()
        expect(field("json")).to_be_disabled()
        expect(report).not_to_contain_text("每日交互趋势")
        zone.fill("America/New_York")
        field("week").select_option("sunday")
        start.fill("2024-03-11")
        count = len(reads)
        page.get_by_role("button", name="更新报告").click()
        expect(report).to_contain_text("周报起始日应为周日")
        assert len(reads) == count
        start.fill("2024-03-10")
        weekly = update().json()
        assert weekly["comparison"]["duration_seconds"] == 167 * 3600
        expect(report).to_contain_text("两期时长不同")
        expect(report).to_contain_text("167 小时")
        expect(report).to_contain_text("数量差")
        field("missing").locator("summary").click()
        expect(field("missing")).to_contain_text("2024-03-16")
        check_width()
        with page.expect_response(lambda r:urlsplit(r.url).path == endpoint):
            page.locator("#refresh").click()
        expect(start).to_have_value("2024-03-10")
        expect(field("week")).to_have_value("sunday")
        expect(field("json")).to_be_enabled()
        text, name = save("json")
        assert json.loads(text)["window"] == weekly["window"] and "week-2024-03-10" in name
        period.select_option("month")
        expect(field("week")).to_be_hidden()
        expect(start).to_have_value("")
        field("language").select_option("en")
        expect(field("content")).to_have_attribute("lang", "en")
        expect(field("json")).to_be_disabled()
        start.fill("2024-02-03")
        page.get_by_role("button",name="Update report").click()
        expect(report).to_contain_text("first day of the month")
        start.fill("2024-02-01")
        monthly = update().json()
        expect(report).to_contain_text("Count change")
        expect(report).to_contain_text("696 hours")
        expect(report).to_contain_text("744 hours")
        expect(report).to_contain_text("At generation time")
        expect(report).to_contain_text("Dates with no visible interactions")
        assert monthly["window"]["days"] == 29
        assert not page.locator("#ops-report-results").evaluate(r"root => /[\u4e00-\u9fff]/.test(root.textContent)")
        check_width()
        html, name = save("html")
        assert "Monthly report" in html and "Count change" in html and "month-2024-02-01" in name
        offline = context.new_page()
        offline.set_content(html)
        expect(offline.locator("html")).to_have_attribute("lang", "en")
        assert offline.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
        offline.close()
        period.select_option("day")
        zone.fill("Pacific/Apia")
        start.fill("2011-12-30")
        update(422)
        expect(report).to_contain_text("fully completed period")
        expect(field("html")).to_be_disabled()
        start.fill("2011-12-29")
        update()
        expect(report).to_contain_text("Dates skipped by the timezone and excluded")
        expect(report).to_contain_text("2011-12-30")
        zone.fill("Local")
        update(422)
        expect(report).not_to_contain_text("Daily interactions")
        zone.fill("Asia/Shanghai")
        start.fill("")
        latest = update().json()["window"]["calendar"]["start_date"]
        assert "period_start" not in parse_qs(urlsplit(reads[-1].url).query)
        text, name = save("json")
        assert parse_qs(urlsplit(reads[-1].url).query)["period_start"] == [latest]
        assert json.loads(text)["window"]["calendar"]["start_date"] == latest
        assert latest in name
        # A stale response is not usable after a filter change.
        def change_before_release(route):
            result = route.fetch()
            zone.fill("UTC")
            route.fulfill(response=result)
        pattern = "**/api/v1/reports/operations?*"
        page.route(pattern, change_before_release, times=1)
        update()
        expect(report).to_contain_text("Filters changed")
        expect(field("json")).to_be_disabled()
        update()
        expect(report).to_contain_text("Daily interactions")
        page.route(pattern, lambda route: route.fulfill(status=503,json={"detail":{"code":"unavailable"}}))
        before = len(downloads)
        field("html").click()
        expect(field("download-status")).to_contain_text("Report unavailable")
        assert before == len(downloads)
        update(503)
        expect(report).to_contain_text("audit writer")
        expect(report).not_to_contain_text("Daily interactions")
        expect(field("json")).to_be_disabled()
        page.unroute(pattern)
        update()
        page.route(pattern, lambda route: route.fulfill(status=403,json={"detail":{"code":"forbidden"}}))
        field("json").click()
        expect(report).to_contain_text("Your role cannot read")
        expect(report).not_to_contain_text("Daily interactions")
        expect(field("html")).to_be_disabled()
        page.unroute(pattern)
        period.select_option("")
        expect(start).to_be_hidden()
        expect(field("days")).to_be_visible()
        update()
        expect(report).to_contain_text("Daily interactions")
        expect(report).not_to_contain_text("Count change")
        check_width()
        with page.expect_event("load"):
            page.locator("#logout").click()
        expect(field("content")).to_be_empty()
        login(evidence)
        expect(tab).to_be_hidden()
        expect(field("content")).to_be_empty()
        with page.expect_event("load"):
            page.locator("#logout").click()
        page.locator("#token").fill(admin)
        page.locator("#login-form button").click()
        tab.tap() if mobile else tab.click()
        expect(report).to_contain_text("每日交互趋势")
        expect(field("language")).to_have_value("zh")
        expect(zone).to_have_value("UTC")
        expect(period).to_have_value("")
        period.select_option("month")
        update()
        expect(report).to_contain_text("完整月报")
        expect(field("html")).to_be_enabled()
        assert not errors, errors
        context.close()
    browser.close()
`
