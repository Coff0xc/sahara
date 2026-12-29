package factbench

import "strings"

// Two ledgers prevent archived observations (including those of earlier
// cases) from influencing the original window. Neither ledger stores labels.
type splitHistory struct{ live, all splitLedger }
type splitLedger struct {
	sources map[string][2]concordance
	pairs   map[[2]string]residuals
	rank    ranks
}

func newSplitHistory() splitHistory {
	fresh := func() splitLedger { return splitLedger{map[string][2]concordance{}, map[[2]string]residuals{}, nil} }
	return splitHistory{fresh(), fresh()}
}
func (h splitHistory) learn(events []Event, original int, collect bool) {
	h.live.observe(events[:original])
	if collect {
		h.all.observe(events)
	}
}

// Allocate by receipt rank after excluding the tested readers. Each
// referee panel casts a strict vote or abstains. A single noisy referee
// can never create two simultaneous residual errors for a tested pair.
func panels(events []Event, left, right int) (string, string) {
	var balance [2]int
	slot := 0
	for k, e := range events {
		if k == left || k == right {
			continue
		}
		if e.Signal == anomaly {
			balance[slot]++
		} else {
			balance[slot]--
		}
		slot = 1 - slot
	}
	verdict := func(v int) string {
		if v == 0 {
			return unknown
		}
		if v < 0 {
			return normal
		}
		return anomaly
	}
	return verdict(balance[0]), verdict(balance[1])
}

func (l splitLedger) observe(events []Event) {
	unique := make([]Event, 0, len(events))
	seen, origins := map[string]bool{}, map[string]bool{}
	for _, e := range events {
		key := strings.ToLower(e.Proof)
		if seen[key] {
			continue
		}
		seen[key] = true
		if !origins[e.Origin] {
			unique = append(unique, e)
			origins[e.Origin] = true
		}
	}
	if l.rank != nil {
		l.rank.observe(unique)
	}
	for i, e := range unique {
		// Require concordant independent panels, then store alternating
		// validation folds. Inconsistent signs cannot confer high/low trust.
		if a, b := panels(unique, i, -1); a == b && a != unknown {
			folds := l.sources[e.Origin]
			x := &folds[(folds[0].count+folds[1].count)%2]
			x.count++
			if a == e.Signal {
				x.agreed++
			}
			l.sources[e.Origin] = folds
		}
		for j, p := range unique[:i] {
			a, b := panels(unique, j, i)
			if a == unknown || b == unknown {
				continue
			}
			// Keep disagreements between referees. Filtering by agreement
			// here would itself induce correlated errors.
			key := sourcePair(p.Origin, e.Origin)
			u, v := p.Signal != a, e.Signal != b
			if key[0] != p.Origin {
				u, v = v, u
			}
			x := l.pairs[key]
			x.count++
			if u {
				x.left++
			}
			if v {
				x.right++
			}
			if u && v {
				x.joint++
			}
			l.pairs[key] = x
		}
	}
}

func (l splitLedger) assess(e Event) SourceAssessment {
	f := l.sources[e.Origin]
	n, k := f[0].count+f[1].count, f[0].agreed+f[1].agreed
	a, b := 2*f[0].agreed-f[0].count, 2*f[1].agreed-f[1].count
	strong := (a+b)*(a+b)*10000 > 196*196*n
	trusted := strong && a > 0 && b > 0
	return SourceAssessment{Origin: e.Origin, EventID: e.ID, Group: e.ID, Trusted: &trusted, Low: strong && a < 0 && b < 0,
		History: n, Agreed: k, Weight: (10000*(k+1) + (n+2)/2) / (n + 2)}
}

type PairWarning struct {
	Left  string `json:"left"`
	Right string `json:"right"`
	Peer  bool   `json:"peer"`
	Split bool   `json:"split"`
}

// Use the larger leave-one-out ledger for probability estimates. The Wilson
// midpoint uses the same 95% z as the interval test. Overlapping reference
// sets do not create two trials: the panel estimate only checks direction.
func corroborate(s SourceAssessment, peer peerLedger, e Event) SourceAssessment {
	p := peer.assess(e)
	p.PanelHistory, p.PanelAgreed = &s.History, &s.Agreed
	gap := 2*p.Agreed - p.History
	trusted := *s.Trusted && gap > 0 && gap*gap*10000 > 196*196*p.History
	p.Trusted = &trusted
	p.Low = p.Low && s.Low
	const z2 = 196 * 196
	d := int64(10000*p.History + z2)
	p.Weight = int((int64(10000*p.Agreed+z2/2)*10000 + d/2) / d)
	return p
}

func (l splitLedger) append(q *ReliabilityCase, e Event, peer *peerLedger) {
	s := l.assess(e)
	if peer != nil {
		s = corroborate(s, *peer, e)
		if l.rank != nil {
			s.Weight = pooledWeight(s)
		}
	}
	for _, p := range q.Sources {
		key := sourcePair(p.Origin, e.Origin)
		if l.rank != nil {
			if w, ok := l.rank.strongest(key); ok {
				*q.Ranked = append(*q.Ranked, w)
			}
		}
		x := l.pairs[key]
		link := x.linked(len(l.pairs))
		if peer != nil {
			// Neither test is independent of the other. Do not multiply
			// probabilities. Preserve discordant tests as non-voting warnings.
			shared := peer.pairs[key].linked(len(peer.pairs))
			if shared != link {
				*q.Warnings = append(*q.Warnings, PairWarning{key[0], key[1], shared, link})
			}
			link = link && shared
		}
		if !link {
			continue
		}
		q.Links = append(q.Links, SourceLink{Left: key[0], Right: key[1], History: x.count, Joint: x.joint,
			LeftDisagreements: x.left, RightDisagreements: x.right, Comparisons: len(l.pairs)})
		old := s.Group
		s.Group = min(old, p.Group)
		for k, m := range q.Sources {
			if m.Group == old || m.Group == p.Group {
				q.Sources[k].Group = s.Group
			}
		}
	}
	q.Sources = append(q.Sources, s)
}

// An uncertain proxy alone cannot veto two witnesses. Require either
// loss of the independent quorum or a contrary quorum with both historical
// support and greater total weight. No weighted vote can flip a raw vote.
func (b *reliabilityBoard) blocked(groups map[int]sourceGroup, winner string) bool {
	q := &b.quality
	n, other, weight, against := q.NormalGroups, q.AnomalyGroups, q.NormalWeight, q.AnomalyWeight
	if winner == anomaly {
		n, other, weight, against = other, n, against, weight
	}
	return n < 2 || (other >= 2 && against > weight && q.counterQuorum(groups, winner))
}

func (h splitHistory) review(events []Event, original int) (Arm, *ReliabilityCase) {
	return h.combine(events, original, nil)
}

func (h splitHistory) combine(events []Event, original int, peers *sourceHistory) (Arm, *ReliabilityCase) {
	var b reliabilityBoard
	b.board = board{arm: Arm{Verdict: unknown, Trace: Trace{Source: "synthetic"}}, origins: map[string]bool{}, proofs: map[string]bool{}, votes: map[string][]Event{}, spent: map[string]int{}}
	b.quality.Limited = new(bool)
	b.quality.Links = []SourceLink{}
	if peers != nil {
		b.quality.Warnings = &[]PairWarning{}
		if h.live.rank != nil {
			b.quality.Ranked = &[]PairRank{}
		}
	}
	for i, e := range events {
		f := Frame{Event: e.ID, AtMS: e.ReceivedMS}
		key := strings.ToLower(e.Proof)
		switch {
		case b.proofs[key]:
			f.Action = "duplicate"
		case b.origins[e.Origin]:
			b.proofs[key] = true
			f.Action = "same_origin"
		default:
			b.proofs[key], b.origins[e.Origin] = true, true
			b.votes[e.Signal] = append(b.votes[e.Signal], e)
			l := h.live
			if i >= original {
				l = h.all
			}
			var peer *peerLedger
			if peers != nil {
				peer = &peers.live
				if i >= original {
					peer = &peers.all
				}
			}
			l.append(&b.quality, e, peer)
			f.Action = b.reconsider(&f, events[:i+1], i >= original)
		}
		b.record(f)
	}
	if b.pending != "" {
		// A close adds no evidence. The earlier receipt already passed
		// quorum, proof, dependency and quality checks.
		f := Frame{AtMS: events[len(events)-1].ReceivedMS, Action: "settle"}
		groups := b.quality.reconcile(events)
		pair, _, local := b.witnessesFor(events, groups, b.pending)
		b.publishVerified(&f, pair)
		*b.quality.Limited = local
		b.record(f)
	}
	return b.arm, &b.quality
}

func (b *reliabilityBoard) reconsider(f *Frame, events []Event, supplement bool) string {
	e := events[len(events)-1]
	q := &b.quality
	groups := q.reconcile(events)
	q.Quarantined, *q.Limited, b.pending = false, false, ""
	if len(b.origins) == 1 {
		b.witnesses[0] = e
		b.propose(f, e)
		return "hold"
	}
	if b.decision != 0 && e.Signal != b.claim {
		b.object(f, e)
	}
	n, a := len(b.votes[normal]), len(b.votes[anomaly])
	trusted := 0
	clean := len(q.Links) == 0 && (q.Warnings == nil || len(*q.Warnings) == 0) && (q.Ranked == nil || len(*q.Ranked) == 0)
	for _, s := range q.Sources {
		if s.Low {
			clean = false
		}
		if *s.Trusted && (s.EventID == b.witnesses[0].ID || s.EventID == b.witnesses[1].ID || s.EventID == e.ID) {
			trusted++
		}
	}
	if !clean {
		b.recall(f, e)
	}
	if n == a {
		b.arm.Verdict = unknown
		if b.decision != 0 {
			return "suspend"
		}
		return "isolate"
	}
	winner, margin := normal, n-a
	if a > n {
		winner, margin = anomaly, a-n
	}
	keep := b.decision != 0 && winner == b.claim
	share := keep && supplement && (n == 0 || a == 0) && b.derived == 0
	canShare := clean && trusted == 3
	if share && !canShare {
		q.Withheld = true
	}
	pair, ok, local := b.witnessesFor(events, groups, winner)
	if !ok {
		q.Quarantined = true
		b.arm.Verdict = unknown
		return "quarantine"
	}

	if keep {
		resume := b.arm.Verdict == unknown
		b.arm.Verdict = winner
		*q.Limited = local
		if local {
			return "local"
		}
		if resume {
			return "resume"
		}
		if e.Signal != winner {
			return "dissent"
		}
		if n != 0 && a != 0 {
			return "monitor"
		}
		if share && canShare {
			b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.root, b.second}}, "correlation", winner, e.ID)
			b.confirm(f, e)
			return "share"
		}
		return "confirm"
	}
	// Keep a narrow reversal pending. At first publication, separate
	// corroborated independent support from a fragile contested quorum.
	// A warning suppresses sharing, not an independent vote.
	delay := q.Warnings == nil || b.decision != 0 || !clean
	if margin == 1 && !delay {
		support, dissent := false, false
		for _, s := range q.Sources {
			if *s.Trusted {
				if events[s.EventID-1].Signal == winner {
					support = true
				} else {
					dissent = true
				}
			}
		}
		delay = dissent && !support
	}
	// With two consistent references, a fully verified independent pair
	// may correct immediately. Rank-only signals affect downstream use only.
	if (q.Ranked == nil && margin == 1 && delay) || local {
		b.pending = winner
		b.arm.Verdict = unknown
		return "pending"
	}
	return b.publishVerified(f, pair)
}
