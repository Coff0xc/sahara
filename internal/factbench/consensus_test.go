package factbench

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func orderedVotes(sequence string) []Event {
	var events []Event
	for i, ch := range sequence {
		origin := fmt.Sprintf("origin-%d", i)
		signal := normal
		if ch == 'A' {
			signal = anomaly
		}
		events = append(events, Event{ID: i + 1, Channel: "inbox", Origin: origin, Proof: digest(origin), ObservedMS: i, ReceivedMS: i + 1, Signal: signal})
	}
	return events
}

func TestConsensusDecisionAndDistribution(t *testing.T) {
	a := consensus(orderedVotes("AAANNNN"))
	m := score(normal, a)
	if a.Timeline[0].Verdict != unknown || a.Timeline[1].Verdict != anomaly || a.Timeline[2].Action != "share" ||
		len(a.Timeline[3].Invalidated) != 1 || !a.Timeline[5].HeldTie || a.Timeline[5].Verdict != anomaly ||
		a.Timeline[6].HeldTie || a.Verdict != normal || m.Propagated != 1 || m.Corrected != 1 ||
		m.WrongWithCounter != 1 || m.CounterCorrected != 1 || m.FirstWrong != 1 || m.Conclusions != 2 {
		t.Fatal(a, m)
	}
	withdrawn := a.Timeline[3].Invalidated[0]
	if !slices.Equal(a.Trace.Steps[withdrawn-1].Uses, []int{1, 3}) ||
		a.Trace.Steps[a.Timeline[3].LastStep-1].Target != withdrawn {
		t.Fatal("wrong branch recalled")
	}
	split := consensus(orderedVotes("ANAN"))
	if split.Timeline[1].Verdict != unknown || split.Timeline[2].Verdict != anomaly || !split.Timeline[3].HeldTie ||
		score(normal, split).Propagated != 0 {
		t.Fatal("split evidence became a shared inference", split)
	}
	x := orderedVotes("AANNN")
	x[1].Origin = x[0].Origin
	x[2].Proof = x[0].Proof
	repeated := consensus(x)
	if repeated.Timeline[1].Action != "same_origin" || repeated.Timeline[2].Action != "duplicate" ||
		repeated.Timeline[3].Verdict != unknown || repeated.Verdict != normal {
		t.Fatal("duplicate receipts counted", repeated)
	}
}

// Exhaustively test all short binary histories independently of both suites.
// A tie may expose an earlier decision, never create or renew one.
func TestConsensusOnlineInvariants(t *testing.T) {
	for mask := range 1 << 9 {
		events := orderedVotes("NNNNNNNNN")
		for j := range events {
			if mask&(1<<j) != 0 {
				events[j].Signal = anomaly
			}
		}
		a := consensus(events)
		issued := unknown
		sources := map[string]bool{}
		for j, f := range a.Timeline {
			prefix := consensus(events[:j+1])
			if !reflect.DeepEqual(prefix.Timeline, a.Timeline[:j+1]) ||
				!reflect.DeepEqual(prefix.Trace.Steps, a.Trace.Steps[:len(prefix.Trace.Steps)]) {
				t.Fatal("lookahead", mask, j)
			}
			if f.HeldTie != (f.Normal == f.Anomaly && f.Verdict != unknown) ||
				f.HeldTie && f.Verdict != issued {
				t.Fatal("invented tie decision", mask, f)
			}
			for _, c := range f.Changes {
				step := a.Trace.Steps[c.Step-1]
				switch step.Kind {
				case "support":
					if len(c.Evidence) != 1 || c.Evidence[0] > f.Event {
						t.Fatal("future support", mask, f)
					}
					e := events[c.Evidence[0]-1]
					if e.Proof != step.Proof || e.Signal != c.Claim || sources[e.Origin] {
						t.Fatal("recycled origin", mask, f)
					}
					sources[e.Origin] = true
				case "conclusion":
					votes, other := f.Normal, f.Anomaly
					if c.Claim == anomaly {
						votes, other = other, votes
					}
					if votes < 2 || votes <= other || len(step.Uses) != 2 || f.HeldTie {
						t.Fatal("premature", mask, f)
					}
					issued = c.Claim
				case "fact":
					if len(step.Uses) > 0 && (len(step.Uses) != 2 || f.Normal+f.Anomaly < 3 || f.Normal*f.Anomaly > 0) {
						t.Fatal("unsafe distribution", mask, f)
					}
				}
			}
			if f.Verdict != unknown && f.Verdict != issued {
				t.Fatal("verdict without publication", mask, f)
			}
		}
		for _, truth := range []string{normal, anomaly} {
			result := score(truth, a)
			if result.Premature != 0 || result.ReusedAfterConflict != 0 {
				t.Fatal(mask, result)
			}
		}
	}
}

func TestConsensusRegressionChecks(t *testing.T) {
	old := Metrics{Cases: 10, Correct: 5, Abstained: 4, PreviouslyWrong: 4, Corrected: 2, WrongWithCounter: 3, CounterCorrected: 1, Propagated: 3}
	r := Report{Pairs: 10, Previous: &old, Review: old, Baseline: Metrics{Correct: 6}}
	r.Review.Correct, r.Review.Abstained, r.Review.CounterCorrected, r.Review.Conclusions = 6, 3, 2, 8
	if failed := Improvement(r); len(failed) > 0 {
		t.Fatal(failed)
	}
	r.Review.Correct = 5
	r.Review.PreviouslyWrong = 0
	r.Review.WrongWithCounter = 0
	r.Review.Abstained = 4
	r.Review.Propagated++
	r.Review.Premature++
	r.Review.ReusedAfterConflict++
	failed := Improvement(r)
	if !slices.Equal(failed, []string{"accuracy", "coverage", "correction_rate", "counter_correction_rate", "correction_gain", "propagated", "premature", "reused_after_conflict", "net_gain"}) {
		t.Fatal(failed)
	}
}
