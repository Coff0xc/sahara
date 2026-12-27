package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func insertSyntheticSearchEvent(t *testing.T, f *controlFixture, session string) string {
	t.Helper()
	obs := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: session, PeerRef: strings.Repeat("e", 24),
		Transport: "http", Method: "GET", Target: "config", Respond: true, Signals: []model.Signal{model.SignalSensitivePath}}
	if r := f.request(t, "POST", "/internal/v1/interact", f.node, obs); r.Code != 200 {
		t.Fatalf("event fixture: %d", r.Code)
	}
	return obs.EventID.String()
}

func TestEventSearchAuthorizationAuditAndStream(t *testing.T) {
	const path = "/api/v1/event-search"
	f := newControlFixture(t)
	insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	id := insertSyntheticSearchEvent(t, f, strings.Repeat("c", 64))
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	evidence := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Evidence))
	call := func(token string, input any, status int) store.EventSearchPage {
		t.Helper()
		r := f.request(t, "POST", path, token, input)
		if r.Code != status {
			t.Fatalf("got status %d, expected %d", r.Code, status)
		}
		var result store.EventSearchPage
		if status == 200 {
			if r.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(r.Body.Bytes(), &result) != nil {
				t.Fatal("invalid search response")
			}
			for _, key := range []string{`"response"`, `"peer_ref"`, `"source_ref"`, `"sealed"`, `"credential_id"`, "192.0.2.55"} {
				if strings.Contains(r.Body.String(), key) {
					t.Fatal("non-allowlisted field", key)
				}
			}
		}
		return result
	}
	call(f.node, map[string]any{}, 401)
	call(evidence, map[string]any{}, 403)
	call(evidence, map[string]any{"event_id": id}, 403)
	call(evidence, map[string]any{"technique": "T1552.001"}, 403)
	call(analyst, map[string]any{"technique": "T1552.001", "tactic": "TA0007"}, 422)
	if p := call(analyst, map[string]any{"technique": "T1552.001", "tactic": "TA0006"}, 200); len(p.Items) != 2 || len(p.Techniques) != 9 || len(p.Items[0].Techniques) != 1 {
		t.Fatal("technique filter unavailable")
	}
	var techniqueAudit string
	if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='events_searched' ORDER BY id DESC LIMIT 1").Scan(&techniqueAudit); err != nil || !strings.Contains(techniqueAudit, "technique") || !strings.Contains(techniqueAudit, "tactic") || strings.Contains(techniqueAudit, "T1552.001") || strings.Contains(techniqueAudit, "TA0006") {
		t.Fatal("unexpected mapping audit")
	}
	if p := call(analyst, map[string]any{"event_id": id, "protocol": "http"}, 200); len(p.Items) != 1 || p.Items[0].ID != id || p.Scanned != 1 {
		t.Fatal("exact filter unavailable")
	}
	var exactAudit string
	if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='events_searched' ORDER BY id DESC LIMIT 1").Scan(&exactAudit); err != nil || !strings.Contains(exactAudit, "event_id") || strings.Contains(exactAudit, id) {
		t.Fatal("exact filter audit should omit ID", err)
	}
	call(f.admin, map[string]any{"response": "invalid"}, 422)
	call(f.admin, map[string]any{"keyword": strings.Repeat("x", 5000)}, 413)
	if r := f.request(t, "POST", path+"?keyword=synthetic", f.admin, map[string]any{}); r.Code != 422 {
		t.Fatal("query string accepted")
	}
	q := store.EventSearch{Protocol: "http", Kind: "interaction", Signal: "sensitive_path", Node: "edge-01", Keyword: "配置", Limit: 1}
	page := call(analyst, q, 200)
	if page.Next == "" || len(page.Items) != 1 || page.Items[0].ID != id {
		t.Fatal(page.Items)
	}
	var details string
	if err := f.server.Store.DB.QueryRow(`SELECT detail FROM audit WHERE action='events_searched' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil ||
		!strings.Contains(details, `"actor":"operator:test-analyst"`) || !strings.Contains(details, `"count":1`) || !strings.Contains(details, `"keyword"`) ||
		strings.Contains(details, "配置") || strings.Contains(details, "edge-01") || strings.Contains(details, "sensitive_path") || strings.Contains(details, id) {
		t.Fatal("unexpected search audit metadata", err)
	}
	if err := f.server.Store.RenewSIEMStream(t.Context()); err != nil {
		t.Fatal(err)
	}
	q.Cursor = page.Next
	call(analyst, q, 409)
	call(f.admin, map[string]any{"keyword": "unmatched-synthetic-private-text"}, 200)
	if err := f.server.Store.DB.QueryRow(`SELECT detail FROM audit WHERE action='events_searched' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil ||
		!strings.Contains(details, `"count":0`) || strings.Contains(details, "private-text") {
		t.Fatal("empty search was not privately audited", err)
	}
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER stop_search_audit BEFORE INSERT ON audit WHEN NEW.action='events_searched' BEGIN SELECT RAISE(ABORT,'fixture'); END;`); err != nil {
		t.Fatal(err)
	}
	r := f.request(t, "POST", path, f.admin, map[string]any{})
	if r.Code < 500 || strings.Contains(r.Body.String(), id) || strings.Contains(r.Body.String(), `"items"`) {
		t.Fatal("disclosed results on audit failure")
	}
}

func TestEventSearchAndCaseGraphBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright")
	}
	f := newControlFixture(t)
	anchor := insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
	for range 20 {
		insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
	}
	related := insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	record, err := f.server.Store.OpenCase(t.Context(), anchor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.server.Store.ReviewCase(t.Context(), record.ID, store.CaseReviewInput{
		Action: "associate", Operation: uuid.NewString(), Expected: 1, Event: related, Reason: "possible_common_context",
	}); err != nil {
		t.Fatal(err)
	}
	key := provisionTestOperator(t, f, operator.Analyst)
	f.server.ManagedLocal = true
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "testdata/event_search.py")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s\n", hub.URL, f.admin, key, testOperatorPass, anchor, related))
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.NewReplacer(f.admin, "[private]", key, "[private]", testOperatorPass, "[private]").Replace(string(out))
		t.Fatalf("event search browser: %v\n%s", err, msg)
	}
}
