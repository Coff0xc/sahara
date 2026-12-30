package control

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

// Opt-in smoke test. GET only, fixed public repositories, no site data.
func TestIndicatorPublicSources(t *testing.T) {
	if os.Getenv("SAHARA_TEST_PUBLIC_INDICATORS") != "1" {
		t.Skip("requires access to public GitHub rule sources")
	}
	f := newControlFixture(t)
	rev, stats, result := f.server.collectIndicators(t.Context(), *f.server.library.state.Load(), time.Now())
	if result != "updated" && result != "unchanged" {
		t.Fatal(result, stats, rev.Crowd, rev.Community)
	}
	t.Log(result, stats, len(rev.Program.Rules), rev.Crowd, rev.Community)
}

const testCrowdUA = "name: crowdsecurity/generic-agentic-pentest-user-agent\n  value: '(?:^|[^a-z0-9])(?:hexstrike|samplebot|artificial-worker)'\n"
const testCrowdMarkers = "name: crowdsecurity/generic-agentic-pentest-markers\n value: '(?:^|[^a-z0-9])(?:artex_write_probe|example_marker_test)'\n value: '^x-(?:artx-key|example-custom-test)$'\n"
const testCommunity = "type,value,confidence,context,actor,source,source_url,reported,review_by,framework\n" +
	"user_agent,SampleBot,high,,,,,2025-04-01,,samplebot\n" +
	"user_agent,product-demo/1,high,,,,,2025-04-01,,demoagent\n" +
	"user_agent,AnotherClient,high,,,,,2025-04-01,,anotherclient\n" +
	"user_agent,FixtureCloud/3,high,,,,,2025-04-01,,fixturecloud\n" +
	"user_agent,FixtureLake/2,high,,,,,2025-04-01,,fixturelake\n" +
	"user_agent,UnderTest,low,,,,,2025-04-01,,undertest\n" +
	"user_agent,Mozilla/5.0,high,,,,,2025-04-01,,mozilla\n"

type libraryTransport func(*http.Request) (*http.Response, error)

func (fn libraryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func serveIndicators(t *testing.T, f *controlFixture, revision, table string) {
	t.Helper()
	f.server.library.client.Transport = libraryTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Scheme != "https" || r.URL.RawQuery != "" {
			t.Error("nonpublic request")
			return nil, errors.New("request")
		}
		var content string
		switch {
		case r.URL.Host == "api.github.com":
			content = `{"object":{"sha":"` + revision + `","type":"commit"}}`
		case r.URL.Host != "raw.githubusercontent.com" || !strings.Contains(r.URL.Path, "/"+revision+"/"):
			return nil, errors.New("untrusted or unpinned")
		case strings.HasSuffix(r.URL.Path, "user-agent.yaml"):
			content = testCrowdUA
		case strings.HasSuffix(r.URL.Path, "markers.yaml"):
			content = testCrowdMarkers
		case strings.HasSuffix(r.URL.Path, "indicators.csv"):
			content = table
		default:
			return nil, errors.New("unexpected file")
		}
		return &http.Response{Body: io.NopCloser(strings.NewReader(content)), StatusCode: 200, Header: http.Header{}}, nil
	})
}

const libURL = "/api/v1/automation/library"

func TestIndicatorLibraryLifecycle(t *testing.T) {
	f := newControlFixture(t)
	v := registeredRuntime(t, f, "http")
	s := f.server
	initial := s.library.state.Load()
	cfg := libraryConfig{Enabled: true, Hours: 6}
	save := map[string]any{"action": "configure", "expected": 0, "config": cfg, "confirm": true}
	automationRequest(t, f, "POST", libURL, f.node, save, 401)
	automationRequest(t, f, "POST", libURL, f.admin, save, 200)
	automationRequest(t, f, "POST", libURL, f.admin, save, 409)
	serveIndicators(t, f, strings.Repeat("a", 40), testCommunity)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go s.libraryLoop(ctx, done)
	for i := 0; i < 200 && s.library.state.Load().Version == 1; i++ {
		time.Sleep(time.Millisecond * 10)
	}
	cancel()
	<-done
	updated := s.library.state.Load()
	if updated.Outcome != "updated" || updated.Stats.Duplicates < 3 || updated.Stats.Skipped < 2 || updated.Next-updated.Last != 21600 || !updated.Current.Program.Valid() {
		t.Fatal(updated)
	}
	if err := s.initLibrary(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.library.state.Load().Current.Program.Hash != updated.Current.Program.Hash {
		t.Fatal("lost snapshot")
	}
	if err := v.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("User-Agent", "SampleBot")
	v.Handler().ServeHTTP(httptest.NewRecorder(), req)
	if err := v.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	var total int
	if err := s.Store.DB.QueryRow("SELECT count(*) FROM events WHERE instr(signals,'agent_feed_ua_samplebot')>0").Scan(&total); err != nil || total == 0 {
		t.Fatal("missing heartbeat mark", err, total)
	}
	page := automationRequest(t, f, "POST", "/api/v1/event-search", f.admin, map[string]any{"limit": 10, "keyword": "_samplebot"}, 200)
	if !strings.Contains(string(page), "agent_feed_ua_samplebot") {
		t.Fatal("search dropped indicator")
	}
	serveIndicators(t, f, strings.Repeat("a", 40), testCommunity)
	if err := s.syncIndicators(t.Context(), *updated, true); err != nil {
		t.Fatal(err)
	}
	same := s.library.state.Load()
	if same.Outcome != "unchanged" || same.Previous.Program.Hash != initial.Current.Program.Hash {
		t.Fatal("duplicate displaced rollback")
	}
	serveIndicators(t, f, strings.Repeat("b", 40), "bad")
	if err := s.syncIndicators(t.Context(), *same, true); err != nil {
		t.Fatal(err)
	}
	failed := s.library.state.Load()
	if failed.Outcome != "invalid" || failed.Current.Program.Hash != same.Current.Program.Hash {
		t.Fatal("invalid replaced active")
	}
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"expected": failed.Version, "action": "rollback", "confirm": true}, 200)
	after := s.library.state.Load()
	if after.Config.Enabled || after.Current.Program.Hash != initial.Current.Program.Hash || after.Previous != nil {
		t.Fatal(after)
	}
	if err := s.syncIndicators(t.Context(), *failed, true); !errors.Is(err, errReviewVersion) {
		t.Fatal("stale result resurrected")
	}
	if ok, err := s.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("audit mismatch", err)
	}
}

func TestIndicatorConflictAndInvalidInputs(t *testing.T) {
	now := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	rejected := "user_agent,SampleBot,high,,,,,2025-04-01,,unrelated\n" +
		"user_agent,FutureClient,high,,,,,2039-04-01,,clientx\n" +
		"user_agent,OldVersion,high,,,,,2025-04-01,2025-04-02,oldclient\n" +
		"user_agent,InvalidDate,high,,,,,2025-04-01,never,clientname\n" +
		"user_agent,Invalid(.*),high,,,,,2025-04-01,,clientname\n"
	p, stats, err := agentmark.Parse(testCrowdUA, testCrowdMarkers, testCommunity+rejected, now)
	if err != nil || len(p.Rules) != 7 || !p.Valid() || !p.CheckMatches() || stats.Skipped < 6 {
		t.Fatal(p, stats, err)
	}
	if hits := p.Match("SampleBot", "", "", "", nil, nil); len(hits) != 0 {
		t.Fatal("conflicting attribution retained", hits)
	}
	if codes := p.Match("Product-Demo/1", "/example_marker_test", "", "", []string{"X-Example-Custom-Test"}, nil); len(codes) != 3 {
		t.Fatal(codes)
	}
	p.Rules[0].Token = "unverified"
	if p.Valid() {
		t.Fatal("mutated rule accepted")
	}
	if _, _, err = agentmark.Parse("name: unknown", testCrowdMarkers, testCommunity, now); err == nil {
		t.Fatal("unknown input accepted")
	}
}

func TestIndicatorInvalidModelResponseKeepsSnapshot(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"[true,null]"},"finish_reason":"stop"}]}`)
	}))
	defer stub.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = stub.URL + "/screen"; c.ReviewModel = "local" })
	serveIndicators(t, f, strings.Repeat("c", 40), testCommunity)
	cfg := libraryConfig{AI: true, Hours: 24}
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"action": "configure", "expected": 0, "config": cfg, "confirm": true}, 200)
	initial := f.server.library.state.Load().Current.Program.Hash
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"action": "sync", "expected": 1, "confirm": true}, 200)
	st := f.server.library.state.Load()
	if st.Outcome != "model_unavailable" || st.Current.Program.Hash != initial || st.Previous != nil {
		t.Fatal("unverified model changed the active revision")
	}
	assertStructuredModelAudit(t, f, 1, 1, 0, "indicator_screen", "failure", "invalid_response")
}

func TestIndicatorSyncCancelledByRuleChange(t *testing.T) {
	f := newControlFixture(t)
	s := f.server
	served, release := make(chan struct{}, 1), make(chan struct{})
	s.library.client.Transport = libraryTransport(func(r *http.Request) (*http.Response, error) {
		select {
		case served <- struct{}{}:
		default:
		}
		<-release
		return nil, errors.New("repository offline")
	})
	original := *s.library.state.Load()
	done := make(chan error, 1)
	go func() { done <- s.syncIndicators(t.Context(), original, false) }()
	select {
	case <-served:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("request not made")
	}
	original.Config.Hours = 72
	if err := s.saveLibrary(t.Context(), original, "configure"); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, errReviewVersion) {
		t.Fatal("unexpected commit result", err)
	}
	st := s.library.state.Load()
	if st.Config.Hours != 72 || st.Last != 0 || st.Version != 1 {
		t.Fatal("stale request overwrote changed config")
	}
}

func TestIndicatorModelVeto(t *testing.T) {
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) != 2 {
			t.Error("bad request")
			return
		}
		var rules []agentmark.Rule
		if json.Unmarshal([]byte(in.Messages[1].Content), &rules) != nil || len(rules) == 0 {
			t.Error("unexpected data")
			return
		}
		allowed := make([]bool, len(rules))
		for i, rule := range rules {
			allowed[i] = rule.Token != "samplebot"
		}
		decisions, _ := json.Marshal(allowed)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(decisions)}, "finish_reason": "stop"}}})
	}))
	defer modelServer.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = modelServer.URL + "/rank"; c.ReviewModel = "local" })
	serveIndicators(t, f, strings.Repeat("a", 40), testCommunity)
	cfg := libraryConfig{AI: true, Hours: 24}
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"action": "configure", "expected": 0, "config": cfg, "confirm": true}, 200)
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"action": "sync", "expected": 1, "confirm": true}, 200)
	st := f.server.library.state.Load()
	if !st.Current.Screened || st.Stats.Held != 1 || st.Outcome != "updated" || slices.Contains(st.Known, "agent_feed_ua_samplebot") {
		t.Fatal(st)
	}
	assertStructuredModelAudit(t, f, 1, 1, 0, "indicator_screen", "success", "accepted")
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"action": "sync", "expected": 2, "confirm": true}, 429)
}
func TestIndicatorDerivedLabels(t *testing.T) {
	if reviewTrigger([]string{"behavior"}, []string{agentmark.Adapt}) != "behavior" || reviewTrigger([]string{"behavior"}, []string{"agent_trace", "scanner"}) != "" {
		t.Fatal("wrong chain trigger")
	}
	f := newControlFixture(t)
	automationObservation(t, f, f.node, "edge-01-http", "b", model.SignalSensitivePath)
	v := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("e", 24), Transport: "http", Method: "GET", Target: "config"}
	if err := v.Validate(); err != nil {
		t.Fatal(err)
	}
	v.Signals = []model.Signal{agentmark.Adapt}
	if v.Validate() == nil {
		t.Fatal("derived signal accepted from sensor")
	}
}
