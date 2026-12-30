package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

// An actual held intake must reach the next plan exactly once. Only the
// provider is local to this test. Keep two outstanding cases in the sample
// window, then correct and verify one before the heartbeat.
func TestManagedSceneReviewFeedback(t *testing.T) {
	const resource = "coldchain-crossdock"
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&request) != nil || len(request.Messages) != 2 {
			t.Error("missing prompt")
			return
		}
		var facts struct {
			Reviews   []*[3]int `json:"review_hour"`
			Committed []*[3]int `json:"committed_hour"`
		}
		data := request.Messages[1].Content
		if json.Unmarshal([]byte(data), &facts) != nil || len(facts.Reviews) != 6 || len(facts.Committed) != 6 || strings.Contains(data, resource) || strings.Contains(data, "交接清单") || strings.Contains(data, "SIM-") {
			t.Error("unexpected data in feedback")
			return
		}
		answer := strings.NewReplacer("[5,1,0", "[2,1,0", "[2,1,2", "[1,1,2").Replace(sceneFixture)
		if calls.Add(1) == 1 {
			if facts.Reviews[1] != nil {
				t.Error("missing evidence treated as a result")
			}
			answer = strings.Replace(answer, "50,60,2,35", "50,60,2,60", 1)
		} else {
			if facts.Reviews[1] == nil || *facts.Reviews[1] != [3]int{1, 2, 1} || facts.Committed[1] == nil || *facts.Committed[1] != [3]int{0, 2, 0} {
				t.Error("incorrect review or total feedback bands")
			}
			answer = strings.Replace(answer, "50,60,2,35", "50,60,1,10", 1)
		}
		writeSceneModelReply(w, answer)
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = provider.URL + "/chat"; c.ReviewModel = "scene-local" })
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "ledger")
	if err = privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	rt := sceneRuntime(t, f, dir)
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", Services: []string{resource}}
	automationRequest(t, f, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}}, 200)
	start := time.Now().Add(-time.Hour)
	if reason, err := f.server.generateScene(t.Context(), 0, uuid.NewString(), 0, start); err != nil || reason != "" {
		t.Fatal(reason, err)
	}
	if err = f.server.setScene(t.Context(), 1, 1, 60, start); err != nil {
		t.Fatal(err)
	}
	if err = rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	visit := sceneVisitor(t, rt)
	// Establish the same session cookie and workspace version as the page
	// before its first state-changing request.
	visit(resource, "list", nil)
	visit(resource, "", map[string]any{"action": "workspace_create"})
	var held []bizsim.Record
	for _, row := range visit(resource, "list", nil).Records {
		if row.State != "intake_review" {
			continue
		}
		cmd := map[string]any{"action": "exception", "id": row.ID, "revision": row.Revision, "fields": map[string]string{"review_issue": "交接清单缺失"}, "request_id": uuid.NewString()}
		got := visit(resource, "", cmd)
		if got.Record == nil || got.Record.State != "intake_hold" || !visit(resource, "", cmd).Replayed {
			t.Fatal("hold or retry failed")
		}
		held = append(held, *got.Record)
		if len(held) == 2 {
			break
		}
	}
	if len(held) != 2 {
		t.Fatal("expected at least two reviews in four slices at sixty percent")
	}
	row := held[0]
	for _, step := range []struct{ action, key, value string }{
		{"resolve", "review_remedy", "补签交接清单"},
		{"inspect", "verified_qty", strconv.Itoa(row.Quantity)},
	} {
		reply := visit(resource, "", map[string]any{"action": step.action, "id": row.ID, "revision": row.Revision, "fields": map[string]string{step.key: step.value}, "request_id": uuid.NewString()})
		if reply.Record == nil {
			t.Fatal(step.action)
		}
		row = *reply.Record
	}
	if err = rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = f.server.refreshScene(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	st := sceneGET(t, f)
	if st.Active == nil || st.Active.Version != 3 || calls.Load() != 2 || st.History[0].ReviewHour["logistics"] != [3]int{1, 2, 1} || st.Active.Industries[1].ReviewPercent != 25 {
		t.Fatalf("review floor absent: %s %v", st.LastAttempt.Reason, st.ReviewHour)
	}
	if err = rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	var old, newRow bool
	for _, r := range visit(resource, "list", nil).Records {
		old = old || r.ID == held[1].ID && r.State == "intake_hold" && r.Fields["band"] == "2至8"
		newRow = newRow || r.Fields["scene_version"] == "3" && r.Fields["band"] == "15至25"
	}
	if !old || !newRow {
		t.Fatal("old hold lost or new intake not applied")
	}
	expired, err := f.server.sceneStatus(t.Context(), time.Now().Add(time.Hour))
	if err != nil || len(expired.ReviewHour) != 0 || expired.History[0].ReviewHour["logistics"] != [3]int{1, 2, 1} {
		t.Fatal("review history or expiration failed")
	}
}
