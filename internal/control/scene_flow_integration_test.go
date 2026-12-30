package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

// Only the model response is synthetic. The center, node registration,
// heartbeat, assigned HTTP routes and SQLite ledger all use their normal paths.
func TestScenePublishedWorkspaceRestart(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		const proposal = `{"seconds":60,"loads":[[55,66,1,20],[50,60,2,25],[30,42,3,10],[35,50,1,20],[70,85,2,15],[40,60,3,20]],"events":[[1,1,0,8,40,0],[2,1,2,8,25,1],[4,1,5,6,15,2]]}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]string{"content": proposal}, "finish_reason": "stop",
		}}})
	}))
	defer model.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = model.URL+"/chat", "preview-local"
	})
	type state struct {
		Revision int
		Active   *bizsim.Scene
		History  []struct{ Scene bizsim.Scene }
	}
	scene := func(t *testing.T, method, suffix string, body any) state {
		t.Helper()
		res := f.request(t, method, "/api/v1/scenes"+suffix, f.admin, body)
		var s state
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &s) != nil {
			t.Fatalf("scene %s%s: %d", method, suffix, res.Code)
		}
		return s
	}
	selectVersion := func(t *testing.T, revision, version int) state {
		t.Helper()
		return scene(t, "PUT", "", map[string]int{"revision": revision, "version": version, "refresh_minutes": 0})
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "ledger")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	const output, quality = "factory-production-output", "factory-quality-inspections"
	var code string
	var batch bizsim.Record
	var version int
	inspect := func() map[string]any {
		return map[string]any{"action": "inspect", "id": batch.ID, "revision": batch.Revision,
			"fields": map[string]string{"defects": "0"}, "request_id": "inspect-01"}
	}
	checkReceipt := func(t *testing.T, rt *sensor.Runtime, want int) {
		t.Helper()
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		var status struct{ Reports map[string]swarm.Report }
		r := f.request(t, "GET", "/api/v1/swarm", f.admin, nil)
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &status) != nil {
			t.Fatal("cannot read node status")
		}
		receipt := status.Reports["edge-01"].Scene
		if receipt == nil || receipt.Revision <= 0 || receipt.Version != want {
			t.Fatalf("missing node confirmation for scene %d", want)
		}
	}
	if !t.Run("publish", func(t *testing.T) {
		rt := sceneRuntime(t, f, dir)
		card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", X: 25, Y: 160, Services: []string{output, quality}}
		res := f.request(t, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}})
		if res.Code != 200 {
			t.Fatal("publish", res.Code)
		}
		preview := scene(t, "POST", "/generate", map[string]any{"revision": 0, "request_id": uuid.NewString()})
		if preview.Active != nil || len(preview.History) != 1 {
			t.Fatal("invalid preview")
		}
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		visit := sceneVisitor(t, rt)
		if len(visit(output, "list", nil).Records) != 0 {
			t.Fatal("preview reached node")
		}
		version = preview.History[0].Scene.Version
		selected := selectVersion(t, preview.Revision, version)
		if selected.Active == nil || selected.Active.Version != version {
			t.Fatal("not activated")
		}
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		created := visit(output, "", map[string]any{"action": "workspace_create"})
		code = created.ResumeCode
		if code == "" || !created.Shared {
			t.Fatal("missing workspace")
		}
		lots := visit(output, "list", nil)
		if len(lots.Records) == 0 || !lots.Simulated {
			t.Fatal("no live production")
		}
		batch = lots.Records[0]
		if batch.Quantity != selected.Active.At("manufacturing", batch.Tick).Completed {
			t.Fatal("production differs from the active scenario")
		}
		checkReceipt(t, rt, version)
		result := visit(quality, "", inspect())
		if result.Record == nil || result.Record.State != "graded" || result.Replayed {
			t.Fatal("inspection failed")
		}
	}) {
		return
	}
	organizationRestart(t, f, f.config)
	saved := scene(t, "GET", "", nil)
	if saved.Active == nil || saved.Active.Version != version {
		t.Fatal("lost active scene")
	}
	t.Run("resume", func(t *testing.T) {
		rt := sceneRuntime(t, f, dir)
		visit := sceneVisitor(t, rt)
		if initial := visit(output, "list", nil); initial.Shared || len(initial.Records) == 0 {
			t.Fatal("unexpected new session or scene not restored")
		}
		if !visit(output, "", map[string]any{"action": "workspace_open", "resume_code": code}).Shared {
			t.Fatal("workspace not restored")
		}
		if replay := visit(quality, "", inspect()); !replay.Replayed || replay.Record == nil || replay.Record.ID != batch.ID {
			t.Fatal("missing original inspection receipt")
		}
		if selectVersion(t, saved.Revision, 0).Active != nil {
			t.Fatal("unexpected active scene")
		}
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		checkReceipt(t, rt, 0)
		records := visit(output, "list", nil).Records
		if len(records) != 1 || records[0].ID != batch.ID || records[0].State != "graded" {
			t.Fatal("stopping must preserve committed work")
		}
		if len(visit(output, "history", nil).History) != 1 {
			t.Fatal("inspection was not exactly once")
		}
		if visit(output, "", map[string]any{"action": "workspace_leave"}).Shared || len(visit(output, "list", nil).Records) != 0 {
			t.Fatal("inactive scene still generates batches")
		}
	})
	if calls.Load() != 1 {
		t.Fatal("unexpected model calls", calls.Load())
	}
}

func sceneRuntime(t *testing.T, f *controlFixture, dir string) *sensor.Runtime {
	t.Helper()
	rt := openSceneRuntime(t, f, dir, t.TempDir())
	done := rt.Start(t.Context())
	t.Cleanup(func() { <-done })
	return rt
}

func openSceneRuntime(t *testing.T, f *controlFixture, dir, state string) *sensor.Runtime {
	hub := httptest.NewServer(f.server.Handler)
	t.Cleanup(hub.Close)
	node, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok {
		t.Fatal("node registration unavailable")
	}
	cfg := config.Defaults()
	cfg.StateDir = state
	cfg.NodeID, cfg.SensorID = node.ID, node.ID+"-http"
	cfg.PersonaSeed, cfg.EvidenceKey = node.PersonaSeed, node.EvidenceKey
	cfg.PrivacyKey, cfg.SensorToken, cfg.ControlURL = strings.Repeat("p", 48), f.node, hub.URL
	cfg.SimFlowEnabled, cfg.SimFlowDir, cfg.SimFlowSite, cfg.SimFlowGeneration = true, dir, "lab-a", "run-1"
	rt, err := sensor.NewHTTP(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	return rt
}

type sceneReply struct {
	bizsim.Result
	Shared     bool   `json:"workspace_shared"`
	Version    string `json:"workspace_version"`
	ResumeCode string `json:"resume_code"`
}

func sceneVisitor(t *testing.T, rt *sensor.Runtime) func(string, string, map[string]any) sceneReply {
	var cookie *http.Cookie
	var version string
	return func(resource, query string, cmd map[string]any) sceneReply {
		t.Helper()
		item, ok := swarm.Lookup(resource)
		if !ok {
			t.Fatal("unknown resource", resource)
		}
		method, path, body := "GET", item.Path, ""
		if cmd != nil {
			cmd["workspace_version"] = version
			b, err := json.Marshal(cmd)
			if err != nil {
				t.Fatal(err)
			}
			method, body = "POST", string(b)
		} else {
			path += "?action=" + query
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, req)
		var reply sceneReply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Version == "" {
			t.Fatalf("%s %s: %d, missing workspace or invalid response", method, path, w.Code)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "business_session" {
				cookie = c
			}
		}
		version = reply.Version
		return reply
	}
}
