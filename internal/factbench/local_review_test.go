package factbench

import (
	"reflect"
	"testing"
)

func TestLocalReviewBoundaries(t *testing.T) {
	h := newSourceHistory()
	h.localReview = true
	es := orderedVotes("AAANN")
	for i, e := range es {
		record := concordance{15, 0}
		if i >= 3 {
			record.agreed = 15
		}
		h.live.sources[e.Origin] = record
		h.all.sources[e.Origin] = record
	}
	// Shared history alone cannot veto an unopposed pair, but it must
	// prevent exporting their conclusion beyond the current case.
	a, q := h.review(es[:3], 2)
	if a.Verdict != anomaly || !*q.Limited || q.Quarantined || !q.Withheld || score(normal, a).Propagated != 0 {
		t.Fatal(a, q)
	}
	b, q := h.review(es, 2)
	if b.Timeline[3].Verdict != anomaly || b.Verdict != unknown || *q.Limited || !q.Quarantined {
		t.Fatal("independent counter-quorum", b, q)
	}
	h.all.pairs[sourcePair(es[3].Origin, es[4].Origin)] = residuals{20, 10, 10, 10}
	b, q = h.review(es, 2)
	if len(q.Links) != 1 || b.Verdict != anomaly || !*q.Limited || q.Quarantined {
		t.Fatal("correlated counter pair counted twice", q)
	}
	x := orderedVotes("AANN")
	a, q = h.review(x, 4)
	if a.Verdict != unknown || *q.Limited || q.Quarantined {
		t.Fatal("tie")
	}
}

func TestLocalReviewOnline(t *testing.T) {
	h := newSourceHistory()
	h.localReview = true
	for i, e := range orderedVotes("NNNNNNNN") {
		h.live.sources[e.Origin] = concordance{20, 10 * (i % 3)}
		h.all.sources[e.Origin] = concordance{20, 10 * ((i + 1) % 3)}
	}
	for mask := range 1 << 8 {
		es := orderedVotes("NNNNNNNN")
		for i := range es {
			if mask&(1<<i) != 0 {
				es[i].Signal = anomaly
			}
		}
		a, _ := h.review(es, 4)
		for i, f := range a.Timeline {
			if f.Verdict != unknown && (f.Normal == f.Anomaly || max(f.Normal, f.Anomaly) < 2 || (f.Verdict == anomaly) != (f.Anomaly > f.Normal)) {
				t.Fatal(mask, f)
			}
			p, _ := h.review(es[:i+1], min(i+1, 4))
			if !reflect.DeepEqual(p.Timeline, a.Timeline[:i+1]) || !reflect.DeepEqual(p.Trace.Steps, a.Trace.Steps[:len(p.Trace.Steps)]) {
				t.Fatal("prefix", mask, i)
			}
		}
		seen := map[string]bool{}
		for _, step := range a.Trace.Steps {
			if step.Kind == "support" {
				if seen[step.Proof] {
					t.Fatal("support reused", mask)
				}
				seen[step.Proof] = true
			}
		}
		m := score(normal, a)
		if m.Premature != 0 || m.ReusedAfterConflict != 0 {
			t.Fatal(m)
		}
	}
}
