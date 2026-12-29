package factbench

import (
	"math/big"
	"strings"
)

// A ledger belongs to one replay, never to a process or another suite.
// Live sources only see live history. A retained observation can consult the
// augmented history, but only after that specific observation arrives.
type sourceHistory struct {
	live, all   peerLedger
	localReview bool
}
type concordance struct{ count, agreed int }
type residuals struct{ count, left, right, joint int }
type peerLedger struct {
	sources map[string]concordance
	pairs   map[[2]string]residuals
}

func newSourceHistory() sourceHistory {
	ledger := func() peerLedger { return peerLedger{map[string]concordance{}, map[[2]string]residuals{}} }
	return sourceHistory{live: ledger(), all: ledger()}
}

func (h sourceHistory) learn(events []Event, original int, collect bool) {
	h.live.observe(events[:original])
	if collect {
		h.all.observe(events)
	}
}

func sourcePair(a, b string) [2]string {
	if a > b {
		a, b = b, a
	}
	return [2]string{a, b}
}

// Leave the entire tested pair out of the reference. Agreement with peers
// is a proxy, not a label. Ties and single witnesses supply no reference.
func (l peerLedger) observe(events []Event) {
	origins, proofs := map[string]bool{}, map[string]bool{}
	unique := make([]Event, 0, len(events))
	for _, e := range events {
		key := strings.ToLower(e.Proof)
		if proofs[key] {
			continue
		}
		proofs[key] = true
		if !origins[e.Origin] {
			origins[e.Origin] = true
			unique = append(unique, e)
		}
	}
	reference := func(i, j int) string {
		n, a := 0, 0
		for k, e := range unique {
			if k == i || k == j {
				continue
			}
			if e.Signal == anomaly {
				a++
			} else {
				n++
			}
		}
		if a >= 2 && a > n {
			return anomaly
		}
		if n >= 2 && n > a {
			return normal
		}
		return unknown
	}
	for i, e := range unique {
		if vote := reference(i, -1); vote != unknown {
			s := l.sources[e.Origin]
			s.count++
			if e.Signal == vote {
				s.agreed++
			}
			l.sources[e.Origin] = s
		}
		for j, p := range unique[:i] {
			vote := reference(i, j)
			if vote == unknown {
				continue
			}
			key := sourcePair(e.Origin, p.Origin)
			x := l.pairs[key]
			x.count++
			a, b := e.Signal != vote, p.Signal != vote
			if key[0] != e.Origin {
				a, b = b, a
			}
			if a {
				x.left++
			}
			if b {
				x.right++
			}
			if a && b {
				x.joint++
			}
			l.pairs[key] = x
		}
	}
}

// One-sided Fisher exact test of excess joint disagreement conditional on
// margins. Compare the hypergeometric tail with 0.05 / number of pairs
// using integers. A link signals dependence worth checking, not causality.
func (x residuals) linked(comparisons int) bool {
	if comparisons < 1 || x.joint*x.count <= x.left*x.right {
		return false
	}
	choose := func(n, k int) *big.Int { return new(big.Int).Binomial(int64(n), int64(k)) }
	denom := choose(x.count, x.right)
	sum := new(big.Int)
	for j := x.joint; j <= min(x.left, x.right); j++ {
		sum.Add(sum, new(big.Int).Mul(choose(x.left, j), choose(x.count-x.left, x.right-j)))
	}
	return sum.Mul(sum, big.NewInt(int64(20*comparisons))).Cmp(denom) <= 0
}

func (l peerLedger) assess(e Event) SourceAssessment {
	x := l.sources[e.Origin]
	// Inverting the 95% Wilson interval at 1/2 gives the same decision
	// without rounding the endpoints. Cold-start observations are neutral.
	gap := x.count - 2*x.agreed
	low := gap > 0 && gap*gap*10000 > 196*196*x.count
	den := x.count + 2
	weight := (10000*(x.agreed+1) + den/2) / den
	return SourceAssessment{EventID: e.ID, Origin: e.Origin, History: x.count, Agreed: x.agreed, Weight: weight, Low: low, Group: e.ID}
}

// Components can grow as new receipts arrive. Use the earliest event as
// the stable representative, with no dependence on map iteration order.
func (q *ReliabilityCase) appendSource(l peerLedger, e Event) {
	s := l.assess(e)
	for _, p := range q.Sources {
		key := sourcePair(p.Origin, s.Origin)
		x := l.pairs[key]
		if !x.linked(len(l.pairs)) {
			continue
		}
		q.Links = append(q.Links, SourceLink{Left: key[0], Right: key[1], History: x.count, Joint: x.joint,
			LeftDisagreements: x.left, RightDisagreements: x.right, Comparisons: len(l.pairs)})
		old := s.Group
		s.Group = min(s.Group, p.Group)
		for k, m := range q.Sources {
			if m.Group == p.Group || m.Group == old {
				q.Sources[k].Group = s.Group
			}
		}
	}
	q.Sources = append(q.Sources, s)
}

type sourceGroup struct {
	signal string
	weight int
}

func (q *ReliabilityCase) reconcile(events []Event) map[int]sourceGroup {
	groups := map[int]sourceGroup{}
	for _, s := range q.Sources {
		g := groups[s.Group]
		signal := events[s.EventID-1].Signal
		if g.signal == "" {
			g.signal = signal
		} else if g.signal != signal {
			g.signal = unknown
		}
		if !s.Low {
			g.weight = max(g.weight, s.Weight)
		}
		groups[s.Group] = g
	}
	q.NormalGroups, q.AnomalyGroups, q.NormalWeight, q.AnomalyWeight = 0, 0, 0, 0
	for _, g := range groups {
		if g.weight == 0 {
			continue
		}
		switch g.signal {
		case normal:
			q.NormalGroups++
			q.NormalWeight += g.weight
		case anomaly:
			q.AnomalyGroups++
			q.AnomalyWeight += g.weight
		}
	}
	return groups
}

func (q *ReliabilityCase) confirms(winner string) bool {
	n, a, nw, aw := q.NormalGroups, q.AnomalyGroups, q.NormalWeight, q.AnomalyWeight
	if winner == normal {
		return n >= 2 && n > a && nw > aw
	}
	return winner == anomaly && a >= 2 && a > n && aw > nw
}

func (s *ReliabilitySummary) include(r *ReliabilityCase) {
	if r.Limited != nil && *r.Limited {
		(*s.Limited)++
	}
	s.Assessed += len(r.Sources)
	s.Linked += len(r.Links)
	for _, x := range r.Sources {
		if x.Low {
			s.Low++
		}
	}
	if r.Quarantined {
		s.Quarantined++
	}
	if r.Withheld {
		s.Withheld++
	}
}
