package bizsim

import (
	"fmt"
	"strconv"
)

func init() {
	for _, resource := range []string{"logistics-shipment-batches", "coldchain-consignment"} {
		Register(resource, reduceFreight)
		RegisterSeed(resource, freightSeeds)
		RegisterView(resource, freightView)
	}
	RegisterAlias("logistics-fleet-dispatch", "logistics-shipment-batches")
	RegisterAlias("logistics-parcel-tracking", "logistics-shipment-batches")
	RegisterAlias("coldchain-trucks", "coldchain-consignment")
	RegisterAlias("coldchain-handover", "coldchain-consignment")
}

// outboundFreight reads only accepted stock movements. The append-only
// journal also holds pre-link shipments, which have cumulative counters
// but no per-dispatch quantity. Never forward the source record or its fields.
func outboundFreight(receipts []businessReceipt) []Record {
	totals := make(map[[2]string]int)
	var loads []Record
	for _, receipt := range receipts {
		r := receipt.Record
		if r == nil || receipt.Action != "ship" || receipt.Status != 200 || receipt.Code != "ok" {
			continue
		}
		if _, ok := productionLines[r.Resource]; !ok {
			continue
		}
		key := [2]string{r.Resource, r.ID}
		total, err := strconv.Atoi(r.Fields["shipped"])
		if err != nil || total <= totals[key] || total > r.Quantity || r.Quantity > 200 {
			continue
		}
		qty := total - totals[key]
		totals[key] = total
		ref := dispatchReference(receipt.Key, r.Resource, r.ID, r.Revision, qty)
		parts := (qty + 59) / 60
		for i := 1; i <= parts; i++ {
			part := newFreight("logistics-shipment-batches", min(qty, 60))
			part.ID = ref + "-" + strconv.Itoa(i)
			part.Resource, part.Revision, part.Tick = "logistics-shipment-batches", 1, receipt.Tick
			part.Fields["dispatch_ref"] = ref
			part.Fields["part"] = fmt.Sprintf("%d/%d", i, parts)
			loads = append(loads, part)
			qty -= part.Quantity
		}
	}
	return loads
}

// Split each demand pulse into consignments that fit the fleet. Arrivals
// consume no truck capacity until explicitly allocated in the workspace.
func freightSeeds(ctx Context) []Record {
	if ctx.Scene.Version == 0 {
		return nil
	}
	var loads []Record
	for tick := ctx.Tick; tick >= max(0, ctx.Tick-3); tick-- {
		p := ctx.Scene.At("logistics", tick)
		left := p.Demand
		for i := 0; left > 0; i++ {
			q := min(left, 60)
			left -= q
			r := newFreight(ctx.Resource, q)
			r.ID = fmt.Sprintf("%s-%d-%d-%d", r.Fields["route"], ctx.Scene.Version, tick, i)
			r.Tick = tick
			r.Fields["scene_version"] = strconv.Itoa(ctx.Scene.Version)
			r.Fields["arrival_tick"] = strconv.FormatInt(tick, 10)
			r.Fields["pulse"] = p.Kind
			r.Fields["backlog"] = strconv.Itoa(p.Backlog)
			// Estimated arrival includes dispatch queue and line-haul time.
			travel := 2 + (ctx.Scene.Seed+tick+int64(i))%3
			eta := tick + travel + int64(p.Backlog/max(1, p.Capacity))
			r.Fields["eta_tick"] = strconv.FormatInt(eta, 10)
			loads = append(loads, r)
		}
	}
	return loads
}

var truckCapacity = map[string]int{"V1": 20, "V2": 40, "V3": 60}

// An exception freezes the load in place. Release only at final receipt
// or confirmed return, including when a different host takes that action.
func freightAvailable(ctx Context) [3]int {
	free := [3]int{truckCapacity["V1"], truckCapacity["V2"], truckCapacity["V3"]}
	for i := range ctx.Records {
		r := &ctx.Records[i]
		vehicle := r.Fields["vehicle"]
		if len(vehicle) != 2 || vehicle[0] != 'V' || vehicle[1] < '1' || vehicle[1] > '3' {
			continue
		}
		slot := vehicle[1] - '1'
		switch r.State {
		case "allocated":
			free[slot] = max(0, free[slot]-r.Quantity)
		case "signed", "returned":
			continue
		default:
			// The manifest closes at first departure, even with spare space.
			free[slot] = 0
		}
	}
	return free
}

func freightView(ctx Context) []Record {
	free := freightAvailable(ctx)
	v1, v2, v3 := strconv.Itoa(free[0]), strconv.Itoa(free[1]), strconv.Itoa(free[2])
	version := strconv.Itoa(ctx.Scene.Version)
	for _, r := range ctx.Records {
		r.Fields["free_v1"], r.Fields["free_v2"], r.Fields["free_v3"] = v1, v2, v3
		if eta, err := strconv.ParseInt(r.Fields["eta_tick"], 10, 64); err == nil {
			switch {
			case r.State == "signed" || r.State == "returned":
				r.Fields["eta_status"] = "closed"
			case r.Fields["scene_version"] != version:
				r.Fields["eta_status"] = "paused"
			case ctx.Tick > eta:
				r.Fields["eta_status"] = "late"
			default:
				r.Fields["eta_status"] = "on_schedule"
			}
		}
	}
	return ctx.Records
}

func newFreight(resource string, quantity int) Record {
	route, unit := "RT-08", "parcel"
	if resource == "coldchain-consignment" {
		route, unit = "CC-12", "chilled_lot"
	}
	return Record{
		Quantity: quantity, State: "queued", NextActions: []string{"allocate"},
		Fields: map[string]string{
			"route": route, "unit": unit, "loaded": "0", "signed": "0", "returned": "0",
		},
	}
}

func reduceFreight(ctx Context, current *Record, cmd Command) (Record, string) {
	if current == nil {
		if cmd.Action != "create" || len(cmd.Fields) != 0 || cmd.Quantity < 1 || cmd.Quantity > 60 {
			return Record{}, "invalid_shipment"
		}
		return newFreight(ctx.Resource, cmd.Quantity), ""
	}
	if cmd.Quantity != 0 && cmd.Action != "sign" {
		return Record{}, "invalid_fields"
	}
	switch cmd.Action {
	case "allocate", "exception", "resolve":
		if len(cmd.Fields) != 1 {
			return Record{}, "invalid_fields"
		}
	default:
		if len(cmd.Fields) != 0 {
			return Record{}, "invalid_fields"
		}
	}

	r := current.clone()
	f := r.Fields
	delete(f, "free_v1")
	delete(f, "free_v2")
	delete(f, "free_v3")
	switch {
	case cmd.Action == "allocate" && r.State == "queued":
		vehicle := cmd.Fields["vehicle"]
		capacity, ok := truckCapacity[vehicle]
		if !ok {
			return Record{}, "invalid_vehicle"
		}
		if freightAvailable(ctx)[vehicle[1]-'1'] < r.Quantity {
			return Record{}, "vehicle_full"
		}
		f["vehicle"], f["capacity"], f["loaded"] = vehicle, strconv.Itoa(capacity), strconv.Itoa(r.Quantity)
		r.State, r.NextActions = "allocated", []string{"depart"}
	case cmd.Action == "depart" && r.State == "allocated":
		r.State, r.NextActions = "in_transit", []string{"handover", "exception"}
	case cmd.Action == "handover" && r.State == "in_transit":
		r.State, r.NextActions = "handed_over", []string{"sign", "exception"}
	case cmd.Action == "sign" && r.State == "handed_over":
		// Quantity zero preserves the original whole-receipt command. A
		// partial receipt keeps the manifest closed and the truck occupied.
		loaded, signed := freightValue(&r, "loaded"), freightValue(&r, "signed")
		if loaded < 1 || signed < 0 || loaded+signed != r.Quantity || cmd.Quantity > loaded {
			return Record{}, "invalid_quantity"
		}
		amount := cmd.Quantity
		if amount == 0 {
			amount = loaded
		}
		f["loaded"], f["signed"] = strconv.Itoa(loaded-amount), strconv.Itoa(signed+amount)
		if amount == loaded {
			r.State, r.NextActions = "signed", []string{}
		}
	case cmd.Action == "exception" && (r.State == "in_transit" || r.State == "handed_over"):
		reason := cmd.Fields["reason"]
		if reason != "delay" && reason != "damage" && reason != "blocked" &&
			!(reason == "temperature" && ctx.Resource == "coldchain-consignment") {
			return Record{}, "invalid_reason"
		}
		delete(f, "decision")
		f["reason"], f["paused_at"] = reason, r.State
		r.State, r.NextActions = "exception", []string{"resolve"}
	case cmd.Action == "resolve" && r.State == "exception":
		switch cmd.Fields["decision"] {
		case "return":
			f["loaded"], f["returned"] = "0", f["loaded"]
			r.State, r.NextActions = "returned", []string{}
		case "resume":
			if f["reason"] == "damage" || f["reason"] == "temperature" {
				return Record{}, "return_required"
			}
			switch f["paused_at"] {
			case "in_transit":
				r.State, r.NextActions = "in_transit", []string{"handover", "exception"}
			case "handed_over":
				r.State, r.NextActions = "handed_over", []string{"sign", "exception"}
			default:
				return Record{}, "invalid_transition"
			}
		default:
			return Record{}, "invalid_decision"
		}
		f["decision"] = cmd.Fields["decision"]
		delete(f, "paused_at")
	default:
		return Record{}, "invalid_transition"
	}
	return r, ""
}
