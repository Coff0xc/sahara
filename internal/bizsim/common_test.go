package bizsim

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestBusinessRegistryAndInput(t *testing.T) {
	resources := Resources()
	if len(resources) == 0 || !slices.IsSorted(resources) {
		t.Fatal("no sorted workflow registry")
	}
	for _, name := range resources {
		if !Registered(name) || reducers[Canonical(name)] == nil {
			t.Fatalf("unbound alias %s", name)
		}
	}
	const resource = "factory-production-output"
	var w Workspace
	now := time.Unix(1800000000, 0)
	for _, bad := range []Command{
		{Resource: "unknown", Action: "list"},
		{Resource: resource, Action: "list", Quantity: 1},
		{Resource: resource, Action: "history", RequestID: "read"},
		{Resource: resource, Action: "create", Quantity: 1},
		{Resource: resource, Action: "create", ID: "BIZ-0001", Quantity: 1, RequestID: "id"},
		{Resource: resource, Action: "create", Revision: 1, Quantity: 1, RequestID: "id"},
		{Resource: resource, Action: "inspect", ID: "BIZ-0001", RequestID: "id"},
		{Resource: resource, Action: "create", Quantity: 1, RequestID: "id", Fields: map[string]string{"state": "shipped"}},
	} {
		if got := w.Apply(Scene{}, now, bad); got.Status != 400 || !w.Empty() {
			t.Fatalf("accepted %+v: %+v", bad, got)
		}
	}
	list := Command{Resource: resource, Action: "list"}
	for _, invalid := range []Scene{{Seed: 3}, {Version: 1}, {Events: []SceneEvent{{Group: "unknown"}}}} {
		if got := w.Apply(invalid, now, list); got.Code != "invalid_scene" || !w.Empty() {
			t.Fatal(got)
		}
	}
	for i := 0; i < maxBusinessRecords; i++ {
		c := Command{Resource: resource, Action: "create", Quantity: 1, RequestID: fmt.Sprint(i)}
		if got := w.Apply(Scene{}, now, c); got.Status != 200 || got.Record.ID != businessID(i+1) {
			t.Fatal(got)
		}
	}
	overflow := Command{Resource: resource, Action: "create", Quantity: 1, RequestID: "extra"}
	if got := w.Apply(Scene{}, now, overflow); got.Code != "record_limit" {
		t.Fatal(got)
	}
	inspect := Command{Resource: resource, Action: "inspect", ID: "BIZ-0001", Revision: 1, RequestID: "extra", Fields: map[string]string{"defects": "0"}}
	if got := w.Apply(Scene{}, now, inspect); got.Status != 200 || !w.Valid() {
		t.Fatal(got)
	}
	if got := w.Apply(Scene{}, now, Command{Resource: "machining-jobs", Action: "list"}); len(got.Records) != 0 {
		t.Fatal("unrelated resource shared state")
	}
}

func TestBusinessClockAndProjectionLimits(t *testing.T) {
	scene := Scene{Version: 2147483647, Seed: 2147483647, StartUnix: 1577836800, TickSeconds: 10,
		Events: []SceneEvent{{Group: "logistics", Kind: "surge", Tick: 0, Duration: 24, Percent: 60}}}
	for _, group := range []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"} {
		scene.Industries = append(scene.Industries, Industry{Group: group, Demand: 100, Capacity: 50})
	}
	var w Workspace
	now := time.Unix(4102444800, 0)
	for _, resource := range Resources() {
		r := w.Apply(scene, now, Command{Resource: resource, Action: "list"})
		if r.Status != 200 || r.Tick != scene.Tick(now) || len(r.Records) > maxBusinessSeeds {
			t.Fatalf("%s: %+v", resource, r)
		}
		for _, row := range r.Records {
			if row.Tick > r.Tick || row.Resource != Canonical(resource) || row.Revision < 1 {
				t.Fatal(row)
			}
		}
	}
	previous := scene
	advance := Command{Resource: "factory-production-output", Action: "history"}
	scene.Version = 2
	if r := w.Apply(scene, time.Unix(scene.StartUnix+10, 0), advance); r.Tick != 1 {
		t.Fatal(r)
	}
	if r := w.Apply(previous, time.Unix(previous.StartUnix, 0), advance); r.Tick != previous.Tick(now) {
		t.Fatal("clock moved backwards")
	}
	if !w.Valid() || len(w.Receipts) != 0 {
		t.Fatal("synthetic arrivals spent receipts")
	}
}
