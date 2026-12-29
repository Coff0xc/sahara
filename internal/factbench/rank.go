package factbench

// PairRank is a lead for human inspection. Mutual nearest neighbours are
// not hypothesis tests and must never change the vote count or verdict.
type PairRank struct {
	Left    string `json:"left"`
	Right   string `json:"right"`
	History int    `json:"history"`
	Excess  int    `json:"excess"`
}

// For signs i,j and two distinct external witnesses k,l, compare
// E[ij] E[kl] with E[ik] E[jl]. Under independent symmetric reader errors
// both factor into the product of four reader skills. Average over ordered
// external pairs inside each case so a large receipt set has only one vote.
// Changes of population and common conditions can still confound this rank.
type moments struct {
	n              int
	ij, kl, ik, jl float64
}
type ranks map[[2]string]moments

func (r ranks) observe(events []Event) {
	sign := func(e Event) int {
		if e.Signal == anomaly {
			return 1
		}
		return -1
	}
	m := len(events) - 2
	if m < 2 {
		return
	}
	total := 0
	for _, e := range events {
		total += sign(e)
	}
	for i, e := range events {
		for _, p := range events[:i] {
			key := sourcePair(e.Origin, p.Origin)
			a, b := sign(e), sign(p)
			if key[0] != e.Origin {
				a, b = b, a
			}
			s := total - a - b
			x := r[key]
			x.n++
			x.ij += float64(a * b)
			x.kl += float64(s*s-m) / float64(m*(m-1))
			x.ik += float64(a*s) / float64(m)
			x.jl += float64(b*s) / float64(m)
			r[key] = x
		}
	}
}

func (x moments) excess() int {
	if x.n < 2 {
		return 0
	}
	return int(10000*(x.ij*x.kl-x.ik*x.jl)/float64(x.n*(x.n+2)) + 0.5)
}

func (r ranks) strongest(key [2]string) (PairRank, bool) {
	x := r[key]
	top := x.excess()
	if top <= 0 {
		return PairRank{}, false
	}
	for other, z := range r {
		if other != key && (other[0] == key[0] || other[0] == key[1] || other[1] == key[0] || other[1] == key[1]) && z.excess() >= top {
			return PairRank{}, false
		}
	}
	return PairRank{key[0], key[1], x.n, top}, true
}

// Equal-weight pooling avoids counting overlapping history twice. Round
// the final rational estimate only once. Sparse panels fall back to the
// available historical reference instead of a fabricated observation.
func pooledWeight(x SourceAssessment) int {
	num, den := int64(x.Agreed+1), int64(x.History+2)
	if *x.PanelHistory > 0 {
		a, b := int64(*x.PanelAgreed+1), int64(*x.PanelHistory+2)
		num, den = num*b+a*den, 2*den*b
	}
	return int((10000*num + den/2) / den)
}

// One low historical rating cannot cancel a fresh supporting origin.
// Such a pair is local only and requires a separate non-low witness,
// no grouped origins and no trusted contrary quorum.
func (b *reliabilityBoard) witnessesFor(events []Event, groups map[int]sourceGroup, winner string) ([2]Event, bool, bool) {
	pair, ok := b.choose(events, groups, winner)
	q := &b.quality
	keep := b.decision != 0 && b.claim == winner
	if !b.blocked(groups, winner) && ok && (!keep || b.independent(groups)) {
		return pair, true, !q.confirms(winner)
	}
	if q.Ranked == nil || len(q.Links) > 0 || q.counterQuorum(groups, winner) {
		return pair, false, false
	}
	for _, s := range q.Sources {
		e := events[s.EventID-1]
		if !s.Low && e.Signal == winner && e.ID > b.spent[winner] {
			for _, other := range b.votes[winner] {
				if other.ID != e.ID && other.ID > b.spent[winner] {
					if other.ID < e.ID {
						return [2]Event{other, e}, true, true
					}
					return [2]Event{e, other}, true, true
				}
			}
		}
	}
	return pair, false, false
}
