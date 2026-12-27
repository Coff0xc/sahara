package sensor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
)

type policyCacheOfflineTransport struct{}

func (policyCacheOfflineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("synthetic control outage")
}

func newPolicyCacheRuntime(t *testing.T, stateDir, nodeID, sensorID, scenarioHash string) *Runtime {
	t.Helper()
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.StateDir, cfg.NodeID, cfg.SensorID, cfg.EvidenceKey = stateDir, nodeID, sensorID, key
	return &Runtime{Config: cfg, scenarioSHA256: scenarioHash, now: time.Now,
		policy: model.Policy{Version: 1, Mode: "paused"}, policySource: "cold", directives: map[string]Directive{}}
}

func TestPolicyCacheRestartLoadsOnlyConservativeAuthenticatedPolicy(t *testing.T) {
	stateDir := t.TempDir()
	first := newPolicyCacheRuntime(t, stateDir, "node-a", "node-a-http", strings.Repeat("a", 64))
	policy := model.Policy{Version: 7, Mode: "adaptive", ChallengeEnabled: true,
		SamplePercent: 75, NarrativeProfile: "ops-portal"}
	savedAt := time.Now()
	if err := first.persistPolicyCache(policy, savedAt); err != nil {
		t.Fatal(err)
	}
	info, err := privatefile.StatRegular(filepath.Join(stateDir, policyCacheFile))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("cache file permissions=%v err=%v", info, err)
	}

	// Simulate a new process with the same node identity, key and validated scenario.
	second := &Runtime{Config: first.Config, scenarioSHA256: first.scenarioSHA256, now: time.Now,
		policy: model.Policy{Version: 1, Mode: "paused"}, policySource: "cold",
		directives: map[string]Directive{"node-a-http:" + strings.Repeat("b", 24): {SensorID: "node-a-http"}}}
	second.restoreCachedPolicy()
	got, usable := second.Policy()
	if !usable || got.Mode != "observe" || got.ChallengeEnabled || got.NarrativeProfile != "" {
		t.Fatalf("cached policy was not downgraded: %+v usable=%v", got, usable)
	}
	if !second.Paused() || second.Healthy() || second.ControlFresh() || second.PolicySource() != "cache" {
		t.Fatalf("cached state claimed live control service: paused=%v healthy=%v fresh=%v source=%s",
			second.Paused(), second.Healthy(), second.ControlFresh(), second.PolicySource())
	}
	if len(second.directives) != 0 {
		t.Fatalf("cached directives were restored: %+v", second.directives)
	}
	if savedAt.After(time.Now()) {
		t.Fatal("test clock moved backwards")
	}
}

func TestPolicyCacheRejectsTamperAndIdentityMismatches(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*Runtime)
	}{
		{name: "wrong node", mutate: func(value *Runtime) { value.Config.NodeID = "node-b" }},
		{name: "wrong sensor", mutate: func(value *Runtime) { value.Config.SensorID = "node-a-ssh" }},
		{name: "wrong key", mutate: func(value *Runtime) { value.Config.EvidenceKey = strings.Repeat("x", 64) }},
		{name: "wrong scenario", mutate: func(value *Runtime) { value.scenarioSHA256 = strings.Repeat("c", 64) }},
		{name: "tampered mac", mutate: func(value *Runtime) {
			path := filepath.Join(value.Config.StateDir, policyCacheFile)
			raw, err := os.ReadFile(path)
			if err != nil {
				panic(err)
			}
			for index := len(raw) - 1; index >= 0; index-- {
				if raw[index] == '0' {
					raw[index] = '1'
					break
				}
				if raw[index] == '1' {
					raw[index] = '0'
					break
				}
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				panic(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stateDir := t.TempDir()
			writer := newPolicyCacheRuntime(t, stateDir, "node-a", "node-a-http", strings.Repeat("a", 64))
			if err := writer.persistPolicyCache(model.Policy{Version: 2, Mode: "observe"}, time.Now()); err != nil {
				t.Fatal(err)
			}
			reader := &Runtime{Config: writer.Config, scenarioSHA256: writer.scenarioSHA256, now: time.Now,
				policy: model.Policy{Version: 1, Mode: "paused"}, policySource: "cold"}
			test.mutate(reader)
			reader.restoreCachedPolicy()
			if reader.policySource != "cold" || reader.PolicySource() != "cold" {
				t.Fatalf("untrusted cache activated: source=%s", reader.PolicySource())
			}
			if _, usable := reader.Policy(); usable || !reader.Paused() {
				t.Fatal("invalid cache did not fail closed")
			}
		})
	}
}

func TestPolicyCacheExpiryAndPolicyTTLFailClosed(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for _, test := range []struct {
		name      string
		savedAt   time.Time
		expiresAt *float64
	}{
		{name: "cache age", savedAt: now.Add(-policyCacheMaxAge - time.Second)},
		{name: "future timestamp", savedAt: now.Add(time.Second)},
		{name: "policy ttl", savedAt: now, expiresAt: func() *float64 { expired := float64(now.Add(-time.Second).Unix()); return &expired }()},
	} {
		t.Run(test.name, func(t *testing.T) {
			stateDir := t.TempDir()
			writer := newPolicyCacheRuntime(t, stateDir, "node-a", "node-a-http", noScenarioDigest())
			policy := model.Policy{Version: 3, Mode: "observe", ExpiresAt: test.expiresAt}
			if err := writer.persistPolicyCache(policy, test.savedAt); err != nil {
				t.Fatal(err)
			}
			reader := &Runtime{Config: writer.Config, scenarioSHA256: writer.scenarioSHA256, now: func() time.Time { return now },
				policy: model.Policy{Version: 1, Mode: "paused"}, policySource: "cold"}
			reader.restoreCachedPolicy()
			if _, usable := reader.Policy(); usable || !reader.Paused() {
				t.Fatal("expired cache did not fail closed")
			}
		})
	}
}

func TestPolicyCacheRejectsSymlinkStateParent(t *testing.T) {
	root := t.TempDir()
	realState := filepath.Join(root, "real", "node-state")
	writer := newPolicyCacheRuntime(t, realState, "node-a", "node-a-http", noScenarioDigest())
	if err := writer.persistPolicyCache(model.Policy{Version: 1, Mode: "observe"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(root, "real"), alias); err != nil {
		// ERROR_PRIVILEGE_NOT_HELD on Windows without developer mode.
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skip("current Windows account cannot create symbolic links")
		}
		t.Fatal(err)
	}
	reader := &Runtime{Config: writer.Config, scenarioSHA256: writer.scenarioSHA256, now: time.Now,
		policy: model.Policy{Version: 1, Mode: "paused"}, policySource: "cold"}
	reader.Config.StateDir = filepath.Join(alias, "node-state")
	reader.restoreCachedPolicy()
	if reader.policySource != "cold" {
		t.Fatal("cache under a symlinked parent was accepted")
	}
}

func TestCachedPolicyDoesNotBecomeOfflineProtocolResponse(t *testing.T) {
	runtime := replayRuntime(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	runtime.Config.NodeID = "node-a"
	if err := runtime.persistPolicyCache(model.Policy{Version: 4, Mode: "adaptive", ChallengeEnabled: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	runtime.stateMu.Lock()
	runtime.policySource = "cold"
	runtime.seen = time.Time{}
	runtime.cachedPolicyValid = false
	runtime.directives = map[string]Directive{}
	runtime.stateMu.Unlock()
	runtime.restoreCachedPolicy()
	runtime.Client.CloseIdleConnections()
	runtime.Client.Transport = policyCacheOfflineTransport{}
	if err := runtime.Synchronize(context.Background()); err == nil {
		t.Fatal("synthetic outage unexpectedly synchronized")
	}
	health := performRequest(runtime, http.MethodGet, "/_sensor/healthz", nil, "127.0.0.1:9000", nil)
	if health.Code != http.StatusServiceUnavailable || !strings.Contains(health.Body.String(), `"policy_source":"cache"`) ||
		!strings.Contains(health.Body.String(), `"control_fresh":false`) {
		t.Fatalf("cached state was reported as live/healthy: %d %s", health.Code, health.Body.String())
	}
	response := performRequest(runtime, "GET", "/", nil, "198.51.100.10:4000", nil)
	if response.Code != 503 || runtime.ControlFresh() || runtime.Healthy() || !runtime.Paused() {
		t.Fatalf("cached policy produced an offline response or healthy state: code=%d source=%s", response.Code, runtime.PolicySource())
	}
	observation, found, err := runtime.Outbox.Next(context.Background(), "ordinary", time.Now())
	if err != nil || !found || observation.Respond || !observation.Passive {
		t.Fatalf("offline observation overstates response generation: %+v found=%v err=%v", observation, found, err)
	}
}

func TestScenarioBundleBindingUsesValidatedBundleDigest(t *testing.T) {
	stateDir := t.TempDir()
	writer := newPolicyCacheRuntime(t, stateDir, "node-a", "node-a-http", noScenarioDigest())
	writer.now = time.Now
	bundle := testNarrativeBundle(t)
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	writer.scenarioSHA256 = scenarioDigest(raw)
	if err := writer.persistPolicyCache(model.Policy{Version: 8, Mode: "adaptive", ChallengeEnabled: true}, time.Now()); err != nil {
		t.Fatal(err)
	}

	reader := newPolicyCacheRuntime(t, stateDir, "node-a", "node-a-http", noScenarioDigest())
	reader.Config.EvidenceKey = writer.Config.EvidenceKey
	if err := reader.SetScenarioBundle(bundle, "web"); err != nil {
		t.Fatal(err)
	}
	if !reader.cachedPolicyValid || reader.scenarioSHA256 != scenarioDigest(raw) {
		t.Fatalf("validated scenario cache was not loaded: valid=%v digest=%s", reader.cachedPolicyValid, reader.scenarioSHA256)
	}
	otherSpec := bundle.Spec.Clone()
	otherSpec.ID = "orchard-portal-next"
	other, err := scenario.Generate(otherSpec, time.Now().UTC().Truncate(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	otherReader := newPolicyCacheRuntime(t, stateDir, "node-a", "node-a-http", noScenarioDigest())
	otherReader.Config.EvidenceKey = writer.Config.EvidenceKey
	if err := otherReader.SetScenarioBundle(other, "web"); err != nil {
		t.Fatal(err)
	}
	if otherReader.cachedPolicyValid || otherReader.policySource != "cold" {
		t.Fatal("cache was reused for a different validated scenario")
	}
}
