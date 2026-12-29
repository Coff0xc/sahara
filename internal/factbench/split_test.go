package factbench

import (
	"reflect"
	"strings"
	"testing"
)

func TestAssociationRanking(t *testing.T) {
	h, p := newSplitHistory(), newSourceHistory()
	h.live.rank, h.all.rank = ranks{}, ranks{}
	for i := range 40 {
		pattern := "NNNNNN"
		if i%2 == 0 {
			pattern = "AANNNN"
		}
		es := orderedVotes(pattern)
		h.learn(es, 6, true)
		p.learn(es, 6, true)
	}
	es := orderedVotes("NNN")
	key := sourcePair(es[0].Origin, es[1].Origin)
	if w, ok := h.live.rank.strongest(key); !ok || w.History != 40 || w.Excess <= 0 {
		t.Fatal(w)
	}
	a, q := h.combine(es, 2, &p)
	if len(*q.Ranked) == 0 || score(anomaly, a).Propagated != 0 {
		t.Fatal(q, a)
	}
	h.live.rank[sourcePair(es[0].Origin, es[2].Origin)] = h.live.rank[key]
	if _, ok := h.live.rank.strongest(key); ok {
		t.Fatal("arbitrary tie break")
	}
}

func TestRankedSafety(t *testing.T) {
	h, p := newSplitHistory(), newSourceHistory()
	h.live.rank, h.all.rank = ranks{}, ranks{}
	es := orderedVotes("NN")
	for _, e := range es {
		h.live.sources[e.Origin] = [2]concordance{{10, 0}, {10, 0}}
		p.live.sources[e.Origin] = concordance{20, 0}
		a, q := h.combine(es, 2, &p)
		if e.ID == 1 && (!*q.Limited || a.Verdict != normal) {
			t.Fatal(q, a)
		}
		if e.ID == 2 && (!q.Quarantined || a.Verdict != unknown) {
			t.Fatal(q, a)
		}
	}
	for mask := range 1 << 9 {
		stream := orderedVotes("NNNNNNNNN")
		for i := range stream {
			if mask&(1<<i) != 0 {
				stream[i].Signal = anomaly
			}
		}
		a, _ := h.combine(stream, 4, &p)
		seen := map[string]bool{}
		for _, s := range a.Trace.Steps {
			if s.Kind == "support" {
				if seen[s.Proof] {
					t.Fatal(mask, "spent proof")
				}
				seen[s.Proof] = true
			}
		}
		for _, f := range a.Timeline {
			if f.Verdict != unknown && (f.Normal == f.Anomaly || max(f.Normal, f.Anomaly) < 2 || (f.Normal > f.Anomaly) != (f.Verdict == normal)) {
				t.Fatal(mask, f)
			}
		}
		m := score(normal, a)
		if m.Premature+m.ReusedAfterConflict != 0 {
			t.Fatal(m)
		}
	}
}

func TestPairedWarning(t *testing.T) {
	h, p := newSplitHistory(), newSourceHistory()
	es := orderedVotes("NNNN")
	key := sourcePair(es[0].Origin, es[1].Origin)
	v := residuals{60, 20, 20, 20}
	p.live.pairs[key] = v
	a, q := h.combine(es, 2, &p)
	if len(*q.Warnings) != 1 || len(q.Links) != 0 || !q.Withheld || a.Verdict != normal {
		t.Fatal(a, q)
	}
	h.live.pairs[key] = v
	a, q = h.combine(es[:2], 2, &p)
	if len(*q.Warnings) != 0 || len(q.Links) != 1 || !q.Quarantined || a.Verdict != unknown {
		t.Fatal(a, q)
	}
	delete(p.live.pairs, key)
	a, q = h.combine(es[:2], 2, &p)
	if a.Verdict != normal || len(*q.Warnings) != 1 || !(*q.Warnings)[0].Split || (*q.Warnings)[0].Peer {
		t.Fatal(q)
	}
}

func TestPairedReliability(t *testing.T) {
	h, p := newSplitHistory(), newSourceHistory()
	es := orderedVotes("ANN")
	for _, e := range es {
		p.live.sources[e.Origin] = concordance{20, 20}
	}
	_, q := h.combine(es, 3, &p)
	if *q.Sources[0].Trusted || q.Sources[0].Weight <= 5000 || q.Sources[0].Weight >= 10000 {
		t.Fatal(q)
	}
	h.live.sources[es[0].Origin] = [2]concordance{{10, 10}, {10, 10}}
	a, q := h.combine(es, 3, &p)
	if !*q.Sources[0].Trusted || a.Timeline[2].Action != "pending" || a.Verdict != normal {
		t.Fatal(a, q)
	}
	for mask := range 1 << 8 {
		stream := orderedVotes("NNNNNNNN")
		for i := range stream {
			if mask&(1<<i) != 0 {
				stream[i].Signal = anomaly
			}
		}
		a, _ = h.combine(stream, 4, &p)
		b, _ := h.combine(stream[:4], 4, &p)
		if !reflect.DeepEqual(a.Timeline[:4], b.Timeline[:4]) {
			t.Fatal(mask)
		}
		m := score(anomaly, a)
		if m.Premature+m.ReusedAfterConflict != 0 {
			t.Fatal(mask, m)
		}
		for _, f := range a.Timeline {
			if f.Normal == f.Anomaly && f.Verdict != unknown {
				t.Fatal(mask, f)
			}
		}
	}
}

func TestSplitReferences(t *testing.T) {
	h := newSplitHistory()
	x := orderedVotes("NNAN")
	key := sourcePair(x[0].Origin, x[1].Origin)
	h.learn(x, 3, true)
	if h.live.pairs[key].count != 0 || h.all.pairs[key].count != 1 || h.all.pairs[key].joint != 0 || h.all.pairs[key].left+h.all.pairs[key].right != 1 {
		t.Fatal("split disagreement censored or counted twice", h)
	}
	duplicate := orderedVotes("NNANAA")
	duplicate[4].Proof = strings.ToUpper(x[1].Proof)
	duplicate[5].Origin = x[0].Origin
	other := newSplitHistory()
	other.learn(duplicate, 3, true)
	if !reflect.DeepEqual(h, other) {
		t.Fatal("duplicate learning")
	}
	for range 40 {
		h.learn(orderedVotes("NNNN"), 3, true)
	}
	_, q := h.review(x, 3)
	if q.Sources[0].History != 40 || !*q.Sources[0].Trusted || q.Sources[3].History != 40 {
		t.Fatal(q)
	}
	h.live.sources[x[0].Origin] = [2]concordance{{20, 20}, {20, 10}}
	if *h.live.assess(x[0]).Trusted {
		t.Fatal("one fold decided trust")
	}
}

func TestSplitConfounds(t *testing.T) {
	h := newSplitHistory()
	for i := range 60 {
		es := orderedVotes("NNNNNN")
		if i%3 == 0 {
			es[0].Signal, es[1].Signal = anomaly, anomaly
		}
		h.learn(es, 6, true)
	}
	a, q := h.review(orderedVotes("NN"), 2)
	if a.Verdict != unknown || !q.Quarantined || len(q.Links) == 0 || q.Sources[0].Group != q.Sources[1].Group {
		t.Fatal(q)
	}
	// Two correlated correct-looking receipts can be confirmed by a
	// separate reader, but cannot by themselves seed a shared assertion.
	a, q = h.review(orderedVotes("NNN"), 2)
	if a.Verdict != normal || score(anomaly, a).Propagated != 0 {
		t.Fatal(q, a)
	}
	h = newSplitHistory()
	es := orderedVotes("NNNA")
	for range 12 {
		h.learn(orderedVotes("NNNN"), 2, true)
	}
	a, q = h.review(es, 2)
	if !q.Withheld || score(anomaly, a).Propagated != 0 {
		t.Fatal(q, a)
	}
	for range 12 {
		h.learn(orderedVotes("NNNN"), 4, true)
	}
	a, q = h.review(es, 2)
	if score(anomaly, a).Propagated != 1 || len(a.Timeline[3].Invalidated) == 0 {
		t.Fatal(q, a)
	}
}

func TestSplitWindow(t *testing.T) {
	for mask := range 1 << 9 {
		es := orderedVotes("NNNNNNNNN")
		for i := range es {
			if mask&(1<<i) != 0 {
				es[i].Signal = anomaly
			}
		}
		h := newSplitHistory()
		a, _ := h.review(es, 4)
		for i, f := range a.Timeline[:len(es)] {
			p, _ := h.review(es[:i+1], min(i+1, 4))
			if !reflect.DeepEqual(p.Timeline[:i+1], a.Timeline[:i+1]) {
				t.Fatal("prefix", mask, i)
			}
			if f.Normal == f.Anomaly && f.Verdict != unknown {
				t.Fatal("tie", mask, i)
			}
		}
		if len(a.Timeline) > len(es) {
			last := a.Timeline[len(es)]
			if last.Event != 0 || last.Action != "settle" || last.Anomaly+last.Normal != len(es) || last.AtMS != es[len(es)-1].ReceivedMS {
				t.Fatal(last)
			}
		}
		m := score(normal, a)
		if m.Premature+m.ReusedAfterConflict != 0 {
			t.Fatal(mask, m)
		}
		used := map[string]bool{}
		for _, s := range a.Trace.Steps {
			if s.Kind == "support" {
				if used[s.Proof] {
					t.Fatal("spent evidence", mask)
				}
				used[s.Proof] = true
			}
		}
	}
	h := newSplitHistory()
	a, _ := h.review(orderedVotes("AANNN"), 2)
	m := score(normal, a)
	if m.CounterCorrected != 1 || m.Corrected != 1 || m.WrongConclusions != 1 {
		t.Fatal(m)
	}
}

func TestFixedRecovery(t *testing.T) {
	ok := Metrics{Correct: 1}
	fixed := Metrics{Correct: 1, PreviouslyWrong: 1, Corrected: 1, WrongWithCounter: 1, CounterCorrected: 1}
	bad := Metrics{Wrong: 1, PreviouslyWrong: 1, WrongWithCounter: 1}
	var c Cohort
	c.add(ok, fixed)
	c.add(fixed, ok)
	c.add(bad, fixed)
	c.add(bad, Metrics{Abstained: 1})
	c.add(ok, bad)
	if c.Wrong != 3 || c.Common != 1 || c.CommonAfter != 1 || c.CommonBefore != 0 || c.CounterCommon != 1 || c.CounterAfter != 1 || c.ExcludedCorrections != 1 || c.NewWrong != 2 || c.PreventedCorrect != 1 || c.Prevented != 2 || c.Regressed != 1 || c.Rescued != 1 || c.Unresolved != 1 {
		t.Fatal(c)
	}
}
