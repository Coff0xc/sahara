package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

const timelineURL = "/api/v1/workflow-timeline"

func seedTimelinePage(t *testing.T, f *controlFixture) {
	t.Helper()
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<48)
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('task-%02d',i),'edge-01-http',printf('%064x',i),'fixture','http',1,1,1,'observed',0,'unknown','[]','','','[]' FROM ids;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT id||'-event',id,1,1,'job_open','GET','["job_offered"]','observed',0,'{"status":200,"scenario_version":"fixture@1","body":"SYNTHETIC-MUST-NOT-BE-CACHED"}'
 FROM sessions WHERE id<'task-48' AND id LIKE 'task-%'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowTimelineCursors(t *testing.T) {
	f := newControlFixture(t)
	seedTimelinePage(t, f)
	read := func(query, user string, code int) timelinePage {
		t.Helper()
		w := f.request(t, http.MethodGet, timelineURL+query, user, nil)
		if w.Code != code || strings.Contains(w.Body.String(), "SYNTHETIC-MUST-NOT-BE-CACHED") {
			t.Fatal(w.Code, code, w.Body)
		}
		var p timelinePage
		if code == 200 && json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Body)
		}
		if code == 409 && (w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "workflow_cursor_expired")) {
			t.Fatal(w.Body)
		}
		return p
	}
	first := read("", f.admin, 200)
	if len(first.Items) != 20 || !first.More || first.Next == "" || first.Previous != "" {
		t.Fatal(first)
	}
	second := read("?cursor="+first.Next, f.admin, 200)
	if !reflect.DeepEqual(second, read("?offset=20", f.admin, 200)) || !reflect.DeepEqual(first, read("?cursor="+second.Previous, f.admin, 200)) {
		t.Fatal("unstable pagination")
	}
	third := read("?offset=40&cursor="+second.Next, f.admin, 200)
	if third.Next != "" || third.More || len(third.Items) != 7 {
		t.Fatal(third)
	}
	items := slices.Concat(first.Items, second.Items, third.Items)
	for i, row := range items {
		if row.Session != fmt.Sprintf("task-%02d", i+1) || row.Last != 1 || row.Version != "fixture@1" {
			t.Fatal(i, row)
		}
	}
	if len(read("?offset=1073741824", f.admin, 200).Items) != 0 {
		t.Fatal("out of range offset")
	}
	for _, q := range []string{"?offset=-1", "?offset=1073741825", "?stage=invalid", "?cursor=x&cursor=y", "?gap=any&gap=none"} {
		read(q, f.admin, 422)
	}
	for _, q := range []string{"?cursor=", "?cursor=wrong", "?cursor=" + first.Next[:26] + "_" + first.Next[27:] + "&offset=21", "?cursor=" + first.Next + "&offset=40",
		"?cursor=" + first.Next + "&risk=unknown", "?cursor=" + first.Next + "&version=fixture@1", "?cursor=" + first.Next + "&gap=none", "?cursor=" + first.Next + "&stage=admission"} {
		read(q, f.admin, 409)
	}
	forged := []byte(first.Next)
	if forged[30] == 'A' {
		forged[30] = 'B'
	} else {
		forged[30] = 'A'
	}
	read("?cursor="+string(forged), f.admin, 409)
	read("?cursor="+first.Next, "", 401)
	named := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	read("?cursor="+first.Next, named, 409)
	namedFirst := read("", named, 200)
	if namedFirst.Next == first.Next {
		t.Fatal("cursor reused across logins")
	}
	read("?cursor="+namedFirst.Next, named, 200)
	other := newControlFixture(t)
	seedTimelinePage(t, other)
	if w := other.request(t, "GET", timelineURL+"?cursor="+first.Next, other.admin, nil); w.Code != 409 {
		t.Fatal("cursor replayed across stores", w.Code)
	}
	db := f.server.Store
	abort := errors.New("discard")
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM events WHERE id='task-01-event'"); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(read("?cursor="+first.Next, f.admin, 200), second) {
		t.Fatal("rollback invalidated cursor")
	}
	// An ordinary event outside the evidence set must not bump the revision.
	if _, err := db.DB.Exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
        VALUES('ignored','task-48',1,2,'root','GET','[]','observed',0,'{}')`); err != nil {
		t.Fatal(err)
	}
	read("?cursor="+first.Next, f.admin, 200)
	if _, err := db.DB.Exec(`INSERT INTO event_risk VALUES('task-02-event','{"level":"high"}')`); err != nil {
		t.Fatal(err)
	}
	read("?cursor="+first.Next, f.admin, 409)
	high := read("?risk=high", f.admin, 200)
	if len(high.Items) != 1 || high.Items[0].Session != "task-02" {
		t.Fatal(high)
	}
	if _, err := db.DB.Exec(`UPDATE sessions SET steps=3 WHERE id='task-01';
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('alias','task-01',2,2,'job_list','GET','[]','observed',0,'{"scenario_version":"secondary@1"}')`); err != nil {
		t.Fatal(err)
	}
	extra := read("?version=secondary@1&gap=retention_gap", f.admin, 200)
	if len(extra.Items) != 1 || extra.Items[0].Version != "fixture@1" || extra.Items[0].Gaps != 1 || extra.Items[0].Last != 2 {
		t.Fatal(extra)
	}
}

func TestWorkflowTimelineConcurrentReaders(t *testing.T) {
	f := newControlFixture(t)
	seedTimelinePage(t, f)
	s := f.server.Store
	type result struct {
		index *store.WorkflowTimelineIndex
		err   error
	}
	results := make(chan result, 24)
	ready := make(chan struct{})
	for range cap(results) {
		go func() {
			<-ready
			idx, err := s.WorkflowTimeline(t.Context(), -1)
			results <- result{idx, err}
		}()
	}
	close(ready)
	var first *store.WorkflowTimelineIndex
	for range cap(results) {
		r := <-results
		if r.err != nil || first != nil && first != r.index {
			t.Fatal("cold readers rebuilt the same generation", r.err)
		}
		first = r.index
	}
	items, versions, _ := first.Page("", "", "", "", 0)
	items[0].Session = "misuse"
	versions[0] = "misuse"
	items, versions, _ = first.Page("", "", "", "", 0)
	if items[0].Session != "task-01" || versions[0] != "fixture@1" {
		t.Fatal("mutable cache exposed")
	}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM events WHERE id='task-01-event'"); err != nil {
			return err
		}
		idx, err := s.WorkflowTimeline(t.Context(), first.Generation())
		if err != nil || idx != first {
			return fmt.Errorf("exposed uncommitted generation: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WorkflowTimeline(t.Context(), first.Generation()); !errors.Is(err, store.ErrTimelineChanged) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.WorkflowTimeline(canceled, -1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	second, err := s.WorkflowTimeline(t.Context(), -1)
	if err != nil || second == first {
		t.Fatal(err)
	}
	items, _, _ = second.Page("", "", "", "", 0)
	if items[0].Session != "task-02" {
		t.Fatal("pruned item retained")
	}
}

func TestWorkflowTimelineCursorBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for timeline pagination")
	}
	f := newControlFixture(t)
	seedTimelinePage(t, f)
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,key=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1366,height=900));pg.set_default_timeout(6000)
 errors=[]; calls=[]
 pg.on("pageerror",lambda e:errors.append(str(e)))
 def intercept(r):
  if not r.request.url.startswith(url+"/"): return r.abort()
  if "/workflow-timeline?" in r.request.url:
   calls.append(r.request.url)
   if len(calls)==4:return r.fulfill(status=409,json={"detail":{"code":"workflow_cursor_expired"}})
  return r.continue_()
 pg.route("**/*",intercept)
 pg.goto(url)
 pg.fill("#token",key)
 pg.click("#login-form button")
 pg.wait_for_selector("#workspace")
 pg.click("[data-tab=workflow]")
 pg.select_option("#workflow-language","en")
 first=pg.locator("#workflow-index article").first
 expect(first).to_have_attribute("data-workflow-session","task-01")
 pg.click("#workflow-next");expect(first).to_have_attribute("data-workflow-session","task-21")
 pg.click("#workflow-prev");expect(first).to_have_attribute("data-workflow-session","task-01")
 pg.click("#workflow-next")
 expect(pg.locator("#workflow-status")).to_contain_text("has changed")
 expect(pg.locator("#workflow-index article")).to_have_count(0)
 pg.click("#workflow-reload")
 expect(first).to_have_attribute("data-workflow-session","task-01")
 assert len(calls)==5 and all("cursor=" in v for v in calls[1:4]) and "cursor=" not in calls[-1],calls
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin})
}
