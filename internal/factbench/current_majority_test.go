package factbench

import (
	"reflect"
	"testing"
)

func TestConsensusCurrentMajority(t *testing.T) {
	r := Report{Pairs: 3, Previous: &Metrics{Cases: 3}}
	for _, seq := range []string{"AANNNA", "NNAA", "NNA"} {
		events := orderedVotes(seq)
		prev := replay(events, true)
		c := Case{Truth: normal, Events: events, Baseline: replay(events, false), Previous: &prev, Review: consensus(events)}
		c.Review.Metrics = score(c.Truth, c.Review)
		r.Cases = append(r.Cases, c)
	}
	if r.Cases[0].Review.Metrics.CounterCorrected != 1 {
		t.Fatal("missing correction fixture")
	}
	before, err := Seal(r)
	if err != nil {
		t.Fatal(err)
	}
	check := CurrentMajority(r)
	after, err := Seal(r)
	if err != nil || after.ReportSHA256 != before.ReportSHA256 {
		t.Fatal("audit mutated original observations")
	}
	if check.Review.Abstained != 2 || check.Review.Correct != 1 || check.Review.Corrected != 0 ||
		check.Review.WrongWithCounter != 1 || check.Review.CounterCorrected != 0 || check.Review.MeanCorrectionMS != nil ||
		check.Cases[0].Review.Verdict != "unknown" || check.Cases[1].Review.Verdict != "unknown" ||
		check.Paired.WrongToUnknown != 1 || check.Paired.Lost != 1 || check.Paired.BothCorrect != 1 {
		t.Fatal("incorrect strict denominator", check.Review, check.Paired)
	}
	if !reflect.DeepEqual(CurrentMajority(check), check) {
		t.Fatal("conservative audit changed on second pass")
	}
}
