package control

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

// Exercise the actual publication, business admission and heartbeat paths.
// Only committed operations may contribute to the model's next aggregate.
func TestIndustryTransferReceipts(t *testing.T) {
	const (
		production = "production-backlog"
		transit    = "production-lot-transfer"
		quality    = "quality-inspection-plan"
	)
	f := newControlFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "industry")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	rt := sceneRuntime(t, f, dir)
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", X: 25, Y: 160, Services: []string{production, transit, quality}}
	r := f.request(t, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}})
	if r.Code != 200 {
		t.Fatal("release", r.Code)
	}
	heartbeat := func() {
		t.Helper()
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	heartbeat()
	visit := sceneVisitor(t, rt)
	visit(production, "list", nil)
	ws := visit(production, "", map[string]any{"action": "workspace_create"})
	if ws.ResumeCode == "" || !ws.Shared {
		t.Fatal("workspace unavailable")
	}
	create := func() sceneReply {
		t.Helper()
		return visit(production, "", map[string]any{"action": "create", "quantity": 7, "request_id": "produce-seven"})
	}
	initial := create()
	if initial.Record == nil || initial.Record.Quantity != 7 || initial.Replayed {
		t.Fatal("missing production order")
	}
	if duplicate := create(); !duplicate.Replayed || duplicate.Record == nil || duplicate.Record.ID != initial.Record.ID {
		t.Fatal("production order duplicated")
	}
	checkFeedback := func(want [3]int) {
		t.Helper()
		heartbeat()
		var status struct {
			Committed map[string][3]int `json:"committed_hour"`
		}
		w := f.request(t, "GET", "/api/v1/scenes", f.admin, nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Committed["manufacturing"] != want {
			t.Fatalf("confirmed manufacturing activity: got %v, want %v", status.Committed, want)
		}
	}
	checkFeedback([3]int{1, 0, 0})
	advance := func(rec *bizsim.Record, action string, qty int, fields map[string]string) *bizsim.Record {
		t.Helper()
		args := map[string]any{"id": rec.ID, "revision": rec.Revision, "action": action, "request_id": fmt.Sprintf("%s-%s-%d", action, rec.Resource, rec.Revision)}
		if qty != 0 {
			args["quantity"] = qty
		}
		if fields != nil {
			args["fields"] = fields
		}
		res := visit(rec.Resource, "", args)
		if res.Replayed || res.Record == nil || res.Record.Revision != rec.Revision+1 || res.Record.ID != rec.ID {
			t.Fatalf("missing transition %s/%s", rec.Resource, action)
		}
		return res.Record
	}
	linked := func(resource string, source *bizsim.Record) *bizsim.Record {
		t.Helper()
		var found *bizsim.Record
		for _, row := range visit(resource, "list", nil).Records {
			if row.Fields["source_resource"] == source.Resource && row.Fields["source_id"] == source.ID {
				if found != nil || row.Quantity != source.Quantity {
					t.Fatal("duplicate or inconsistent downstream lot")
				}
				found = &row
			}
		}
		return found
	}
	job := advance(initial.Record, "allocate", 0, nil)
	job = advance(job, "stock", 3, nil)
	if linked(transit, job) != nil {
		t.Fatal("partially completed lot reached transport")
	}
	job = advance(job, "stock", 4, nil)
	load := linked(transit, job)
	if job.State != "completed" || load == nil {
		t.Fatal("missing transport instruction")
	}
	for _, action := range []string{"allocate", "depart", "handover"} {
		load = advance(load, action, 0, nil)
	}
	if linked(quality, load) != nil {
		t.Fatal("inspection before handover acceptance")
	}
	load = advance(load, "sign", 0, nil)
	if load.State != "received" {
		t.Fatal("transport not received")
	}

	// A second browser has no inherited authority to see this linked lot.
	visit = sceneVisitor(t, rt)
	if linked(quality, load) != nil {
		t.Fatal("work leaked into a private session")
	}
	if !visit(quality, "", map[string]any{"action": "workspace_open", "resume_code": ws.ResumeCode}).Shared {
		t.Fatal("could not resume inspection")
	}
	inspection := linked(quality, load)
	if inspection == nil {
		t.Fatal("missing linked inspection")
	}
	inspection = advance(inspection, "inspect", 0, map[string]string{"defects": "0"})
	inspection = advance(inspection, "sign", 0, nil)
	if current := linked(quality, load); current == nil || current.ID != inspection.ID || current.State != "released" {
		t.Fatal("release lost its upstream reference")
	}
	if history := visit(quality, "history", nil).History; len(history) != 2 {
		t.Fatal("unexpected inspection writes", len(history))
	}
	checkFeedback([3]int{1, 3, 0})
	checkFeedback([3]int{1, 3, 0})
}

// Stop between a successful admission and its confirmation heartbeat.
// A new local outbox rules out recovery from the sensor state directory.
func TestIndustryCommitRestart(t *testing.T) {
	f := newControlFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, state := filepath.Join(root, "ledger"), filepath.Join(root, "sensor")
	for _, path := range []string{dir, state} {
		if err := privatefile.Mkdir(path); err != nil {
			t.Fatal(err)
		}
	}
	const job = "production-backlog"
	check := func(t *testing.T, want [3]int) {
		t.Helper()
		var info struct {
			Committed map[string][3]int `json:"committed_hour"`
		}
		r := f.request(t, "GET", "/api/v1/scenes", f.admin, nil)
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &info) != nil || info.Committed["manufacturing"] != want {
			t.Fatalf("confirmed activity %v, want %v", info.Committed, want)
		}
	}
	var code string
	if !t.Run("commit-before-heartbeat", func(t *testing.T) {
		rt := openSceneRuntime(t, f, dir, state)
		card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", X: 25, Y: 160, Services: []string{job}}
		r := f.request(t, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}})
		if r.Code != 200 {
			t.Fatal("publish", r.Code)
		}
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		visit := sceneVisitor(t, rt)
		visit(job, "list", nil)
		code = visit(job, "", map[string]any{"action": "workspace_create"}).ResumeCode
		written := visit(job, "", map[string]any{"action": "create", "request_id": "before-stop", "quantity": 4})
		if code == "" || written.Record == nil || written.Replayed {
			t.Fatal("missing initial transaction")
		}
		check(t, [3]int{})
	}) {
		return
	}
	t.Run("confirm-after-reopen", func(t *testing.T) {
		rt := openSceneRuntime(t, f, dir, t.TempDir())
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		check(t, [3]int{1, 0, 0})
		visit := sceneVisitor(t, rt)
		visit(job, "list", nil)
		if !visit(job, "", map[string]any{"action": "workspace_open", "resume_code": code}).Shared {
			t.Fatal("cannot resume workspace")
		}
		replayed := visit(job, "", map[string]any{"action": "create", "request_id": "before-stop", "quantity": 4})
		if !replayed.Replayed || replayed.Record == nil {
			t.Fatal("lost original receipt")
		}
		if err := rt.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		check(t, [3]int{1, 0, 0})
	})
}
