package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

const sceneFixture = `{"seconds":60,"loads":[[55,66,1,20],[50,60,2,35],[30,42,1,15],[35,50,1,15],[70,85,3,30],[40,60,2,20]],"events":[[5,1,0,8,40,0],[2,1,2,8,25,1],[4,1,5,6,15,2]]}`
const scenePath = "/api/v1/scenes"

func writeSceneModelReply(w http.ResponseWriter, reply string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}, "finish_reason": "stop"}}, "usage": map[string]int{"prompt_tokens": 300, "completion_tokens": 120, "total_tokens": 420}})
}

func sceneGET(t *testing.T, f *controlFixture) sceneStatus {
	t.Helper()
	var status sceneStatus
	if err := json.Unmarshal(automationRequest(t, f, "GET", scenePath, f.admin, nil, 200), &status); err != nil {
		t.Fatal(err)
	}
	return status
}

func TestManagedSceneRefresh(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var in struct{ Messages []struct{ Content string } }
		if json.Unmarshal(raw, &in) != nil || len(in.Messages) != 2 {
			t.Error("invalid request")
			return
		}
		for _, bad := range []string{"edge-01", "request_id", "finance-reconciliation", "operator:", "legacy:admin", "private-marker"} {
			if strings.Contains(string(raw), bad) {
				t.Error("unexpected private field")
			}
		}
		var facts struct {
			Deployed []int
			Prior    [][]int
			Recent   [][][]int
			Observed []*[3]int `json:"observed_hour"`
		}
		if json.Unmarshal([]byte(in.Messages[1].Content), &facts) != nil || len(facts.Deployed) != 6 || facts.Deployed[4] != 1 {
			t.Error("missing deployment counts")
		}
		n := calls.Add(1)
		if len(facts.Observed) != 6 || facts.Observed[0] != nil || n == 1 && (facts.Observed[1] == nil || *facts.Observed[1] != [3]int{1, 2, 1}) || n > 1 && facts.Observed[1] != nil {
			t.Error("wrong frequency bands, missing data or time window")
		}
		if n > 1 && (len(facts.Prior) != 6 || len(facts.Recent) != 6 || len(facts.Recent[4]) != 4 || facts.Recent[4][0][2] == 0) {
			t.Error("missing prior outcomes")
		}
		switch n {
		case 1:
			writeSceneModelReply(w, sceneFixture)
		case 2:
			writeSceneModelReply(w, strings.Replace(sceneFixture, "25,1", "25,2", 1))
		default:
			writeSceneModelReply(w, strings.Replace(sceneFixture, "70,85", "75,90", 1))
		}
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = provider.URL + "/chat"; c.ReviewModel = "scene-local" })
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	gen := map[string]any{"revision": 0, "request_id": uuid.NewString()}
	selectPlan := map[string]int{"revision": 1, "version": 1, "refresh_minutes": 60}
	automationRequest(t, f, "GET", scenePath, analyst, nil, 403)
	automationRequest(t, f, "PUT", scenePath, analyst, selectPlan, 403)
	automationRequest(t, f, "POST", scenePath+"/generate", analyst, gen, 403)
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, map[string]any{"request_id": uuid.NewString()}, 422)
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", Services: []string{"finance-reconciliation"}}
	automationRequest(t, f, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}}, 200)
	for _, sample := range []struct {
		action, group string
		status        int
		replay        bool
	}{
		{"list", "logistics", 200, false}, {"create", "logistics", 200, false}, {"ship", "logistics", 200, false},
		{"ship", "logistics", 409, false}, {"create", "logistics", 200, true}, {"list", "private-marker", 200, false},
	} {
		id := insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
		data, _ := json.Marshal(map[string]any{"simflow": map[string]any{"kind": "business", "group": sample.group, "entry": "http", "action": sample.action, "status": sample.status, "replayed": sample.replay}, "other": "private-marker"})
		if _, err := f.server.Store.DB.Exec("UPDATE events SET created=?,target='simflow',response=? WHERE id=?", time.Now().Add(-time.Minute).Unix(), string(data), id); err != nil {
			t.Fatal(err)
		}
	}
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, gen, 200)
	v := sceneGET(t, f)
	if v.Active != nil || v.Revision != 1 || v.DistributionRevision != 0 || len(v.History) != 1 || v.LastAttempt.Reason != "accepted" || v.DailyUsed != 1 || !v.LastAttempt.Reserved || v.LastAttempt.Usage == nil {
		t.Fatal("invalid preview")
	}
	assertStructuredModelAudit(t, f, 1, 1, 0, "scene_generate", "success", "accepted")
	impact := scenePath + "?view=impact&version=1&base=0&tick=13&resource=coldchain-crossdock"
	automationRequest(t, f, "GET", impact, analyst, nil, 403)
	automationRequest(t, f, "GET", impact+"&tick=0", f.admin, nil, 400)
	automationRequest(t, f, "GET", strings.Replace(impact, "version=1", "version=9", 1), f.admin, nil, 404)
	var diff struct{ Base, Candidate sceneSample }
	raw := automationRequest(t, f, "GET", impact, f.admin, nil, 200)
	if json.Unmarshal(raw, &diff) != nil || diff.Base.Version != 0 || diff.Base.Review || diff.Candidate.Version != 1 || diff.Candidate.Variant != 2 || diff.Candidate.ReviewPercent != 35 || diff.Candidate.State == "" || len(diff.Candidate.Preferences) == 0 || diff.Candidate.Preferences[0].Value != "2至8" || calls.Load() != 1 {
		t.Fatalf("invalid scene comparison %s", raw)
	}
	gen["revision"] = 1
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, gen, 409)
	automationRequest(t, f, "PUT", scenePath, f.admin, selectPlan, 200)
	automationRequest(t, f, "PUT", scenePath, f.admin, selectPlan, 409)
	active := sceneGET(t, f)
	if active.Active == nil || active.Active.Version != 1 || len(active.Pulses) != 6 || active.DistributionRevision != 2 || active.NextRefreshAt == 0 {
		t.Fatal("activation failed")
	}
	tick := func(due int64) {
		t.Helper()
		if err := f.server.refreshScene(t.Context(), time.Unix(due, 0)); err != nil {
			t.Fatal(err)
		}
	}
	tick(active.NextRefreshAt - 1)
	// Simulate reopening this site with a policy that excludes scenes.
	f.server.Config.EnterprisePolicyFile = "policy-enabled"
	tick(active.NextRefreshAt)
	withdrawn, revision, err := f.server.distributedScene(t.Context())
	if err != nil || withdrawn.Version != 0 || revision <= active.DistributionRevision {
		t.Fatal("site policy did not withdraw the existing scene")
	}
	f.server.Config.EnterprisePolicyFile = ""
	if calls.Load() != 1 {
		t.Fatal("read, early refresh or policy-excluded refresh charged")
	}
	tick(active.NextRefreshAt)
	failed := sceneGET(t, f)
	if !failed.UsingPrevious || failed.Active == nil || failed.Active.Version != 1 || failed.Revision != 2 || failed.LastAttempt.Reason != "invalid_response" || failed.NextRefreshAt <= active.NextRefreshAt {
		t.Fatal("failed refresh replaced active scene")
	}
	tick(failed.NextRefreshAt)
	tick(failed.NextRefreshAt)
	next := sceneGET(t, f)
	if next.Active == nil || next.Active.Version != 3 || next.History[0].BasedOnVersion != 1 || !next.LastAttempt.Automatic || next.UsingPrevious || next.DistributionRevision != 3 || next.DailyUsed != 3 || calls.Load() != 3 {
		t.Fatal("unexpected refresh outcome")
	}
	automationRequest(t, f, "PUT", scenePath, f.admin, map[string]int{"revision": 3, "version": 1}, 200)
	if rollback := sceneGET(t, f); rollback.Active == nil || rollback.Active.Version != 1 || rollback.NextRefreshAt != 0 || rollback.DistributionRevision <= next.DistributionRevision {
		t.Fatal("rollback failed")
	}
}

func TestManagedSceneStopDuringGeneration(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		writeSceneModelReply(w, sceneFixture)
	}))
	defer provider.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = provider.URL + "/chat"; c.ReviewModel = "scene-local" })
	gen := map[string]any{"revision": 0, "request_id": uuid.NewString()}
	done := make(chan int, 1)
	go func() { done <- f.request(t, "POST", scenePath+"/generate", f.admin, gen).Code }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model not called")
	}
	if !sceneGET(t, f).Busy {
		t.Fatal("generation not visible")
	}
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, gen, 429)
	automationRequest(t, f, "PUT", scenePath, f.admin, map[string]int{"revision": 0, "version": 0}, 200)
	unblock()
	if <-done != 409 {
		t.Fatal("stale generation committed")
	}
	if got := sceneGET(t, f); got.Active != nil || len(got.History) != 0 || got.DailyUsed != 1 {
		t.Fatal("late result replaced stopped state")
	}
}

func TestManagedSceneUnconfiguredAndTimeout(t *testing.T) {
	gen := map[string]any{"revision": 0, "request_id": uuid.NewString()}
	f := newControlFixture(t)
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, gen, 503)
	if got := sceneGET(t, f); got.Configured || got.LastAttempt.Reason != "model_unconfigured" || got.DailyUsed != 0 {
		t.Fatal("missing configuration misreported")
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(150 * time.Millisecond) }))
	defer provider.Close()
	f = newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL = provider.URL + "/chat"
		c.ReviewModel = "scene-local"
		c.ReviewTimeout = 30 * time.Millisecond
	})
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, gen, 504)
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, gen, 409)
	if got := sceneGET(t, f); got.Active != nil || got.LastAttempt.Reason != "timeout" || got.DailyUsed != 1 || len(got.History) != 0 {
		t.Fatal("timeout recharged or activated")
	}
}
