package enterprise

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestValueTwoLinesIndependentAudit(t *testing.T) {
	b, err := SyntheticValueBatch()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	if len(raw) > 1<<20 {
		t.Fatal("batch exceeds CLI limit", len(raw))
	}
	r, err := ReconcileValue(b)
	if err != nil || r.Authorized || r.Submitted != 1104 || r.Replayed != 200 || r.Deferred != 0 || len(r.Groups) != 8 {
		t.Fatal(err, r.Submitted, r.Replayed, r.Deferred, len(r.Groups))
	}
	roots := map[eventKey]bool{}
	entries := map[eventKey]bool{}
	counts := map[string]int{}
	cases := map[string]int{}
	minutes := map[string]int64{}
	for _, g := range r.Groups {
		// Five copies of a five-root pattern in each cohort: correct, incorrect,
		// withdrawn, still open and corrected after a reopen. Check the expected
		// amounts independently of the event aggregation implementation.
		if g.Tasks != 25 || g.Valid != 10 || g.Withdrawn != 5 || g.Incorrect != 5 || g.Unresolved != 5 ||
			g.Estimated != 1 || g.Missing != 1 || g.Excluded.Minutes != 3 || g.Excluded.Total == nil || *g.Excluded.Total != 3000 ||
			g.Costs.Known != (ValueCost{Review: 155, Supplement: 25, Duplicate: 25, Withdrawal: 10, Model: 250, Retention: 125}) ||
			g.Costs.Total == nil || *g.Costs.Total != 215375 || g.Costs.Minutes != 215 ||
			g.PerHundred == nil || *g.PerHundred != 40 || g.MinutesPerClose == nil || *g.MinutesPerClose != 21.5 {
			t.Fatal("cohort", g.Template, g.Region, g.Period, g.Costs)
		}
		var known int64
		for _, a := range g.Audit {
			k := valueIdentity(a.Scope, a.Root)
			if roots[k] || a.Case == "" || a.Revision < 1 {
				t.Fatal("root counted twice or no audit")
			}
			roots[k] = true
			counts[g.Template]++
			if a.State == "correct" {
				cases[g.Template]++
			}
			known += a.Costs.Minutes
			for _, id := range a.Events {
				eid := valueIdentity(a.Scope, id)
				if entries[eid] {
					t.Fatal("event charged twice")
				}
				entries[eid] = true
			}
		}
		if known != g.Costs.Minutes {
			t.Fatal("untraceable minutes")
		}
		minutes[g.Template] += known
	}
	if len(roots) != 200 || len(entries) != 880 {
		t.Fatal(len(roots), len(entries))
	}
	for _, line := range capabilityLines {
		if counts[line] != 100 || cases[line] != 40 || minutes[line] != 860 {
			t.Fatal(line, counts[line], cases[line], minutes[line])
		}
		t.Log(line, "unique", counts[line], "correct cases", cases[line], "minutes", minutes[line], "differences vs fixture", counts[line]-100, cases[line]-40, minutes[line]-860)
	}
	slices.Reverse(b.Events)
	reverse, err := ReconcileValue(b)
	if err != nil || !reflect.DeepEqual(r, reverse) {
		t.Fatal("arrival order changed cohort", err)
	}
}

func valueSmall() ValueBatch {
	origin := EventScope{Binding: Binding{"synthetic", "synthetic-a", "synthetic-site", "synthetic-a"}, Lineage: "synthetic-line"}
	start := time.Unix(1735689600, 0).UTC()
	b := ValueBatch{Source: "synthetic", Format: ValueFormat, Mode: "replay", From: start, Until: start.Add(2 * time.Hour), Known: start.Add(4 * time.Hour), LaborRate: 500, Regions: []string{"synthetic-a"}}
	e := ValueEvent{Scope: origin, Template: "purchase-review", ID: "synthetic-task", Kind: "root", At: start, Received: start, Root: "synthetic-task", Cost: &ValueCost{Review: 2}}
	b.Events = append(b.Events, e)
	e.ID, e.Kind, e.Case, e.Revision, e.Status, e.Reviewer = "synthetic-open", "case", "synthetic-case", 1, "open", 1
	e.At, e.Received = start.Add(time.Minute), start.Add(time.Minute)
	b.Events = append(b.Events, e)
	e.ID, e.Revision, e.Status, e.Evidence = "synthetic-close", 2, "correct", e.Root
	e.At, e.Received = start.Add(2*time.Minute), start.Add(2*time.Minute)
	b.Events = append(b.Events, e)
	return b
}

func TestValueAsOfWithdrawalMissingAndZero(t *testing.T) {
	b := valueSmall()
	withdrawal := b.Events[2]
	withdrawal.ID, withdrawal.Revision, withdrawal.Status, withdrawal.Evidence = "synthetic-withdrawal", 3, "withdrawn", ""
	withdrawal.At, withdrawal.Received = b.Until.Add(time.Minute), b.Known
	withdrawal.Cost = &ValueCost{Withdrawal: 4}
	b.Events = append(b.Events, withdrawal)
	prior := b
	prior.Known = prior.Known.Add(-time.Nanosecond)
	before, err := ReconcileValue(prior)
	if err != nil || before.Deferred != 1 || before.Groups[0].Valid != 1 || *before.Groups[0].MinutesPerClose != 6 {
		t.Fatal(err)
	}
	after, err := ReconcileValue(b)
	if err != nil || after.Groups[0].Valid != 0 || after.Groups[0].Withdrawn != 1 || after.Groups[0].Costs.Minutes != 10 || after.Groups[0].MinutesPerClose != nil ||
		after.Groups[1].Tasks != 0 || after.Groups[1].PerHundred != nil || after.Groups[1].MinutesPerClose != nil {
		t.Fatal("bad cohort or zero denominator", err)
	}
	prior.Events[1].Cost = nil
	incomplete, err := ReconcileValue(prior)
	if err != nil || incomplete.Groups[0].Valid != 1 || incomplete.Groups[0].Costs.Missing != 1 || incomplete.Groups[0].Costs.Total != nil || incomplete.Groups[0].MinutesPerClose != nil {
		t.Fatal("unknown effort treated as free")
	}
	b.Events = []ValueEvent{}
	empty, err := ReconcileValue(b)
	if err != nil || len(empty.Groups) != 4 || empty.Groups[0].PerHundred != nil {
		t.Fatal("empty frame", err)
	}
}

func TestValueConflictAndRecovery(t *testing.T) {
	for _, edit := range []func(*ValueBatch){
		func(b *ValueBatch) { b.Events[1].Revision = 2 },
		func(b *ValueBatch) { b.Events[2].Revision = 4 },
		func(b *ValueBatch) { b.Events[2].Evidence = "synthetic-other" },
		func(b *ValueBatch) { b.Events[2].Case = "synthetic-other" },
		func(b *ValueBatch) { b.Events[2].Reviewer = 0 },
		func(b *ValueBatch) { b.Events[2].Scope.Lineage = "synthetic-other" },
		func(b *ValueBatch) { b.Events[2].Template = "artifact-search" },
		func(b *ValueBatch) { b.Events[0].Cost = &ValueCost{Review: -1} },
		func(b *ValueBatch) { b.Events[0].Scope.Tenant = "unrelated" },
		func(b *ValueBatch) { b.Events[2].Received = b.From },
		func(b *ValueBatch) { b.Events[0].ID = "synthetic-mismatch" },
		func(b *ValueBatch) { b.Events[0].Kind = "estimate" },
		func(b *ValueBatch) { e := b.Events[0]; e.Cost = &ValueCost{}; b.Events = append(b.Events, e) },
		func(b *ValueBatch) {
			e := b.Events[0]
			e.ID, e.Root = "synthetic-x", "synthetic-x"
			b.Events = append(b.Events, e)
			f := b.Events[1]
			f.ID, f.Root = "synthetic-y", e.ID
			b.Events = append(b.Events, f)
		},
	} {
		b := valueSmall()
		edit(&b)
		if r, err := ReconcileValue(b); err == nil || len(r.Groups) > 0 {
			t.Fatal("invalid value journal partially applied")
		}
	}
	if r, err := ReconcileValue(valueSmall()); err != nil || r.Groups[0].Valid != 1 {
		t.Fatal("rebuild after failure", err)
	}
}

func BenchmarkValue(b *testing.B) {
	sample, err := SyntheticValueBatch()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		report, err := ReconcileValue(sample)
		if err != nil || report.Replayed != 200 || len(report.Groups) != 8 {
			b.Fatal(err)
		}
	}
}
