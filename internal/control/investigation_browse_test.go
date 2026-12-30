package control

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestInvestigationSeekAndFilter(t *testing.T) {
	f := newControlFixture(t)
	// The whole run shares a timestamp to exercise the ID tie-breaker.
	_, err := f.server.Store.DB.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS
	 (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10004)
	 INSERT INTO sessions (id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
	 SELECT printf('00000000-0000-4000-8000-%012d',i),'edge-01-http',printf('%064d',i),
	 printf('peer%05d',i),'http',1,123.456789,0,'observed',0,'unknown','["sensitive_path"]','','','[]' FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/sessions?limit=2&node_id=edge-01&source_filter=exclude&classification=unknown"
	read := func(query string, expected []string) string {
		t.Helper()
		r := f.request(t, "GET", path+query, f.admin, nil)
		var page struct {
			Items []struct {
				Peer string `json:"peer_ref"`
			} `json:"items"`
			Next string `json:"next_cursor"`
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &page) != nil || len(page.Items) != len(expected) {
			t.Fatal(query, r.Code, r.Body.String())
		}
		for i, peer := range expected {
			if page.Items[i].Peer != peer {
				t.Fatalf("row %d got %q want %q", i, page.Items[i].Peer, peer)
			}
		}
		return page.Next
	}
	next := read("&offset=10000&q=SENSITIVE_PATH", []string{"peer10001", "peer10002"})
	if next == "" || read("&cursor="+url.QueryEscape(next)+"&q=SENSITIVE_PATH", []string{"peer10003", "peer10004"}) != "" {
		t.Fatal("seek beyond offset limit or exact final page failed")
	}
	read("&q=PEER10004", []string{"peer10004"})
	read("&q=%25", nil)
	read("&q=http&restore_stage=restore_selected", nil)
	for _, invalid := range []string{"&cursor=invalid", "&cursor=NaN," + strings.Split(next, ",")[1], "&cursor=" + next + "&offset=1", "&q=x&q=y", "&q=" + strings.Repeat("a", 101)} {
		if got := f.request(t, "GET", path+invalid, f.admin, nil); got.Code != 422 {
			t.Fatal(invalid, got.Code)
		}
	}
	// Historical classifications can predate alerts. Both shortcuts must
	// find them even when newer, unrelated sessions fill many pages.
	if _, err := f.server.Store.DB.ExecContext(t.Context(), `UPDATE sessions SET classification='suspected_agent',
	 last_seen=2 WHERE peer_ref IN ('peer00001','peer00002','peer00003','peer00004')`); err != nil {
		t.Fatal(err)
	}
	path = "/api/v1/sessions?limit=2&classification=suspected_agent&source_filter=all"
	next = read("", []string{"peer00001", "peer00002"})
	if next == "" || read("&cursor="+url.QueryEscape(next), []string{"peer00003", "peer00004"}) != "" {
		t.Fatal("historical sessions without alerts were skipped or paginated incorrectly")
	}
}

func TestInvestigationQueueAndSessionPages(t *testing.T) {
	f := newControlFixture(t)
	first := queueCase(t, f)
	queueCase(t, f)
	query := func(filter string, total int) store.CaseQueuePage {
		t.Helper()
		r := f.request(t, "GET", "/api/v1/case-queue?"+filter, f.admin, nil)
		var page store.CaseQueuePage
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &page) != nil || page.Total != total {
			t.Fatal(filter, r.Code, r.Body.String())
		}
		return page
	}
	query("reference="+strings.ToUpper(first.ID), 1)
	result := query("anchor=retained&status=open&reference="+first.Anchor, 1)
	session := result.Items[0].Session
	query("reference="+session+"&scope=unassigned", 2)
	query("reference="+first.ID+"&anchor=missing", 0)
	for _, path := range []string{"/case-queue?anchor=other", "/case-queue?reference=*", "/cases/" + first.ID + "/assignments?anchor=missing", "/sessions/" + session + "?limit=201"} {
		if r := f.request(t, "GET", "/api/v1"+path, f.admin, nil); r.Code != 422 {
			t.Fatal(path, r.Code)
		}
	}
	for i := range 2 {
		r := f.request(t, "GET", fmt.Sprintf("/api/v1/sessions/%s?limit=1&after=%d", session, i), f.admin, nil)
		var detail struct {
			Events []struct{ Seq int }
			Next   int `json:"next_seq"`
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &detail) != nil || len(detail.Events) != 1 || detail.Events[0].Seq != i+1 || detail.Next != i+1 {
			t.Fatal("event page", i, r.Code)
		}
	}
}

func TestInvestigationBrowseBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright")
	}
	f := newControlFixture(t)
	for i := range 22 {
		insertSyntheticSearchEvent(t, f, fmt.Sprintf("%064x", i+1))
	}
	for range 13 {
		queueCase(t, f)
	}
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, investigationBrowseScript, []string{hub.URL, f.admin})
}

const investigationBrowseScript = `
import os
from playwright.sync_api import expect, sync_playwright
url, key = input(), input()
assert url.startswith("http://127.0.0.1:")
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    pg = browser.new_page(viewport={"width":390,"height":844})
    pg.set_default_timeout(6500)
    errors = []
    pg.on("pageerror", lambda error: errors.append(str(error)))
    pg.goto(url)
    pg.fill("#token",key)
    pg.click("#login-form button")
    pg.wait_for_selector("#overview-panel")
    def tab(name):
        region = "triage" if name == "event-search" else "investigation"
        pg.click('#workspace-groups button[aria-controls="nav-'+region+'"]')
        pg.click('[data-tab="'+name+'"].nav-button')
    tab("sessions")
    rows = pg.locator("#session-rows tr")
    expect(rows).to_have_count(20)
    pg.click("#next-page")
    expect(rows).to_have_count(3)
    expect(pg.locator("#next-page")).to_be_disabled()
    target = rows.first.get_attribute("data-session-id")
    pg.click("#session-first")
    expect(rows).to_have_count(20)
    pg.fill("#session-query",target)
    pg.press("#session-query","Enter")
    expect(rows).to_have_count(1)
    expect(rows.first).to_have_attribute("data-session-id",target)
    rows.first.locator("button").click()
    pg.click("#back-to-sessions")
    expect(pg.locator("#session-query")).to_have_value(target)
    expect(rows.first.locator("button")).to_be_focused()
    tab("case-queue")
    pg.select_option("#queue-anchor","retained")
    pg.click("#case-queue-content > .pagination button:nth-of-type(2)")
    cards = pg.locator("#queue-list article")
    expect(cards).to_have_count(1)
    case_id = cards.first.get_attribute("data-case-id")
    cards.first.get_by_role("button",name="查看案件").click()
    pg.wait_for_selector("#case-panel")
    pg.click("#investigation-return")
    expect(pg.locator("#queue-anchor")).to_have_value("retained")
    expect(cards).to_have_count(1)
    expect(cards.first).to_have_attribute("data-case-id",case_id)
    assert pg.evaluate("document.documentElement.scrollWidth <= innerWidth")
    tab("event-search")
    pg.locator("#search-filters summary").click()
    pg.select_option("#search-protocol","http")
    pg.click("#event-search-form button[type=submit]")
    pg.locator("#event-search-pages button").last.click()
    results = pg.locator("#event-search-results article")
    expect(results).to_have_count(15)
    results.first.get_by_role("button",name="查看会话").click()
    pg.click("#session-search-back")
    expect(results).to_have_count(15)
    expect(pg.locator("#search-protocol")).to_have_value("http")
    assert not errors, errors
    browser.close()
`
