package factbench

import (
	"math/big"
	"strings"
)

// Histories estimate agreement, never truth. Count only the positive
// part of twice the Beta(1,1) posterior mean minus one. A weak observer
// cannot turn into evidence for the opposite sign.
func netSupport(n, k int) *big.Rat {
	return big.NewRat(int64(max(0, 2*k-n)), int64(n+2))
}

// Test removal of the strongest challenger independently in each history.
// Exact fractions avoid a map iteration order or numeric tie deciding a case.
// The two histories overlap, so their likelihoods must not be multiplied.
func robustCounter(q *ReliabilityCase, groups map[int]sourceGroup, winner string) bool {
	if !q.counterQuorum(groups, winner) {
		return false
	}
	for _, panelsOnly := range []bool{false, true} {
		strength := map[int]*big.Rat{}
		for _, s := range q.Sources {
			g := groups[s.Group]
			if g.signal == unknown || g.signal != winner && !*s.Trusted {
				continue
			}
			n, k := s.History, s.Agreed
			if panelsOnly {
				n, k = *s.PanelHistory, *s.PanelAgreed
			}
			x := netSupport(n, k)
			if v := strength[s.Group]; v == nil || x.Cmp(v) > 0 {
				strength[s.Group] = x
			}
		}
		net, strongest := new(big.Rat), new(big.Rat)
		for key, x := range strength {
			if groups[key].signal == winner {
				net.Sub(net, x)
				continue
			}
			net.Add(net, x)
			if x.Cmp(strongest) > 0 {
				strongest = x
			}
		}
		if net.Cmp(strongest) <= 0 {
			return false
		}
	}
	return true
}

// Co-membership in an upstream family and joint errors on this alert are
// different targets. Mask both tested votes, require two contrary origins
// and recheck against the entire current prefix. Never infer a direction on
// a raw tie. Findings are recomputed on new evidence, not carried forward.
func jointFlags(es []Event, q *ReliabilityCase, n, a int, challenge bool) []JointFlag {
	flags := []JointFlag{}
	if n == a {
		return flags
	}
	for i, s := range q.Sources {
		sign := es[s.EventID-1].Signal
		agree, oppose := n, a
		if sign == anomaly {
			agree, oppose = a, n
		}
		if oppose < 2 || oppose <= agree-2 || oppose <= agree && !challenge {
			continue
		}
		for _, p := range q.Sources[:i] {
			if es[p.EventID-1].Signal != sign {
				continue
			}
			key := sourcePair(p.Origin, s.Origin)
			flags = append(flags, JointFlag{Left: key[0], Right: key[1], Signal: sign, Supporting: agree - 2, Opposing: oppose})
		}
	}
	return flags
}

type incidentBoard struct {
	reliabilityBoard
	joint JointCase
}

// Independent replays for the primary policy and its no-referral control.
// Training, scoring and the generator are outside this function.
func (h splitHistory) incident(es []Event, original int, peers sourceHistory, referrals bool) (Arm, *ReliabilityCase, *JointCase) {
	var b incidentBoard
	b.board = board{arm: Arm{Verdict: unknown, Trace: Trace{Source: "synthetic"}}, origins: map[string]bool{}, proofs: map[string]bool{}, votes: map[string][]Event{}, spent: map[string]int{}}
	b.quality = ReliabilityCase{Limited: new(bool), Links: []SourceLink{}, Warnings: &[]PairWarning{}, Ranked: &[]PairRank{}}
	for i, e := range es {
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
			l, p := h.live, peers.live
			if i >= original {
				l, p = h.all, peers.all
			}
			l.append(&b.quality, e, &p)
			f.Action = b.updateIncident(&f, es[:i+1], original, referrals)
		}
		b.record(f)
	}
	return b.arm, &b.quality, &b.joint
}

// Case-local judgments never grant authority to publish downstream. A
// reusable fact also needs two unused, trusted archive confirmations after
// the decision. Each support is traceable and can be used only once.
func (b *incidentBoard) shareIncident(f *Frame, es []Event, original int) bool {
	q := &b.quality
	if *q.Limited || len(q.Links)+len(*q.Ranked)+len(*q.Warnings) > 0 {
		return false
	}
	confirmed := 0
	var archives []Event
	for _, s := range q.Sources {
		if s.Low {
			return false
		}
		if !*s.Trusted {
			continue
		}
		if s.EventID == b.witnesses[0].ID || s.EventID == b.witnesses[1].ID {
			confirmed++
			continue
		}
		if s.EventID > original && s.EventID > b.witnesses[1].ID {
			archives = append(archives, es[s.EventID-1])
		}
	}
	if confirmed != 2 || len(archives) < 2 {
		return false
	}
	u, v := archives[0], archives[1]
	b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.root, b.second}}, "correlation", b.claim, u.ID, v.ID)
	b.confirm(f, u)
	b.confirm(f, v)
	return true
}

func (b *incidentBoard) updateIncident(f *Frame, es []Event, original int, referrals bool) string {
	e := es[len(es)-1]
	q := &b.quality
	groups := q.reconcile(es)
	n, a := len(b.votes[normal]), len(b.votes[anomaly])
	winner := normal
	if a > n {
		winner = anomaly
	}
	challenge := n != a && robustCounter(q, groups, winner)
	b.joint = JointCase{Flags: jointFlags(es, q, n, a, challenge)}
	q.Quarantined, *q.Limited = false, false
	if len(b.origins) == 1 {
		b.witnesses[0] = e
		b.propose(f, e)
		return "hold"
	}
	if b.decision != 0 && e.Signal != b.claim {
		b.object(f, e)
	}
	if b.derived != 0 {
		risk := len(q.Links)+len(*q.Warnings)+len(*q.Ranked) > 0
		for _, s := range q.Sources {
			risk = risk || s.Low
		}
		if risk {
			b.recall(f, e)
		}
	}
	if n == a {
		b.arm.Verdict = unknown
		if b.decision != 0 {
			return "suspend"
		}
		return "isolate"
	}
	if referrals && challenge {
		b.joint.Referred, b.joint.Reason = true, "counter_quorum"
		q.Quarantined = true
		b.arm.Verdict = unknown
		return "refer"
	}
	keep := b.decision != 0 && b.claim == winner
	pair, ok := b.choose(es, groups, winner)
	local := challenge || !ok || !q.confirms(winner) || keep && !b.independent(groups)
	if !ok && !keep {
		pair, ok = b.localPair(es, winner)
		if !ok {
			b.arm.Verdict = unknown
			return "hold"
		}
	}
	*q.Limited = local
	if !keep {
		action := b.publishVerified(f, pair)
		if local {
			return "local"
		}
		return action
	}
	resumed := b.arm.Verdict == unknown
	b.arm.Verdict = winner
	if (n == 0 || a == 0) && e.ID > original && b.derived == 0 {
		if b.shareIncident(f, es, original) {
			return "share"
		}
		q.Withheld = true
	}
	switch {
	case local:
		return "local"
	case resumed:
		return "resume"
	case e.Signal != winner:
		return "dissent"
	case n != 0 && a != 0:
		return "monitor"
	default:
		return "confirm"
	}
}
