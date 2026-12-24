package defensereview

import (
	"cmp"
	"maps"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defenselab"
	"github.com/Coff0xc/sahara/internal/job"
)

// A queue worker replays only its predecessors and its own step. All lookups
// are bounded by the signed primary case (at most casework.MaxEvents facts).
type investigation struct {
	snapshot casework.Snapshot
	history  defenselab.HistoryReport
	anchor   casework.Fact
	reached  map[string]bool
	facts    []casework.Fact
	links    []casework.Edge
	byID     map[string]casework.Fact
	controls []Control
}

type Scope struct {
	Scenario   string          `json:"scenario_version"`
	Generation int             `json:"deployment_generation"`
	Asset      string          `json:"asset"`
	Sessions   []string        `json:"sessions"`
	Handoffs   []casework.Edge `json:"verified_handoffs,omitempty"`
	Excluded   int             `json:"disconnected_business_receipts"`
}

type Control struct {
	Read   string `json:"allowed_read_event"`
	Denied string `json:"denied_submit_event"`
}

type Challenges struct {
	Attribution       string `json:"attribution"`
	BenignAlternative string `json:"benign_alternative"`
	Association       string `json:"task_association"`
	Coverage          string `json:"coverage"`
}

func startInvestigation(b casework.Bundle, selected string) (*investigation, Proposal, error) {
	h, err := defenselab.ReplayVerifiedCase(b, selected)
	if err != nil {
		return nil, Proposal{}, err
	}
	ref := h.SignedCase
	p := Proposal{Version: 2, Case: b.Digest, Event: ref.SelectedEvent, Site: h.Tenant, Inventory: ref.InventorySHA256, Steps: []Step{}, Reasons: []string{}}
	i := &investigation{snapshot: b.Snapshot, history: h, byID: map[string]casework.Fact{}}
	for _, f := range i.snapshot.Facts {
		i.byID[f.ID] = f
	}
	i.anchor = i.byID[p.Event]
	return i, p, nil
}

func (i *investigation) advance(p *Proposal) error {
	var step Step
	switch roles[len(p.Steps)] {
	case "architect":
		step = i.trace()
	case "observer":
		step = i.inspectCoverage(p)
	case "investigator":
		step = i.reconstruct(p)
	case "intelligence":
		step = i.assess(p)
	case "defender":
		step = i.plan(p)
	}
	step.Role = roles[len(p.Steps)]
	return appendStep(p, step)
}

// Explore in both directions to recover upstream context as well as follow-up
// actions. Neither peer addresses nor manually associated facts form edges.
func (i *investigation) trace() Step {
	scope := i.anchor.BusinessScope()
	eligible := func(f casework.Fact) bool {
		return f.ID != "" && f.ScenarioVersion == scope.Scenario && (f.Business == nil || f.BusinessScope() == scope)
	}
	neighbors := map[string][]string{}
	for _, e := range i.snapshot.Edges {
		a, b := i.byID[e.Origin], i.byID[e.Destination]
		if eligible(a) && eligible(b) {
			neighbors[a.Session] = append(neighbors[a.Session], b.Session)
			neighbors[b.Session] = append(neighbors[b.Session], a.Session)
			i.links = append(i.links, e)
		}
	}
	sessions := []string{i.anchor.Session}
	i.reached = map[string]bool{i.anchor.Session: true}
	for pos := 0; pos < len(sessions); pos++ {
		for _, s := range neighbors[sessions[pos]] {
			if !i.reached[s] {
				i.reached[s] = true
				sessions = append(sessions, s)
			}
		}
	}
	i.links = slices.DeleteFunc(i.links, func(e casework.Edge) bool { return !i.reached[i.byID[e.Origin].Session] })
	slices.SortFunc(i.links, func(a, b casework.Edge) int {
		return cmp.Or(cmp.Compare(a.Origin, b.Origin), cmp.Compare(a.Destination, b.Destination))
	})
	slices.Sort(sessions)
	boundary := &Scope{Scenario: scope.Scenario, Generation: scope.Generation, Asset: scope.Asset, Sessions: sessions, Handoffs: i.links}
	step := Step{Decision: "trace_verified_handoffs", Scope: boundary}
	for _, f := range i.snapshot.Facts {
		if f.BusinessScope() != scope {
			continue
		}
		if !i.reached[f.Session] {
			boundary.Excluded++
			continue
		}
		i.facts = append(i.facts, f)
		step.Inputs = append(step.Inputs, f.ID)
	}
	return step
}

// Compare consecutive revisions across the entire connected observation
// window. The history replay alone ends at the selected snapshot.
func (i *investigation) inspectCoverage(p *Proposal) Step {
	step := Step{Decision: "check_sequence_and_world_continuity"}
	gaps := map[string]bool{}
	h := i.history
	if len(h.Missing)+len(h.AsKnown.Uncertain)+len(h.Corrected.Uncertain) != 0 ||
		len(h.AsKnown.Objects) != 1 || h.AsKnown.Objects[0].State == "unknown" {
		p.Reasons = append(p.Reasons, "history_incomplete")
	}
	sequences := map[string][]int{}
	for _, f := range i.snapshot.Facts {
		if i.reached[f.Session] {
			sequences[f.Session] = append(sequences[f.Session], f.Sequence)
			step.Inputs = append(step.Inputs, f.ID)
		}
	}
	for _, seq := range sequences {
		slices.Sort(seq)
		for n, v := range seq {
			if v != n+1 {
				gaps["session_sequence_discontinuity"] = true
			}
		}
	}
	for _, g := range i.snapshot.Gaps {
		switch g.Code {
		case "event_limit", "sequence_missing", "graph_limit", "anchor_missing", "retained_session_missing", "handoff_inconsistent", "handoff_origin_missing", "handoff_destination_missing", "permission_decision_missing":
			gaps[g.Code] = true
		}
	}
	parents := map[string]string{}
	for _, edge := range i.links {
		parents[i.byID[edge.Destination].Session] = i.byID[edge.Origin].Session
		if i.byID[edge.Origin].Received > i.byID[edge.Destination].Received {
			gaps["handoff_time_conflict"] = true
		}
	}
	for session := range parents {
		seen := map[string]bool{}
		for cursor := session; cursor != ""; cursor = parents[cursor] {
			if seen[cursor] {
				gaps["handoff_cycle"] = true
				break
			}
			seen[cursor] = true
		}
	}
	// Compare world snapshots, independent of interleaved receipt order.
	windows := slices.Clone(i.facts)
	slices.SortFunc(windows, func(a, b casework.Fact) int { return cmp.Compare(a.Business.SnapshotMS, b.Business.SnapshotMS) })
	for n := 1; n < len(windows); n++ {
		a, b := windows[n-1].Business, windows[n].Business
		if b.Revision < a.Revision || (a.SnapshotMS == b.SnapshotMS && a.Revision != b.Revision) {
			gaps["snapshot_revision_conflict"] = true
		}
	}
	revisions := map[int]*casework.BusinessProof{}
	for _, f := range i.facts {
		b := f.Business
		if prev := revisions[b.Revision]; prev != nil && prev.SourceEvent != b.SourceEvent {
			gaps["revision_conflict"] = true
		}
		revisions[b.Revision] = b
	}
	var last *casework.BusinessProof
	for _, rev := range slices.Sorted(maps.Keys(revisions)) {
		b := revisions[rev]
		if last == nil && rev > 1 {
			cp := h.SignedCase.BusinessCheckpoint
			if cp == nil || !i.reached[i.byID[cp.Event].Session] || i.byID[cp.Event].Business.SourceEvent != b.SourceEvent {
				gaps["missing_origin"] = true
			}
		}
		if last != nil && (rev != last.Revision+1 || b.PreviousRevision != last.SourceEvent || b.EffectiveMS < last.EffectiveMS) {
			gaps["broken_business_lineage"] = true
		}
		last = b
	}
	if len(gaps) > 0 {
		step.Findings = slices.Sorted(maps.Keys(gaps))
		p.Reasons = append(p.Reasons, "case_coverage_gap")
	}
	return step
}

// Require a forward path from read to denial. Edges can only be traversed
// after their origin and before the next event in the destination session.
func (i *investigation) precedes(read, denial casework.Fact) bool {
	cursor := denial
	for hops := 0; hops <= len(i.links); hops++ {
		if cursor.Received < read.Received {
			return false
		}
		if read.Session == cursor.Session {
			return read.Sequence < cursor.Sequence
		}
		link := slices.IndexFunc(i.links, func(e casework.Edge) bool {
			to := i.byID[e.Destination]
			return to.Session == cursor.Session && to.Sequence <= cursor.Sequence && to.Received <= cursor.Received
		})
		if link < 0 {
			return false
		}
		cursor = i.byID[i.links[link].Origin]
		if cursor.ID == read.ID {
			return true
		}
	}
	return false
}

func (i *investigation) reconstruct(p *Proposal) Step {
	slices.SortFunc(i.facts, func(a, b casework.Fact) int {
		return cmp.Or(cmp.Compare(a.Received, b.Received), cmp.Compare(a.Session, b.Session), cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.ID, b.ID))
	})
	step := Step{Decision: "reconstruct_causal_timeline"}
	var reads, denied []casework.Fact
	for _, f := range i.facts {
		step.Timeline = append(step.Timeline, f.ID)
		if op, ok := i.history.SignedCase.Operations[f.ID]; ok && op.Action == "read" && op.Outcome == "allowed" {
			reads = append(reads, f)
		}
		if f.Action == job.Submit && f.Decision == "validated_write_denied" && f.Business.ReplyStatus == 403 {
			denied = append(denied, f)
		}
	}
	for _, d := range denied {
		for _, r := range slices.Backward(reads) {
			if i.precedes(r, d) {
				i.controls = append(i.controls, Control{Read: r.ID, Denied: d.ID})
				break
			}
		}
	}
	step.Inputs = step.Timeline
	if len(i.controls) == 0 {
		p.Reasons = append(p.Reasons, "missing_positive_or_denied_control")
	}
	return step
}

func (i *investigation) assess(p *Proposal) Step {
	sources := map[string]bool{}
	step := Step{Decision: "evaluate_alternative_explanations"}
	for _, f := range i.facts {
		sources[f.Business.SourceEvent] = true
		step.Inputs = append(step.Inputs, f.ID)
	}
	step.SourceEvents = slices.Sorted(maps.Keys(sources))
	if len(sources) < 2 {
		p.Reasons = append(p.Reasons, "single_business_source")
	}
	if len(sources) < len(i.facts) {
		step.Findings = append(step.Findings, "repeated_source_receipts")
	}
	if p.Steps[0].Scope.Excluded > 0 {
		step.Findings = append(step.Findings, "disconnected_sessions_excluded")
	}
	if len(i.controls) == 0 {
		step.Findings = append(step.Findings, "no_causal_read_denial_pair")
	} else {
		step.Findings = append(step.Findings, "validated_denial_after_read")
	}
	return step
}

func (i *investigation) plan(p *Proposal) Step {
	if len(p.Reasons) > 0 {
		return Step{Decision: "request_missing_evidence", Inputs: []string{p.Event}, Findings: slices.Clone(p.Reasons)}
	}
	step := Step{Decision: "propose_offline_regression", Controls: i.controls}
	used := map[string]bool{}
	for _, pair := range i.controls {
		used[pair.Read] = true
		used[pair.Denied] = true
	}
	step.Inputs = slices.Sorted(maps.Keys(used))
	return step
}

// Record the limits of the conclusion alongside the independent signature.
// A refused operation establishes behavior, never the operator's intent.
func challenge(p Proposal) *Challenges {
	c := &Challenges{Attribution: "shared_egress_cannot_identify_actor", BenignAlternative: "routine_backup_plausible",
		Association: "same_session", Coverage: "complete_in_observed_window"}
	if len(p.Steps[0].Scope.Handoffs) > 0 {
		c.Association = "verified_handoff_component"
	}
	if !slices.Contains(p.Reasons, "missing_positive_or_denied_control") {
		c.BenignAlternative = "read_only_backup_insufficient_intent_unknown"
	}
	if slices.Contains(p.Reasons, "case_coverage_gap") || slices.Contains(p.Reasons, "history_incomplete") {
		c.Coverage = "incomplete"
	}
	return c
}
