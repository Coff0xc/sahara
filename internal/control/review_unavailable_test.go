package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
)

type reviewMaterialFaultRepo struct {
	managementRepository
	afterSamples func() error
	beforeCommit func() error
}

func TestReviewUnavailableAfterExistingModelAttemptDoesNotRepeat(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review" })
	setReviewLaneRule(t, f, 1, true)
	event := normalReviewEvidence(t, f, 0)
	var sequence int64
	if err := f.server.Store.DB.QueryRow(`SELECT sequence FROM siem_offsets WHERE source_id=?`, event).Scan(&sequence); err != nil {
		t.Fatal(err)
	}
	base := f.server.managementStore()
	f.server.management = &reviewMaterialFaultRepo{managementRepository: base, beforeCommit: func() error {
		return f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`DELETE FROM events WHERE id=?`, event)
			return err
		})
	}}
	state := automationTick(t, f)
	f.server.management = base
	if len(state.Runs) != 0 || state.Rule.Cursor != sequence {
		t.Fatal("deleted material became a review result", state)
	}
	organizationRestart(t, f, f.config)
	if state = automationTick(t, f); len(state.Runs) != 0 || state.Rule.Cursor != sequence {
		t.Fatal("restart changed unavailable outcome", state)
	}
	var reservations, outcomes, missing int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call_reserved'`).Scan(&reservations); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call'`).Scan(&outcomes); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_task_unavailable' AND json_extract(detail,'$.event')=? AND json_extract(detail,'$.reason')='event_removed_before_commit'`, event).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || reservations != 1 || outcomes != 1 || missing != 1 {
		t.Fatalf("existing provider attempts=%d reservations=%d outcomes=%d missing=%d", calls.Load(), reservations, outcomes, missing)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("signed budget and unavailable receipts", err)
	}
	t.Log("one actual failed loopback ranking attempt and its signed reservation/outcome retained; missing result signed and no repeat after restart")
}

func (r *reviewMaterialFaultRepo) ReviewSamples(ctx context.Context, cursor int64) ([]store.ReviewSample, error) {
	samples, err := r.managementRepository.ReviewSamples(ctx, cursor)
	if err == nil && r.afterSamples != nil {
		err = r.afterSamples()
	}
	return samples, err
}

func (r *reviewMaterialFaultRepo) CommitReviewBatch(ctx context.Context, batch store.ReviewBatch) error {
	if r.beforeCommit != nil {
		if err := r.beforeCommit(); err != nil {
			return err
		}
	}
	return r.managementRepository.CommitReviewBatch(ctx, batch)
}

func TestReviewUnavailableMaterialAndStreamGapsDurable(t *testing.T) {
	f := newControlFixture(t)
	setReviewLaneRule(t, f, 1, false)
	type evidence struct {
		id       string
		sequence int64
	}
	admit := func(i int) evidence {
		t.Helper()
		e := evidence{id: normalReviewEvidence(t, f, i)}
		if err := f.server.Store.DB.QueryRow(`SELECT sequence FROM siem_offsets WHERE kind='interaction' AND source_id=?`, e.id).Scan(&e.sequence); err != nil {
			t.Fatal(err)
		}
		return e
	}
	remove := func(items ...evidence) error {
		return f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
			for _, item := range items {
				res, err := tx.Exec(`DELETE FROM events WHERE id=?`, item.id)
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return err
				}
				if n != 1 {
					return sql.ErrNoRows
				}
			}
			return nil
		})
	}
	first, second, third := admit(0), admit(1), admit(2)
	if err := remove(first); err != nil {
		t.Fatal(err)
	}
	base := f.server.managementStore()
	f.server.management = &reviewMaterialFaultRepo{managementRepository: base, afterSamples: func() error { return remove(second) }}
	initial := automationTick(t, f)
	f.server.management = base
	if len(initial.Runs) != 1 || initial.Runs[0].Event != third.id || initial.Rule.Cursor != third.sequence {
		t.Fatal("retained evidence did not progress", initial)
	}
	var firstGap, missing int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_stream_gap' AND json_extract(detail,'$.slot')=1 AND json_extract(detail,'$.eligibility')='unknown' AND json_extract(detail,'$.first_sequence')=? AND json_extract(detail,'$.last_sequence')=?`, first.sequence, first.sequence).Scan(&firstGap); err != nil || firstGap != 1 {
		t.Fatal("pre-scan unavailable stream position not signed", err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_task_unavailable' AND json_extract(detail,'$.event')=? AND json_extract(detail,'$.sequence')=? AND json_extract(detail,'$.reason')='review_evidence_unavailable' AND json_extract(detail,'$.eligibility')='selected'`, second.id, second.sequence).Scan(&missing); err != nil || missing != 1 {
		t.Fatal("post-scan missing material not individually signed", err)
	}
	fourth, fifth := admit(3), admit(4)
	f.server.management = &reviewMaterialFaultRepo{managementRepository: base, beforeCommit: func() error { return remove(fourth) }}
	next := automationTick(t, f)
	f.server.management = base
	if len(next.Runs) != 2 || next.Runs[0].Event != fifth.id || next.Rule.Cursor != fifth.sequence {
		t.Fatal("commit-time material deletion changed surviving work")
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_task_unavailable' AND json_extract(detail,'$.event')=? AND json_extract(detail,'$.sequence')=? AND json_extract(detail,'$.reason')='event_removed_before_commit'`, fourth.id, fourth.sequence).Scan(&missing); err != nil || missing != 1 {
		t.Fatal("commit-time missing material not individually signed", err)
	}
	sixth, seventh := admit(5), admit(6)
	if err := remove(sixth, seventh); err != nil {
		t.Fatal(err)
	}
	gap := automationTick(t, f)
	if len(gap.Runs) != 2 || gap.Rule.Cursor != seventh.sequence {
		t.Fatal("empty retained page did not reconcile known stream watermark")
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_stream_gap' AND json_extract(detail,'$.first_sequence')=? AND json_extract(detail,'$.last_sequence')=? AND json_extract(detail,'$.eligibility')='unknown'`, sixth.sequence, seventh.sequence).Scan(&firstGap); err != nil || firstGap != 1 {
		t.Fatal("completely unavailable page did not receive signed range", err)
	}
	organizationRestart(t, f, f.config)
	eighth := admit(7)
	if after := automationTick(t, f); len(after.Runs) != 3 || after.Runs[0].Event != eighth.id || after.Rule.Cursor != eighth.sequence {
		t.Fatal("available work did not continue after durable omissions and restart")
	}
	var status struct {
		Stats struct {
			Unavailable []json.RawMessage `json:"unavailable"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", automationURL, f.admin, nil, 200), &status); err != nil || len(status.Stats.Unavailable) != 4 {
		t.Fatal("signed unavailable records not observable in normal review status", err)
	}
	var count int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action IN ('model_call_reserved','model_call')`).Scan(&count); err != nil || count != 0 {
		t.Fatal("missing normal evidence reserved model budget", err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("signed unavailable disposition audit", err)
	}
	// An independently corrupted signed detail cannot disappear from the
	// normal review page as if there had never been unresolved material.
	var auditID int64
	var original string
	if err := f.server.Store.DB.QueryRow(`SELECT id,detail FROM audit WHERE action='review_task_unavailable' ORDER BY id LIMIT 1`).Scan(&auditID, &original); err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Store.DB.Exec(`UPDATE audit SET detail='{}' WHERE id=?`, auditID); err != nil {
		t.Fatal(err)
	}
	automationRequest(t, f, "GET", automationURL, f.admin, nil, 503)
	if _, err := f.server.Store.DB.Exec(`UPDATE audit SET detail=? WHERE id=?`, original, auditID); err != nil {
		t.Fatal(err)
	}
	automationRequest(t, f, "GET", automationURL, f.admin, nil, 200)
	t.Log("unknown pre-scan gaps, two individually known unavailable tasks, no fabricated results, retained subsequent work and restart")
}

func TestReviewUnavailableBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("requires Chrome")
	}
	f := newControlFixture(t)
	setReviewLaneRule(t, f, 1, false)
	lost := normalReviewEvidence(t, f, 0)
	normalReviewEvidence(t, f, 1)
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM events WHERE id=?`, lost)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	completed := automationTick(t, f)
	normalReviewEvidence(t, f, 2)
	local := httptest.NewServer(f.server.Handler)
	defer local.Close()
	runOpsConsole(t, python, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin=input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--no-proxy-server'])
 pg=b.new_page(viewport=dict(width=1100,height=850))
 pg.set_default_timeout(7000)
 errors=[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.route('**/*',lambda r:r.continue_() if r.request.url.startswith(url+'/') else r.abort())
 pg.goto(url)
 pg.fill('#token:enabled',admin)
 pg.click('#login-form button')
 pg.click('[data-tab=automation].nav-button')
 pg.click('#auto-quality summary')
 expect(pg.locator('#auto-quality')).to_contain_text('流位置不可用，任务资格未知')
 expect(pg.locator('#auto-quality')).to_contain_text('签名审计')
 pg.uncheck('#auto-enabled')
 pg.click('#auto-save')
 pg.select_option('#auto-backlog-mode','pause')
 with pg.expect_response(lambda r:r.request.method=='PUT' and '/api/v1/automation?slot=1' in r.url) as saved:
  pg.click('#auto-confirm')
 assert saved.value.status==200,saved.value.text()
 expect(pg.locator('#auto-state')).to_contain_text('v2')
 assert not errors,errors
 b.close()
`, []string{local.URL, f.admin})
	state := automationStatus(t, f)
	if state.Rule.Version != 2 || state.Rule.Config.Enabled || state.Rule.Cursor != completed.Rule.Cursor || len(state.Runs) != 1 {
		t.Fatal("browser pause did not preserve pending cursor", state)
	}
	var signed int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_backlog_disposition' AND json_extract(detail,'$.mode')='pause'`).Scan(&signed); err != nil || signed != 1 {
		t.Fatal("browser pause audit unavailable", err)
	}
}
