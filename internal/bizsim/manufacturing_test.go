package bizsim

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// Drive the registered workflows through the same entry point as simflow.
type supplyExercise struct {
	w        Workspace
	resource string
	scene    Scene
	now      time.Time
	seq      int
}

func (x *supplyExercise) step(t *testing.T, current Record, action string, qty int, fields map[string]string, code string) Record {
	t.Helper()
	x.seq++
	cmd := Command{Resource: x.resource, RequestID: fmt.Sprintf("step-%d", x.seq), Action: action,
		ID: current.ID, Revision: current.Revision, Quantity: qty, Fields: fields}
	got := x.w.Apply(x.scene, x.now, cmd)
	if got.Code != code || !got.Simulated || !x.w.Valid() {
		t.Fatalf("%+v: want %s, got %+v", cmd, code, got)
	}
	if code != "ok" {
		if got.Record != nil || got.Status < 400 {
			t.Fatalf("accepted rejected step: %+v", got)
		}
		return current
	}
	if got.Record == nil || got.Status != 200 {
		t.Fatalf("missing receipt: %+v", got)
	}
	retry := x.w.Apply(x.scene, x.now, cmd)
	if !retry.Replayed || !reflect.DeepEqual(retry.Record, got.Record) {
		t.Fatalf("unstable retry: %+v", retry)
	}
	return *got.Record
}

func (x *supplyExercise) list(t *testing.T) []Record {
	t.Helper()
	got := x.w.Apply(x.scene, x.now, Command{Resource: x.resource, Action: "list"})
	if got.Status != 200 || len(got.Records) == 0 {
		t.Fatalf("list: %+v", got)
	}
	return got.Records
}

func supplyScene() Scene {
	s := Scene{Version: 7, Seed: 33, StartUnix: 1800000000, TickSeconds: 60,
		Events: []SceneEvent{
			{Group: "manufacturing", Kind: "slowdown", Tick: 1, Duration: 2, Percent: 50},
			{Group: "logistics", Kind: "surge", Tick: 2, Duration: 2, Percent: 60, Parent: 1},
		}}
	for _, group := range []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"} {
		s.Industries = append(s.Industries, Industry{Group: group, Demand: 100, Capacity: 80})
	}
	return s
}

func TestProductionGradesAndSplitShipment(t *testing.T) {
	x := supplyExercise{resource: "electronics-boards"}
	x.step(t, Record{}, "create", 201, nil, "invalid_batch")
	r := x.step(t, Record{}, "create", 20, nil, "ok")
	x.resource = "electronics-functional"
	x.step(t, r, "stock", 0, nil, "state_conflict")
	for _, bad := range []string{"-1", "21", "1.0", " 1", "01"} {
		x.step(t, r, "inspect", 0, map[string]string{"defects": bad}, "invalid_defects")
	}
	x.step(t, r, "inspect", 0, map[string]string{"defects": "3", "on_hand": "5"}, "invalid_defects")
	r = x.step(t, r, "inspect", 0, map[string]string{"defects": "3"}, "ok")
	x.resource = "electronics-repair"
	r = x.step(t, r, "rework", 0, nil, "ok")
	x.step(t, r, "reinspect", 0, map[string]string{"recovered": "4"}, "invalid_recovery")
	r = x.step(t, r, "reinspect", 0, map[string]string{"recovered": "2"}, "ok")
	x.resource = "electronics-shipment"
	r = x.step(t, r, "stock", 0, nil, "ok")
	if r.Fields["first_pass"] != "17" || r.Fields["recovered"] != "2" || r.Fields["scrap"] != "1" || r.Fields["on_hand"] != "19" {
		t.Fatalf("unbalanced grades: %+v", r)
	}
	x.step(t, r, "ship", 20, nil, "invalid_shipment")
	part := x.step(t, r, "ship", 9, nil, "ok")
	x.step(t, r, "ship", 9, nil, "revision_conflict")
	if part.Fields["on_hand"] != "10" || part.Fields["free_slots"] != "590" {
		t.Fatal(part)
	}
	r = x.step(t, part, "ship", 10, nil, "ok")
	x.step(t, r, "ship", 1, nil, "state_conflict")
	x.resource = "electronics-boards"
	if got := x.list(t)[0]; got.State != "shipped" || got.Fields["shipped"] != "19" || got.Fields["on_hand"] != "0" {
		t.Fatal(got)
	}
	h := x.w.Apply(Scene{}, time.Time{}, Command{Resource: x.resource, Action: "history"})
	if len(h.History) != 7 || h.History[4].Record.Fields["on_hand"] != "19" {
		t.Fatalf("history: %+v", h)
	}
}

func TestProductionStorageAndScrap(t *testing.T) {
	x := supplyExercise{resource: "automotive-sequence"}
	grade := func(qty int, defects string) Record {
		r := x.step(t, Record{}, "create", qty, nil, "ok")
		return x.step(t, r, "inspect", 0, map[string]string{"defects": defects}, "ok")
	}
	a := x.step(t, grade(200, "0"), "stock", 0, nil, "ok")
	b := grade(41, "0")
	x.resource = "automotive-yard"
	x.step(t, b, "stock", 0, nil, "storage_full")
	x.step(t, a, "ship", 1, nil, "ok")
	x.step(t, b, "stock", 0, nil, "ok")
	for _, row := range x.list(t) {
		if row.Fields["free_slots"] != "0" {
			t.Fatal(row)
		}
	}
	r := x.step(t, grade(3, "3"), "rework", 0, nil, "ok")
	r = x.step(t, r, "reinspect", 0, map[string]string{"recovered": "0"}, "ok")
	if r.State != "scrapped" || r.Fields["scrap"] != "3" || len(r.NextActions) != 0 {
		t.Fatal(r)
	}
}

func TestProductionScenePreservesInspection(t *testing.T) {
	x := supplyExercise{resource: "factory-production-output", scene: supplyScene()}
	x.now = time.Unix(x.scene.StartUnix+60, 0)
	rows := x.list(t)
	if len(rows) != 2 || rows[0].Quantity != 40 || rows[0].Fields["pulse"] != "slowdown" || rows[1].Quantity <= 40 {
		t.Fatal(rows)
	}
	x.resource = "factory-quality-inspections"
	r := x.step(t, rows[0], "inspect", 0, map[string]string{"defects": "5"}, "ok")
	x.resource = "factory-batch-traceability"
	x.now = x.now.Add(24 * time.Hour)
	after := x.list(t)
	if len(after) != 5 || !reflect.DeepEqual(after[4], r) {
		t.Fatal(after)
	}
	x.scene = Scene{}
	if rows := x.list(t); len(rows) != 1 || !reflect.DeepEqual(rows[0], r) {
		t.Fatal(rows)
	}
}
