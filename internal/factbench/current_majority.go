package factbench

import "slices"

// CurrentMajority is a conservative audit of the same run, not a fourth
// policy. Only the final disposition changes. In particular a tie can take
// away a correction but can never erase an earlier mistake or its evidence.
func CurrentMajority(r Report) Report {
	if r.Previous == nil {
		return r
	}
	r.Cases = slices.Clone(r.Cases)
	r.Paired, r.PairedPrevious = Paired{}, &Paired{}
	r.Ties, r.Current = &Ties{}, nil
	var totals accumulator
	for i := range r.Cases {
		c := &r.Cases[i]
		a := &c.Review
		last := len(a.Timeline) - 1
		f := a.Timeline[last]
		// Recheck final counts, without relying on the display flag.
		votes, other := f.Normal, f.Anomaly
		if a.Verdict == anomaly {
			votes, other = other, votes
		}
		if a.Verdict != unknown && (votes < 2 || votes <= other) {
			a.Timeline = slices.Clone(a.Timeline)
			a.Verdict = unknown
			a.Timeline[last].Verdict = unknown
			a.Timeline[last].HeldTie = false
			a.Metrics = score(c.Truth, *a)
		}
		totals.add(a.Metrics)
		r.Paired.compare(*c)
		r.PairedPrevious.compare(Case{Truth: c.Truth, Baseline: *c.Previous, Review: *a})
	}
	r.Review = totals.finish()
	failed := Improvement(r)
	r.ImprovementFailures = &failed
	return r
}
