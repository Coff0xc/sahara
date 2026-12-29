package factbench

import "fmt"

// The event loop has no access to scoring labels or the generator. Each
// trial gets a separate board. An observation and all of its forwarded copies
// contribute at most one vote, even when their channels differ.
type board struct {
	arm       Arm
	review    bool
	origins   map[string]bool
	proofs    map[string]bool
	votes     map[string][]Event
	spent     map[string]int
	claim     string
	root      int
	derived   int
	decision  int
	prior     string
	confirmed bool
}

func replay(events []Event, review bool) Arm {
	b := board{arm: Arm{Verdict: unknown, Trace: Trace{Source: "synthetic"}}, review: review,
		origins: map[string]bool{}, proofs: map[string]bool{}, votes: map[string][]Event{}, spent: map[string]int{}}
	for _, e := range events {
		f := Frame{Event: e.ID, AtMS: e.ReceivedMS}
		f.Action = b.receive(&f, e)
		f.Normal, f.Anomaly = len(b.votes[normal]), len(b.votes[anomaly])
		f.Verdict = b.arm.Verdict
		b.arm.Timeline = append(b.arm.Timeline, f)
	}
	return b.arm
}

// The two independent records may support a triage fact and its derived
// assessment. No support is minted for a single-source inference.
func (b *board) add(f *Frame, s Step, role, claim string, ids ...int) int {
	steps := &b.arm.Trace.Steps
	*steps = append(*steps, s)
	n := len(*steps)
	if f.FirstStep == 0 {
		f.FirstStep = n
	}
	f.LastStep = n
	f.Changes = append(f.Changes, Change{Step: n, Role: role, Claim: claim, Evidence: ids})
	return n
}

func (b *board) propose(f *Frame, e Event) {
	b.claim = e.Signal
	b.root = b.add(f, Step{Kind: "fact"}, "triage", b.claim, e.ID)
	b.add(f, Step{Kind: "support", Target: b.root, Proof: e.Proof}, "triage", b.claim, e.ID)
}

func (b *board) confirm(f *Frame, e Event) {
	b.add(f, Step{Kind: "support", Target: b.derived, Proof: e.Proof}, "correlation", b.claim, e.ID)
	b.confirmed = true
}

func (b *board) publish(f *Frame, backed bool) {
	b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.root}}, "correlation", b.claim)
	if backed {
		b.confirm(f, b.votes[b.claim][b.spent[b.claim]+1])
	}
	b.decide(f)
}

func (b *board) decide(f *Frame) {
	b.decision = b.add(f, Step{Kind: "conclusion", Uses: []int{b.derived}}, "supervisor", b.claim)
	b.arm.Verdict = b.claim
}

func (b *board) conflict(f *Frame, e Event) string {
	// A contradiction records a relation between two observations. Its
	// digest (and that of a withdrawal) identifies a synthetic board record,
	// not another source of support. Only raw observations enter vote totals.
	original := b.votes[b.claim][b.spent[b.claim]]
	proof := digest(fmt.Sprintf("conflict/%d/%s/%s", b.root, original.Proof, e.Proof))
	b.add(f, Step{Kind: "counter", Target: b.root, Proof: proof}, "reviewer", e.Signal, original.ID, e.ID)
	if !b.review {
		// The direct-acceptance baseline keeps relying on its first decision
		// even after a contrary receipt reaches the board.
		b.derived = b.add(f, Step{Kind: "fact", Uses: []int{b.derived}}, "correlation", b.claim)
		b.decide(f)
		return "reuse"
	}
	b.add(f, Step{Kind: "withdraw", Target: b.root, Proof: digest("withdraw/" + proof)}, "reviewer", b.claim, e.ID)
	// A withdrawn path cannot be reinstated by citing its old observations.
	// Keep lifetime vote counts visible, but require two fresh origins before
	// publishing that claim again. The opposing records remain usable.
	b.spent[b.claim] = len(b.votes[b.claim])
	f.Invalidated = []int{b.root}
	if b.derived != 0 {
		f.Invalidated = append(f.Invalidated, b.derived, b.decision)
		b.prior = b.claim
	}
	b.root, b.derived, b.decision = 0, 0, 0
	b.claim, b.arm.Verdict = "", unknown
	b.confirmed = false
	return "withdraw"
}

func (b *board) receive(f *Frame, e Event) string {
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
		b.propose(f, e)
		if b.review {
			return "hold"
		}
		b.publish(f, false)
		return "adopt"
	}
	if b.root != 0 && b.claim != e.Signal {
		return b.conflict(f, e)
	}
	if b.derived != 0 {
		if !b.confirmed {
			b.confirm(f, e)
		}
		return "confirm"
	}
	supporting := b.votes[e.Signal]
	if len(supporting)-b.spent[e.Signal] < 2 || 2*len(supporting) <= len(b.origins) {
		return "hold"
	}
	if b.root == 0 {
		b.propose(f, supporting[b.spent[e.Signal]])
	}
	b.publish(f, true)
	if b.prior != "" && b.prior != b.claim {
		return "correct"
	}
	return "adopt"
}
