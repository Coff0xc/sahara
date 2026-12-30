package control

import (
	"encoding/binary"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestIngressServiceLevelBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to exercise the service level console")
	}
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.IngressAdmissionSLOBPS = 9990
		cfg.IngressHandlerSLOBPS = 9990
	})
	start := time.Now().UTC().Truncate(time.Minute)
	one := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	if r := f.request(t, "POST", "/internal/v1/interact", f.node, one); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	// The minute-resolution form deliberately selects a window extending
	// beyond the current time. Its observed count must remain visible while
	// the service objective is correctly withheld for incomplete coverage.
	runOpsConsole(t, python, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin,start,end=input(),input(),input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--disable-sync','--no-proxy-server','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1'])
 page=b.new_page(viewport=dict(width=1150,height=830))
 page.set_default_timeout(7000)
 errors=[]
 page.on('pageerror',lambda e:errors.append(str(e)))
 requests=[]
 page.on('request',lambda r:requests.append(r.url) if '/api/v1/telemetry?' in r.url else None)
 page.route('**/*',lambda r:r.continue_() if r.request.url.startswith(url+'/') else r.abort())
 page.goto(url)
 page.fill('#token',admin)
 page.click('#login-form button')
 page.click('[data-tab="ops-report"]')
 page.locator('#ops-telemetry summary').first.click()
 form=page.locator('#telemetry-query')
 form.locator('[name="from"]').fill(start)
 form.locator('[name="until"]').fill(end)
 form.locator('button').click()
 result=page.locator('#telemetry-result')
 summary=result.get_by_text('事件接纳服务水平',exact=True)
 expect(summary).to_be_visible()
 summary.click()
 row=result.get_by_role('row',name='事件接纳或幂等重试',exact=False)
 cells=row.get_by_role('cell')
 expect(cells.nth(1)).to_have_text('1')
 expect(cells.nth(2)).to_have_text('1')
 expect(cells.nth(4)).to_have_text('100%')
 expect(cells.nth(5)).to_have_text('99.9%')
 expect(cells.nth(6)).to_have_text('时间覆盖不足')
 expect(cells.nth(7)).to_have_text('未知')
 expect(cells.nth(8)).to_have_text('未知')
 section=result.locator('#telemetry-service-levels')
 reads=len(requests)
 page.locator('#console-language').click()
 expect(page.locator('html')).to_have_attribute('lang','en')
 expect(section.locator('summary')).to_have_text('Event ingress service levels')
 expect(section.locator('p').first).to_contain_text('Site interaction requests are counted by completion time')
 expect(section.locator('p').nth(1)).to_contain_text('client receipt is unknown')
 expect(section.get_by_role('columnheader',name='Eligible attempts')).to_be_visible()
 row=section.get_by_role('row',name='Admission or idempotent replay',exact=False)
 cells=row.get_by_role('cell')
 expect(cells.nth(1)).to_have_text('1')
 expect(cells.nth(2)).to_have_text('1')
 expect(cells.nth(6)).to_have_text('Incomplete time coverage')
 expect(cells.nth(7)).to_have_text('Unknown')
 assert section.evaluate('(element) => element.open')
 page.locator('#console-language').click()
 expect(page.locator('html')).to_have_attribute('lang','zh-CN')
 expect(section.locator('summary')).to_have_text('事件接纳服务水平')
 expect(section.get_by_role('columnheader',name='适用请求')).to_be_visible()
 expect(section.get_by_role('row',name='事件接纳或幂等重试',exact=False).get_by_role('cell').nth(1)).to_have_text('1')
 assert section.evaluate('(element) => element.open')
 assert len(requests)==reads,requests
 page.set_viewport_size({'width':390,'height':844})
 assert page.evaluate('document.documentElement.scrollWidth <= window.innerWidth')
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin, start.Format("2006-01-02T15:04"), start.Add(2 * time.Minute).Format("2006-01-02T15:04")})
}

func TestIngressServiceLevelsFromActualRequests(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.IngressAdmissionSLOBPS = 6666
		cfg.IngressHandlerSLOBPS = 6667
	})
	f.server.Config.MaxEvents = 1
	start := time.Now().UTC()
	one := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	two := one
	two.EventID = uuid.New()
	for _, request := range []struct {
		body any
		want int
	}{{one, 200}, {one, 200}, {two, 503}, {model.Observation{}, 422}} {
		if r := f.request(t, "POST", "/internal/v1/interact", f.node, request.body); r.Code != request.want {
			t.Fatalf("%d: %s", r.Code, r.Body.String())
		}
	}
	// The half-open completion window must include the last request even
	// when multiple handlers finish on the same coarse wall-clock tick.
	end := time.Now().UTC().Add(time.Millisecond)
	for time.Now().Before(end) {
		time.Sleep(time.Millisecond)
	}
	query := func(from, until time.Time) string {
		return "?from=" + from.Format(time.RFC3339Nano) + "&until=" + until.Format(time.RFC3339Nano)
	}
	report := readTelemetry(t, f, query(start, end))
	// Independently count the outcomes from the four completed request
	// attempts above: two eligible successes, one eligible capacity failure,
	// and one excluded validation failure. The replay does not add a record.
	if report.Totals.Records != 1 || report.Stages.Ingress.Received != 4 {
		t.Fatalf("unexpected committed records or attempts: %+v", report.Stages.Ingress)
	}
	levels := report.Stages.IngressSLIs
	for _, level := range []ingressSLI{levels.Admission, levels.HandlerCompletion} {
		if level.EligibleAttempts != 3 || level.Successful != 2 || level.Failed != 1 || level.ExcludedRefusals != 1 ||
			level.Coverage != "complete" || level.SuccessRatio == nil || *level.SuccessRatio != 2.0/3 || level.ObjectiveState != "evaluated" {
			t.Fatalf("unexpected SLI: %+v", level)
		}
	}
	if got := levels.Admission.ErrorBudget; got == nil || *got != (ingressErrorBudget{AllowedFailures: 1, ConsumedFailures: 1, RemainingFailures: 0, Met: true}) {
		t.Fatalf("admission budget: %+v", got)
	}
	if got := levels.HandlerCompletion.ErrorBudget; got == nil || *got != (ingressErrorBudget{AllowedFailures: 0, ConsumedFailures: 1, RemainingFailures: -1, Met: false}) {
		t.Fatalf("handler budget: %+v", got)
	}
	f.server.flushIngress()
	stored := readTelemetry(t, f, query(start, end)+"&protocol=ssh")
	if stored.Stages.Ingress.Persisted != 4 || !reflect.DeepEqual(levels, stored.Stages.IngressSLIs) {
		t.Fatalf("persisted or filtered SLI changed: %+v", stored.Stages)
	}
	partial := readTelemetry(t, f, query(start.Add(-time.Hour), end)).Stages.IngressSLIs.Admission
	if partial.Coverage != "partial" || partial.ObjectiveState != "insufficient_coverage" || partial.SuccessRatio == nil || partial.ErrorBudget != nil {
		t.Fatalf("partial interval claimed a budget: %+v", partial)
	}
	empty := readTelemetry(t, f, query(end, time.Now().UTC())).Stages.IngressSLIs.Admission
	if empty.Coverage != "complete" || empty.ObjectiveState != "no_eligible_attempts" || empty.SuccessRatio != nil || empty.ErrorBudget != nil {
		t.Fatalf("empty interval claimed a result: %+v", empty)
	}
}

func TestIngressSLIDistinguishesAdmissionAndHandlerFailures(t *testing.T) {
	totals := ingressTotals{State: "complete"}
	totals.count(ingressReceipt{state: admittedIngress, ackFailed: true})
	totals.count(ingressReceipt{state: replayIngress})
	totals.count(ingressReceipt{state: replicaRefusedIngress})
	totals.count(ingressReceipt{state: failedIngress})
	totals.count(ingressReceipt{state: refusedIngress})
	levels := ingressSLIs(totals, 10000, 0)
	if a := levels.Admission; a.EligibleAttempts != 4 || a.Successful != 2 || a.ErrorBudget == nil || a.ErrorBudget.RemainingFailures != -2 || a.ErrorBudget.Met {
		t.Fatalf("100 percent admission objective: %+v", a)
	}
	if h := levels.HandlerCompletion; h.EligibleAttempts != 4 || h.Successful != 1 || h.Failed != 3 || h.ObjectiveState != "unconfigured" || h.ErrorBudget != nil {
		t.Fatalf("handler outcome: %+v", h)
	}
	unavailable := ingressSLIs(ingressTotals{State: "unavailable"}, 10000, 10000).Admission
	if unavailable.ObjectiveState != "insufficient_coverage" || unavailable.SuccessRatio != nil || unavailable.ErrorBudget != nil {
		t.Fatalf("unavailable interval claimed a result: %+v", unavailable)
	}
}

func TestIngressServiceLevelsExcludeMalformedPersistedReceipts(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.IngressAdmissionSLOBPS = 9000
		cfg.IngressHandlerSLOBPS = 9000
	})
	start := time.Now().UTC().Add(-time.Hour)
	invalidAt := start.Add(5 * time.Second)
	end := invalidAt.Add(time.Second)
	var payload []byte
	for i, receipt := range []ingressReceipt{
		{state: admittedIngress},
		{state: refusedIngress, capacity: true},
		{state: replicaRefusedIngress},
		{state: refusedIngress},
		{state: replicaRefusedIngress, capacity: true},
	} {
		payload = binary.LittleEndian.AppendUint64(payload, uint64(start.Add(time.Duration(i+1)*time.Second).UnixNano()))
		payload = append(payload, receipt.flags())
	}
	if err := f.server.Store.AppendIngress(t.Context(), start.UnixNano(), end.UnixNano(), payload, 7); err != nil {
		t.Fatal(err)
	}
	query := func(until time.Time) string {
		return "?from=" + start.Format(time.RFC3339Nano) + "&until=" + until.Format(time.RFC3339Nano)
	}
	// The persisted time range is complete before the malformed record.
	valid := readTelemetry(t, f, query(invalidAt)).Stages
	if i := valid.Ingress; i.State != "complete" || i.Received != 4 || i.Invalid != 0 || i.Persisted != 4 {
		t.Fatalf("valid historical window: %+v", i)
	}
	if valid.IngressSLIs.Admission.ErrorBudget == nil {
		t.Fatal("valid independent window lost its budget")
	}
	malformed := readTelemetry(t, f, query(end)).Stages
	if i := malformed.Ingress; i.State != "partial" || i.Received != 4 || i.Invalid != 1 || i.Persisted != 4 || i.CoverageGaps != 0 {
		t.Fatalf("malformed historical window: %+v", i)
	}
	for _, level := range []ingressSLI{malformed.IngressSLIs.Admission, malformed.IngressSLIs.HandlerCompletion} {
		if level.EligibleAttempts != 3 || level.ExcludedRefusals != 1 || level.Successful != 1 || level.Failed != 2 || level.InvalidReceipts != 1 ||
			level.Coverage != "partial" || level.ObjectiveState != "insufficient_coverage" || level.ErrorBudget != nil {
			t.Fatalf("malformed receipt affected SLO: %+v", level)
		}
	}
}
