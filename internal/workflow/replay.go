package workflow

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

// Replay works on one retained task. A frame includes all events sharing a
// receipt timestamp. The cohort is fixed before the exclusion experiment.
const ScanLimit = 80

var ErrReplayInput = errors.New("invalid replay selection")

type ReplayFrame struct {
	Events      int      `json:"events"`
	Sessions    int      `json:"sessions"`
	Fragments   int      `json:"fragments"`
	Links       int      `json:"links"`
	Revocations int      `json:"revocations"`
	Stages      []string `json:"stages"`
	Gaps        []string `json:"gaps"`
	Findings    []string `json:"findings"`
	Connected   bool     `json:"connected"`
	ReceiptPath bool     `json:"receipt_path"`
	Risk        string   `json:"risk"`
}

type ReplayResult struct {
	Latest   ReplayFrame  `json:"latest"`
	Previous *ReplayFrame `json:"previous,omitempty"`
	At       ReplayFrame  `json:"at"`
	Without  ReplayFrame  `json:"without"`
	Scan     *Sensitivity `json:"scan,omitempty"`
}

type Sensitivity struct {
	Claim    string   `json:"claim"`
	Critical []string `json:"critical"`
	Support  []string `json:"support"`
}

type replayInput struct {
	events   []Event
	edges    []Edge
	missing  map[string]bool
	sessions int
	roots    map[string]bool
}

// A late counterpart must not turn an issuance into a verified reference
// before both events arrived. Session-only legacy links cannot date a proof.
func replayAt(task Task, through float64) replayInput {
	// Imported tasks need not be ordered. Size the prefix without copying
	// full event records during repeated slice growth.
	n := 0
	for i := range task.Events {
		if task.Events[i].Received <= through {
			n++
		}
	}
	p := replayInput{events: make([]Event, 0, n), missing: make(map[string]bool)}
	seen := make(map[string]string, n)
	for _, e := range task.Events {
		if e.Received <= through {
			p.events = append(p.events, e)
			seen[e.ID] = e.Session
			p.missing[e.Session] = false
		}
	}
	p.sessions = len(p.missing)
	for _, gap := range task.Gaps {
		if session, ok := strings.CutPrefix(gap, "retention_gap:"); ok {
			p.missing[session] = true
		}
	}
	for _, edge := range task.Edges {
		if edge.OriginEvent == "" || seen[edge.OriginEvent] != edge.OriginSession {
			continue
		}
		if edge.RevokedAt != nil && *edge.RevokedAt > through {
			edge.RevokedAt = nil
		}
		// A missing retained redemption and an as-yet unseen redemption
		// are different. Keep the former gap supplied by the store.
		if edge.Association == "verified_reference" && (edge.DestinationEvent == "" || seen[edge.DestinationEvent] != edge.DestinationSession || edge.DestinationSession == "") {
			edge.Association = "issued_only"
			edge.DestinationSession, edge.DestinationEvent = "", ""
		}
		p.edges = append(p.edges, edge)
	}
	return p
}

func (p replayInput) frame() ReplayFrame {
	return p.summarize(Build(p.events, p.edges, p.missing), true)
}

func (p replayInput) summarize(tasks []Task, includeFindings bool) ReplayFrame {
	f := ReplayFrame{Risk: "unknown", Stages: []string{}, Gaps: []string{}, Findings: []string{}}
	for _, task := range tasks {
		f.Events += len(task.Events)
		f.Sessions += len(task.Sessions)
		// Excluding an upstream handoff can leave another job_open in
		// a downstream session. It cannot replace the original entry.
		rooted := task.ID != "" && (p.roots == nil || p.roots[task.ID])
		if !rooted {
			f.Fragments++
			if !slices.Contains(f.Gaps, "origin_unavailable") {
				f.Gaps = append(f.Gaps, "origin_unavailable")
			}
		}
		if rooted && p.sessions > 1 && len(task.Sessions) == p.sessions {
			f.Connected = true
		}
		if riskRank(task.RiskLevel) > riskRank(f.Risk) {
			f.Risk = task.RiskLevel
		}
		for _, stage := range timelineStages {
			if task.Stages[stage] == "observed" && !slices.Contains(f.Stages, stage) {
				f.Stages = append(f.Stages, stage)
			}
		}
		for _, gap := range task.Gaps {
			code, _, _ := strings.Cut(gap, ":")
			if !slices.Contains(f.Gaps, code) {
				f.Gaps = append(f.Gaps, code)
			}
		}
		if includeFindings {
			for _, finding := range EvaluateBehavior(task).Findings {
				if finding.State == "observed" && !slices.Contains(f.Findings, finding.Code) {
					f.Findings = append(f.Findings, finding.Code)
				}
			}
		}
		for _, edge := range task.Edges {
			if edge.RevokedAt != nil {
				f.Revocations++
			}
			if edge.Association != "verified_reference" {
				continue
			}
			f.Links++
			if rooted && !f.ReceiptPath && slices.ContainsFunc(task.Events, func(e Event) bool {
				return e.ID == edge.DestinationEvent && slices.Contains(e.Stages, Receipt)
			}) {
				f.ReceiptPath = true
			}
		}
	}
	return f
}

// Each experiment reuses its own buffers. Only the unfiltered prefix and
// an explicit manual exclusion need the full, ordered set of findings.
func (p replayInput) exclusions(claim string) func(map[string]bool) ReplayFrame {
	build := Build
	if claim != "" {
		build = BuildForTimeline // Scans only check whether a state is observed.
	}
	includeFindings := claim == "" || strings.HasPrefix(claim, "finding:")
	events := make([]Event, 0, len(p.events))
	edges := make([]Edge, 0, len(p.edges))
	return func(drop map[string]bool) ReplayFrame {
		events, edges = events[:0], edges[:0]
		for _, e := range p.events {
			if !drop[e.ID] {
				events = append(events, e)
			}
		}
		for _, edge := range p.edges {
			if !drop[edge.OriginEvent] {
				edges = append(edges, edge)
			}
		}
		return p.summarize(build(events, edges, p.missing), includeFindings)
	}
}

func (f ReplayFrame) supports(claim string) bool {
	switch claim {
	case "connected":
		return f.Connected
	case "receipt_path":
		return f.ReceiptPath
	default:
		if code, ok := strings.CutPrefix(claim, "finding:"); ok {
			return slices.Contains(f.Findings, code)
		}
		return slices.Contains(f.Stages, claim)
	}
}

// Replay compares the same prefix with and without the selected event IDs.
// A scan starts from the unmodified prefix and uses the original cohort
// throughout. Its greedy witness is not necessarily the shortest one.
func Replay(task Task, through float64, exclude []string, claim string) (ReplayResult, error) {
	var out ReplayResult
	visible := make(map[string]bool, len(task.Events))
	validTime := false
	latest := through
	var previous float64
	hasPrevious := false
	observe := func(at float64) {
		validTime = validTime || at == through
		latest = max(latest, at)
		if at < through && (!hasPrevious || at > previous) {
			previous, hasPrevious = at, true
		}
	}
	for _, e := range task.Events {
		if _, seen := visible[e.ID]; e.ID == "" || e.Session == "" || seen {
			return out, ErrReplayInput
		}
		visible[e.ID] = e.Received <= through
		observe(e.Received)
	}
	for _, e := range task.Edges {
		if e.RevokedAt != nil {
			observe(*e.RevokedAt)
		}
	}
	if !validTime {
		return out, ErrReplayInput
	}
	p := replayAt(task, through)
	drop := map[string]bool{}
	for _, id := range exclude {
		if drop[id] || !visible[id] {
			return out, ErrReplayInput
		}
		drop[id] = true
	}
	if len(p.events) == 0 || claim != "" && (len(p.events) > ScanLimit || len(drop) != 0) {
		return out, ErrReplayInput
	}
	groups := Build(p.events, p.edges, p.missing)
	out.At = p.summarize(groups, true)
	if hasPrevious {
		if prior := replayAt(task, previous); len(prior.events) > 0 {
			f := prior.frame()
			out.Previous = &f
		}
	}
	out.Latest, out.Without = out.At, out.At
	if latest > through {
		out.Latest = replayAt(task, latest).frame()
	}
	if claim == "" && len(drop) == 0 {
		return out, nil
	}
	if claim != "" && !out.At.supports(claim) {
		return ReplayResult{}, ErrReplayInput
	}
	// Only roots in the original prefix are admissible after exclusions.
	p.roots = make(map[string]bool, len(groups))
	for _, group := range groups {
		p.roots[group.ID] = true
	}
	without := p.exclusions(claim)
	if claim == "" {
		out.Without = without(drop)
		return out, nil
	}
	scan := &Sensitivity{Claim: claim, Critical: []string{}, Support: []string{}}
	// Equal timestamps can span sessions. Stabilize the greedy witness
	// even for imported tasks whose input rows were permuted.
	slices.SortFunc(p.events, func(a, b Event) int {
		return cmp.Or(cmp.Compare(a.Received, b.Received), cmp.Compare(a.Session, b.Session),
			cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.ID, b.ID))
	})
	for _, e := range p.events {
		supported := without(map[string]bool{e.ID: true}).supports(claim)
		if !supported {
			scan.Critical = append(scan.Critical, e.ID)
		}
		drop[e.ID] = true
		if len(drop) > 1 {
			supported = without(drop).supports(claim)
		}
		if !supported {
			delete(drop, e.ID)
			scan.Support = append(scan.Support, e.ID)
		}
	}
	out.Scan = scan
	return out, nil
}
