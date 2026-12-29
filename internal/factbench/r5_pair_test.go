package factbench

import (
	"reflect"
	"slices"
	"testing"
)

// Check the additive safety conditions without relying on any benchmark seed.
// Every change below defeats a specific requirement of an otherwise passing run.
func TestR5SafetyGate(t *testing.T) {
	ref := Metrics{Cases: 12, Correct: 6, Wrong: 2, Abstained: 4, FalsePositives: 1, FalseNegatives: 1,
		PreviouslyWrong: 4, Corrected: 1, WrongWithCounter: 2, CounterCorrected: 1, Propagated: 1}
	good := ref
	good.Correct, good.Abstained, good.Corrected, good.Conclusions = 7, 3, 2, 9
	makeReport := func() Report {
		same := ref
		return Report{Version: Version, Pairs: 12, Reference: &ref, R4: &same, Review: good, Cases: make([]Case, 12)}
	}
	if failures := Safety(makeReport()); len(failures) > 0 {
		t.Fatal(failures)
	}
	for name, change := range map[string]func(*Report){
		"accuracy":        func(r *Report) { r.Review.Correct-- },
		"coverage":        func(r *Report) { r.Review.Abstained++ },
		"wrong":           func(r *Report) { r.Review.Wrong++ },
		"shared_wrong":    func(r *Report) { r.R4.Wrong-- },
		"false_positives": func(r *Report) { r.Review.FalsePositives++ },
		"false_negatives": func(r *Report) { r.Review.FalseNegatives++ },
		"missed": func(r *Report) {
			r.Cases[0] = Case{Truth: anomaly, ReferenceVerdict: anomaly, Review: Arm{Verdict: unknown}}
		},
		"correction_gain":         func(r *Report) { r.Review.Corrected-- },
		"correction_rate":         func(r *Report) { r.Review.PreviouslyWrong = 0 },
		"counter_correction_rate": func(r *Report) { r.Review.CounterCorrected = 0 },
		"propagated":              func(r *Report) { r.Review.Propagated++ },
		"premature":               func(r *Report) { r.Review.Premature++ },
		"reused_after_conflict":   func(r *Report) { r.Review.ReusedAfterConflict++ },
		"tie": func(r *Report) {
			r.Cases[0].Review.Timeline = []Frame{{Normal: 2, Anomaly: 2, Verdict: normal}, {Normal: 3, Anomaly: 2, Verdict: normal}}
		},
		"missing_comparison": func(r *Report) { r.R4 = nil },
	} {
		r := makeReport()
		change(&r)
		if failures := Safety(r); !slices.Contains(failures, name) {
			t.Errorf("missing %s in %v", name, failures)
		}
	}
}

func TestR5PairedIsolation(t *testing.T) {
	for _, suite := range []string{"original", "holdout", "unseen"} {
		for _, seed := range []int{63, 349, 8801} {
			raw, err := RunR5(seed, 80, suite, false)
			if err != nil {
				t.Fatal(err)
			}
			augmented, err := RunR5(seed, 80, suite, true)
			if err != nil {
				t.Fatal(err)
			}
			if raw.Collection.OriginalSHA256 != augmented.Collection.OriginalSHA256 || raw.Collection.ReserveSHA256 != augmented.Collection.ReserveSHA256 ||
				raw.Collection.Requested != 0 || augmented.Collection.Requested != raw.Pairs ||
				!reflect.DeepEqual(raw.Reference, augmented.Reference) || !reflect.DeepEqual(raw.Reference, raw.R4) {
				t.Fatalf("%s %d: changed precommitted inputs or reference", suite, seed)
			}
			if suite != "unseen" {
				legacy, err := RunSuite(seed, 80, suite)
				if err != nil || !reflect.DeepEqual(legacy.Current.Metrics, *raw.Reference) {
					t.Fatalf("%s strict audit mismatch: %v", suite, err)
				}
			}
			for _, r := range []Report{raw, augmented} {
				if !reflect.DeepEqual(r.Current.Metrics, r.Review) || !reflect.DeepEqual(*r.ImprovementFailures, r.Current.ImprovementFailures) ||
					*r.Ties != (Ties{}) || r.Review.Premature != 0 || r.Review.ReusedAfterConflict != 0 {
					t.Fatalf("%s %d: audit changes review", suite, seed)
				}
			}
			accepted, rejected := 0, 0
			for i, c := range augmented.Cases {
				b := raw.Cases[i]
				k := c.Collection.OriginalCount
				if b.Truth != c.Truth || c.ReferenceVerdict != b.R4.Verdict || k != len(b.Events) || !reflect.DeepEqual(b.Events, c.Events[:k]) ||
					!reflect.DeepEqual(b.Review.Timeline, c.Review.Timeline[:k]) {
					t.Fatalf("%s %d: retrospective change at %d", suite, seed, i)
				}
				origins, proofs := map[string]bool{}, map[string]bool{}
				for _, e := range b.Events {
					origins[e.Origin], proofs[e.Proof] = true, true
				}
				for _, v := range c.Collection.Checks {
					if v.Status != "accepted" {
						rejected++
						continue
					}
					if origins[v.Origin] || proofs[v.Proof] || v.EventID != k+1 || c.Events[k].Proof != v.Proof || v.Signal != c.Events[k].Signal || v.Origin != c.Events[k].Origin {
						t.Fatalf("duplicate or unbound receipt: %+v", v)
					}
					origins[v.Origin], proofs[v.Proof] = true, true
					accepted++
					k++
				}
				if k != len(c.Events) {
					t.Fatal("unchecked evidence")
				}
			}
			if accepted != augmented.Collection.Admitted || rejected != augmented.Collection.Rejected {
				t.Fatal("collection totals")
			}
		}
	}
}
