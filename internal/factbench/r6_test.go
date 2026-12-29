package factbench

import (
	"reflect"
	"slices"
	"testing"
)

func TestR6EvidenceParity(t *testing.T) {
	for _, suite := range []string{"original", "holdout", "unseen", "blind"} {
		raw, err := RunR6(3049, 80, suite, false)
		if err != nil {
			t.Fatal(err)
		}
		plus, err := RunR6(3049, 80, suite, true)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(raw.Reference, plus.Reference) || raw.Collection.OriginalSHA256 != plus.Collection.OriginalSHA256 || raw.Collection.ReserveSHA256 != plus.Collection.ReserveSHA256 {
			t.Fatal("streams changed")
		}
		for i, a := range raw.Cases {
			b := plus.Cases[i]
			k := len(a.Events)
			if k != b.Collection.OriginalCount || !reflect.DeepEqual(a.Events, b.Events[:k]) ||
				!reflect.DeepEqual(a.Review.Timeline[:k], b.Review.Timeline[:k]) {
				t.Fatal("lookahead or augmented inputs leaked before collection", suite, i)
			}
			replayed := settledReview(b.Events[:k], k)
			replayed.Metrics = score(a.Truth, replayed)
			if !reflect.DeepEqual(a.Review, replayed) {
				t.Fatal("standalone replay failed")
			}
		}
		for _, r := range []Report{raw, plus} {
			if !reflect.DeepEqual(r.Current.Metrics, r.Review) || !reflect.DeepEqual(r.Current.ImprovementFailures, *r.ImprovementFailures) ||
				r.Limits.Eligible != r.Pairs-r.Review.Abstained || r.Limits.Correct != r.Review.Correct ||
				r.Limits.Wrong != r.Review.Wrong || r.Limits.Ties+r.Limits.Single != r.Review.Abstained {
				t.Fatal("wrong independent bound")
			}
			if r.PairedR5.Gained-r.PairedR5.Lost != r.Review.Correct-r.R5.Correct {
				t.Fatal("R5 contrast")
			}
		}
	}
}

func TestR6SharedNonRegression(t *testing.T) {
	a := Metrics{Cases: 2, Correct: 1, PreviouslyWrong: 2, Corrected: 1, WrongWithCounter: 2, CounterCorrected: 1, Conclusions: 2}
	arm := Arm{Verdict: anomaly, Timeline: []Frame{{Verdict: anomaly, Anomaly: 2}}}
	c := Case{Truth: anomaly, R4: &arm, R5: &arm, Review: arm}
	r := Report{Version: Version, Pairs: 2, R4: &a, R5: &a, Review: a, Cases: []Case{c, c}}
	if got := Shared(r); len(got) != 0 {
		t.Fatal(got)
	}
	r.Cases[0].Review.Verdict = unknown
	r.Cases[1].Review.Timeline = []Frame{{Verdict: normal, Anomaly: 1, Normal: 1}}
	r.Review.Wrong++
	r.Review.PreviouslyWrong = 0
	r.Review.WrongWithCounter++
	r.Review.FalsePositives++
	got := Shared(r)
	for _, want := range []string{"tie", "wrong", "missed", "correction_rate", "counter_correction_rate", "false_positives"} {
		if !slices.Contains(got, want) {
			t.Fatalf("missing failure %s: %v", want, got)
		}
	}
	r.R5 = nil
	if !slices.Equal(Shared(r), []string{"missing_comparison"}) {
		t.Fatal("missing comparison passed")
	}
}
