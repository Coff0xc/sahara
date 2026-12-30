package bizsim

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
)

func plantInput(key, value string) map[string]string { return map[string]string{key: value} }

func TestPlantReclassificationHoldAndRecount(t *testing.T) {
	for _, id := range []string{"quality-nonconforming", "semiconductor-yield", "mining-screens"} {
		t.Run(id, func(t *testing.T) {
			p, _ := Profile(id)
			x := supplyExercise{resource: id}
			r := x.step(t, Record{}, "create", 4, nil, "ok")
			r = x.step(t, r, "inspect", 0, plantInput("split_qty", "2"), "ok")
			moved := x.step(t, r, "handover", 0, plantInput("reclassify", "1"), "ok")
			if moved.Fields["available"] != strconv.Itoa(p.Capacity-4) || moved.Fields["split_qty"] != "3" {
				t.Fatal(moved)
			}
			limit := p.Steps[0].Max
			x.step(t, Record{}, "create", limit, nil, "ok")
			x.step(t, Record{}, "create", limit, nil, "capacity_exceeded")
			x.step(t, Record{}, "create", p.Capacity-limit-4, nil, "ok")
			reload := func() {
				t.Helper()
				data, err := json.Marshal(x.w)
				var restored Workspace
				if err != nil || json.Unmarshal(data, &restored) != nil || !restored.Restore() {
					t.Fatal("cannot resume reclassification")
				}
				x.w = restored
			}
			reload()
			r = x.step(t, moved, "exception", 0, nil, "ok")
			if r.Fields["split_qty"] != "2" || r.Fields["balance"] != "2" || r.Fields["share"] != "50.00" ||
				r.Fields["available"] != "0" || r.Fields["reclassify"] != "" || r.Fields["original_qty"] != "" {
				t.Fatal(r)
			}
			r = x.step(t, r, "reinspect", 0, plantInput("split_qty", "1"), "ok")
			reload()
			for _, row := range x.list(t) {
				if row.ID == r.ID && (row.Fields["original_qty"] != "" || row.Fields["reclassify"] != "") {
					t.Fatal(row)
				}
			}
			x.step(t, Record{}, "create", 1, nil, "capacity_exceeded")
			r = x.step(t, r, "sign", 0, nil, "ok")
			if r.Fields["split_qty"] != "1" || r.Fields["balance"] != "3" || r.Fields["share"] != "25.00" ||
				r.Fields["available"] != "4" || r.Fields["reclassify"] != "" || r.Fields["original_qty"] != "" {
				t.Fatal(r)
			}
			r = x.step(t, Record{}, "create", 4, nil, "ok")
			r = x.step(t, r, "inspect", 0, plantInput("split_qty", "2"), "ok")
			r = x.step(t, r, "handover", 0, plantInput("reclassify", "1"), "ok")
			r = x.step(t, r, "sign", 0, nil, "ok")
			if r.Fields["reclassify"] != "1" || r.Fields["original_qty"] != "2" || r.Fields["split_qty"] != "3" {
				t.Fatal(r)
			}
		})
	}
}

func TestPlantHandoffs(t *testing.T) {
	x := supplyExercise{resource: "production-lot-transfer"}
	begin := func() Record { return x.step(t, Record{}, "create", 10, nil, "ok") }
	advance := func(r Record, action string) Record { return x.step(t, r, action, 0, nil, "ok") }
	r := begin()
	for _, action := range []string{"allocate", "depart", "handover"} {
		r = advance(r, action)
	}
	r = x.step(t, r, "inspect", 4, nil, "ok")
	x.step(t, r, "sign", 0, nil, "state_conflict")
	x.step(t, r, "inspect", 7, nil, "invalid_quantity")
	r = x.step(t, r, "inspect", 6, nil, "ok")
	advance(r, "sign")

	x.resource = "production-backlog"
	r = advance(begin(), "allocate")
	r = x.step(t, r, "stock", 4, nil, "ok")
	r = x.step(t, r, "exception", 0, plantInput("hold", "交班"), "ok")
	r = advance(r, "handover")
	if r.Fields["carried"] != "6" || r.Fields["available"] != "120" {
		t.Fatal(r)
	}
	r = advance(r, "allocate")
	x.step(t, r, "stock", 6, nil, "ok")

	x.resource = "semiconductor-queue"
	a, b, c := begin(), begin(), begin()
	a = x.step(t, a, "assign", 0, plantInput("carrier", "甲盒"), "ok")
	a = advance(a, "allocate")
	a = x.step(t, a, "stock", 9, nil, "ok")
	x.step(t, b, "assign", 0, plantInput("carrier", "甲盒"), "capacity_exceeded")
	advance(b, "allocate")
	x.step(t, c, "allocate", 0, nil, "capacity_exceeded")
	x.step(t, a, "stock", 1, nil, "ok")
	advance(c, "allocate")

	x.resource = "automotive-marriage"
	r = x.step(t, begin(), "assign", 0, plantInput("chassis", "6"), "ok")
	x.step(t, r, "allocate", 0, nil, "state_conflict")
	x.step(t, r, "handover", 0, plantInput("added", "5"), "invalid_count")
	r = x.step(t, r, "handover", 0, plantInput("added", "4"), "ok")
	advance(r, "allocate")

	x.resource = "mining-ore"
	r = advance(begin(), "allocate")
	r = x.step(t, r, "inspect", 0, map[string]string{"wet": "10", "water": "2"}, "ok")
	x.step(t, r, "stock", 10, nil, "invalid_count")
	r = x.step(t, r, "stock", 8, nil, "ok")
	if r.Fields["removed_water"] != "2" || r.Fields["overburden"] != "12.00" {
		t.Fatal(r)
	}
	x.step(t, r, "inspect", 0, map[string]string{"wet": "10", "water": "2"}, "invalid_count")

	x.resource = "quality-release"
	r = x.step(t, begin(), "inspect", 0, plantInput("defects", "2"), "ok")
	r = advance(r, "handover")
	x.step(t, r, "sign", 0, plantInput("withheld_qty", "1"), "invalid_count")
	r = x.step(t, r, "sign", 0, plantInput("withheld_qty", "2"), "ok")
	if r.Fields["released_qty"] != "8" {
		t.Fatal(r)
	}
}

func TestPlantAccountingBoundaries(t *testing.T) {
	for _, id := range []string{"factory-machine-hours", "robotics-arm-runtime", "ics-drive-hours", "factory-tool-life", "factory-plant-efficiency", "maintenance-labor", "textile-loom", "process-weighbridge"} {
		t.Run(id, func(t *testing.T) {
			x := supplyExercise{resource: id}
			r := x.step(t, Record{}, "create", 10, nil, "ok")
			do := func(action, key, value, code string) {
				var f map[string]string
				if key != "" {
					f = plantInput(key, value)
				}
				r = x.step(t, r, action, 0, f, code)
			}
			want := func(key, value string) {
				t.Helper()
				if r.Fields[key] != value {
					t.Fatalf("expected %s=%s: %+v", key, value, r)
				}
			}
			if id == "process-weighbridge" {
				do("inspect", "tare", "6", "ok")
				do("reinspect", "second_gross", "6", "invalid_count")
				do("reinspect", "second_gross", "9", "ok")
				do("sign", "", "", "state_conflict")
				do("resolve", "basis", "复称", "ok")
				want("net", "3")
			} else {
				do("inspect", "used_qty", "6", "ok")
			}
			switch id {
			case "factory-machine-hours", "robotics-arm-runtime":
				do("inspect", "planned_idle", "5", "invalid_count")
				do("inspect", "planned_idle", "2", "ok")
				want("availability", "75.00")
				want("unplanned", "2")
				if id == "robotics-arm-runtime" {
					do("reinspect", "motion_min", "8", "invalid_count")
					do("reinspect", "motion_min", "6", "ok")
				}
			case "ics-drive-hours", "factory-tool-life":
				do("extend", "advance", "5", "invalid_count")
				do("extend", "advance", "4", "ok")
				want("idle_qty", "0")
				do("extend", "advance", "1", "state_conflict")
				if id == "ics-drive-hours" {
					do("sign", "", "", "state_conflict")
					do("handover", "", "", "ok")
				}
			case "factory-plant-efficiency":
				do("assign", "catchup", "5", "invalid_count")
				do("assign", "catchup", "3", "ok")
				do("stock", "made_up", "4", "invalid_count")
				do("stock", "made_up", "2", "ok")
				want("final_output", "8")
				want("carry", "2")
			case "maintenance-labor":
				do("handover", "transfer_hours", "5", "invalid_count")
				do("handover", "transfer_hours", "3", "ok")
				want("corrective", "9")
				want("preventive", "1")
			case "textile-loom":
				other := x.step(t, Record{}, "create", 10, nil, "ok")
				other = x.step(t, other, "inspect", 0, plantInput("used_qty", "8"), "ok")
				do("allocate", "spare_looms", "3", "ok")
				x.step(t, other, "allocate", 0, plantInput("spare_looms", "1"), "capacity_exceeded")
				do("cancel", "", "", "ok")
				x.step(t, other, "allocate", 0, plantInput("spare_looms", "1"), "ok")
				want("covered", "6")
			}
			do("sign", "", "", "ok")
			if len(r.NextActions) > 0 {
				t.Fatal(r)
			}
		})
	}
}

func TestPlantSupplyConsumedOnce(t *testing.T) {
	for _, tc := range []struct {
		source, target string
		quantity       int
	}{
		{"production-kit-issue", "production-work-cell", 3},
		{"packaging-cartons", "packaging-pallets", 49},
		{"semiconductor-probe", "semiconductor-assembly", 3},
	} {
		t.Run(tc.target, func(t *testing.T) {
			x := supplyExercise{resource: tc.target}
			a := x.step(t, Record{}, "create", 2, nil, "ok")
			b := x.step(t, Record{}, "create", 1, nil, "ok")
			x.step(t, a, "assign", 0, nil, "capacity_exceeded")
			x.resource = tc.source
			source := x.step(t, Record{}, "create", tc.quantity, nil, "ok")
			switch tc.source {
			case "production-kit-issue":
				source = x.step(t, source, "inspect", 0, nil, "ok")
				x.step(t, source, "ship", 2, nil, "ok")
			case "packaging-cartons":
				source = x.step(t, source, "allocate", 0, nil, "ok")
				source = x.step(t, source, "stock", 49, nil, "ok")
				x.step(t, source, "handover", 0, plantInput("returned_qty", "1"), "ok")
			case "semiconductor-probe":
				source = x.step(t, source, "inspect", 0, plantInput("split_qty", "1"), "ok")
				source = x.step(t, source, "followup", 0, plantInput("retry_ok", "1"), "ok")
				x.step(t, source, "sign", 0, nil, "ok")
			}
			x.resource = tc.target
			a = x.step(t, a, "assign", 0, nil, "ok")
			x.step(t, b, "assign", 0, nil, "capacity_exceeded")
			x.step(t, a, "cancel", 0, nil, "ok")
			b = x.step(t, b, "assign", 0, nil, "ok")
			b = x.step(t, b, "allocate", 0, nil, "ok")
			x.step(t, b, "stock", 1, nil, "ok")
			data, err := json.Marshal(x.w)
			var restored Workspace
			if err != nil || json.Unmarshal(data, &restored) != nil || !restored.Restore() {
				t.Fatal("workspace restore failed")
			}
			x.w = restored
			c := x.step(t, Record{}, "create", 2, nil, "ok")
			x.step(t, c, "assign", 0, nil, "capacity_exceeded")
			other := supplyExercise{resource: tc.target}
			d := other.step(t, Record{}, "create", 1, nil, "ok")
			other.step(t, d, "assign", 0, nil, "capacity_exceeded")
		})
	}
}

func TestPlantRepairAndSalvage(t *testing.T) {
	x := supplyExercise{resource: "electronics-optical"}
	start := func() Record {
		r := x.step(t, Record{}, "create", 10, nil, "ok")
		return x.step(t, r, "inspect", 0, plantInput("defects", "4"), "ok")
	}
	a, b := start(), start()
	a = x.step(t, a, "rework", 0, nil, "ok")
	x.step(t, b, "rework", 0, nil, "capacity_exceeded")
	a = x.step(t, a, "reinspect", 0, plantInput("residual", "1"), "ok")
	a = x.step(t, a, "rework", 0, nil, "ok")
	x.step(t, a, "reinspect", 0, plantInput("residual", "2"), "invalid_count")
	a = x.step(t, a, "reinspect", 0, plantInput("residual", "1"), "ok")
	if !slices.Equal(a.NextActions, []string{"exception"}) || a.Fields["restored"] != "3" {
		t.Fatal(a)
	}
	x.step(t, b, "rework", 0, nil, "ok")
	x.resource = "packaging-seal"
	r := x.step(t, start(), "allocate", 0, nil, "ok")
	x.step(t, r, "stock", 0, plantInput("accepted_qty", "9"), "invalid_count")
	r = x.step(t, r, "stock", 0, plantInput("accepted_qty", "6"), "ok")
	if r.Fields["scrap_qty"] != "4" || r.Fields["salvaged_qty"] != "6" {
		t.Fatal(r)
	}
	x.resource = "metals-scrap"
	r = x.step(t, Record{}, "create", 10, nil, "ok")
	r = x.step(t, r, "inspect", 0, plantInput("split_qty", "6"), "ok")
	x.step(t, r, "rework", 0, plantInput("recovery_qty", "5"), "invalid_count")
	r = x.step(t, r, "rework", 0, plantInput("recovery_qty", "3"), "ok")
	x.step(t, r, "reinspect", 0, plantInput("rejected_qty", "4"), "invalid_count")
	r = x.step(t, r, "reinspect", 0, plantInput("rejected_qty", "1"), "ok")
	r = x.step(t, r, "sign", 0, nil, "ok")
	if r.Fields["usable"] != "8" || r.Fields["discarded"] != "2" {
		t.Fatal(r)
	}
}

func TestPlantLaneAndLegacyGrades(t *testing.T) {
	x := supplyExercise{resource: "packaging-run"}
	queue := func() Record { return x.step(t, Record{}, "create", 10, plantInput("pack_line", "甲线"), "ok") }
	a, b, c := queue(), queue(), queue()
	a = x.step(t, a, "allocate", 0, nil, "ok")
	b = x.step(t, b, "assign", 0, nil, "ok")
	x.step(t, b, "allocate", 0, nil, "capacity_exceeded")
	x.step(t, a, "stock", 10, nil, "ok")
	x.step(t, c, "allocate", 0, nil, "state_conflict")
	x.step(t, b, "allocate", 0, nil, "ok")
	x.resource = "machining-jobs"
	produce := func() Record {
		r := x.step(t, Record{}, "create", 14, nil, "ok")
		return x.step(t, r, "inspect", 0, plantInput("defects", "3"), "ok")
	}
	a, b = produce(), produce()
	a = x.step(t, a, "rework", 0, nil, "ok")
	x.step(t, b, "rework", 0, nil, "capacity_exceeded")
	a = x.step(t, a, "reinspect", 0, plantInput("recovered", "2"), "ok")
	x.step(t, b, "rework", 0, nil, "ok")
	a = x.step(t, a, "stock", 0, nil, "ok")
	if a.Fields["free_slots"] != "376" || a.Fields["first_stock"] != "11" || a.Fields["repaired_stock"] != "2" {
		t.Fatal(a)
	}
	a = x.step(t, a, "ship", 12, nil, "ok")
	if a.Fields["first_stock"] != "0" || a.Fields["repaired_stock"] != "1" || a.Fields["free_slots"] != "388" {
		t.Fatal(a)
	}
}
