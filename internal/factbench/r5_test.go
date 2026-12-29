package factbench

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCollectionIndependence(t *testing.T) {
	base := orderedVotes("AN")
	pool := orderedVotes("ANANNAAANNN")[2:]
	pool[0].Proof = strings.ToUpper(base[0].Proof)
	pool[1].Origin = base[1].Origin
	pool[2].Proof = pool[1].Proof
	pool[3].ReceivedMS = 1
	pool[3].ObservedMS = 1
	pool[4].Channel = "relay"
	pool[5].Proof = strings.Repeat("0", 64)
	pool[6].ObservedMS = 1000
	pool[7].Signal = anomaly
	before := slices.Clone(pool)
	var totals Collection
	es, c := collectEvidence(base, pool, true, &totals)
	statuses := []string{"duplicate", "same_origin", "duplicate", "stale", "invalid", "invalid", "invalid", "accepted", "accepted"}
	for i, x := range c.Checks {
		if x.Status != statuses[i] {
			t.Fatal(i, x)
		}
		if x.Status == "accepted" && (x.EventID <= len(base) || es[x.EventID-1].Proof != x.Proof) {
			t.Fatal("lost receipt binding", x)
		}
	}
	if !reflect.DeepEqual(pool, before) || len(es) != 4 || totals.Rejected != 7 || totals.Admitted != 2 || c.Resolution != "mixed" {
		t.Fatal("collection accounting", es, c, totals)
	}
	es, c = collectEvidence(base, pool, false, &totals)
	if !reflect.DeepEqual(es, base) || len(c.Checks) != 0 || totals.Requested != 1 {
		t.Fatal("disabled collection consumed input")
	}
}

func TestCrossCheckArbitration(t *testing.T) {
	// The original two inputs agree. A contrary reserve reading suspends
	// the decision even though the total still favors that decision.
	es := orderedVotes("AANNN")
	a := crossCheck(es, 2)
	if a.Timeline[1].Verdict != anomaly || a.Timeline[2].Verdict != unknown ||
		a.Timeline[3].Verdict != unknown || a.Verdict != normal ||
		a.Timeline[4].Action != "correct" || score(normal, a).CounterCorrected != 1 {
		t.Fatal(a)
	}
	// A tied reserve cannot reinstate even a clear overall majority.
	b := crossCheck(orderedVotes("AANAA"), 2)
	if b.Timeline[3].Verdict != unknown || b.Verdict != anomaly {
		t.Fatal(b)
	}
	c := crossCheck(orderedVotes("AAAN"), 2)
	if c.Timeline[2].Action != "share" || len(c.Timeline[3].Invalidated) != 1 || c.Verdict != unknown {
		t.Fatal(c)
	}
}

func TestCrossCheckPrefixAndNoTie(t *testing.T) {
	for mask := range 1 << 8 {
		events := orderedVotes("NNNNNNNN")
		for i := range events {
			if mask&(1<<i) != 0 {
				events[i].Signal = anomaly
			}
		}
		for boundary := 1; boundary <= len(events); boundary++ {
			a := crossCheck(events, boundary)
			for j, f := range a.Timeline {
				if f.HeldTie || f.Verdict != unknown && (f.Normal == f.Anomaly || max(f.Normal, f.Anomaly) < 2 ||
					(f.Verdict == anomaly) != (f.Anomaly > f.Normal)) {
					t.Fatal("strict majority", mask, boundary, f)
				}
				if f.Verdict != unknown && j >= boundary {
					support := 0
					for _, e := range events[boundary : j+1] {
						if e.Signal == f.Verdict {
							support++
						}
					}
					if 2*support <= j+1-boundary {
						t.Fatal("missing independent confirmation", mask, boundary, f)
					}
				}
				p := crossCheck(events[:j+1], min(boundary, j+1))
				if !reflect.DeepEqual(p.Timeline, a.Timeline[:j+1]) || !reflect.DeepEqual(p.Trace.Steps, a.Trace.Steps[:len(p.Trace.Steps)]) {
					t.Fatal("future observations affected decision", mask, boundary, j)
				}
			}
			if m := score(normal, a); m.Premature != 0 || m.ReusedAfterConflict != 0 {
				t.Fatal(mask, boundary, m)
			}
		}
	}
}
