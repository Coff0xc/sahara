package control

import (
	"encoding/json"
	"fmt"
	"github.com/Coff0xc/sahara/internal/agentmark"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDiscoveryPublic(t *testing.T) {
	if os.Getenv("SAHARA_TEST_PUBLIC_INDICATORS") != "1" {
		t.Skip("public discovery is opt-in")
	}
	f := newControlFixture(t)
	st := *f.server.library.state.Load()
	st.Config.Discover = true
	rev, stats, result := f.server.collectIndicators(t.Context(), st, time.Now())
	if result != "updated" && result != "unchanged" {
		t.Fatalf("%s %+v %+v", result, stats, rev.Discovery)
	}
	st.Current = rev
	f.server.library.state.Store(&st)
	t.Log("families", f.server.libraryStatus().(map[string]any)["families"], "rules", len(rev.Program.Rules), stats, "discovery", rev.Discovery)
	if rev.Discovery == nil || len(rev.Discovery.Sources) < 1 {
		t.Fatal("empty discovery")
	}
}

func TestDiscoveryConsensusAndPartialFailure(t *testing.T) {
	f := newControlFixture(t)
	s := f.server
	revision := strings.Repeat("e", 40)
	serveIndicators(t, f, revision, testCommunity)
	regular := s.library.client.Transport
	const row = `{"tool":"sky-demo","ua":"SkyDemo/1.1","confidence":"high","generation":"hardcoded","first_seen":"2025-01-01","source":"Vendor report","source_url":"https://first.example.org/article"}`
	const mirror = `{"tool":"mirrordemo","ua":"MirrorDemo/1.1","confidence":"high","generation":"hardcoded","first_seen":"2025-01-01","source":"Vendor report","source_url":"https://first.example.org/article"}`
	const split = `{"tool":"splitdemo","ua":"SplitDemo/1.1","confidence":"high","generation":"hardcoded","first_seen":"2025-01-01","source":"Vendor report","source_url":"https://first.example.org/article"}`
	const one = `{"tool":"solodemo","ua":"SoloDemo/1.1","confidence":"high","generation":"hardcoded","first_seen":"2025-01-01","source":"Vendor report","source_url":"https://first.example.org/article"}`
	broken := false
	s.library.client.Transport = libraryTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Scheme != "https" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("request leaked")
		}
		var body string
		switch {
		case r.URL.String() == trackerURL:
			body = `{"meta":{"schema_version":3,"updated":"2025-01-05"},"user_agents":[` + strings.Join([]string{row, mirror, split, one}, ",") + "]}"
		case r.URL.Host == "api.github.com" && r.URL.Path == "/search/repositories":
			body = fmt.Sprintf(`{"items":[{"full_name":"other/agent-detections","owner":{"type":"Organization","login":"other"},"license":{"spdx_id":"MIT"},"stargazers_count":30,"default_branch":"main","created_at":"2024-02-02T00:00:00Z","pushed_at":%q},{"full_name":"../bad/iocs"},{"full_name":"mirror/iocs","fork":true}]}`, time.Now().UTC().Format(time.RFC3339))
		case r.URL.Host == "api.github.com" && r.URL.Path == "/repos/other/agent-detections/git/trees/"+revision:
			body = `{"tree":[{"type":"blob","mode":"120000","path":"data/user-agents.json","size":50},{"type":"blob","mode":"100644","path":"indicators.csv","size":550}]}`
		case r.URL.Host == "raw.githubusercontent.com" && r.URL.Path == "/other/agent-detections/"+revision+"/indicators.csv":
			if broken {
				return nil, io.ErrUnexpectedEOF
			}
			body = strings.Split(testCommunity, "\n")[0] + "\n" +
				"user_agent,skydemo/1.1,high,,,defense,https://vendor.com/data,2025-01-04,,sky-demo\n" +
				"user_agent,mirrordemo/1.1,high,,,defense,https://www.example.org/another,2025-01-04,,mirrordemo\n" +
				"user_agent,splitdemo/1.1,high,,,defense,https://vendor.com/data,2025-01-04,,different\n"
		default:
			return regular.RoundTrip(r)
		}
		return &http.Response{Body: io.NopCloser(strings.NewReader(body)), StatusCode: 200}, nil
	})
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"expected": 0, "action": "configure", "config": libraryConfig{Hours: 12, Discover: true}, "confirm": true}, 200)
	automationRequest(t, f, "POST", libURL, f.admin, map[string]any{"expected": 1, "action": "sync", "confirm": true}, 200)
	st := s.library.state.Load()
	d := st.Current.Discovery
	if d == nil || len(d.Proofs) != 1 || d.Pending != 2 || d.Conflicts != 1 || d.Inspected != 1 {
		t.Fatalf("%+v %+v", st, d)
	}
	p := st.Current.Program
	if result := p.Match("SkyDemo/1.1", "", "", "", nil, nil); len(result) != 1 || result[0] != "agent_feed_ua_sky_demo" {
		t.Fatal(result)
	}
	for _, ua := range []string{"SoloDemo/1.1", "SplitDemo/1.1", "MirrorDemo/1.1"} {
		if len(p.Match(ua, "", "", "", nil, nil)) != 0 {
			t.Fatal("unverified indicator published")
		}
	}
	if err := s.syncIndicators(t.Context(), *st, true); err != nil {
		t.Fatal(err)
	}
	if s.library.state.Load().Outcome != "unchanged" {
		t.Fatal("unnecessary rollback displacement")
	}
	broken = true
	if err := s.syncIndicators(t.Context(), *s.library.state.Load(), true); err != nil {
		t.Fatal(err)
	}
	st = s.library.state.Load()
	if st.Outcome != "unavailable" || st.Current.Program.Hash != p.Hash {
		t.Fatal(st)
	}
}
func TestDiscoveryRejectBadMetadata(t *testing.T) {
	var repo ghRepository
	if err := json.Unmarshal([]byte(`{"full_name":"test/rules","owner":{"login":"test"},"license":{"spdx_id":"MIT"},"default_branch":"main","stargazers_count":7,"created_at":"2025-01-01T00:00:00Z","pushed_at":"2026-12-01T00:00:00Z"}`), &repo); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	if _, ok := repo.publisher(now); !ok {
		t.Fatal("expected eligible")
	}
	for _, name := range []string{"other/rules", "test/../rules", "test/evil?rules", "test/rules:80", "test//rules", "test/rules#fragment", "test/rules%23"} {
		x := repo
		x.Name = name
		if _, ok := x.publisher(now); ok {
			t.Fatal(name)
		}
	}
	for _, fn := range []func(*ghRepository){func(r *ghRepository) { r.Fork = true }, func(r *ghRepository) { r.Archived = true }, func(r *ghRepository) { r.Branch = "../main" }, func(r *ghRepository) { r.Private = true }, func(r *ghRepository) { r.Created = now }, func(r *ghRepository) { r.Stars = 1 }, func(r *ghRepository) { r.License.ID = "" }} {
		x := repo
		fn(&x)
		if _, ok := x.publisher(now); ok {
			t.Fatal("permissive source gate")
		}
	}
	if _, err := agentmark.ReadFeed(agentmark.Descriptor{Path: "data/user-agents.json"}, `{"meta":{"schema_version":4}}`, now); err == nil {
		t.Fatal("invalid schema")
	}
}
