package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestCaseSourceWatermarkFencesRealHistoryAndCaseChanges(t *testing.T) {
	f := newControlFixture(t)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	open := func(index int) casework.Case {
		t.Helper()
		anchor := normalReviewEvidence(t, f, index)
		var result casework.Case
		if json.Unmarshal(automationRequest(t, f, "POST", "/api/v1/cases", analyst, map[string]string{"event_id": anchor}, 200), &result) != nil || result.Anchor != anchor {
			t.Fatal("actual normal case creation failed")
		}
		return result
	}
	c, otherCase := open(0), open(1)
	now := time.Now().UTC()
	third := uuid.NewString()
	batch := siemimport.Batch{Version: 1, Source: obsSource, Authorization: obsAuth, First: 1, Through: 3, Events: []siemimport.Event{
		{ID: obsEvent, Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"},
		{ID: obsEvent2, Sequence: 2, Observed: now, Protocol: "http", Outcome: "success"},
		{ID: third, Sequence: 3, Observed: now, Protocol: "http", Outcome: "success"},
	}}
	automationRequest(t, f, "POST", externalBase+"/import?source="+obsSource+"&authorization="+obsAuth+"&approved=true", f.admin, batch, 201)
	path := "/api/v1/cases/" + c.ID + "/sources"
	associate := func(event string) store.SourceDecision {
		t.Helper()
		ref, err := siemimport.Lookup(t.Context(), f.server.externalDirectory(), obsSource, event)
		if err != nil {
			t.Fatal(err)
		}
		decision := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: c.Anchor, Kind: "external_observation", Source: obsSource, Record: event, Digest: ref.Receipt.SHA256}
		automationRequest(t, f, "POST", path, analyst, decision, 201)
		return decision
	}
	a, b := associate(obsEvent), associate(obsEvent2)
	type page struct {
		Revision    int                   `json:"revision"`
		Total       int                   `json:"total"`
		Items       []store.SourceReceipt `json:"items"`
		Watermark   string                `json:"watermark"`
		Consistency string                `json:"page_consistency"`
	}
	read := func(query, consistency string) page {
		t.Helper()
		var result page
		if json.Unmarshal(automationRequest(t, f, "GET", path+query, analyst, nil, 200), &result) != nil || len(result.Watermark) != 64 || result.Consistency != consistency {
			t.Fatal("case source watermark or legacy consistency status missing")
		}
		return result
	}
	first := read("?limit=1", "current_unpinned")
	if len(first.Items) != 1 || first.Items[0].Operation != b.Operation || first.Total != 2 {
		t.Fatal("wrong initial case history")
	}
	second := read("?limit=1&offset=1&watermark="+first.Watermark, "watermark_matched")
	if second.Watermark != first.Watermark || len(second.Items) != 1 || second.Items[0].Operation != a.Operation || second.Items[0].State != "retained_digest_verified" {
		t.Fatal("stable authorized source pagination drifted")
	}
	if raw := automationRequest(t, f, "GET", path+"?watermark="+strings.Repeat("a", 64), analyst, nil, 409); !strings.Contains(string(raw), "case_source_watermark_mismatch") || strings.Contains(string(raw), b.Operation) {
		t.Fatal("incorrectly accepted or exposed mismatched watermark")
	}
	automationRequest(t, f, "GET", path+"?watermark=invalid", analyst, nil, 422)
	automationRequest(t, f, "GET", path+"?watermark="+first.Watermark, f.admin, nil, 409)
	automationRequest(t, f, "GET", path+"?watermark="+first.Watermark, auditor, nil, 403)
	automationRequest(t, f, "GET", "/api/v1/cases/"+otherCase.ID+"/sources?watermark="+first.Watermark, analyst, nil, 409)
	cRef := associate(third)
	if raw := automationRequest(t, f, "GET", path+"?limit=1&offset=1&watermark="+first.Watermark, analyst, nil, 409); strings.Contains(string(raw), b.Operation) {
		t.Fatal("appended history leaked stale pinned page")
	}
	appended := read("?limit=1", "current_unpinned")
	if appended.Revision != first.Revision || appended.Watermark == first.Watermark || appended.Items[0].Operation != cRef.Operation {
		t.Fatal("new source not independently reflected in fresh watermark")
	}
	withdraw := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "withdraw", Withdraws: a.Operation}
	automationRequest(t, f, "POST", path, analyst, withdraw, 201)
	automationRequest(t, f, "GET", path+"?limit=1&offset=1&watermark="+appended.Watermark, analyst, nil, 409)
	current := read("?limit=10", "current_unpinned")
	if current.Revision != first.Revision || len(current.Items) != 4 || current.Items[0].Operation != withdraw.Operation || current.Items[0].State != "withdrawal" || current.Items[3].Operation != a.Operation || current.Items[3].State != "withdrawn" {
		t.Fatal("withdrawal history or unchanged case revision lost")
	}
	// Independent source retention changes the live evidence state, not this
	// case's signed history watermark. Current availability must be re-read.
	if removed, err := f.server.pruneExternal(t.Context(), now.AddDate(0, 0, f.config.RetentionDays+1)); err != nil || removed.Records != 3 {
		t.Fatal("ordinary approved source retention did not execute", removed, err)
	}
	pruned := read("?limit=10&watermark="+current.Watermark, "watermark_matched")
	if pruned.Items[1].State != "retention_pruned" || pruned.Items[2].State != "retention_pruned" || pruned.Items[3].State != "withdrawn" {
		t.Fatal("live unavailable source was mistaken as retained or restored withdrawal")
	}
	// A genuine human case revision and later loss of a retained fact are
	// independent reasons to invalidate the case-specific pagination watermark.
	link := store.CaseReviewInput{Operation: uuid.NewString(), Expected: c.Revision, Action: "associate", Event: otherCase.Anchor, Reason: "possible_common_context"}
	automationRequest(t, f, "POST", "/api/v1/cases/"+c.ID+"/reviews", analyst, link, 200)
	automationRequest(t, f, "GET", path+"?watermark="+current.Watermark, analyst, nil, 409)
	revised := read("?limit=10", "current_unpinned")
	if revised.Revision <= current.Revision || revised.Items[1].State != "case_revised" || revised.Items[3].State != "withdrawn" {
		t.Fatal("case revision incorrectly revived a signed source reference")
	}
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE events SET created=? WHERE id=?`, time.Now().AddDate(0, 0, -30).Unix(), c.Anchor)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if removed, err := f.server.Store.Prune(t.Context(), 7); err != nil || removed != 1 {
		t.Fatal("underlying case fact was not really removed", removed, err)
	}
	automationRequest(t, f, "GET", path+"?watermark="+revised.Watermark, analyst, nil, 409)
	missing := read("?limit=10", "current_unpinned")
	if missing.Revision != revised.Revision || missing.Items[1].State != "event_missing" || missing.Items[2].State != "event_missing" || missing.Items[3].State != "withdrawn" {
		t.Fatal("missing case evidence was not kept distinct from independent source and withdrawal")
	}
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("signed case source history invalid", err)
	}
	t.Log("actual ordinary case and approved local observations: stable two pages, new association/withdrawal fenced at unchanged revision, different case/actor denied, live source prune remained unknown, actual case revision and fact removal fenced")
}

func TestCaseSourceWatermarkBrowserRefreshesAfterWithdrawal(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("requires local Chrome")
	}
	f := newControlFixture(t)
	key := provisionTestOperator(t, f, operator.Analyst)
	analyst := loginTestOperator(t, f, key)
	anchor := normalReviewEvidence(t, f, 0)
	var c casework.Case
	if err := json.Unmarshal(automationRequest(t, f, "POST", "/api/v1/cases", analyst, map[string]string{"event_id": anchor}, 200), &c); err != nil {
		t.Fatal(err)
	}
	const count = 11
	now := time.Now().UTC()
	batch := siemimport.Batch{Version: 1, Source: obsSource, Authorization: obsAuth, First: 1, Through: count}
	for i := range count {
		batch.Events = append(batch.Events, siemimport.Event{ID: uuid.NewString(), Sequence: int64(i + 1), Observed: now, Protocol: "http", Outcome: "success"})
	}
	automationRequest(t, f, "POST", externalBase+"/import?source="+obsSource+"&authorization="+obsAuth+"&approved=true", f.admin, batch, 201)
	var first string
	path := "/api/v1/cases/" + c.ID + "/sources"
	for _, event := range batch.Events {
		ref, err := siemimport.Lookup(t.Context(), f.server.externalDirectory(), obsSource, event.ID)
		if err != nil {
			t.Fatal(err)
		}
		decision := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: anchor, Kind: "external_observation", Source: obsSource, Record: event.ID, Digest: ref.Receipt.SHA256}
		automationRequest(t, f, "POST", path, analyst, decision, 201)
		if first == "" {
			first = decision.Operation
		}
	}
	f.server.ManagedLocal = true
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	withdraw := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "withdraw", Withdraws: first}
	raw, err := json.Marshal(withdraw)
	if err != nil {
		t.Fatal(err)
	}
	runOpsConsole(t, python, `
import json,os
from playwright.sync_api import sync_playwright,expect
url,key,password,case_id,withdraw=input(),input(),input(),input(),json.loads(input())
assert url.startswith('http://127.0.0.1:')
path='/api/v1/cases/'+case_id+'/sources'
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--no-proxy-server'])
 pg=b.new_page(viewport=dict(width=1280,height=960))
 pg.set_default_timeout(7000)
 errors=[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.route('**/*',lambda r:r.continue_() if r.request.url.startswith(url+'/') else r.abort())
 pg.goto(url)
 pg.fill('#token:enabled',key)
 pg.fill('#operator-password',password)
 with pg.expect_response(lambda r:r.url.endswith('/api/v1/operator/session') and r.request.method=='POST',timeout=15000) as login:
  pg.click('#login-form button')
 token=login.value.json()['token']
 pg.click('[data-tab="case-queue"].nav-button')
 pg.locator('[data-case-id="'+case_id+'"]').get_by_role('button',name='查看案件').click()
 expect(pg.locator('#case-panel')).to_be_visible()
 source=pg.locator('.source-history')
 with pg.expect_response(lambda r:path+'?' in r.url) as initial:
  source.locator('summary').first.click()
 first=initial.value.json()
 assert first['total']==11 and first['page_consistency']=='current_unpinned'
 expect(source).to_contain_text('已固定本站引用水位')
 expect(source.get_by_role('button',name='下一页')).to_be_visible()
 result=pg.request.post(url+path,headers={'Authorization':'Bearer '+token},data=withdraw)
 assert result.status==201
 with pg.expect_response(lambda r:path+'?' in r.url) as stale:
  source.get_by_role('button',name='下一页').click()
 assert stale.value.status==409 and first['watermark'] in stale.value.url
 expect(source).to_contain_text('来源历史或案件材料已更新')
 expect(source.locator('details')).to_have_count(0)
 with pg.expect_response(lambda r:path+'?' in r.url) as refreshed:
  source.get_by_role('button',name='刷新来源').click()
 current=refreshed.value.json()
 assert current['total']==12 and current['watermark']!=first['watermark']
 with pg.expect_response(lambda r:path+'?' in r.url) as next_page:
  source.get_by_role('button',name='下一页').click()
 second=next_page.value.json()
 assert second['page_consistency']=='watermark_matched' and second['watermark']==current['watermark']
 assert len(second['items'])==2 and second['items'][1]['state']=='withdrawn'
 assert not errors,errors
 b.close()
`, []string{site.URL, key, testOperatorPass, c.ID, string(raw)})
}
