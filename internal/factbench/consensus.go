package factbench

import "fmt"

// The adjudicator supplies neither labels nor a case identifier. The only
// inputs used for decisions are signal, distinct origin and proof identity.
// The frame records the published decision at the end of each prefix.
func consensus(events []Event) Arm {
	b := reviewBoard{board: board{arm: Arm{Verdict: unknown, Trace: Trace{Source: "synthetic"}},
		origins: map[string]bool{}, proofs: map[string]bool{}, votes: map[string][]Event{}, spent: map[string]int{}}}
	for _, e := range events {
		f := Frame{Event: e.ID, AtMS: e.ReceivedMS}
		f.Action = b.observe(&f, e)
		f.Normal, f.Anomaly = len(b.votes[normal]), len(b.votes[anomaly])
		f.Verdict = b.arm.Verdict
		f.HeldTie = f.Normal == f.Anomaly && f.Verdict != unknown
		b.arm.Timeline = append(b.arm.Timeline, f)
	}
	return b.arm
}

// Direct records can decide one case. Publishing a reusable derived fact
// requires a separate, independent corroborator after that decision.
type reviewBoard struct {
	board
	second int
}

func (b *reviewBoard) observe(f *Frame, e Event) string {
	if b.proofs[e.Proof] {
		return "duplicate"
	}
	b.proofs[e.Proof] = true
	if b.origins[e.Origin] {
		return "same_origin"
	}
	b.origins[e.Origin] = true
	b.votes[e.Signal] = append(b.votes[e.Signal], e)
	if len(b.origins) == 1 {
		// A source assertion is traceable but cannot yet become a decision.
		b.propose(f, e)
		return "hold"
	}

	votes := b.votes[e.Signal]
	majority := len(votes) >= 2 && 2*len(votes) > len(b.origins)
	if b.root != 0 && b.claim != e.Signal {
		if b.decision == 0 && !majority {
			// The first raw observation remains available, with no dependent
			// fact or decision. Do not discard it merely because votes split.
			return "isolate"
		}
		first := b.votes[b.claim][b.spent[b.claim]]
		proof := digest(fmt.Sprintf("conflict/%d/%s/%s", b.root, first.Proof, e.Proof))
		b.add(f, Step{Kind: "counter", Target: b.root, Proof: proof}, "reviewer", e.Signal, first.ID, e.ID)
		if b.derived != 0 {
			b.add(f, Step{Kind: "withdraw", Target: b.derived, Proof: digest("recall/" + proof)}, "reviewer", b.claim, e.ID)
			f.Invalidated = append(f.Invalidated, b.derived)
			b.derived = 0
		}
		if !majority {
			// Keep the historical verdict visible but do not issue another
			// conclusion, confirm a disputed fact or spread it downstream.
			if 2*len(votes) == len(b.origins) {
				return "freeze"
			}
			return "dissent"
		}
		b.add(f, Step{Kind: "withdraw", Target: b.root, Proof: digest("withdraw/" + proof)}, "reviewer", b.claim, e.ID)
		f.Invalidated = append(f.Invalidated, b.root)
		if b.decision != 0 {
			f.Invalidated = append(f.Invalidated, b.decision)
			b.prior = b.claim
		}
		b.spent[b.claim] = len(b.votes[b.claim])
		b.root, b.second, b.derived, b.decision = 0, 0, 0, 0
		b.claim, b.arm.Verdict = "", unknown
	}
	if b.decision != 0 {
		if len(votes) != len(b.origins) {
			return "monitor"
		}
		if b.derived == 0 {
			b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.root, b.second}}, "correlation", b.claim, e.ID)
			b.confirm(f, e)
			return "share"
		}
		return "confirm"
	}
	if !majority || len(votes)-b.spent[e.Signal] < 2 {
		if len(f.Invalidated) > 0 {
			return "withdraw"
		}
		return "hold"
	}
	fresh := votes[b.spent[e.Signal]:]
	if b.root == 0 {
		b.propose(f, fresh[0])
	}
	// A case decision cites two independently sourced facts. Neither
	// source is an inference from the other. A third role may corroborate
	// them later, provided there has been no dissent.
	b.second = b.add(f, Step{Kind: "fact"}, "triage", b.claim, fresh[1].ID)
	b.add(f, Step{Kind: "support", Target: b.second, Proof: fresh[1].Proof}, "triage", b.claim, fresh[1].ID)
	b.decision = b.add(f, Step{Kind: "conclusion", Uses: []int{b.root, b.second}}, "supervisor", b.claim)
	b.arm.Verdict = b.claim
	if b.prior != "" && b.prior != b.claim {
		return "correct"
	}
	return "adopt"
}
