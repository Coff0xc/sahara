package factbench

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func incidentHistories() (splitHistory, sourceHistory) {
	h, p := newSplitHistory(), newSourceHistory()
	h.live.rank, h.all.rank = ranks{}, ranks{}
	return h, p
}

func trustReader(h splitHistory, p sourceHistory, e Event) {
	for _, l := range []splitLedger{h.live, h.all} {
		l.sources[e.Origin] = [2]concordance{{10, 10}, {10, 10}}
	}
	for _, l := range []peerLedger{p.live, p.all} {
		l.sources[e.Origin] = concordance{20, 20}
	}
}

func TestIncidentReferral(t *testing.T) {
	h, p := incidentHistories()
	es := orderedVotes("NNNAA")
	for _, i := range []int{3, 4} {
		trustReader(h, p, es[i])
	}
	a, q, j := h.incident(es, 5, p, true)
	x, _, _ := h.incident(es, 5, p, false)
	if !j.Referred || j.Reason != "counter_quorum" || a.Verdict != unknown || !q.Quarantined || x.Verdict != normal || a.Timeline[4].Action != "refer" {
		t.Fatal(a, x, j)
	}
	if score(anomaly, a).Corrected != 0 || score(anomaly, a).WrongWithCounter != 1 {
		t.Fatal("referral credited as correction")
	}
	// Equal residual strength after dropping the strongest must not veto.
	trustReader(h, p, es[0])
	if a, _, j := h.incident(es, 5, p, true); j.Referred || a.Verdict != normal {
		t.Fatal(a, j)
	}
	// The same challenge is not independent when both readers share a group.
	h, p = incidentHistories()
	for _, i := range []int{3, 4} {
		trustReader(h, p, es[i])
	}
	key := sourcePair(es[3].Origin, es[4].Origin)
	v := residuals{60, 20, 20, 20}
	h.live.pairs[key], p.live.pairs[key] = v, v
	if a, _, j := h.incident(es, 5, p, true); j.Referred || a.Verdict != normal {
		t.Fatal(a, j)
	}
}

func TestJointExclusion(t *testing.T) {
	h, p := incidentHistories()
	es := orderedVotes("AANNN")
	a, _, j := h.incident(es, 3, p, true)
	if len(j.Flags) != 1 || j.Flags[0].Signal != anomaly || j.Flags[0].Supporting != 0 || j.Flags[0].Opposing != 3 || a.Verdict != normal || score(normal, a).CounterCorrected != 1 {
		t.Fatal(j, a)
	}
	if a, _, j := h.incident(es[:4], 3, p, true); a.Verdict != unknown || len(j.Flags) != 0 || j.Referred {
		t.Fatal("tie")
	}
	copy := orderedVotes("AANNNAA")
	copy[5].Proof = strings.ToUpper(es[4].Proof)
	copy[6].Origin = es[0].Origin
	_, q, b := h.incident(copy, 3, p, true)
	if len(q.Sources) != 5 || !reflect.DeepEqual(j, b) {
		t.Fatal("forwarded evidence")
	}
}

func TestIncidentPublication(t *testing.T) {
	h, p := incidentHistories()
	es := orderedVotes("NNNNA")
	for _, e := range es {
		trustReader(h, p, e)
	}
	a, _, _ := h.incident(es, 2, p, true)
	if a.Timeline[2].Action == "share" || a.Timeline[3].Action != "share" || len(a.Timeline[4].Invalidated) == 0 || score(anomaly, a).Propagated != 1 {
		t.Fatal(a)
	}
	if a, _, _ := h.incident(es, 3, p, true); score(anomaly, a).Propagated != 0 {
		t.Fatal("one unused archive record shared")
	}
}

func TestIncidentCausality(t *testing.T) {
	h, p := incidentHistories()
	for i, e := range orderedVotes("NNNNNNNN") {
		if i%2 == 0 {
			trustReader(h, p, e)
		}
	}
	for mask := range 1 << 8 {
		es := orderedVotes("NNNNNNNN")
		for i := range es {
			if mask&(1<<i) != 0 {
				es[i].Signal = anomaly
			}
		}
		for _, guard := range []bool{false, true} {
			a, _, _ := h.incident(es, 4, p, guard)
			for i, f := range a.Timeline {
				b, _, _ := h.incident(es[:i+1], min(i+1, 4), p, guard)
				if !reflect.DeepEqual(b.Timeline, a.Timeline[:i+1]) || !reflect.DeepEqual(b.Trace.Steps, a.Trace.Steps[:len(b.Trace.Steps)]) {
					t.Fatal(mask, "future leak")
				}
				if f.Verdict != unknown && (f.Normal == f.Anomaly || max(f.Normal, f.Anomaly) < 2 || (f.Normal > f.Anomaly) != (f.Verdict == normal)) {
					t.Fatal(f)
				}
			}
			seen := map[string]bool{}
			for _, s := range a.Trace.Steps {
				if s.Kind == "support" {
					if seen[s.Proof] {
						t.Fatal("duplicate support")
					}
					seen[s.Proof] = true
				}
			}
			if m := score(normal, a); m.Premature+m.ReusedAfterConflict != 0 {
				t.Fatal(mask, m)
			}
		}
	}
}

func TestTerminalBounds(t *testing.T) {
	r := Report{Pairs: 3, Limits: &Limits{Correct: 1, Eligible: 2}, Previous: &Metrics{Abstained: 2}, Reference: &Metrics{Abstained: 1, Correct: 1, FalseNegatives: 1}, R4: &Metrics{Abstained: 1, Correct: 1, FalseNegatives: 1}}
	for _, truth := range []string{normal, anomaly, anomaly} {
		sign := normal
		frame := Frame{Normal: 2}
		if len(r.Cases) == 2 {
			frame.Anomaly = 2
			sign = unknown
		}
		r.Cases = append(r.Cases, Case{Truth: truth, Review: Arm{Timeline: []Frame{frame}}, R4: &Arm{Verdict: sign}, ReferenceVerdict: sign})
	}
	f := terminalBounds(r)
	if !slices.Equal(f.Blockers, []string{"accuracy", "coverage"}) || f.MinFN != 1 || f.MinMissed != 2 || f.RequiredDecided != 3 {
		t.Fatal(f)
	}
	r.Reference = &Metrics{Abstained: 2}
	if f = terminalBounds(r); !slices.Equal(f.Blockers, []string{"false_negatives"}) {
		t.Fatal(f)
	}
}
