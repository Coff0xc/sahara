package bizsim

import "fmt"

// Only unattended requests age out. The workspace replaces each touched
// arrival with its durable record, even after the four-tick intake window.
// Grouping 40 demand units per sample bounds the window at 16 records.
// Use the arrival pulse, never the query tick, for immutable seed facts.
func serviceArrivals(ctx Context, group, prefix string, makeRecord func(int64, int64) Record) []Record {
	if ctx.Scene.Version == 0 {
		return nil
	}
	var out []Record
	for age := min(int64(3), ctx.Tick); age >= 0; age-- {
		tick := ctx.Tick - age
		pulse := ctx.Scene.At(group, tick)
		count := min(4, (pulse.Demand+39)/40)
		for n := 0; n < count; n++ {
			sample := ctx.Scene.Seed + tick*17 + int64(n)*11
			r := makeRecord(tick, sample)
			r.ID = fmt.Sprintf("%s-%d-%d-%d", prefix, ctx.Scene.Version, tick, n+1)
			r.Resource, r.Revision, r.Tick = ctx.Resource, 1, tick
			r.Fields["demand"] = fmt.Sprint(pulse.Demand)
			r.Fields["arrival_event"] = pulse.Kind
			out = append(out, r)
		}
	}
	return out
}

func stayArrivals(ctx Context) []Record {
	return serviceArrivals(ctx, "hospitality", "STAY", func(_ int64, sample int64) Record {
		kind := "standard"
		if sample%4 == 0 {
			kind = "suite"
		}
		return newStay(kind, 1+int(sample%7), "waiting")
	})
}
