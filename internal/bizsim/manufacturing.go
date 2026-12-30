package bizsim

import (
	"fmt"
	"strconv"
)

type productionLine struct {
	product string
	line    string
	slots   int
}

var productionLines = map[string]productionLine{
	"factory-production-output": {"motor", "L02", 500},
	"machining-jobs":            {"shaft", "CN4", 400},
	"electronics-boards":        {"board", "SMT6", 600},
	"automotive-sequence":       {"vehicle", "AU8", 240},
}

func init() {
	for resource := range productionLines {
		Register(resource, reduceProduction)
		RegisterView(resource, productionView)
		RegisterSeed(resource, productionSeeds)
	}
	RegisterAlias("factory-quality-inspections", "factory-production-output")
	RegisterAlias("factory-batch-traceability", "factory-production-output")
	RegisterAlias("machining-rework", "machining-jobs")
	RegisterAlias("machining-output", "machining-jobs")
	RegisterAlias("electronics-functional", "electronics-boards")
	RegisterAlias("electronics-repair", "electronics-boards")
	RegisterAlias("electronics-shipment", "electronics-boards")
	RegisterAlias("automotive-test", "automotive-sequence")
	RegisterAlias("automotive-correction", "automotive-sequence")
	RegisterAlias("automotive-yard", "automotive-sequence")
}

// Each pulse produces one lot. Reconstruct only recent arrivals; the
// workspace retains claimed lots even after they leave this window.
func productionSeeds(ctx Context) []Record {
	if ctx.Scene.Version == 0 {
		return nil
	}
	line := productionLines[ctx.Resource]
	var lots []Record
	for tick := ctx.Tick; tick >= max(0, ctx.Tick-3); tick-- {
		p := ctx.Scene.At("manufacturing", tick)
		if p.Completed == 0 {
			continue
		}
		r, code := reduceProduction(ctx, nil, Command{Action: "create", Quantity: p.Completed})
		if code != "" {
			continue
		}
		r.ID = fmt.Sprintf("%s-%d-%d", line.line, ctx.Scene.Version, tick)
		r.Tick = tick
		r.Fields["scene_version"] = strconv.Itoa(ctx.Scene.Version)
		r.Fields["arrival_tick"] = strconv.FormatInt(tick, 10)
		r.Fields["pulse"] = p.Kind
		r.Fields["backlog"] = strconv.Itoa(p.Backlog)
		// Under load, flag more pieces for review. Only an explicit
		// inspection grades them and authorizes rework or receipt.
		rate := 1 + int((ctx.Scene.Seed+tick)%4) + min(10, p.Backlog/5)
		r.Fields["flagged"] = strconv.Itoa((p.Completed*rate + 50) / 100)
		lots = append(lots, r)
	}
	return lots
}

func productionFree(ctx Context) int {
	free := productionLines[ctx.Resource].slots
	for _, r := range ctx.Records {
		q, err := strconv.Atoi(r.Fields["on_hand"])
		if err != nil || q < 0 || q > r.Quantity {
			return 0
		}
		free -= productionSpace(r, q)
	}
	return free
}

// Machined lots occupy dedicated trays. Do not re-price the footprint
// of lots already in storage before tray accounting was introduced.
func productionSpace(r Record, units int) int {
	if r.FlowVersion > 0 && r.Resource == "machining-jobs" {
		return ((units + 11) / 12) * 12
	}
	return units
}

func productionView(ctx Context) []Record {
	free := strconv.Itoa(productionFree(ctx))
	for _, r := range ctx.Records {
		r.Fields["free_slots"] = free
		if r.FlowVersion == 0 {
			continue
		}
		// Dispatch first-pass stock first. Only a successful inspection
		// and stock receipt can contribute finished inventory.
		stock := plantInt(&r, "on_hand")
		first := min(stock, max(0, plantInt(&r, "first_pass")-plantInt(&r, "shipped")))
		r.Fields["first_stock"] = strconv.Itoa(first)
		r.Fields["repaired_stock"] = strconv.Itoa(stock - first)
		switch ctx.Resource {
		case "machining-jobs":
			r.Fields["trays"] = strconv.Itoa(productionSpace(r, stock) / 12)
		case "electronics-boards":
			r.Fields["panels"] = strconv.Itoa((r.Quantity + 3) / 4)
			r.Fields["placements"] = strconv.Itoa(r.Quantity * 120)
		case "factory-production-output":
			r.Fields["motors"] = strconv.Itoa(r.Quantity)
			r.Fields["brackets"] = strconv.Itoa(2 * r.Quantity)
		case "automotive-sequence":
			r.Fields["joint_checks"] = strconv.Itoa(r.Quantity * 4)
		}
	}
	return ctx.Records
}

// Inspect and reinspect take exactly one canonical, non-negative count.
func inspectionCount(cmd Command, key string, limit int) (int, bool) {
	raw := cmd.Fields[key]
	n, err := strconv.Atoi(raw)
	return n, len(cmd.Fields) == 1 && err == nil && n >= 0 && n <= limit && strconv.Itoa(n) == raw
}

// A display reference, never an authorization token or a lookup outside
// the current workspace. Older receipts carry the same key and revision.
func dispatchReference(key, resource, id string, revision, quantity int) string {
	return "OUT-" + businessDigest([]byte(fmt.Sprintf("dispatch/%s/%s/%s/%d/%d", key, resource, id, revision, quantity)))[:20]
}

func reduceProduction(ctx Context, current *Record, cmd Command) (Record, string) {
	if current == nil {
		line, ok := productionLines[ctx.Resource]
		if !ok || cmd.Action != "create" || len(cmd.Fields) != 0 || cmd.Quantity < 1 || cmd.Quantity > 200 {
			return Record{}, "invalid_batch"
		}
		return Record{
			Quantity: cmd.Quantity, State: "produced", FlowVersion: 1, NextActions: []string{"inspect"},
			Fields: map[string]string{
				"product": line.product, "line": line.line, "slots": strconv.Itoa(line.slots),
				"first_pass": "0", "defects": "0", "recovered": "0", "scrap": "0",
				"on_hand": "0", "shipped": "0",
			},
		}, ""
	}
	if cmd.Action != "ship" && cmd.Quantity != 0 ||
		cmd.Action != "inspect" && cmd.Action != "reinspect" && len(cmd.Fields) != 0 {
		return Record{}, "invalid_fields"
	}
	r := current.clone()
	f := r.Fields
	delete(f, "free_slots")
	switch {
	case cmd.Action == "inspect" && r.State == "produced":
		defects, ok := inspectionCount(cmd, "defects", r.Quantity)
		if !ok {
			return Record{}, "invalid_defects"
		}
		f["first_pass"], f["defects"] = strconv.Itoa(r.Quantity-defects), strconv.Itoa(defects)
		r.State, r.NextActions = "graded", []string{"stock"}
		if defects > 0 {
			r.State, r.NextActions = "needs_rework", []string{"rework"}
		}
	case cmd.Action == "rework" && r.State == "needs_rework":
		if r.FlowVersion > 0 {
			for _, batch := range ctx.Records {
				if batch.State == "reworked" {
					return Record{}, "capacity_exceeded"
				}
			}
		}
		r.State, r.NextActions = "reworked", []string{"reinspect"}
	case cmd.Action == "reinspect" && r.State == "reworked":
		defects, err := strconv.Atoi(f["defects"])
		recovered, ok := inspectionCount(cmd, "recovered", defects)
		if err != nil || !ok {
			return Record{}, "invalid_recovery"
		}
		scrap := defects - recovered
		f["recovered"], f["scrap"] = strconv.Itoa(recovered), strconv.Itoa(scrap)
		r.State, r.NextActions = "graded", []string{"stock"}
		if scrap == r.Quantity {
			r.State, r.NextActions = "scrapped", []string{}
		}
	case cmd.Action == "stock" && r.State == "graded":
		scrap, err := strconv.Atoi(f["scrap"])
		if err != nil || scrap < 0 || scrap >= r.Quantity {
			return Record{}, "invalid_batch"
		}
		// Grade A is first pass, grade B is recovered. Neither grade
		// occupies storage until the entire inspected lot fits.
		if plantInt(&r, "first_pass")+plantInt(&r, "recovered") != r.Quantity-scrap {
			return Record{}, "invalid_batch"
		}
		if productionSpace(r, r.Quantity-scrap) > productionFree(ctx) {
			return Record{}, "storage_full"
		}
		f["on_hand"] = strconv.Itoa(r.Quantity - scrap)
		r.State, r.NextActions = "stocked", []string{"ship"}
	case cmd.Action == "ship" && r.State == "stocked":
		onHand, err := strconv.Atoi(f["on_hand"])
		shipped, errShipped := strconv.Atoi(f["shipped"])
		if err != nil || errShipped != nil || cmd.Quantity < 1 || cmd.Quantity > onHand ||
			shipped < 0 || onHand+shipped != r.Quantity-plantInt(&r, "scrap") {
			return Record{}, "invalid_shipment"
		}
		f["on_hand"], f["shipped"] = strconv.Itoa(onHand-cmd.Quantity), strconv.Itoa(shipped+cmd.Quantity)
		f["ship_qty"] = strconv.Itoa(cmd.Quantity)
		f["dispatch_ref"] = dispatchReference(businessDigest([]byte(cmd.RequestID)), ctx.Resource, r.ID, r.Revision+1, cmd.Quantity)
		if cmd.Quantity == onHand {
			r.State, r.NextActions = "shipped", []string{}
		}
	default:
		return Record{}, "invalid_transition"
	}
	return r, ""
}
