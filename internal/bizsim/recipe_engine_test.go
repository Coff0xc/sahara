package bizsim

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"
)

func recipeTestScene() Scene {
	s := Scene{Version: 3, Seed: 2, StartUnix: 1800000000, TickSeconds: 10, Events: []SceneEvent{
		{Group: "manufacturing", Kind: "surge", Tick: 2, Duration: 1, Percent: 50},
		{Group: "manufacturing", Kind: "slowdown", Tick: 3, Duration: 2, Percent: 50},
	}}
	for _, group := range sceneGroups {
		s.Industries = append(s.Industries, Industry{Group: group, Demand: 80, Capacity: 100})
	}
	return s
}

func TestRecipeMetadataAndDefaults(t *testing.T) {
	scene := recipeTestScene()
	for _, id := range Resources() {
		p, ok := Profile(id)
		if !ok {
			continue
		}
		if p.Resource != id || Canonical(id) != id || p.Name == "" || p.Object == "" || p.Unit == "" || p.Capacity <= 0 || len(p.Steps) < 2 {
			t.Errorf("%s incomplete profile", id)
			continue
		}
		if _, err := json.Marshal(p); err != nil {
			t.Fatal(err)
		}
		if _, ok := p.step(nil, "create"); !ok {
			t.Errorf("%s missing create", id)
		}
		for _, step := range p.Steps {
			if !recipeAction(step.Action) || step.Label == "" || p.States[step.To] == "" || (step.Action == "create") != (step.From == "") ||
				step.From != "" && p.States[step.From] == "" || step.Min < 0 || step.Min > step.Max || step.Max > 1000000 {
				t.Errorf("%s invalid step %+v", id, step)
			}
			seen := map[string]bool{}
			for _, f := range step.Fields {
				if f.Label == "" || !businessToken.MatchString(f.Key) || recipeLabels[f.Key] != "" || seen[f.Key] || f.Min > f.Max {
					t.Errorf("%s invalid field %+v", id, f)
				}
				seen[f.Key] = true
			}
		}
		var w Workspace
		list := Command{Resource: id, Action: "list"}
		for _, s := range []Scene{{}, scene} {
			got := w.Apply(s, time.Unix(scene.StartUnix+40, 0), list)
			if got.Status != 200 || len(got.Records) == 0 || len(got.Records[0].NextActions) == 0 || got.Records[0].Resource != id {
				t.Errorf("%s missing actionable seed for scene %d: %s", id, s.Version, got.Code)
			}
		}
	}
	for _, id := range []string{"factory-production-output", "factory-batch-traceability", "hospitality-housekeeping", "unknown"} {
		if _, ok := Profile(id); ok {
			t.Fatalf("overrode legacy route %s", id)
		}
	}
}

func TestRecipeClockCapacityAndReopen(t *testing.T) {
	const id = "production-backlog"
	p, ok := Profile(id)
	if !ok {
		t.Fatal("missing production profile")
	}
	p.States["planned"] = "mutated"
	p.Steps[0].Max = 0
	again, _ := Profile(id)
	if again.States["planned"] == "mutated" || again.Steps[0].Max == 0 {
		t.Fatal("mutable profile")
	}
	scene := recipeTestScene()
	var w Workspace
	apply := func(tick int64, c Command) Result {
		c.Resource = id
		return w.Apply(scene, time.Unix(scene.StartUnix+tick*10, 0), c)
	}
	list := Command{Action: "list"}
	rows := apply(2, list)
	r := rows.Records[0]
	if r.Fields["demand"] == rows.Records[1].Fields["demand"] || r.Quantity <= rows.Records[1].Quantity {
		t.Fatal("surge did not affect intake")
	}
	assign := Command{ID: r.ID, Revision: 1, Action: "allocate", RequestID: "first"}
	saved := apply(2, assign)
	if saved.Status != 200 || saved.Record.State != "running" {
		t.Fatal(saved)
	}
	saved.Record.Fields["available"] = "0"
	slow := apply(3, list)
	if slow.Records[0].Fields["capacity"] == r.Fields["capacity"] {
		t.Fatal("slowdown did not affect capacity")
	}
	create := apply(3, Command{Action: "create", Quantity: 60, RequestID: "second"})
	if create.Status != 200 {
		t.Fatal(create)
	}
	block := Command{ID: create.Record.ID, Revision: 1, Action: "allocate", RequestID: "blocked"}
	if got := apply(3, block); got.Code != "capacity_exceeded" {
		t.Fatal(got)
	}
	partial := Command{ID: r.ID, Action: "stock", Revision: 2, Quantity: r.Quantity - 1, RequestID: "part"}
	if got := apply(3, partial); got.Status != 200 || got.Record.State != "running" || got.Record.Fields["remaining"] != "1" {
		t.Fatal(got)
	}
	if got := apply(3, block); !got.Replayed || got.Code != "capacity_exceeded" {
		t.Fatal("conflict lost")
	}
	block.RequestID = "resubmit"
	if got := apply(3, block); got.Status != 200 {
		t.Fatal(got)
	}
	raw, err := json.Marshal(w)
	var restored Workspace
	if err != nil || json.Unmarshal(raw, &restored) != nil || !restored.Valid() {
		t.Fatal("invalid restored workspace")
	}
	w = restored
	later := apply(50, list)
	i := slices.IndexFunc(later.Records, func(row Record) bool { return row.ID == r.ID })
	if i < 0 || later.Records[i].Fields["remaining"] != "1" {
		t.Fatal("claimed row rolled out")
	}
	partial.Quantity, partial.Revision, partial.RequestID = 2, 3, "too-much"
	if got := apply(50, partial); got.Status != 400 {
		t.Fatal(got)
	}
	partial.Quantity = 1
	done := apply(50, partial)
	if done.Status != 200 || done.Record.State != "completed" || done.Record.Fields["processed"] != strconv.Itoa(r.Quantity) {
		t.Fatal(done)
	}
	replay := apply(51, partial)
	if !replay.Replayed || !reflect.DeepEqual(replay.Record, done.Record) {
		t.Fatal("unstable receipt")
	}
}

func TestRecipeIsolationAndBudgets(t *testing.T) {
	var w Workspace
	now := time.Unix(1800000000, 0)
	for _, id := range []string{"production-work-cell", "production-backlog"} {
		for n := 0; n < maxBusinessRecords; n++ {
			c := Command{Action: "create", Resource: id, Quantity: 2, RequestID: fmt.Sprintf("%s-%d", id, n)}
			if got := w.Apply(Scene{}, now, c); got.Status != 200 {
				t.Fatal(got)
			}
		}
		if got := w.Apply(Scene{}, now, Command{Action: "create", Resource: id, Quantity: 2, RequestID: "extra"}); got.Code != "record_limit" {
			t.Fatal(got)
		}
	}
	if !w.Valid() {
		t.Fatal("global record budget incorrectly capped at 32")
	}
	for n := 0; n < maxBusinessReceipts-maxBusinessRecords; n++ {
		c := Command{Resource: "production-work-cell", Action: "allocate", ID: "missing", Revision: 1, RequestID: fmt.Sprintf("refused-%d", n)}
		if got := w.Apply(Scene{}, now, c); got.Status != 404 {
			t.Fatal(got)
		}
	}
	c := Command{Resource: "production-work-cell", Action: "allocate", ID: "BIZ-0001", Revision: 1, RequestID: "next"}
	if got := w.Apply(Scene{}, now, c); got.Code != "receipt_limit" {
		t.Fatal(got)
	}
	c.Resource = "production-backlog"
	c.ID = businessID(maxBusinessRecords + 1)
	if got := w.Apply(Scene{}, now, c); got.Status != 200 || !w.Valid() {
		t.Fatal(got)
	}
	c.Resource = "production-work-cell"
	if got := w.Apply(Scene{}, now, c); got.Code != "request_conflict" {
		t.Fatal(got)
	}
}

func TestRecipeSeedRotationAndProgress(t *testing.T) {
	s := recipeTestScene()
	var w Workspace
	// Profiles with no optional material in intake remain usable without
	// any sample text. Only enumerated and numeric facts can vary.
	for _, id := range Resources() {
		p, ok := Profile(id)
		if !ok {
			continue
		}
		first, _ := p.step(nil, "create")
		if len(first.Fields) == 0 {
			continue
		}
		now := time.Unix(s.StartUnix+30, 0)
		list := Command{Resource: id, Action: "list"}
		initial := w.Apply(s, now, list)
		if len(initial.Records) != 4 || !reflect.DeepEqual(initial, w.Apply(s, now, list)) {
			t.Fatalf("%s unstable window", id)
		}
		for _, f := range first.Fields {
			if len(f.Options) < 2 && f.Min == f.Max {
				continue
			}
			if initial.Records[0].Fields[f.Key] == initial.Records[1].Fields[f.Key] {
				t.Errorf("%s constant intake %s", id, f.Key)
			}
		}
	}
	p := Recipe{Steps: []Step{
		{From: "ready", Action: "ship", To: "sent", Partial: true},
		{From: "sent", Action: "sign", To: "done", Partial: true},
	}}
	shipped, received := p.progressKey(p.Steps[0]), p.progressKey(p.Steps[1])
	row := Record{Quantity: 6, State: "sent", Fields: map[string]string{shipped: "6", "processed": "6", "remaining": "0"}}
	p.selectProgress(&row)
	if row.Fields["remaining"] != "6" || row.Fields["processed"] != "0" {
		t.Fatal("previous step leaked into receipt")
	}
	row.Fields[received] = "2"
	p.selectProgress(&row)
	if row.Fields["remaining"] != "4" || row.Fields[shipped] != "6" {
		t.Fatal("independent totals lost")
	}
}
