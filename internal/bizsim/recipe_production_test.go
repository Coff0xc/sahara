package bizsim

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestPlantCatalog(t *testing.T) {
	count := 0
	for _, id := range Resources() {
		info, ok := Resource(id)
		if !ok || !slices.Contains(plantGroups, info.Group) {
			continue
		}
		p, ok := Profile(id)
		if !ok {
			continue
		} // legacy aliases and bespoke workflows
		count++
		t.Run(id, func(t *testing.T) {
			if p.Unit == "" || p.Object == "" || p.SceneGroup != "manufacturing" || p.Resource != id {
				t.Fatalf("missing profile: %+v", p)
			}
			initial, ok := p.step(nil, "create")
			if !ok || initial.Max > p.Capacity || initial.Min != 1 {
				t.Fatal(initial)
			}
			x := supplyExercise{resource: id, scene: supplyScene()}
			x.now = time.Unix(x.scene.StartUnix+60, 0)
			if rows := x.list(t); len(rows) != 2 || rows[0].Quantity > initial.Max {
				t.Fatal(rows)
			}
			// Exercise a complete path with the largest batch. Only follow actions
			// offered by the actual record, and replay each receipt in step().
			intake := map[string]string{}
			for _, field := range initial.Fields {
				intake[field.Key] = field.Options[0]
			}
			r := x.step(t, Record{}, "create", initial.Max, intake, "ok")
			for i := 0; len(r.NextActions) > 0; i++ {
				if i >= 10 {
					t.Fatalf("workflow did not terminate: %+v", r)
				}
				step, ok := p.step(&r, r.NextActions[0])
				if !ok || step.Label == "" || p.States[step.To] == "" {
					t.Fatal(step)
				}
				fields := map[string]string{}
				for _, f := range step.Fields {
					if len(f.Options) > 0 {
						fields[f.Key] = f.Options[0]
					} else {
						fields[f.Key] = strconv.Itoa(f.Min)
					}
				}
				qty := step.Min
				if step.Partial {
					qty = r.Quantity
				}
				r = x.step(t, r, step.Action, qty, fields, "ok")
			}
			if r.Quantity != initial.Max || r.Revision < 3 || slices.Contains(p.Reserved, r.State) || slices.Contains([]string{"cancelled", "voided", "isolated"}, r.State) {
				t.Fatalf("unfinished lot: %+v", r)
			}
			for key := range r.Fields {
				if p.Labels[key] == "" {
					t.Fatalf("unlabelled fact: %s", key)
				}
			}
		})
	}
	if count != 92 {
		t.Fatalf("expected 92 new plant profiles, got %d", count)
	}
	for _, id := range []string{"factory-production-output", "machining-rework", "electronics-repair", "automotive-yard"} {
		if _, ok := Profile(id); ok || !Registered(id) {
			t.Fatalf("changed legacy resource %s", id)
		}
	}
}

func TestPlantReinspection(t *testing.T) {
	x := supplyExercise{resource: "quality-surface"}
	for _, residual := range []string{"0", "1"} {
		r := x.step(t, Record{}, "create", 8, nil, "ok")
		x.step(t, r, "inspect", 0, map[string]string{"defects": "9"}, "invalid_count")
		r = x.step(t, r, "inspect", 0, map[string]string{"defects": "3"}, "ok")
		x.step(t, r, "sign", 0, nil, "state_conflict")
		r = x.step(t, r, "rework", 0, nil, "ok")
		x.step(t, r, "reinspect", 0, map[string]string{"residual": "4"}, "invalid_count")
		r = x.step(t, r, "reinspect", 0, map[string]string{"residual": residual}, "ok")
		if residual == "0" {
			r = x.step(t, r, "sign", 0, nil, "ok")
			if r.State != "released" || r.Fields["accepted"] != "8" {
				t.Fatal(r)
			}
		} else {
			x.step(t, r, "sign", 0, nil, "state_conflict")
			r = x.step(t, r, "exception", 0, nil, "ok")
			if r.State != "isolated" || r.Fields["accepted"] != "7" {
				t.Fatal(r)
			}
		}
	}
}

func TestPlantPackCarryAndCapacity(t *testing.T) {
	x := supplyExercise{resource: "packaging-cartons"}
	r := x.step(t, Record{}, "create", 49, nil, "ok")
	r = x.step(t, r, "allocate", 0, nil, "ok")
	r = x.step(t, r, "stock", 23, nil, "ok")
	r = x.step(t, r, "exception", 0, map[string]string{"hold": "缺料"}, "ok")
	x.step(t, r, "stock", 1, nil, "state_conflict")
	r = x.step(t, r, "resolve", 0, nil, "ok")
	x.step(t, r, "stock", 27, nil, "invalid_quantity")
	r = x.step(t, r, "stock", 26, nil, "ok")
	if r.Fields["full"] != "2" || r.Fields["loose"] != "1" || r.Fields["processed"] != "49" || r.State != "completed" {
		t.Fatal(r)
	}
	x.resource = "factory-agv-fleet"
	a := x.step(t, Record{}, "create", 9, nil, "ok")
	b := x.step(t, Record{}, "create", 4, nil, "ok")
	a = x.step(t, a, "allocate", 0, nil, "ok")
	x.step(t, b, "allocate", 0, nil, "capacity_exceeded")
	a = x.step(t, a, "depart", 0, nil, "ok")
	a = x.step(t, a, "exception", 0, map[string]string{"hold": "接收区满"}, "ok")
	x.step(t, b, "allocate", 0, nil, "capacity_exceeded")
	a = x.step(t, a, "resolve", 0, nil, "ok")
	a = x.step(t, a, "handover", 0, nil, "ok")
	x.step(t, a, "sign", 0, nil, "ok")
	x.step(t, b, "allocate", 0, nil, "ok")
}

func TestPlantBalanceAndSerials(t *testing.T) {
	x := supplyExercise{resource: "process-mass-balance"}
	r := x.step(t, Record{}, "create", 100, nil, "ok")
	x.step(t, r, "inspect", 0, map[string]string{"split_qty": "101"}, "invalid_count")
	r = x.step(t, r, "inspect", 0, map[string]string{"split_qty": "92"}, "ok")
	if r.Fields["balance"] != "8" || r.Fields["share"] != "92.00" {
		t.Fatal(r)
	}
	r = x.step(t, r, "exception", 0, nil, "ok")
	r = x.step(t, r, "reinspect", 0, map[string]string{"split_qty": "95"}, "ok")
	if r.Fields["balance"] != "5" {
		t.Fatal(r)
	}
	x.resource = "process-weighbridge"
	r = x.step(t, Record{}, "create", 900, nil, "ok")
	x.step(t, r, "inspect", 0, map[string]string{"tare": "900"}, "invalid_count")
	r = x.step(t, r, "inspect", 0, map[string]string{"tare": "300"}, "ok")
	if r.Fields["net"] != "600" {
		t.Fatal(r)
	}
	x.resource = "electronics-serial"
	a := x.step(t, Record{}, "create", 5, nil, "ok")
	b := x.step(t, Record{}, "create", 2, nil, "ok")
	a = x.step(t, a, "allocate", 0, map[string]string{"first_serial": "100"}, "ok")
	x.step(t, a, "sign", 0, nil, "ok")
	x.step(t, b, "allocate", 0, map[string]string{"first_serial": "104"}, "serial_conflict")
	x.step(t, b, "allocate", 0, map[string]string{"first_serial": "999999"}, "invalid_range")
	b = x.step(t, b, "allocate", 0, map[string]string{"first_serial": "105"}, "ok")
	if b.Fields["last_serial"] != "106" {
		t.Fatal(b)
	}
}

func TestPlantObservationsAndRepair(t *testing.T) {
	x := supplyExercise{resource: "historian-trend-window"}
	r := x.step(t, Record{}, "create", 2, nil, "ok")
	x.step(t, r, "inspect", 0, map[string]string{"low": "12", "latest": "13", "high": "14"}, "invalid_range")
	r = x.step(t, r, "inspect", 0, map[string]string{"low": "12", "latest": "14", "high": "14"}, "ok")
	if r.Fields["span"] != "2" {
		t.Fatal(r)
	}
	x.resource = "maintenance-repair-tickets"
	r = x.step(t, Record{}, "create", 3, nil, "ok")
	r = x.step(t, r, "assign", 0, map[string]string{"crew": "甲班"}, "ok")
	r = x.step(t, r, "resolve", 0, map[string]string{"minutes": "30"}, "ok")
	r = x.step(t, r, "exception", 0, map[string]string{"reason": "漏检项目"}, "ok")
	r = x.step(t, r, "rework", 0, map[string]string{"crew": "乙班"}, "ok")
	r = x.step(t, r, "resolve", 0, map[string]string{"minutes": "10"}, "ok")
	r = x.step(t, r, "reinspect", 0, nil, "ok")
	if r.Fields["labor"] != "120" || r.Fields["rounds"] != "2" || r.State != "accepted" {
		t.Fatal(r)
	}
}

func TestPlantReviewCapacityAndPasses(t *testing.T) {
	x := supplyExercise{resource: "electronics-stencil"}
	r := x.step(t, Record{}, "create", 10, nil, "ok")
	r = x.step(t, r, "assign", 0, nil, "ok")
	r = x.step(t, r, "inspect", 6, nil, "ok")
	r = x.step(t, r, "exception", 0, map[string]string{"missing": "记录缺失"}, "ok")
	if r.Fields["available"] != "16" || r.Fields["remaining"] != "4" {
		t.Fatal(r)
	}
	r = x.step(t, r, "resolve", 0, nil, "ok")
	r = x.step(t, r, "inspect", 4, nil, "ok")
	if r.State != "review" || r.Fields["available"] != "20" || r.Fields["processed"] != "10" {
		t.Fatal(r)
	}
	x.resource = "electronics-reflow"
	r = x.step(t, Record{}, "create", 48, nil, "ok")
	r = x.step(t, r, "allocate", 0, nil, "ok")
	r = x.step(t, r, "stock", 20, nil, "ok")
	if r.State != "running" || r.Fields["passes"] != "40" {
		t.Fatal(r)
	}
	r = x.step(t, r, "stock", 28, nil, "ok")
	if r.State != "completed" || r.Fields["passes"] != "96" {
		t.Fatal(r)
	}
}
