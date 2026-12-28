package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/narrative"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/google/uuid"
)

func switchReviewPolicy(t *testing.T, f *controlFixture, mode string, percent int) model.Policy {
	t.Helper()
	current, err := f.server.Store.Policy(t.Context(), "edge-01")
	if err != nil {
		t.Fatal(err)
	}
	p, ok, err := f.server.Store.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: current.Version, Mode: mode, ChallengeEnabled: true, SamplePercent: percent, NarrativeProfile: "ops-portal", TTLSeconds: 3600}, "edge-01")
	if err != nil || !ok {
		t.Fatal("set policy", err)
	}
	return p
}

func reviewFixture(t *testing.T) (*controlFixture, *sensor.Runtime, *scenario.Bundle, string) {
	t.Helper()
	return reviewTemplateFixture(t, "data-catalog")
}

func reviewTemplateFixture(t *testing.T, name string) (*controlFixture, *sensor.Runtime, *scenario.Bundle, string) {
	t.Helper()
	f := newControlFixture(t)
	ctx := t.Context()
	switchReviewPolicy(t, f, "adaptive", 100)
	v := registeredRuntime(t, f, "http")
	v.Config.HTTPJobEnabled = true
	now := time.Now().UTC()
	template := syntheticScenarioTemplate{Name: name, Site: "synthetic-west", StartDate: now.AddDate(0, 0, -3).Format(time.DateOnly), Language: "zh-CN", Revision: 1, Seed: 17}
	spec, err := template.synthesize()
	if err != nil {
		t.Fatal(err)
	}
	b, err := scenario.Generate(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := scenario.BundleDigest(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.server.Store.PublishWorkflow(ctx, spec, digest); err != nil {
		t.Fatal(err)
	}
	if _, err = f.server.Store.AssignScenarioDesired(ctx, spec.ID, v.Config.NodeID, spec.Revision, digest, 0); err != nil {
		t.Fatal(err)
	}
	if err = v.SetScenarioBundle(b, "web"); err != nil {
		t.Fatal(err)
	}
	return f, v, b, digest
}

func TestScenarioReviewVisibility(t *testing.T) {
	f, v, b, digest := reviewFixture(t)
	ctx := t.Context()
	check := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("User-Agent", "private-sample-agent")
		req.Header.Set("Authorization", "Bearer synthetic-ignore-value")
		w := httptest.NewRecorder()
		v.Handler().ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), "synthetic-west") || strings.Contains(w.Body.String(), "sk-sahara-") {
			t.Fatalf("%s %s returned %d expected %d", method, path, w.Code, status)
		}
		if status != 200 && strings.Contains(w.Body.String(), "edition") {
			t.Fatal("failed operation returned business data")
		}
		return w
	}
	const endpoint = "/internal/v1/scenario/review-status"
	check("GET", narrative.ReviewJSON, "", 404) // assigned but not yet reported
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	w := check("GET", narrative.ReviewJSON, "", 200)
	var projection scenario.ReviewStatus
	if err := json.Unmarshal(w.Body.Bytes(), &projection); err != nil || !projection.Valid() || len(projection.Previous) != scenario.ReviewHistoryLimit {
		t.Fatal("projection", projection, err)
	}
	ref := scenario.ProjectReview(b.Spec.Workflow.Enterprise, projection.Observed)
	want, _ := json.Marshal(ref)
	if string(want) != w.Body.String() {
		t.Fatal("different projection")
	}
	p, ok := v.Policy()
	if !ok {
		t.Fatal("missing policy")
	}
	q := scenario.ReviewQuery{EventID: uuid.NewString(), ScenarioID: b.Spec.ID, Revision: 1, Bundle: digest, Workflow: scenario.WorkflowDigest(b.Spec.Workflow), PolicyVersion: p.Version}
	if r := f.request(t, "POST", endpoint, f.admin, q); r.Code != 401 {
		t.Fatal("non-node access", r.Code)
	}
	if r := f.request(t, "POST", endpoint, f.node, q); r.Code != 200 || !strings.Contains(r.Body.String(), `"review":null`) {
		t.Fatal("unadmitted request", r.Code)
	}
	if err := f.server.Store.DB.QueryRow("SELECT id FROM events ORDER BY rowid DESC LIMIT 1").Scan(&q.EventID); err != nil {
		t.Fatal(err)
	}
	if r := f.request(t, "POST", endpoint, f.node, q); r.Code != 200 || !strings.Contains(r.Body.String(), `"template":"data-catalog"`) {
		t.Fatal("admitted projection", r.Code)
	}
	for _, change := range []func(*scenario.ReviewQuery){
		func(q *scenario.ReviewQuery) { q.Workflow = strings.Repeat("0", 64) },
		func(q *scenario.ReviewQuery) { q.Bundle = strings.Repeat("0", 64) },
		func(q *scenario.ReviewQuery) { q.Revision++ },
		func(q *scenario.ReviewQuery) { q.PolicyVersion++ },
	} {
		stale := q
		change(&stale)
		if r := f.request(t, "POST", endpoint, f.node, stale); r.Code != 200 || !strings.Contains(r.Body.String(), `"review":null`) {
			t.Fatal("unbound projection", r.Code)
		}
	}
	page := check("GET", narrative.ReviewPage, "", 200)
	if !strings.Contains(page.Body.String(), "数据目录复核") || strings.Contains(page.Body.String(), "<form") || strings.Contains(page.Body.String(), "<script") || page.Header().Get("Content-Security-Policy") != narrative.ReviewCSP() {
		t.Fatal("unsafe page")
	}
	if w := check("HEAD", narrative.ReviewJSON, "", 200); w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal("head body")
	}
	if w := check("POST", narrative.ReviewPage, "private-body", 405); w.Header().Get("Allow") != "GET, HEAD" {
		t.Fatal("methods")
	}
	check("GET", narrative.ReviewJSON+"?private-query=private-value", "", 400)
	check("GET", narrative.ReviewJSON, "private-input", 400)
	rows, err := f.server.Store.DB.Query("SELECT sealed FROM event_evidence")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for rows.Next() {
		var sealed string
		if err := rows.Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		opened, err := evidence.Open(v.Config.EvidenceKey, sealed)
		if err != nil || strings.Contains(opened.Summary, "private-") || strings.Contains(opened.Summary, "synthetic-ignore") ||
			fmt.Sprintf("%x", sha256.Sum256([]byte(opened.Summary))) != opened.InputSHA256 {
			t.Fatal("unexpected input in evidence", err)
		}
		count++
	}
	if err := rows.Close(); err != nil || count != 7 {
		t.Fatal("missing observations", count, err)
	}
	switchReviewPolicy(t, f, "adaptive", 50)
	check("GET", narrative.ReviewJSON, "", 404) // local policy still says 100
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	check("GET", narrative.ReviewJSON, "", 404)
	switchReviewPolicy(t, f, "paused", 100)
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	check("GET", narrative.ReviewPage, "", 503)
	if v.HTTPPassiveQueued.Load() != 1 {
		t.Fatal("passive event not queued")
	}
	switchReviewPolicy(t, f, "adaptive", 100)
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	check("GET", narrative.ReviewJSON, "", 200)
	if _, err := f.server.Store.RevokeScenarioAssignment(ctx, b.Spec.ID, v.Config.NodeID, 1); err != nil {
		t.Fatal(err)
	}
	check("GET", narrative.ReviewJSON, "", 404) // no heartbeat or restart
}

func TestScenarioReviewDisabled(t *testing.T) {
	f, v, b, _ := reviewFixture(t)
	if err := v.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"workflow-disabled", "wrong-role", "no-scenario"} {
		switch kind {
		case "workflow-disabled":
			v.Config.HTTPJobEnabled = false
		case "wrong-role":
			v.Config.HTTPJobEnabled = true
			if err := v.SetScenarioBundle(b, "terminal"); err != nil {
				t.Fatal(err)
			}
		case "no-scenario":
			if err := v.SetScenarioBundle(nil, ""); err != nil {
				t.Fatal(err)
			}
		}
		w := httptest.NewRecorder()
		v.Handler().ServeHTTP(w, httptest.NewRequest("GET", narrative.ReviewJSON, nil))
		if strings.Contains(w.Body.String(), "previous") || strings.Contains(w.Body.String(), "data-catalog") {
			t.Fatal("exposed inactive projection", kind)
		}
		var sealed string
		if err := f.server.Store.DB.QueryRow("SELECT sealed FROM event_evidence ORDER BY rowid DESC LIMIT 1").Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		opened, err := evidence.Open(v.Config.EvidenceKey, sealed)
		if err != nil || !strings.Contains(opened.Summary, "query keys") || strings.Contains(opened.Summary, "review_status") {
			t.Fatal("changed ordinary handling", kind, err)
		}
	}
}

func TestScenarioReviewReleaseChangeAndOutage(t *testing.T) {
	f, v, b, _ := reviewFixture(t)
	ctx := t.Context()
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	hub := httptest.NewServer(v.Handler())
	defer hub.Close()
	check := func(status int) {
		t.Helper()
		r, err := hub.Client().Get(hub.URL + narrative.ReviewJSON)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		if err != nil || r.StatusCode != status || strings.Contains(string(body), "edition") != (status == 200) {
			t.Fatal("status", r.StatusCode, err)
		}
	}
	check(200)
	next := b.Spec.Clone()
	next.Revision++
	updated, err := scenario.Generate(next, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	digest, err := scenario.BundleDigest(updated)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.server.Store.PublishWorkflow(ctx, next, digest); err != nil {
		t.Fatal(err)
	}
	if _, err = f.server.Store.AssignScenarioDesired(ctx, next.ID, v.Config.NodeID, 2, digest, 1); err != nil {
		t.Fatal(err)
	}
	check(404)
	if err = v.SetScenarioBundle(updated, "web"); err != nil {
		t.Fatal(err)
	}
	check(404)
	if err = v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	check(200)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/scenario/review-status" {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
			}
			return
		}
		f.server.Handler.ServeHTTP(w, r)
	}))
	v.Config.ControlURL = slow.URL
	start := time.Now()
	check(503)
	if took := time.Since(start); took > 3500*time.Millisecond {
		t.Fatal("bounded status call", took)
	}
	slow.Close()
	check(503)
	if n, err := v.Outbox.Pending(ctx); err != nil || n == 0 {
		t.Fatal("admission did not persist through outage", n, err)
	}
}

func TestScenarioReviewBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright")
	}
	for _, name := range []string{"artifact-search", "data-catalog", "device-handoff", "purchase-review", "shipment-review", "training-review"} {
		t.Run(name, func(t *testing.T) { testScenarioReviewBrowser(t, name, python) })
	}
}

func testScenarioReviewBrowser(t *testing.T, name, python string) {
	_, v, _, _ := reviewTemplateFixture(t, name)
	if err := v.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	hub := httptest.NewServer(v.Handler())
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "testdata/scenario_review.py")
	cmd.Stdin = strings.NewReader(hub.URL + "\n" + name + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("review browser %v\n%s", err, out)
	}
}
