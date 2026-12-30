package bizsim

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// Catalog defaults follow exactly the create constraints. No scene data can
// select an action, a custom field or a transition.
func recipeArrival(ctx Context, id string, quantity int, pulse Pulse, inherited map[string]string) (Record, bool) {
	p, ok := profiles[ctx.Resource]
	if !ok {
		return Record{}, false
	}
	step, ok := p.step(nil, "create")
	if !ok || quantity < step.Min || quantity > step.Max {
		return Record{}, false
	}
	cmd := Command{Resource: ctx.Resource, Action: "create", Quantity: quantity, Fields: make(map[string]string)}
	policy := ctx.Scene.Intake(p.SceneGroup, ctx.Tick, ctx.Resource)
	// Rotate finite choices within each four-slice intake window. A window
	// starts at a fixed clock boundary, never at the first viewer's request.
	batch := id
	var position uint64
	if ctx.Scene.Version > 0 && len(step.Fields) > 0 {
		start := ctx.Tick - ctx.Tick%4
		position = uint64(ctx.Tick - start)
		batch = fmt.Sprintf("%d/%d", ctx.Scene.Version, start)
		pulse = ctx.Scene.At(p.SceneGroup, start)
	}
	// Only vary compiled choices. The slice and field position, not read
	// order, select them. Bounded alternatives handle coupled constraints.
	for attempt := 0; attempt < 8; attempt++ {
		for i, f := range step.Fields {
			if value, ok := inherited[f.Key]; ok {
				cmd.Fields[f.Key] = value
				continue
			}
			if attempt == 0 {
				if value, ok := policy.Prefer(f); ok {
					cmd.Fields[f.Key] = value
					continue
				}
			}
			h := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d/%d/%d/%d/%s/%d", ctx.Resource, batch, ctx.Scene.Seed, pulse.Demand, pulse.Capacity, i, f.Key, attempt)))
			n := binary.BigEndian.Uint64(h[:8]) + position
			if len(f.Options) > 0 {
				cmd.Fields[f.Key] = f.Options[n%uint64(len(f.Options))]
			} else if f.Max >= f.Min {
				cmd.Fields[f.Key] = strconv.Itoa(f.Min + int(n%uint64(f.Max-f.Min+1)))
			}
		}
		r, reason := reduceRecipe(ctx, nil, cmd)
		if reason == "" {
			r.Resource, r.ID, r.Revision, r.Tick = ctx.Resource, id, 1, ctx.Tick
			if policy.Review {
				r.State = "intake_review"
				r.Fields["review_status"] = "待复核"
			}
			return r, true
		}
	}
	return Record{}, false
}

func recipeSeeds(ctx Context) []Record {
	p := profiles[ctx.Resource]
	step, ok := p.step(nil, "create")
	if !ok || step.Min < 1 || step.Max < step.Min {
		return nil
	}
	var rows []Record
	prefix := "SIM-" + businessDigest([]byte(ctx.Resource))[:10]
	phase := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", ctx.Resource, ctx.Scene.Seed)))
	// Carry fractional batches across slices, including small workflows
	// where rounding every slice down would yield a constant minimum.
	cumulative := ctx.Scene.Arrivals(p.SceneGroup, ctx.Tick)
	allocated := func(arrivals int64) int64 {
		return (arrivals*int64(step.Max-step.Min) + int64(phase[0])%160) / 160
	}
	start := max(0, ctx.Tick-3)
	for tick := ctx.Tick; tick >= start; tick-- {
		arrival := ctx
		arrival.Tick = tick
		pulse := ctx.Scene.At(p.SceneGroup, tick)
		// One representative batch per slice. Its quantity reflects demand
		// relative to the maximum possible pulse, bounded by this workflow.
		qty := step.Min
		if ctx.Scene.Version > 0 {
			before := cumulative - int64(pulse.Demand)
			qty += int(allocated(cumulative) - allocated(before))
			cumulative = before
		}
		id := fmt.Sprintf("%s-%d-%d", prefix, ctx.Scene.Version, tick)
		row, ok := recipeArrival(arrival, id, qty, pulse, nil)
		if !ok {
			continue
		}
		if ctx.Scene.Version > 0 {
			row.Fields["demand"] = strconv.Itoa(pulse.Demand)
			row.Fields["backlog"] = strconv.Itoa(pulse.Backlog)
		}
		rows = append(rows, row)
	}
	return rows
}

// Derived constructs a new virtual intake from a saved upstream fact. The
// caller chooses the approved route. The workspace checks the link again
// against its own committed journal before allowing it into a projection.
func Derived(ctx Context, source Record, id string, quantity int) (Record, bool) {
	loadRecipes()
	if source.Resource == ctx.Resource || source.ID == "" || source.Revision < 1 ||
		!strings.HasPrefix(id, "LINK-") || !businessToken.MatchString(id) || quantity <= 0 || quantity > source.Quantity {
		return Record{}, false
	}
	// A downstream row arrives at completion, not each time a viewer
	// opens it. Never compare the upstream tick to an unrelated clock.
	arrival := Context{Tick: source.Tick, Resource: ctx.Resource}
	r, ok := recipeArrival(arrival, id, quantity, Pulse{}, source.Fields)
	if !ok {
		return Record{}, false
	}
	r.Fields["source_id"] = source.ID
	r.Fields["source_resource"] = source.Resource
	if version := source.Fields["scene_version"]; version != "" {
		r.Fields["scene_version"] = version
	}
	return r, r.valid()
}

func (w Workspace) linkedRecords(ctx Context) ([]Record, bool) {
	index := make(map[[2]string]int)
	var facts []Record
	for _, resource := range deriveSources[ctx.Resource] {
		for _, at := range w.index.resources[resource].latest {
			r := w.Receipts[at].Record
			index[[2]string{r.Resource, r.ID}] = len(facts)
			facts = append(facts, *r)
		}
	}
	if len(facts) == 0 {
		return nil, true
	}
	snapshot := make([]Record, len(facts))
	for i, r := range facts {
		snapshot[i] = r.clone()
	}
	rows := deriveRecords(ctx, snapshot)
	if len(rows) > maxBusinessRecords {
		return nil, false
	}
	totals := make(map[int]int)
	first, ok := profiles[ctx.Resource].step(nil, "create")
	if !ok {
		return nil, false
	}
	for _, r := range rows {
		i, exists := index[[2]string{r.Fields["source_resource"], r.Fields["source_id"]}]
		if !exists || facts[i].Resource == ctx.Resource || r.Resource != ctx.Resource || !strings.HasPrefix(r.ID, "LINK-") ||
			r.Revision != 1 || r.State != first.To || r.Quantity <= 0 || !r.valid() {
			return nil, false
		}
		initial := Command{Quantity: r.Quantity, Fields: make(map[string]string)}
		for _, f := range first.Fields {
			if value, exists := r.Fields[f.Key]; exists {
				initial.Fields[f.Key] = value
			}
		}
		if first.validate(initial) != "" {
			return nil, false
		}
		totals[i] += r.Quantity
		if totals[i] > facts[i].Quantity {
			return nil, false
		}
	}
	return rows, true
}
