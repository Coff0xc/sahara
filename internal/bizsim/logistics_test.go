package bizsim

import (
	"reflect"
	"testing"
	"time"
)

func TestFreightCapacityAndDamage(t *testing.T) {
	x := supplyExercise{resource: "logistics-shipment-batches"}
	x.step(t, Record{}, "create", 61, nil, "invalid_shipment")
	v := map[string]string{"vehicle": "V1"}
	a := x.step(t, Record{}, "create", 12, nil, "ok")
	b := x.step(t, Record{}, "create", 8, nil, "ok")
	c := x.step(t, Record{}, "create", 1, nil, "ok")
	x.resource = "logistics-fleet-dispatch"
	x.step(t, a, "allocate", 0, map[string]string{"vehicle": "V4"}, "invalid_vehicle")
	x.step(t, a, "allocate", 0, map[string]string{"vehicle": "V1", "capacity": "99"}, "invalid_fields")
	a = x.step(t, a, "allocate", 0, v, "ok")
	x.step(t, b, "allocate", 0, v, "ok")
	x.step(t, c, "allocate", 0, v, "vehicle_full")
	a = x.step(t, a, "depart", 0, nil, "ok")
	// V2 has 39 empty slots, but it has already left.
	d := x.step(t, Record{}, "create", 1, nil, "ok")
	d = x.step(t, d, "allocate", 0, map[string]string{"vehicle": "V2"}, "ok")
	x.step(t, d, "depart", 0, nil, "ok")
	x.step(t, c, "allocate", 0, map[string]string{"vehicle": "V2"}, "vehicle_full")
	x.resource = "logistics-parcel-tracking"
	x.step(t, a, "sign", 0, nil, "state_conflict")
	a = x.step(t, a, "exception", 0, map[string]string{"reason": "damage"}, "ok")
	x.step(t, a, "resolve", 0, map[string]string{"decision": "resume"}, "return_required")
	x.step(t, c, "allocate", 0, v, "vehicle_full")
	a = x.step(t, a, "resolve", 0, map[string]string{"decision": "return"}, "ok")
	if a.Fields["returned"] != "12" || a.Fields["loaded"] != "0" || a.Fields["signed"] != "0" || a.State != "returned" {
		t.Fatal(a)
	}
	x.step(t, a, "sign", 0, nil, "state_conflict")
	x.step(t, c, "allocate", 0, v, "ok")
	for _, row := range x.list(t) {
		if row.Fields["free_v1"] != "11" || row.Fields["free_v2"] != "0" || row.Fields["free_v3"] != "60" {
			t.Fatal(row)
		}
	}
}

func TestFreightHandoverResume(t *testing.T) {
	x := supplyExercise{resource: "coldchain-consignment"}
	r := x.step(t, Record{}, "create", 60, nil, "ok")
	x.resource = "coldchain-trucks"
	x.step(t, r, "allocate", 0, map[string]string{"vehicle": "V2"}, "vehicle_full")
	r = x.step(t, r, "allocate", 0, map[string]string{"vehicle": "V3"}, "ok")
	r = x.step(t, r, "depart", 0, nil, "ok")
	x.resource = "coldchain-handover"
	for _, action := range []string{"handover", "sign"} {
		r = x.step(t, r, "exception", 0, map[string]string{"reason": "delay"}, "ok")
		x.step(t, r, action, 0, nil, "state_conflict")
		x.step(t, r, "resolve", 0, map[string]string{"decision": "skip"}, "invalid_decision")
		r = x.step(t, r, "resolve", 0, map[string]string{"decision": "resume"}, "ok")
		if r.Fields["free_v3"] != "0" || r.Fields["loaded"] != "60" {
			t.Fatal(r)
		}
		r = x.step(t, r, action, 0, nil, "ok")
	}
	if r.State != "signed" || r.Fields["loaded"] != "0" || r.Fields["signed"] != "60" || r.Fields["free_v3"] != "60" {
		t.Fatal(r)
	}
	x.step(t, r, "sign", 0, nil, "state_conflict")
}

func TestFreightSceneDemandAndDurableLoad(t *testing.T) {
	x := supplyExercise{resource: "logistics-fleet-dispatch", scene: supplyScene()}
	x.now = time.Unix(x.scene.StartUnix+120, 0)
	rows := x.list(t)
	other := supplyExercise{resource: "logistics-shipment-batches", scene: x.scene, now: x.now}
	if !reflect.DeepEqual(rows, other.list(t)) {
		t.Fatal("inconsistent scene in second workspace")
	}
	var total int
	for _, row := range rows {
		if row.Tick == 2 {
			if row.Quantity > 60 || row.Fields["pulse"] != "surge" || row.Fields["eta_tick"] == "" {
				t.Fatal(row)
			}
			total += row.Quantity
		}
	}
	if total != x.scene.At("logistics", 2).Demand || total <= 100 {
		t.Fatalf("unexpected intake %d", total)
	}
	r := x.step(t, rows[0], "allocate", 0, map[string]string{"vehicle": "V3"}, "ok")
	x.now = x.now.Add(24 * time.Hour)
	next := x.list(t)
	if len(next) > 13 {
		t.Fatal("unbounded projection")
	}
	count := 0
	for _, row := range next {
		if row.Fields["free_v3"] != "0" {
			t.Fatal(row)
		}
		if row.ID == r.ID {
			count++
			if row.Fields["eta_status"] != "late" || row.State != r.State || row.Revision != r.Revision || row.Fields["loaded"] != r.Fields["loaded"] {
				t.Fatal(row)
			}
		}
	}
	if count != 1 {
		t.Fatalf("allocated consignment appears %d times", count)
	}
	x.scene.Version++
	for _, row := range x.list(t) {
		if row.ID == r.ID {
			if row.Fields["eta_status"] != "paused" {
				t.Fatal("old ETA evaluated against a new clock")
			}
			return
		}
	}
	t.Fatal("allocated consignment lost on scene change")
}
