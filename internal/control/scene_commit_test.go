package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

// Real node admissions, ledger commits and heartbeats. Only the provider
// response is a fixture. No UI poll or replay can increase confirmed writes.
func TestManagedSceneCommittedFeedback(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var in struct{ Messages []struct{ Content string } }
		var facts struct {
			Committed []*[3]int `json:"committed_hour"`
			Focus     []int     `json:"focus"`
			Recent    [][][]int `json:"recent"`
		}
		if json.Unmarshal(raw, &in) != nil || len(in.Messages) != 2 || json.Unmarshal([]byte(in.Messages[1].Content), &facts) != nil ||
			strings.Contains(string(raw), "private-marker") || strings.Contains(string(raw), "edge-01") || strings.Contains(string(raw), "factory-production-output") {
			t.Error("unexpected model input")
		}
		if len(facts.Committed) != 6 || facts.Committed[0] == nil || *facts.Committed[0] != [3]int{1, 1, 0} || facts.Committed[1] != nil || len(facts.Focus) != 1 || facts.Focus[0] != 1 {
			t.Error("unconfirmed or missing activity")
		}
		if n > 1 && len(facts.Recent) != 6 {
			t.Error("missing prior curve")
		}
		answer := strings.Replace(sceneFixture, "[5,1,0", "[1,1,0", 1)
		if n > 1 {
			answer = strings.Replace(answer, "55,66", "60,70", 1)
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
	const output = "factory-production-output"
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", Services: []string{output, "erp"}}
	automationRequest(t, f, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}}, 200)
	syncNode := func() {
		t.Helper()
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	syncNode()
	visit := sceneVisitor(t, rt)
	visit(output, "list", nil)
	visit(output, "", map[string]any{"action": "workspace_create"})
	cmd := map[string]any{"action": "create", "quantity": 3, "request_id": "private-marker"}
	first := visit(output, "", cmd)
	if first.Record == nil || !visit(output, "", cmd).Replayed {
		t.Fatal("creation or retry failed")
	}
	visit(output, "", map[string]any{"action": "inspect", "id": first.Record.ID, "revision": 1, "fields": map[string]string{"defects": "0"}, "request_id": "inspect-1"})
	syncNode()
	if got := sceneGET(t, f); got.CommittedHour["manufacturing"] != [3]int{1, 1, 0} {
		t.Fatalf("missing confirmed heartbeat %v", got.CommittedHour)
	}
	// Simulate losing the acknowledgement. Include the earlier replay and
	// read evidence as well; all must leave the feedback unchanged.
	rows, err := f.server.Store.DB.Query("SELECT id FROM events WHERE target='simflow'")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil || len(ids) < 4 {
		t.Fatal("missing admissions", err)
	}
	b := swarm.BusinessCommits{Generation: 1, Events: ids}
	hb := heartbeatInput{SensorID: "edge-01-http", BusinessCommits: &b}
	automationRequest(t, f, "POST", "/internal/v1/heartbeat", f.node, hb, 200)
	b.Generation++
	automationRequest(t, f, "POST", "/internal/v1/heartbeat", f.node, hb, 422)
	req := map[string]any{"revision": 0, "request_id": uuid.NewString()}
	automationRequest(t, f, "POST", scenePath+"/generate", f.admin, req, 200)
	preview := sceneGET(t, f)
	if preview.Active != nil || len(preview.History) != 1 || preview.History[0].CommittedHour["manufacturing"] != [3]int{1, 1, 0} {
		t.Fatal("preview omitted sealed feedback")
	}
	// Schedule the first refresh as due without advancing the sensor clock.
	if err := f.server.setScene(t.Context(), 1, 1, 60, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	syncNode()
	if len(visit(output, "list", nil).Records) < 2 {
		t.Fatal("plan not delivered to node")
	}
	if err := f.server.refreshScene(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	next := sceneGET(t, f)
	if calls.Load() != 2 || next.Active == nil || next.Active.Version != 3 || next.History[0].BasedOnVersion != 1 {
		t.Fatal("next cycle was not activated")
	}
	syncNode()
	used := false
	for _, lot := range visit(output, "list", nil).Records {
		if lot.Fields["scene_version"] == "3" && lot.Quantity == next.Active.At("manufacturing", lot.Tick).Completed {
			used = true
		}
	}
	if !used {
		t.Fatal("node did not use the refreshed plan")
	}
	expired, err := f.server.sceneStatus(t.Context(), time.Now().Add(time.Hour))
	if err != nil || len(expired.CommittedHour) != 0 || len(expired.History[0].CommittedHour) != 1 {
		t.Fatal("feedback expiry changed generation history")
	}
}
