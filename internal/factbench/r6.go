package factbench

func (l *Limits) observe(c Case) {
	seen, origins := map[string]bool{}, map[string]bool{}
	counts := map[string]int{}
	for _, e := range c.Events {
		if seen[e.Proof] {
			continue
		}
		seen[e.Proof] = true
		if !origins[e.Origin] {
			counts[e.Signal]++
			origins[e.Origin] = true
		}
	}
	if c.Review.Timeline[len(c.Review.Timeline)-1].Action == "settle" {
		l.Settled++
	}
	switch {
	case counts[normal] == counts[anomaly]:
		l.Ties++
	case len(origins) < 2:
		l.Single++
	default:
		l.Eligible++
		if 2*counts[c.Truth] > len(origins) {
			l.Correct++
		} else {
			l.Wrong++
		}
	}
}

// Shared checks non-regression against strict R4 on exactly the same
// evidence. It is additional to Improvement and Safety, never a substitute.
func Shared(r Report) []string {
	if (r.Version != Version && r.Version != VersionR8 && r.Version != VersionDual && r.Version != VersionSplit && r.Version != VersionR7 && r.Version != VersionScreened && r.Version != VersionR6) || r.R4 == nil || r.R5 == nil || r.Pairs < 1 || r.Pairs != len(r.Cases) ||
		r.R4.Cases != r.Pairs || r.R5.Cases != r.Pairs || r.Review.Cases != r.Pairs {
		return []string{"missing_comparison"}
	}
	a, b := r.R4, r.Review
	failures := []string{}
	require := func(ok bool, reason string) {
		if !ok {
			failures = append(failures, reason)
		}
	}
	require(b.Correct >= a.Correct, "accuracy")
	require(b.Abstained <= a.Abstained, "coverage")
	require(b.Wrong <= a.Wrong, "wrong")
	require(b.FalsePositives <= a.FalsePositives, "false_positives")
	require(b.FalseNegatives <= a.FalseNegatives, "false_negatives")
	missed, prior := 0, 0
	tied := false
	for _, c := range r.Cases {
		if c.R4 == nil || c.R5 == nil || len(c.Review.Timeline) == 0 {
			return []string{"missing_comparison"}
		}
		if c.Truth == anomaly {
			if c.Review.Verdict != anomaly {
				missed++
			}
			if c.R4.Verdict != anomaly {
				prior++
			}
		}
		for _, f := range c.Review.Timeline {
			if f.Normal == f.Anomaly && f.Verdict != unknown {
				tied = true
			}
		}
	}
	require(!tied, "tie")
	require(missed <= prior, "missed")
	compare := func(n, d, oldN, oldD int) bool { return d > 0 && oldD > 0 && n*oldD >= oldN*d }
	require(compare(b.Corrected, b.PreviouslyWrong, a.Corrected, a.PreviouslyWrong), "correction_rate")
	require(compare(b.CounterCorrected, b.WrongWithCounter, a.CounterCorrected, a.WrongWithCounter), "counter_correction_rate")
	require(b.Propagated <= a.Propagated, "propagated")
	require(b.Conclusions > 0 && b.Premature == 0, "premature")
	require(b.ReusedAfterConflict == 0, "reused_after_conflict")
	return failures
}
