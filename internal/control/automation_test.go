package control

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const automationURL = "/api/v1/automation"

type automationSnapshot struct {
	Pending    *store.ReviewPending `json:"pending"`
	Rule       reviewState          `json:"rule"`
	Runs       []reviewRun          `json:"runs"`
	Advisories int                  `json:"advisories"`
	Current    bool                 `json:"scope_current"`
}

func automationRequest(t *testing.T, f *controlFixture, method, path, token string, body any, status int) []byte {
	t.Helper()
	r := f.request(t, method, path, token, body)
	if r.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, r.Code, status, r.Body.String())
	}
	if status == 200 && (path == automationURL && method == "GET" || strings.HasSuffix(path, "/review")) {
		if r.Header().Get("Cache-Control") != "no-store" {
			t.Error("review response may be cached")
		}
		for _, field := range []string{`"source_ref"`, `"peer_ref"`, `"sealed"`, `"response"`, `"target"`, "Local issuer", "Private product"} {
			if strings.Contains(r.Body.String(), field) {
				t.Fatalf("unexpected private field %s", field)
			}
		}
	}
	return r.Body.Bytes()
}

func automationStatus(t *testing.T, f *controlFixture) automationSnapshot {
	t.Helper()
	var status automationSnapshot
	if err := json.Unmarshal(automationRequest(t, f, "GET", automationURL, f.admin, nil, 200), &status); err != nil {
		t.Fatal(err)
	}
	return status
}

// Run one iteration synchronously. The real HTTP handlers, durable cursor,
// ingestion transactions and scope checks all run against the fixture DB.
func automationTick(t *testing.T, f *controlFixture) automationSnapshot {
	t.Helper()
	if err := f.server.reviewBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	return automationStatus(t, f)
}

func automationObservation(t *testing.T, f *controlFixture, token, sensor, key string, signals ...model.Signal) string {
	t.Helper()
	obs := model.Observation{EventID: uuid.New(), SensorID: sensor, SessionKey: strings.Repeat(key, 64), PeerRef: strings.Repeat("e", 24),
		Transport: "http", Method: "GET", Target: "config", Respond: true, Signals: signals}
	automationRequest(t, f, "POST", "/internal/v1/interact", token, obs, 200)
	return obs.EventID.String()
}

func TestAutomationPermissionWatermarkAndRestart(t *testing.T) {
	f := newControlFixture(t)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	if s := automationTick(t, f); s.Rule.Version != 0 || s.Rule.Config.Enabled || f.server.reviewer.enabled.Load() || len(s.Runs) != 0 {
		t.Fatal("automation should start disabled", s)
	}
	rule := reviewRule{Enabled: true, Triggers: []string{"visit"}, Cooldown: 300}
	save := map[string]any{"config": rule, "confirm": true, "expected": 0}
	for _, who := range []struct {
		token string
		code  int
	}{{"", 401}, {f.node, 401}, {analyst, 403}} {
		automationRequest(t, f, "GET", automationURL, who.token, nil, who.code)
		automationRequest(t, f, "PUT", automationURL, who.token, save, who.code)
	}
	save["confirm"] = false
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 422)
	save["confirm"] = true
	save["advisories"] = []llm.ReviewAdvisory{{ID: "invalid"}}
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 422)
	delete(save, "advisories")
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 409)
	active := automationTick(t, f)
	if active.Rule.Version != 1 || !f.server.reviewer.enabled.Load() || active.Rule.Cursor <= 0 || len(active.Runs) != 0 {
		t.Fatal("historical replay", active)
	}
	key := strings.Repeat("c", 64)
	first := insertSyntheticSearchEvent(t, f, key)
	insertSyntheticSearchEvent(t, f, key)
	batch := automationTick(t, f)
	if len(batch.Runs) != 1 || batch.Runs[0].Event != first || batch.Runs[0].Trigger != "visit" || batch.Runs[0].Result.Steps != 1 ||
		batch.Runs[0].Sequence <= active.Rule.Cursor || batch.Rule.Cursor <= batch.Runs[0].Sequence {
		t.Fatal("cooldown or evidence cutoff failed", batch)
	}
	organizationRestart(t, f, f.config)
	restarted := automationTick(t, f)
	if !f.server.reviewer.enabled.Load() || restarted.Rule.Cursor != batch.Rule.Cursor || len(restarted.Runs) != 1 || restarted.Runs[0].Event != first {
		t.Fatal("cursor not restored", restarted)
	}
	insertSyntheticSearchEvent(t, f, key)
	other := insertSyntheticSearchEvent(t, f, strings.Repeat("d", 64))
	next := automationTick(t, f)
	if len(next.Runs) != 2 || next.Runs[0].Event != other || next.Rule.Cursor <= batch.Rule.Cursor {
		t.Fatal("cooldown leaked across sessions or restart", next)
	}
	rule.Enabled = false
	save["config"], save["expected"] = rule, 1
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	insertSyntheticSearchEvent(t, f, strings.Repeat("e", 64))
	if s := automationTick(t, f); s.Rule.Version != 2 || f.server.reviewer.enabled.Load() || len(s.Runs) != 2 {
		t.Fatal("disabled rule executed", s)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("audit chain", err)
	}
}

func TestAutomationAssignmentRequiresAppliedReportAndStopsOnRevoke(t *testing.T) {
	f := newControlFixture(t)
	other := secondNodeToken(t, f)
	base := "/api/v1/scenarios/atlas/nodes/edge-01"
	digest := strings.Repeat("a", 64)
	automationRequest(t, f, "PUT", base+"/deployment", f.admin, map[string]any{"revision": 1, "sha256": digest, "expected_version": 0}, 200)
	scope := reviewScope{Scenario: "atlas", Node: "edge-01", Revision: 1, Version: 1, Generation: 1}
	save := map[string]any{"config": reviewRule{Enabled: true, Triggers: []string{"visit"}, Scope: scope}, "confirm": true, "expected": 0}
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 409)
	report := map[string]any{"scenario_id": "atlas", "revision": 1, "sha256": strings.Repeat("b", 64)}
	automationRequest(t, f, "POST", "/internal/v1/scenario/report", f.node, report, 200)
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 409)
	report["sha256"] = digest
	automationRequest(t, f, "POST", "/internal/v1/scenario/report", f.node, report, 200)
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	automationObservation(t, f, other, "edge-02-http", "a", model.SignalSensitivePath)
	first := insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	s := automationTick(t, f)
	if !s.Current || len(s.Runs) != 1 || s.Runs[0].Scope != scope || s.Runs[0].Event != first {
		t.Fatal("assignment scope mismatch", s)
	}
	automationRequest(t, f, "POST", base+"/revoke", f.admin, map[string]any{"expected_version": 1}, 200)
	insertSyntheticSearchEvent(t, f, strings.Repeat("d", 64))
	stopped := automationTick(t, f)
	if stopped.Current || len(stopped.Runs) != 1 || stopped.Rule.Cursor != s.Rule.Cursor {
		t.Fatal("revoked assignment still consumed events", stopped)
	}
	save["expected"] = 1
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 409)
}

func TestAutomationModelRankingManualReviewAndFallback(t *testing.T) {
	var calls atomic.Int32
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report := calls.Add(1)
		raw, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected model request")
		}
		for _, value := range []string{"Local issuer", "Private product", "CVE-", "edge-01", "config", "session_id", "source_ref", "sql_probe", "127.0.0.1", strings.Repeat("e", 24)} {
			if strings.Contains(string(raw), value) {
				t.Errorf("model received %s", value)
			}
		}
		if !strings.Contains(string(raw), "after_disclosure") {
			t.Error("disclosure fact missing")
		}
		if report == 1 {
			writeReviewAnalysis(w, "[3,2,1,0]", "0:anomaly", nil)
		} else {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,1,1,1]"},"finish_reason":"stop"}]}`)
		}
	}))
	defer modelServer.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL = modelServer.URL + "/v1/chat/completions"
		c.ReviewModel = "review-stub"
	})
	feed := []llm.ReviewAdvisory{{ID: "CVE-2024-0000000", Issuer: "Local issuer", Product: "Private product", Protocol: "http",
		Published: time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), Signals: []string{"sql_probe", "sensitive_path"}}}
	cfg := reviewRule{Enabled: true, Assist: true, Triggers: []string{"anomaly"}}
	save := map[string]any{"config": cfg, "confirm": true, "expected": 0, "advisories": feed}
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
	event := automationObservation(t, f, f.node, "edge-01-http", "c", model.SignalSQLProbe, model.SignalSensitivePath)
	if calls.Load() != 0 {
		t.Fatal("provider used during ingestion")
	}
	status := automationTick(t, f)
	if status.Advisories != 1 || len(status.Runs) != 1 || status.Runs[0].Event != event || status.Runs[0].Trigger != "anomaly" {
		t.Fatal("wrong trigger", status)
	}
	automatic := status.Runs[0].Result
	ranked := []string{"review_alternative", "trace_origin", "review_anomaly", "review_after"}
	if calls.Load() != 1 || automatic.Source != "model" || automatic.Focus != ranked[0] || !slices.Equal(automatic.Tasks, ranked) || !slices.Equal(automatic.After, []string{feed[0].ID}) || len(automatic.Before) != 0 {
		t.Fatal("model changed local findings or did not rank", automatic)
	}
	path := "/api/v1/sessions/" + automatic.Session + "/review"
	manual := map[string]bool{"confirm": true}
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	match := automatic.Matches[0]
	scope := advisoryCheck{Slot: 1, Sequence: status.Runs[0].Sequence, Event: match.Event, Revision: match.Revision, Product: strings.Repeat("1", 64), Proof: strings.Repeat("d", 64), Version: "included"}
	checkScope := func(want string) {
		t.Helper()
		var got advisoryDecision
		if err := json.Unmarshal(automationRequest(t, f, "POST", automationURL+"/advisory", f.admin, scope, 200), &got); err != nil || got.Status != want {
			t.Fatal(got, err)
		}
	}
	checkScope("different_product")
	scope.Product = match.ProductDigest
	scope.Maintenance = true
	checkScope("maintenance")
	scope.Maintenance = false
	checkScope("in_scope")
	scope.Event = uuid.NewString()
	automationRequest(t, f, "POST", automationURL+"/advisory", f.admin, scope, 409)
	stats, err := f.server.reviewStats(t.Context(), status.Rule)
	if err != nil || len(stats.Checks) != 1 || stats.Checks[0].Status != "in_scope" {
		t.Fatal(stats, err)
	}
	automationRequest(t, f, "POST", path, analyst, manual, 403)
	automationRequest(t, f, "POST", path, f.node, manual, 401)
	automationRequest(t, f, "POST", path, f.admin, map[string]bool{"confirm": false}, 422)
	automationRequest(t, f, "POST", "/api/v1/sessions/"+uuid.NewString()+"/review", f.admin, manual, 404)
	if calls.Load() != 1 {
		t.Fatal("unconfirmed or unauthorized model call")
	}
	var fallback reviewResult
	if err := json.Unmarshal(automationRequest(t, f, "POST", path, f.admin, manual, 200), &fallback); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(ranked)
	if calls.Load() != 2 || fallback.Session != automatic.Session || fallback.Source != "deterministic" || fallback.Reason != "invalid_response" ||
		fallback.Focus != "review_after" || fallback.Count != 1 || !slices.Equal(fallback.Tasks, ranked) || !slices.Equal(fallback.After, automatic.After) {
		t.Fatal("fallback lost review", fallback)
	}
	if latest := automationTick(t, f); len(latest.Runs) != 1 || latest.Rule.Cursor != status.Rule.Cursor || calls.Load() != 2 {
		t.Fatal("manual review replayed automatic work")
	}
	var audited int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='session_reviewed'").Scan(&audited); err != nil || audited != 1 {
		t.Fatal("manual review audit", audited, err)
	}
	assertStructuredModelAudit(t, f, 2, 2, 0, "review_rank", "failure", "invalid_response")
	if _, err := f.server.Store.DB.Exec("UPDATE review_usage SET calls=? WHERE id=1", reviewLimit); err != nil {
		t.Fatal(err)
	}
	automationObservation(t, f, f.node, "edge-01-http", "d", model.SignalSQLProbe, model.SignalSensitivePath)
	limited := automationTick(t, f)
	if calls.Load() != 2 || len(limited.Runs) != 1 || limited.Pending == nil || limited.Pending.Reason != "daily_limit" || limited.Pending.Reserved || limited.Pending.RetryAfter <= time.Now().Unix() {
		t.Fatal("daily cap bypass", limited)
	}
	assertStructuredModelAudit(t, f, 2, 3, 1, "review_rank", "skipped", "daily_limit")
}

func assertStructuredModelAudit(t *testing.T, f *controlFixture, reserved, outcomes, unreserved int, function, result, reason string) {
	t.Helper()
	var page struct {
		Valid   bool `json:"audit_valid"`
		Records []struct {
			Detail string `json:"detail"`
		} `json:"records"`
		Reconciliation struct {
			Valid      bool `json:"valid"`
			Reserved   int  `json:"reserved_calls"`
			Closed     int  `json:"closed_calls"`
			Unreserved int  `json:"unreserved_outcomes"`
		} `json:"model_call_reconciliation"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", "/api/v1/model-audit", f.admin, nil, 200), &page); err != nil {
		t.Fatal(err)
	}
	if !page.Valid || !page.Reconciliation.Valid || page.Reconciliation.Reserved != reserved || page.Reconciliation.Closed != reserved ||
		page.Reconciliation.Unreserved != unreserved || len(page.Records) != outcomes {
		t.Fatalf("model audit missing actual structured calls: %+v", page)
	}
	var call map[string]any
	if err := json.Unmarshal([]byte(page.Records[0].Detail), &call); err != nil || call["function"] != function || call["result"] != result || call["reason"] != reason || call["call_id"] == nil {
		t.Fatal("structured outcome", call, err)
	}
}

func TestAutomationSelectedTaskAndBatchBoundary(t *testing.T) {
	f := newControlFixture(t)
	cfg := reviewRule{Enabled: true, Task: "unknown_operation", Triggers: []string{"agent"}}
	save := map[string]any{"config": cfg, "confirm": true, "expected": 0}
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 422)
	cfg.Task = "review_automation"
	save["config"] = cfg
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	var ids []string
	for range 5 {
		ids = append(ids, automationObservation(t, f, f.node, "edge-01-http", "b", model.SignalScanner))
	}
	first := automationTick(t, f)
	if len(first.Runs) != 4 || first.Runs[0].Event != ids[3] || first.Rule.Cursor != first.Runs[0].Sequence {
		t.Fatal("batch advanced beyond its four completed reviews", first)
	}
	next := automationTick(t, f)
	if len(next.Runs) != 5 || next.Runs[0].Event != ids[4] {
		t.Fatal("missed the next event", next)
	}
	for i, run := range next.Runs {
		if run.Trigger != "agent" || run.Result.Focus != cfg.Task || run.Result.Count != 5-i || run.Result.Steps != 5-i {
			t.Fatal("selected query did not respect each event's cutoff", run)
		}
	}
}

func TestAutomationDisablingDuringModelCallDiscardsOldBatch(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-release:
			w.WriteHeader(http.StatusServiceUnavailable)
		case <-r.Context().Done():
		}
	}))
	defer provider.Close()
	defer close(release)
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL = provider.URL + "/rank"
		c.ReviewModel = "local"
	})
	cfg := reviewRule{Enabled: true, Assist: true, Triggers: []string{"visit"}}
	save := map[string]any{"config": cfg, "confirm": true, "expected": 0}
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	insertSyntheticSearchEvent(t, f, strings.Repeat("d", 64))
	insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	done := make(chan error, 1)
	go func() { done <- f.server.reviewBatch(t.Context()) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("stub did not receive ranking request")
	}
	cfg.Enabled = false
	save["config"], save["expected"] = cfg, 1
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	select {
	case release <- struct{}{}:
	case <-time.After(2 * time.Second):
		t.Fatal("rule update blocked provider")
	}
	if err := <-done; err != nil && !errors.Is(err, errReviewVersion) {
		t.Fatal(err)
	}
	if len(started) != 0 {
		t.Fatal("queued review called model after disable")
	}
	if s := automationStatus(t, f); s.Rule.Version != 2 || s.Rule.Config.Enabled || len(s.Runs) != 0 {
		t.Fatal("old rule committed after disable", s)
	}
}
