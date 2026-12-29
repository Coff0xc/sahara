package factbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func benchRun(t *testing.T, seed, pairs int) Report {
	t.Helper()
	r, err := RunR3(seed, pairs)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFactBenchDeterministicPairedReplay(t *testing.T) {
	for _, ranges := range [][2]int{{0, 12}, {-1, 12}, {1, 11}, {1, 201}} {
		if _, err := Run(ranges[0], ranges[1]); !errors.Is(err, ErrRange) {
			t.Fatal(ranges, err)
		}
	}
	a := benchRun(t, 42, 200)
	repeat := benchRun(t, 42, 200)
	x, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := json.Marshal(repeat)
	if err != nil || !slices.Equal(x, y) {
		t.Fatal("same seed yielded different bytes")
	}
	b := benchRun(t, 2147483647, 200)
	if !reflect.DeepEqual(a.Cases[:14], b.Cases[:14]) || a.Paired == b.Paired {
		t.Fatal("seed should perturb additional samples only", a.Paired, b.Paired)
	}
	short := benchRun(t, 42, 48)
	if !reflect.DeepEqual(short.Cases, a.Cases[:48]) {
		t.Fatal("requested count leaked into generated samples")
	}
	seen := map[string]bool{}
	scenarios := map[string]bool{}
	for i, c := range short.Cases {
		seen[c.Variant] = true
		if c.ID != i+1 || c.Truth != normal && c.Truth != anomaly || (i < 14) != (c.Variant == "fixed") {
			t.Fatal(c.ID)
		}
		if i < 14 {
			scenarios[c.Scenario] = true
		}
	}
	if len(seen) != 5 || len(scenarios) != 14 {
		t.Fatal("inadequate scenario variety", seen, scenarios)
	}
	for _, r := range []Report{benchRun(t, 1, 12), short, a, b} {
		p := r.Paired
		n := r.Pairs
		if p.Gained+p.Lost+p.BothCorrect+p.BothWrong+p.BothUnknown+p.WrongToUnknown+p.UnknownToWrong != n ||
			p.Gained+p.BothCorrect != r.Review.Correct || p.Lost+p.BothCorrect != r.Baseline.Correct || p.Gained == 0 || p.Lost == 0 {
			t.Fatal("paired partition", n, p)
		}
		for _, m := range []Metrics{r.Baseline, r.Review} {
			if m.FirstCorrect+m.FirstWrong+m.NoDecision != n || m.CounterCorrected > m.WrongWithCounter || m.WrongWithCounter > m.FirstWrong || m.FirstWrong > m.PreviouslyWrong {
				t.Fatal("first decision partition", m)
			}
			if m.Cases != n || m.Normal+m.Anomaly != n || m.Wrong != m.FalsePositives+m.FalseNegatives ||
				m.Correct+m.Wrong+m.Abstained != n || m.Coverage != float64(n-m.Abstained)/float64(n) ||
				m.CorrectionRate == nil || *m.CorrectionRate != float64(m.Corrected)/float64(m.PreviouslyWrong) {
				t.Fatal("invalid denominator", m)
			}
		}
		if r.Review.Wrong == 0 || r.Review.Abstained == 0 || r.Review.Corrected == 0 || r.Review.Premature != 0 || r.Review.ReusedAfterConflict != 0 ||
			r.Baseline.Corrected != 0 || r.Baseline.MeanCorrectionMS != nil || r.Baseline.ReusedAfterConflict == 0 {
			t.Fatal("expected both policy failure and correction", r.Baseline, r.Review)
		}
	}
	raw, _ := json.Marshal([]Metrics{short.Baseline, short.Review})
	t.Logf("48 pairs, seed 42: %s paired %+v", raw, short.Paired)
}

func TestFactBenchFrozenFirstDecision(t *testing.T) {
	// Compare a frozen first verdict with the final verdict from the same
	// stream. Decisions absent throughout are distinct from later abstention.
	for _, tc := range []struct {
		sequence                                            string
		first                                               string
		end                                                 string
		wrongWithCounter, counterCorrected, previouslyWrong int
	}{
		{"A", unknown, unknown, 0, 0, 0},
		{"AA", anomaly, anomaly, 0, 0, 1},
		{"AAN", anomaly, unknown, 1, 0, 1},
		{"AANNN", anomaly, normal, 1, 1, 1},
		{"NNAAA", normal, anomaly, 0, 0, 1},
		{"NNAAANNN", normal, normal, 0, 0, 1},
		{"AANNNAAA", anomaly, anomaly, 1, 0, 1},
	} {
		var es []Event
		for i, c := range tc.sequence {
			signal := normal
			if c == 'A' {
				signal = anomaly
			}
			origin := fmt.Sprintf("source-%d", i)
			es = append(es, Event{ID: i + 1, ReceivedMS: 10 * (i + 1), Origin: origin, Signal: signal, Proof: digest(origin)})
		}
		arm := replay(es, true)
		m := score(normal, arm)
		if (m.FirstCorrect == 1) != (tc.first == normal) || (m.FirstWrong == 1) != (tc.first == anomaly) || (m.NoDecision == 1) != (tc.first == unknown) ||
			m.WrongWithCounter != tc.wrongWithCounter || m.CounterCorrected != tc.counterCorrected || m.PreviouslyWrong != tc.previouslyWrong || arm.Verdict != tc.end {
			t.Fatal(tc, m, arm.Verdict)
		}
	}
	// A counter against a separate branch is not an opportunity to repair
	// the first chain, even when the terminal decision is correct.
	a := Arm{Verdict: normal, Trace: Trace{Steps: []Step{
		{Kind: "fact"}, {Kind: "conclusion", Uses: []int{1}}, {Kind: "fact"}, {Kind: "counter", Target: 3}, {Kind: "fact"}, {Kind: "conclusion", Uses: []int{5}},
	}}, Timeline: []Frame{
		{AtMS: 1, Verdict: anomaly, Changes: []Change{{Step: 1, Claim: anomaly}, {Step: 2, Claim: anomaly}}},
		{AtMS: 2, Verdict: normal, Changes: []Change{{Step: 3, Claim: anomaly}, {Step: 4, Claim: normal}, {Step: 5, Claim: normal}, {Step: 6, Claim: normal}}},
	}}
	if m := score(normal, a); m.WrongWithCounter != 0 || m.CounterCorrected != 0 || m.Corrected != 1 {
		t.Fatal(m)
	}
}

func TestFactBenchNoFutureOrTruthLeak(t *testing.T) {
	r := benchRun(t, 42, 48)
	for _, c := range r.Cases {
		for i, e := range c.Events {
			if e.ID != i+1 || e.ObservedMS > e.ReceivedMS || i > 0 && e.ReceivedMS <= c.Events[i-1].ReceivedMS {
				t.Fatal("not ordered by receipt", c.Scenario, e)
			}
		}
		for _, review := range []bool{false, true} {
			full := c.Baseline
			if review {
				full = c.Review
			}
			for k := 1; k <= len(c.Events); k++ {
				prefix := replay(c.Events[:k], review)
				n := len(prefix.Trace.Steps)
				if !reflect.DeepEqual(prefix.Timeline, full.Timeline[:k]) || !reflect.DeepEqual(prefix.Trace.Steps, full.Trace.Steps[:n]) || prefix.Verdict != full.Timeline[k-1].Verdict {
					t.Fatal("future information changed earlier decision", c.ID, k)
				}
			}
			alternate := normal
			if c.Truth == normal {
				alternate = anomaly
			}
			frozen := replay(c.Events, review)
			a, b := score(c.Truth, frozen), score(alternate, frozen)
			if a.Wrong != b.Correct || a.Correct != b.Wrong || a.Premature != b.Premature || a.ReusedAfterConflict != b.ReusedAfterConflict || !reflect.DeepEqual(frozen, replay(c.Events, review)) {
				t.Fatal("scoring changed arm", c.ID)
			}
		}
	}
}

func TestFactBenchWithdrawalAndCorrection(t *testing.T) {
	r := benchRun(t, 1, 12)
	c := r.Cases[3]
	direct, review := c.Baseline, c.Review
	if c.Scenario != "late_counter" || direct.Metrics.ReusedAfterConflict != 3 || direct.Metrics.Propagated != 4 || direct.Metrics.WrongConclusions != 4 {
		t.Fatal("transitive reuse escaped", direct.Metrics)
	}
	if review.Timeline[1].Verdict == c.Truth || review.Timeline[2].Verdict != unknown || !slices.Equal(review.Timeline[2].Invalidated, []int{1, 3, 5}) ||
		review.Timeline[3].Verdict != unknown || review.Timeline[4].Verdict != c.Truth || review.Timeline[4].Action != "correct" ||
		review.Metrics.Corrected != 1 || *review.Metrics.MeanCorrectionMS != float64(c.Events[4].ReceivedMS-c.Events[1].ReceivedMS) {
		t.Fatal(review)
	}
	duplicate := r.Cases[2].Review
	if duplicate.Timeline[1].Action != "duplicate" || duplicate.Timeline[2].Action != "same_origin" || duplicate.Timeline[2].Normal+duplicate.Timeline[2].Anomaly != 1 || duplicate.Timeline[2].Verdict != unknown {
		t.Fatal("same source inflated tally", duplicate)
	}
	if r.Cases[5].Events[1].ObservedMS >= r.Cases[5].Events[0].ObservedMS || r.Cases[5].Review.Verdict != r.Cases[5].Truth {
		t.Fatal("reordering fixture")
	}
	if r.Cases[0].Review.Metrics.CorrectionRate != nil || r.Cases[0].Review.Metrics.MeanCorrectionMS != nil {
		t.Fatal("no prior error must have no correction denominator")
	}
}

// Check all direction changes, including AA→B→A. A withdrawn origin must
// never serve again as fresh confirmation. Re-delivery has no extra vote.
func TestFactBenchFreshEvidenceAfterWithdrawal(t *testing.T) {
	for bits := range 1 << 8 {
		events := make([]Event, 8)
		for j := range events {
			signal := normal
			if bits&(1<<j) != 0 {
				signal = anomaly
			}
			origin := fmt.Sprintf("s%d", j)
			events[j] = Event{ID: j + 1, Origin: origin, Signal: signal, Proof: digest(origin), ReceivedMS: j + 1}
		}
		for _, review := range []bool{false, true} {
			a := replay(events, review)
			if review && bits == 4 && (a.Timeline[3].Verdict != unknown || a.Timeline[4].Verdict != normal) {
				t.Fatal("old path reused before fresh corroboration", a)
			}
			ids := map[string]bool{}
			withdrawn := map[int]bool{}
			next := 1
			for _, f := range a.Timeline {
				for _, x := range f.Changes {
					if x.Step != next {
						t.Fatal("out of order step", x)
					}
					next++
					s := a.Trace.Steps[x.Step-1]
					if s.Proof != "" {
						if ids[s.Proof] || len(s.Proof) != 64 || s.Target < 1 || s.Target >= x.Step || withdrawn[s.Target] || a.Trace.Steps[s.Target-1].Kind != "fact" {
							t.Fatal("invalid proof target or duplicate", bits, f, s)
						}
						ids[s.Proof] = true
						if s.Kind == "withdraw" {
							withdrawn[s.Target] = true
						}
						if s.Kind == "support" && (len(x.Evidence) != 1 || events[x.Evidence[0]-1].Proof != s.Proof) {
							t.Fatal("support did not cite real observation", x)
						}
					}
					for _, id := range s.Uses {
						if id < 1 || id >= x.Step || withdrawn[id] || a.Trace.Steps[id-1].Kind != "fact" {
							t.Fatal("bad dependency", bits, x)
						}
					}
					for _, id := range x.Evidence {
						if id < 1 || id > f.Event {
							t.Fatal("future evidence", x)
						}
					}
				}
			}
			if next != len(a.Trace.Steps)+1 {
				t.Fatal("lost steps")
			}
		}
	}
}
