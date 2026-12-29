package study

import (
	"encoding/json"
	"testing"
)

func TestMatchedProductComparison(t *testing.T) {
	files, proofs := ProductRehearsal()
	var plan productPlan
	var truth productTruth
	var register productEnrollment
	var responses productResponses
	reset := func() {
		if !behaviorDecode(files["plan.json"], &plan) || !behaviorDecode(files["truth.json"], &truth) || !behaviorDecode(files["register.json"], &register) || !behaviorDecode(files["responses.json"], &responses) {
			t.Fatal("invalid rehearsal")
		}
	}
	proof := func(digest string) (bool, error) { return behaviorDigest(proofs[digest]) == digest, nil }
	marshal := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	run := func() (ProductComparison, error) {
		t.Helper()
		labels := marshal(truth)
		plan.Truth = behaviorDigest(labels)
		raw := marshal(plan)
		pin := behaviorDigest(raw)
		register.Plan = pin
		responses.Plan = pin
		return CompareProducts(raw, labels, marshal(register), marshal(responses), pin, proof)
	}
	reset()
	result, err := run()
	if err != nil || result.VerifiedHumans != 0 || result.Pairs != 4 || !result.Balanced || result.Reduction == nil || result.Scope != "synthetic_rehearsal_only" {
		t.Fatal(result, err)
	}
	a, b := result.Results["fixture-a"], result.Results["fixture-b"]
	if a.Missing != 2 || a.Failure != 1 || a.NA != 1 || a.Completed != 4 || b.PairedUnknown.Numerator != 1 || b.PairedAccuracy.Numerator != 2 || b.PairedAccuracy.Denominator != 4 || *a.PairedMedian != 37500 || *b.PairedMedian != 33500 {
		t.Fatal(a, b)
	}
	for name, mutate := range map[string]func(){
		"mismatched hardware":   func() { responses.Rows[0].Hardware = plan.Authorization },
		"different release":     func() { responses.Rows[0].Build.Version = "9.0" },
		"different task":        func() { responses.Rows[0].Task = truth.Tasks[1].ID },
		"wrong case":            func() { responses.Rows[0].Case = truth.Tasks[0].Cases[1] },
		"wrong order":           func() { responses.Rows[0].Order = 2 },
		"unbalanced enrollment": func() { plan.Seats[0].First = plan.Seats[1].First; responses.Rows = []productObservation{} },
		"non-independent":       func() { truth.Adjudicator = plan.Seats[0].Investigator },
		"reused evidence":       func() { responses.Rows[1].Evidence = responses.Rows[0].Evidence },
		"missing manifest":      func() { responses.Rows[0].Evidence = behaviorDigest([]byte("missing")) },
		"duplicate response":    func() { responses.Rows = append(responses.Rows, responses.Rows[0]) },
		"mixed origin":          func() { responses.Source = "observed" },
		"fixture human":         func() { register.Register[0].Independent = true },
		"elapsed":               func() { responses.Rows[0].Elapsed = 0 },
		"wrong truth":           func() { truth.Tasks[0].Answers[0] = "unknown" },
	} {
		t.Run(name, func(t *testing.T) {
			reset()
			mutate()
			if _, err := run(); err == nil {
				t.Fatal("accepted invalid comparison")
			}
		})
	}
	reset()
	responses.Rows = responses.Rows[1:]
	partial, err := run()
	if err != nil || partial.Pairs != 3 || partial.Balanced || partial.Reduction != nil {
		t.Fatal(partial, err)
	}
	reset()
	plan.Source, register.Source, responses.Source = "observed", "observed", "observed"
	for i := range register.Register {
		register.Register[i].Independent = true
		register.Register[i].Consent = i > 0
	}
	observed, err := run()
	if err != nil || observed.VerifiedHumans != 7 || observed.Pairs != 3 || observed.Results["fixture-b"].Ineligible != 1 || observed.Reduction != nil {
		t.Fatal(observed, err)
	}
	plan.Goal = &ProductGoal{MinimumPairs: 4, MinimumReduction: 0.05}
	if scored, err := run(); err != nil || scored.Gate != "insufficient_pairs" {
		t.Fatal(scored, err)
	}
	register.Register[0].Consent = true
	if scored, err := run(); err != nil || scored.Gate != "accuracy_regression" || scored.CandidateOnlyErrors != 1 || scored.AccuracyDelta == nil || *scored.AccuracyDelta >= 0 {
		t.Fatal(scored, err)
	}
	// Exercise the independently attested input format with fixture rows.
	// Solving the errors alone must not bypass a missed time target.
	for i, row := range responses.Rows {
		if row.Status != "completed" {
			continue
		}
		for _, task := range truth.Tasks {
			if task.ID == row.Task {
				responses.Rows[i].Answer = task.Answers[row.Order-1]
			}
		}
	}
	plan.Goal.MinimumReduction = 0.25
	if scored, err := run(); err != nil || scored.Gate != "time_target_missed" || scored.Reduction == nil || *scored.Reduction >= 0.25 {
		t.Fatal(scored, err)
	}
	plan.Goal.MinimumReduction = 0.05
	if scored, err := run(); err != nil || scored.Gate != "met" || scored.AccuracyDelta == nil || *scored.AccuracyDelta != 0 {
		t.Fatal(scored, err)
	}
	register.Register[0].Consent = false
	responses.Rows = []productObservation{}
	none, err := run()
	if err != nil || none.Results["fixture-a"].Missing != 7 || none.Results["fixture-b"].PairedMedian != nil || none.Results["fixture-a"].Accuracy.Estimate != nil {
		t.Fatal(none, err)
	}
}
