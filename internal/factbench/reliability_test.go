package factbench

import (
	"reflect"
	"strings"
	"testing"
)

func TestPeerHistoryIsolation(t *testing.T) {
	h := newSourceHistory()
	es := orderedVotes("ANNNN")
	before, q := h.review(es, 3)
	for _, s := range q.Sources {
		if s.Weight != 5000 || s.Low || s.History != 0 {
			t.Fatal("cold start", s)
		}
	}
	for range 10 {
		h.learn(es, 3, true)
	}
	after, p := h.review(es, 3)
	if p.Sources[0].History != 10 || !p.Sources[0].Low || p.Sources[0].Agreed != 0 ||
		p.Sources[1].History != 0 || p.Sources[3].History != 10 || p.Sources[3].Agreed != 10 {
		t.Fatal("peer or reserve leakage", p)
	}
	if h.live.pairs[sourcePair(es[0].Origin, es[1].Origin)].count != 0 {
		t.Fatal("single peer counted")
	}
	replayed, _ := h.review(es[:3], 3)
	if !reflect.DeepEqual(after.Timeline[:3], replayed.Timeline) || before.Verdict != normal || after.Verdict != normal {
		t.Fatal("prefix diverged")
	}
	// A forwarded copy with another name and upper-case proof, and a new
	// reading from the same source, cannot change a history or add support.
	copy := orderedVotes("ANNNNAA")
	copy[5].Proof = strings.ToUpper(copy[0].Proof)
	copy[6].Origin = copy[0].Origin
	a, b := newSourceHistory(), newSourceHistory()
	a.learn(es, 3, true)
	b.learn(copy, 3, true)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("duplicates trained twice")
	}
	arm, info := h.review(copy, 3)
	if arm.Timeline[5].Action != "duplicate" || arm.Timeline[6].Action != "same_origin" || len(info.Sources) != 5 {
		t.Fatal("repeated vote")
	}
}

func TestCorrelatedSources(t *testing.T) {
	h := newSourceHistory()
	for i := range 40 {
		es := orderedVotes("NNNNNNNN")
		if i%3 == 0 {
			es[0].Signal, es[1].Signal = anomaly, anomaly
		}
		h.learn(es, len(es), true)
	}
	es := orderedVotes("AANA")
	a, q := h.review(es[:3], 3)
	if a.Verdict != unknown || len(q.Links) != 1 || q.Links[0].Joint != 14 || q.Links[0].History != 40 ||
		q.Sources[0].Group != q.Sources[1].Group || !q.Quarantined || q.AnomalyGroups != 1 {
		t.Fatal("common disagreement missed", q)
	}
	b, q := h.review(es, 3)
	if b.Verdict != anomaly || q.Quarantined || q.AnomalyGroups != 2 || !reflect.DeepEqual(a.Timeline, b.Timeline[:3]) {
		t.Fatal("independent witness did not resolve", q)
	}
	_, q = h.review(orderedVotes("ANAA"), 3)
	if q.AnomalyGroups != 2 || q.NormalGroups != 0 {
		t.Fatal("split family voted", q)
	}
	all := orderedVotes("AAAA")
	arm, q := h.review(all, 2)
	if !q.Withheld || arm.Verdict != anomaly || score(normal, arm).Propagated != 0 {
		t.Fatal("unsafe sharing", q)
	}
	// A pair that always agrees with its peers has no residual dependence.
	if (residuals{count: 80}).linked(1) || (residuals{16, 8, 8, 4}).linked(1) {
		t.Fatal("coincidental agreement linked")
	}
	if !(residuals{8, 4, 4, 4}).linked(1) || (residuals{8, 4, 4, 4}).linked(4) {
		t.Fatal("multiplicity adjustment")
	}
}

func TestCredibilityCrossCheck(t *testing.T) {
	h := newSourceHistory()
	weak := orderedVotes("AAN")
	h.live.sources[weak[0].Origin] = concordance{4, 1}
	h.live.sources[weak[1].Origin] = concordance{4, 1}
	h.live.sources[weak[2].Origin] = concordance{10, 10}
	arm, q := h.review(weak, 3)
	if arm.Verdict != unknown || !q.Quarantined || q.AnomalyGroups != 2 || q.AnomalyWeight >= q.NormalWeight {
		t.Fatal("mass veto", q)
	}
	h.live.sources[weak[0].Origin] = concordance{18, 0}
	arm, q = h.review(orderedVotes("AAA"), 3)
	if arm.Timeline[1].Verdict != unknown || arm.Verdict != anomaly || !q.Sources[0].Low {
		t.Fatal("low quality source counted", q)
	}
	last := arm.Trace.Steps[len(arm.Trace.Steps)-1]
	if last.Kind != "conclusion" || last.Uses[0] == 1 {
		t.Fatal("retired observation reused")
	}
}

func TestVerifiedOnlineInvariants(t *testing.T) {
	h := newSourceHistory()
	for mask := range 1 << 8 {
		es := orderedVotes("NNNNNNNN")
		for j := range es {
			if mask&(1<<j) != 0 {
				es[j].Signal = anomaly
			}
		}
		a, _ := h.review(es, 4)
		for j, f := range a.Timeline {
			if f.Verdict != unknown && (f.Normal == f.Anomaly || max(f.Normal, f.Anomaly) < 2 || (f.Verdict == anomaly) != (f.Anomaly > f.Normal)) {
				t.Fatal("ineligible", f)
			}
			p, _ := h.review(es[:j+1], min(j+1, 4))
			if !reflect.DeepEqual(a.Timeline[:j+1], p.Timeline) || !reflect.DeepEqual(a.Trace.Steps[:len(p.Trace.Steps)], p.Trace.Steps) {
				t.Fatal("future evidence", mask, j)
			}
		}
		for _, truth := range []string{anomaly, normal} {
			m := score(truth, a)
			if m.Premature != 0 || m.ReusedAfterConflict != 0 {
				t.Fatal("unsafe publication", mask, m)
			}
		}
	}
}
