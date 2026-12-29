package factbench

import "fmt"

// A case may reach a local quorum before the supplemental archive arrives.
// Resolve the two populations separately: reserve votes must agree with the
// overall majority. They cannot override a tie, even if unanimous. Neither
// receipt count, delivery path nor the identity of a role is a vote.
type crossBoard struct {
	reviewBoard
	independent map[string]int
}

func crossCheck(events []Event, original int) Arm {
	var b crossBoard
	b.board = board{arm: Arm{Verdict: unknown, Trace: Trace{Source: "synthetic"}}, origins: map[string]bool{}, proofs: map[string]bool{}, votes: map[string][]Event{}, spent: map[string]int{}}
	b.independent = map[string]int{}
	for i, e := range events {
		f := Frame{Event: e.ID, AtMS: e.ReceivedMS}
		f.Action = b.accept(&f, e, i >= original)
		f.Normal, f.Anomaly = len(b.votes[normal]), len(b.votes[anomaly])
		f.Verdict = b.arm.Verdict
		b.arm.Timeline = append(b.arm.Timeline, f)
	}
	return b.arm
}

func (b *crossBoard) accept(f *Frame, e Event, supplement bool) string {
	if b.proofs[e.Proof] {
		return "duplicate"
	}
	b.proofs[e.Proof] = true
	if b.origins[e.Origin] {
		return "same_origin"
	}
	b.origins[e.Origin] = true
	b.votes[e.Signal] = append(b.votes[e.Signal], e)
	if supplement {
		b.independent[e.Signal]++
	}
	if len(b.origins) == 1 {
		b.propose(f, e)
		return "hold"
	}

	n := len(b.origins)
	auditCount := b.independent[normal] + b.independent[anomaly]
	majority := func(signal string) bool {
		votes := len(b.votes[signal])
		return votes >= 2 && 2*votes > n && (auditCount == 0 || 2*b.independent[signal] > auditCount)
	}
	if b.root != 0 && e.Signal != b.claim && (b.decision != 0 || majority(e.Signal)) {
		original := b.votes[b.claim][b.spent[b.claim]]
		proof := digest(fmt.Sprintf("challenge/%d/%s/%s", b.root, original.Proof, e.Proof))
		b.add(f, Step{Kind: "counter", Target: b.root, Proof: proof}, "reviewer", e.Signal, original.ID, e.ID)
		if b.derived != 0 {
			b.add(f, Step{Kind: "withdraw", Target: b.derived, Proof: digest("recall/" + proof)}, "reviewer", b.claim, e.ID)
			f.Invalidated = append(f.Invalidated, b.derived)
			b.derived = 0
		}
		if majority(e.Signal) {
			b.add(f, Step{Kind: "withdraw", Target: b.root, Proof: digest("reverse/" + proof)}, "reviewer", b.claim, e.ID)
			f.Invalidated = append(f.Invalidated, b.root)
			if b.decision != 0 {
				f.Invalidated = append(f.Invalidated, b.decision)
				b.prior = b.claim
			}
			b.spent[b.claim] = len(b.votes[b.claim])
			b.claim, b.arm.Verdict = "", unknown
			b.root, b.second, b.decision = 0, 0, 0
		}
	}
	if b.decision != 0 {
		if !majority(b.claim) {
			// Suspend the disposition. The historical decision is retained
			// only for audit. Do not reshare or renew a challenged assertion.
			b.arm.Verdict = unknown
			return "suspend"
		}
		if b.arm.Verdict == unknown {
			b.arm.Verdict = b.claim
			return "resume"
		}
		if e.Signal != b.claim {
			return "dissent"
		}
		if len(b.votes[b.claim]) != n {
			return "monitor"
		}
		// Direct observation and a distinct collection channel are both
		// required to publish any derived fact beyond this case.
		if supplement && b.derived == 0 {
			b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.root, b.second}}, "correlation", b.claim, e.ID)
			b.confirm(f, e)
			return "share"
		}
		return "confirm"
	}
	fresh := b.votes[e.Signal][b.spent[e.Signal]:]
	if !majority(e.Signal) || len(fresh) < 2 {
		if len(f.Invalidated) > 0 {
			return "withdraw"
		}
		if len(b.votes[normal]) != 0 && len(b.votes[anomaly]) != 0 {
			return "isolate"
		}
		return "hold"
	}
	if b.root == 0 {
		b.propose(f, fresh[0])
	}
	witness := fresh[len(fresh)-1]
	b.second = b.add(f, Step{Kind: "fact"}, "triage", b.claim, witness.ID)
	b.add(f, Step{Kind: "support", Target: b.second, Proof: witness.Proof}, "triage", b.claim, witness.ID)
	b.decision = b.add(f, Step{Kind: "conclusion", Uses: []int{b.root, b.second}}, "supervisor", b.claim)
	b.arm.Verdict = b.claim
	if b.prior != "" && b.prior != b.claim {
		return "correct"
	}
	return "adopt"
}
