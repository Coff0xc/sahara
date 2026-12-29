package factbench

import "fmt"

// The board only receives distinct observations, never generator metadata.
// A one-vote lead can vanish with one arrival. Delay a new publication in
// that state until more evidence arrives or the caller closes the window.
// A close is an explicit non-voting frame, never a synthetic witness.
type settlingBoard struct {
	reviewBoard
	pending string
}

func settledReview(events []Event, original int) Arm {
	var b settlingBoard
	b.board = board{arm: Arm{Verdict: unknown, Trace: Trace{Source: "synthetic"}},
		origins: map[string]bool{}, proofs: map[string]bool{}, votes: map[string][]Event{}, spent: map[string]int{}}
	for i, e := range events {
		b.observeReceipt(e, i >= original)
	}
	b.closeWindow()
	return b.arm
}

func (b *settlingBoard) record(f Frame) {
	f.Normal, f.Anomaly = len(b.votes[normal]), len(b.votes[anomaly])
	f.Verdict = b.arm.Verdict
	b.arm.Timeline = append(b.arm.Timeline, f)
}

func (b *settlingBoard) observeReceipt(e Event, supplement bool) {
	f := Frame{Event: e.ID, AtMS: e.ReceivedMS}
	switch {
	case b.proofs[e.Proof]:
		f.Action = "duplicate"
	case b.origins[e.Origin]:
		b.proofs[e.Proof] = true
		f.Action = "same_origin"
	default:
		b.proofs[e.Proof], b.origins[e.Origin] = true, true
		b.votes[e.Signal] = append(b.votes[e.Signal], e)
		b.pending = ""
		f.Action = b.update(&f, e, supplement)
	}
	b.record(f)
}

func (b *settlingBoard) closeWindow() {
	if b.pending == "" {
		return
	}
	f := Frame{AtMS: b.arm.Timeline[len(b.arm.Timeline)-1].AtMS, Action: "settle"}
	b.issue(&f, b.pending)
	b.pending = ""
	b.record(f)
}

func (b *settlingBoard) challenge(f *Frame, e Event) {
	old := b.votes[b.claim][b.spent[b.claim]]
	proof := digest(fmt.Sprintf("objection/%d/%s/%s", b.root, old.Proof, e.Proof))
	b.add(f, Step{Kind: "counter", Target: b.root, Proof: proof}, "reviewer", e.Signal, old.ID, e.ID)
	if b.derived != 0 {
		b.add(f, Step{Kind: "withdraw", Target: b.derived, Proof: digest("recall/" + proof)}, "reviewer", b.claim, e.ID)
		f.Invalidated = append(f.Invalidated, b.derived)
		b.derived = 0
	}
}

func (b *settlingBoard) update(f *Frame, e Event, supplement bool) string {
	if len(b.origins) == 1 {
		b.propose(f, e)
		return "hold"
	}
	if b.decision != 0 && e.Signal != b.claim {
		b.challenge(f, e)
	}
	n, a := len(b.votes[normal]), len(b.votes[anomaly])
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
	if b.decision != 0 && winner == b.claim {
		if b.arm.Verdict == unknown {
			b.arm.Verdict = winner
			return "resume"
		}
		if e.Signal != winner {
			return "dissent"
		}
		if n != 0 && a != 0 {
			return "monitor"
		}
		// The reserve can corroborate a derived publication. Its origin
		// already has one vote above and never gets a second veto or vote.
		if supplement && b.derived == 0 {
			b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.root, b.second}}, "correlation", winner, e.ID)
			b.confirm(f, e)
			return "share"
		}
		return "confirm"
	}
	b.arm.Verdict = unknown
	if len(b.votes[winner])-b.spent[winner] < 2 {
		return "hold"
	}
	if margin == 1 {
		b.pending = winner
		return "pending"
	}
	return b.issue(f, winner)
}

// Issue only from two independent unspent observations. A prior publication
// is withdrawn on reversal, and its sources cannot be used for a later one.
func (b *settlingBoard) issue(f *Frame, winner string) string {
	fresh := b.votes[winner][b.spent[winner]:]
	witness := fresh[len(fresh)-1]
	reverse := b.decision != 0
	if b.root != 0 && winner != b.claim {
		if !reverse {
			b.challenge(f, witness)
		}
		proof := digest(fmt.Sprintf("retire/%d/%s", b.root, witness.Proof))
		b.add(f, Step{Kind: "withdraw", Target: b.root, Proof: proof}, "reviewer", b.claim, witness.ID)
		f.Invalidated = append(f.Invalidated, b.root)
		if reverse {
			f.Invalidated = append(f.Invalidated, b.decision)
		}
		b.spent[b.claim] = len(b.votes[b.claim])
		b.root, b.second, b.decision = 0, 0, 0
	}
	if b.root == 0 {
		b.propose(f, fresh[0])
	}
	b.second = b.add(f, Step{Kind: "fact"}, "triage", winner, witness.ID)
	b.add(f, Step{Kind: "support", Target: b.second, Proof: witness.Proof}, "triage", winner, witness.ID)
	b.decision = b.add(f, Step{Kind: "conclusion", Uses: []int{b.root, b.second}}, "supervisor", winner)
	b.arm.Verdict = winner
	if reverse {
		return "correct"
	}
	return "adopt"
}
