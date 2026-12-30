package bizsim

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestFreightFromCommittedShipments(t *testing.T) {
	x := supplyExercise{resource: "factory-production-output"}
	batch := x.step(t, Record{}, "create", 200, nil, "ok")
	batch = x.step(t, batch, "inspect", 0, map[string]string{"defects": "0"}, "ok")
	batch = x.step(t, batch, "stock", 0, nil, "ok")
	list := Command{Resource: "logistics-shipment-batches", Action: "list"}
	// The Book and Ledger preview on a detached workspace. Discarding a
	// successful preview must not make any load visible in the original.
	preview := x
	preview.step(t, batch, "ship", 200, nil, "ok")
	x.step(t, batch, "ship", 201, nil, "invalid_shipment")
	if got := x.w.Apply(Scene{}, x.now, list); got.Status != 200 || len(got.Records) != 0 {
		t.Fatalf("uncommitted transfer: %+v", got)
	}
	first := x.step(t, batch, "ship", 125, nil, "ok")
	x.step(t, batch, "ship", 125, nil, "revision_conflict")
	x.resource = "factory-batch-traceability"
	second := x.step(t, first, "ship", 75, nil, "ok")
	a, b := first.Fields["dispatch_ref"], second.Fields["dispatch_ref"]
	if a == "" || b == "" || a == b || first.Fields["ship_qty"] != "125" || second.Fields["ship_qty"] != "75" {
		t.Fatalf("missing dispatch references: %+v %+v", first, second)
	}
	x.resource = "logistics-fleet-dispatch"
	rows := x.list(t)
	if len(rows) != 5 {
		t.Fatal(rows)
	}
	total := map[string]int{}
	for _, r := range rows {
		if r.Quantity < 1 || r.Quantity > 60 || r.State != "queued" || r.Revision != 1 || r.Fields["part"] == "" {
			t.Fatal(r)
		}
		for field := range r.Fields {
			switch field {
			case "dispatch_ref", "part", "unit", "route", "loaded", "signed", "returned", "free_v1", "free_v2", "free_v3":
			default:
				t.Fatalf("unexpected projection field %q", field)
			}
		}
		total[r.Fields["dispatch_ref"]] += r.Quantity
	}
	if total[a] != 125 || total[b] != 75 {
		t.Fatal(total)
	}
	if got := x.w.Apply(Scene{}, x.now, Command{Resource: "coldchain-trucks", Action: "list"}); got.Status != 200 || len(got.Records) != 0 {
		t.Fatal("transfer appeared in another fleet")
	}
	other := supplyExercise{resource: x.resource}
	vehicle := map[string]string{"vehicle": "V3"}
	other.step(t, rows[0], "allocate", 0, vehicle, "record_not_found")
	for _, r := range rows {
		r = x.step(t, r, "allocate", 0, vehicle, "ok")
		r = x.step(t, r, "depart", 0, nil, "ok")
		r = x.step(t, r, "handover", 0, nil, "ok")
		x.step(t, r, "sign", 0, nil, "ok")
	}
	data, err := json.Marshal(x.w)
	var restored Workspace
	if err != nil || json.Unmarshal(data, &restored) != nil || !restored.Valid() {
		t.Fatal("invalid restored workspace")
	}
	got := restored.Apply(Scene{}, x.now, list)
	signed := 0
	for _, r := range got.Records {
		if r.State != "signed" || r.Fields["loaded"] != "0" {
			t.Fatal(r)
		}
		signed += r.Quantity
	}
	if got.Status != 200 || len(got.Records) != 5 || signed != 200 {
		t.Fatalf("transfer duplicated or missing: %+v", got)
	}
	history := restored.Apply(Scene{}, x.now, Command{Resource: list.Resource, Action: "history"})
	if len(history.History) != 20 {
		t.Fatal("source events exposed or logistics history lost")
	}
}

func TestFreightLegacyShipments(t *testing.T) {
	x := supplyExercise{resource: "machining-jobs"}
	r := x.step(t, Record{}, "create", 80, nil, "ok")
	r = x.step(t, r, "inspect", 0, map[string]string{"defects": "0"}, "ok")
	r = x.step(t, r, "stock", 0, nil, "ok")
	r = x.step(t, r, "ship", 20, nil, "ok")
	x.step(t, r, "ship", 60, nil, "ok")
	for _, receipt := range x.w.Receipts {
		if receipt.Action == "ship" {
			delete(receipt.Record.Fields, "dispatch_ref")
			delete(receipt.Record.Fields, "ship_qty")
		}
	}
	x.resource = "logistics-parcel-tracking"
	rows := x.list(t)
	if !x.w.Valid() || len(rows) != 2 || rows[0].Quantity != 20 || rows[1].Quantity != 60 ||
		!reflect.DeepEqual(rows, x.list(t)) {
		t.Fatal(rows)
	}
}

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
