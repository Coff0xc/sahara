package factbench

// Improvement is an additional comparison, independent of any user-supplied
// limits. Compare integer ratios exactly. An absent denominator cannot pass.
func Improvement(r Report) []string {
	if r.Previous == nil || r.Pairs < 1 || r.Previous.Cases != r.Pairs || r.Review.Cases != r.Pairs {
		return []string{"missing_comparison"}
	}
	a, b := *r.Previous, r.Review
	failures := []string{}
	require := func(ok bool, name string) {
		if !ok {
			failures = append(failures, name)
		}
	}
	require(b.Correct > a.Correct, "accuracy")
	require(b.Abstained < a.Abstained, "coverage")
	improved := false
	compare := func(old, oldTotal, current, total int, name string) {
		valid := oldTotal > 0 && total > 0
		diff := current*oldTotal - old*total
		require(valid && diff >= 0, name)
		improved = improved || valid && diff > 0
	}
	compare(a.Corrected, a.PreviouslyWrong, b.Corrected, b.PreviouslyWrong, "correction_rate")
	compare(a.CounterCorrected, a.WrongWithCounter, b.CounterCorrected, b.WrongWithCounter, "counter_correction_rate")
	require(improved, "correction_gain")
	require(b.Propagated <= a.Propagated, "propagated")
	require(b.Conclusions > 0 && b.Premature == 0, "premature")
	require(b.ReusedAfterConflict == 0, "reused_after_conflict")
	require(r.Paired.Gained >= r.Paired.Lost && b.Correct >= r.Baseline.Correct, "net_gain")
	return failures
}
