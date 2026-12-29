package factbench

import (
	"fmt"
	"strings"
)

// R7 keeps raw votes visible and uses quality only as an additional check.
// No reliability score can override a raw tie or create a minority verdict.
type reliabilityBoard struct {
	settlingBoard
	quality   ReliabilityCase
	witnesses [2]Event
}

func (h sourceHistory) review(events []Event, original int) (Arm, *ReliabilityCase) {
	var b reliabilityBoard
	b.board = board{arm: Arm{Verdict: unknown, Trace: Trace{Source: "synthetic"}},
		origins: map[string]bool{}, proofs: map[string]bool{}, votes: map[string][]Event{}, spent: map[string]int{}}
	if h.localReview {
		b.quality.Limited = new(bool)
	}
	b.quality.Links = []SourceLink{}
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
			b.quality.appendSource(l, e)
			if h.localReview {
				s := &b.quality.Sources[len(b.quality.Sources)-1]
				gap := 2*s.Agreed - s.History
				trusted := gap > 0 && gap*gap*10000 > 196*196*s.History
				s.Trusted = &trusted
			}
			f.Action = b.check(&f, events[:i+1], i >= original)
		}
		b.record(f)
	}
	return b.arm, &b.quality
}

func (b *reliabilityBoard) recall(f *Frame, e Event) {
	if b.derived == 0 {
		return
	}
	proof := digest(fmt.Sprintf("unshare/%d/%s", b.derived, e.Proof))
	b.add(f, Step{Kind: "withdraw", Target: b.derived, Proof: proof}, "reviewer", b.claim, e.ID)
	f.Invalidated = append(f.Invalidated, b.derived)
	b.derived = 0
}

func (b *reliabilityBoard) object(f *Frame, e Event) {
	first := b.witnesses[0]
	proof := digest(fmt.Sprintf("counter/%d/%s/%s", b.root, first.Proof, e.Proof))
	b.add(f, Step{Kind: "counter", Target: b.root, Proof: proof}, "reviewer", e.Signal, first.ID, e.ID)
	b.recall(f, e)
}

// Pick separate eligible groups. A previously withdrawn branch cannot be
// reissued from its old support. The representative must actually have the
// weight used by the group in the cross-check.
func (b *reliabilityBoard) choose(events []Event, groups map[int]sourceGroup, winner string) ([2]Event, bool) {
	var pair [2]Event
	first := 0
	for _, s := range b.quality.Sources {
		g := groups[s.Group]
		if s.Low || s.EventID <= b.spent[winner] || g.signal != winner || s.Weight != g.weight || s.Group == first {
			continue
		}
		e := events[s.EventID-1]
		if first == 0 {
			pair[0], first = e, s.Group
		} else {
			pair[1] = e
			return pair, true
		}
	}
	return pair, false
}

func (b *reliabilityBoard) independent(groups map[int]sourceGroup) bool {
	first := 0
	for _, s := range b.quality.Sources {
		if s.EventID != b.witnesses[0].ID && s.EventID != b.witnesses[1].ID {
			continue
		}
		if s.Low || groups[s.Group].signal != b.claim {
			return false
		}
		if first != 0 {
			return first != s.Group
		}
		first = s.Group
	}
	return false
}

func (b *reliabilityBoard) check(f *Frame, events []Event, supplement bool) string {
	e := events[len(events)-1]
	q := &b.quality
	groups := q.reconcile(events)
	q.Quarantined = false
	if q.Limited != nil {
		*q.Limited = false
	}
	if len(b.origins) == 1 {
		b.witnesses[0] = e
		b.propose(f, e)
		return "hold"
	}
	if b.decision != 0 && e.Signal != b.claim {
		b.object(f, e)
	}
	n, a := len(b.votes[normal]), len(b.votes[anomaly])
	unanimous := n == 0 || a == 0
	clean := len(q.Links) == 0
	for _, s := range q.Sources {
		if s.Low {
			clean = false
		}
	}
	if !clean {
		b.recall(f, e)
	}
	canShare := supplement && unanimous && len(b.origins) >= 3 && b.decision != 0 && b.derived == 0
	if canShare && !clean {
		q.Withheld = true
	}
	if n == a {
		b.arm.Verdict = unknown
		if b.decision != 0 {
			return "suspend"
		}
		return "isolate"
	}
	winner := normal
	if a > n {
		winner = anomaly
	}
	keep := b.decision != 0 && winner == b.claim
	pair, ok := b.choose(events, groups, winner)
	if !q.confirms(winner) || !ok || keep && !b.independent(groups) {
		// A historical peer alarm is not independent contrary evidence.
		// Separate local disposition from downstream authorization.
		if q.Limited != nil && !q.counterQuorum(groups, winner) {
			raw, ready := b.localPair(events, winner)
			if keep || ready {
				if keep {
					b.arm.Verdict = winner
				} else {
					b.publishVerified(f, raw)
				}
				*q.Limited = true
				return "local"
			}
		}
		q.Quarantined = true
		b.arm.Verdict = unknown
		return "quarantine"
	}
	if keep {
		if b.arm.Verdict == unknown {
			b.arm.Verdict = winner
			return "resume"
		}
		if e.Signal != winner {
			return "dissent"
		}
		if !unanimous {
			return "monitor"
		}
		if canShare && clean {
			b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.root, b.second}}, "correlation", winner, e.ID)
			b.confirm(f, e)
			return "share"
		}
		return "confirm"
	}
	return b.publishVerified(f, pair)
}

// A single uncorroborated dissenting observation cannot independently
// invalidate a strict raw majority. A co-disagreeing family counts once.
func (q *ReliabilityCase) counterQuorum(groups map[int]sourceGroup, winner string) bool {
	first := 0
	for _, s := range q.Sources {
		g := groups[s.Group]
		if s.Trusted == nil || !*s.Trusted || g.signal == winner || g.signal == unknown {
			continue
		}
		if first != 0 && first != s.Group {
			return true
		}
		first = s.Group
	}
	return false
}

// Prefer independent families even for a local disposition. The secondary
// witness is never the same origin or proof. Never revive retired support.
func (b *reliabilityBoard) localPair(events []Event, winner string) ([2]Event, bool) {
	var pair [2]Event
	first := 0
	for _, s := range b.quality.Sources {
		e := events[s.EventID-1]
		if e.Signal != winner || e.ID <= b.spent[winner] {
			continue
		}
		if first == 0 {
			first = s.Group
			pair[0] = e
			continue
		}
		pair[1] = e
		if s.Group != first {
			break
		}
	}
	return pair, pair[1].ID != 0
}

func (b *reliabilityBoard) publishVerified(f *Frame, pair [2]Event) string {
	reverse := b.decision != 0
	next := pair[0].Signal
	if pair[0].ID != b.witnesses[0].ID {
		if next != b.claim && !reverse {
			b.object(f, pair[1])
		}
		proof := digest(fmt.Sprintf("retire/%d/%s", b.root, pair[1].Proof))
		b.add(f, Step{Kind: "withdraw", Target: b.root, Proof: proof}, "reviewer", b.claim, pair[1].ID)
		f.Invalidated = append(f.Invalidated, b.root)
		if reverse {
			f.Invalidated = append(f.Invalidated, b.decision)
		}
		if next != b.claim {
			b.spent[b.claim] = f.Event
		}
		b.propose(f, pair[0])
	}
	b.witnesses = pair
	b.second = b.add(f, Step{Kind: "fact"}, "triage", next, pair[1].ID)
	b.add(f, Step{Kind: "support", Target: b.second, Proof: pair[1].Proof}, "triage", next, pair[1].ID)
	b.decision = b.add(f, Step{Kind: "conclusion", Uses: []int{b.root, b.second}}, "supervisor", next)
	b.arm.Verdict = next
	if reverse {
		return "correct"
	}
	return "adopt"
}
