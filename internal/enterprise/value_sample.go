package enterprise

import (
	"fmt"
	"time"
)

// SyntheticValueBatch derives the 200 task identities from actual matched E26
// root projections. The accounting and independent case outcomes below are
// explicit test inputs, not findings about any real analyst or customer.
func SyntheticValueBatch() (ValueBatch, error) {
	from := time.Date(2027, 2, 22, 0, 0, 0, 0, time.UTC)
	b := ValueBatch{Format: ValueFormat, Source: "synthetic", Mode: "replay", From: from, Until: from.Add(48 * time.Hour), Known: from.Add(72 * time.Hour), Regions: []string{"synthetic-east", "synthetic-west"}, LaborRate: 1000}
	for _, region := range b.Regions {
		scope := EventScope{Binding: Binding{"synthetic", region, region, region}, Lineage: "synthetic-initial"}
		p, err := CompileCalendar(scope.Binding, SyntheticCalendar(scope.Binding))
		if err != nil {
			return ValueBatch{}, err
		}
		var reads []ReviewRead
		// The rolling schedule is not a daily repetition of the first
		// day's clock. Resolve one approved, SSH-aligned revision per
		// business day and use it consistently for every protocol.
		var slots [2][2]time.Time
		for j, line := range capabilityLines {
			for day := 0; day < 2; day++ {
				start := from.Add(time.Duration(day) * 24 * time.Hour)
				for at := start; at.Before(start.Add(24 * time.Hour)); at = at.Add(6 * time.Minute) {
					rev, ok := p.At(line, at, at)
					if ok && !rev.EffectiveAt.Before(start) && (rev.Status == "approved" || rev.Status == "reapproved") {
						slots[j][day] = at
						break
					}
				}
			}
			for n := 0; n < 50; n++ {
				at := slots[j][n/25]
				rev, ok := p.At(line, at, at)
				if !ok {
					return ValueBatch{}, fmt.Errorf("%w: no calendar data for %s day %d", ErrTaskValue, line, n/25)
				}
				id := fmt.Sprintf("synthetic-%d-%02d", j, n)
				prev := ""
				for _, op := range CapabilityOperations() {
					if op.Template != line {
						continue
					}
					event := id
					if op.Parent != "" {
						event += "-" + op.Step
					}
					outcome := "ok"
					if n%5 == 3 && (op.Step == "purchase_receipt" || op.Step == "artifact_receipt") {
						outcome = "denied"
					}
					reads = append(reads, ReviewRead{ID: event, Template: line, Object: rev.ObjectID, Revision: rev.Revision, Edition: rev.Edition, Digest: rev.SHA256, Step: op.Step, Protocol: op.Protocol, Parent: prev, Outcome: outcome, Observed: at, Received: at})
					prev = event
				}
			}
		}
		review, err := ReviewChain(scope.Binding, p, ReviewBatch{Format: "sahara-synthetic-review-v1", Package: p.SHA256, Watermark: b.Known, Events: reads})
		if err != nil {
			return ValueBatch{}, err
		}
		roots := map[string]bool{}
		states := map[string]int{}
		for _, row := range review.Rows {
			states[row.Step+"/"+row.State]++
			if row.State == "matched" && row.ID == row.Root {
				roots[row.Root] = true
			}
		}
		if len(roots) != 100 {
			return ValueBatch{}, fmt.Errorf("%w: got %d of 100 projected roots, states %v", ErrTaskValue, len(roots), states)
		}
		for j, line := range capabilityLines {
			for n := 0; n < 50; n++ {
				root := fmt.Sprintf("synthetic-%d-%02d", j, n)
				if !roots[root] {
					return ValueBatch{}, ErrTaskValue
				}
				at := slots[j][n/25]
				item := ValueEvent{Scope: scope, Template: line, Root: root, ID: root, Kind: "root", At: at, Received: at, Cost: &ValueCost{Review: 2, Model: 10, Retention: 5}}
				b.Events = append(b.Events, item)
				work := item
				work.Kind, work.ID, work.Cost = "work", root+"-work", &ValueCost{Supplement: 1, Duplicate: 1}
				b.Events = append(b.Events, work)
				work.Received = at.Add(time.Minute)
				b.Events = append(b.Events, work)
				update := func(revision int, state string, effort ValueCost) {
					e := item
					e.Kind, e.ID, e.Case = "case", fmt.Sprintf("%s-rev-%d", root, revision), root+"-case"
					e.Revision, e.Status, e.Reviewer, e.Cost = revision, state, 7, &effort
					e.At = at.Add(time.Duration(revision) * time.Minute)
					e.Received = e.At
					if state == "correct" {
						e.Evidence = root
					}
					b.Events = append(b.Events, e)
				}
				update(1, "open", ValueCost{Review: 1})
				switch n % 5 {
				case 0:
					update(2, "correct", ValueCost{Review: 3})
				case 1:
					update(2, "incorrect", ValueCost{Review: 3})
				case 2:
					update(2, "correct", ValueCost{Review: 3})
					update(3, "withdrawn", ValueCost{Withdrawal: 2})
				case 3: // unresolved task, its costs remain in the cohort
				case 4:
					update(2, "correct", ValueCost{Review: 3})
					update(3, "reopened", ValueCost{Review: 1})
					update(4, "correct", ValueCost{Review: 3})
				}
				if n%25 == 0 {
					estimate := item
					estimate.Kind, estimate.Root, estimate.Session, estimate.ID = "estimate", "", root+"-session", root+"-approx"
					estimate.Cost = &ValueCost{Review: 1}
					b.Events = append(b.Events, estimate)
					estimate.ID += "-again"
					b.Events = append(b.Events, estimate)
					estimate.ID, estimate.Kind, estimate.Session = root+"-missing", "missing", ""
					b.Events = append(b.Events, estimate)
				}
			}
		}
	}
	return b, nil
}
