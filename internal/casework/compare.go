package casework

import (
	"crypto/ed25519"
	"errors"
	"io"
	"slices"
)

const ComparisonFormat = "sahara-case-comparison-v1"

var (
	ErrLeftVerification  = errors.New("left case bundle could not be verified under the trusted public key")
	ErrRightVerification = errors.New("right case bundle could not be verified under the trusted public key")
)

// Comparison deliberately contains no IDs, hashes, timestamps, free-form
// fields or payloads. Even a valid signature is not a display allowlist.
// A nil Details denotes two verified snapshots with no safe common basis.
type Comparison struct {
	Format       string             `json:"format"`
	BothVerified bool               `json:"both_verified"`
	Comparable   bool               `json:"comparable"`
	Relation     string             `json:"relation"`
	Reason       string             `json:"reason,omitempty"`
	Details      *ComparisonDetails `json:"details,omitempty"`
}

type ComparisonDetails struct {
	Left     CaseCoverage        `json:"left"`
	Right    CaseCoverage        `json:"right"`
	Sets     []SetCoverage       `json:"sets"`
	Gaps     []SetCoverage       `json:"gap_types"`
	Reviews  []ReviewExtension   `json:"additional_reviews"`
	Events   []EventDifference   `json:"event_differences"`
	Handoffs []HandoffDifference `json:"handoff_differences"`
}

type HandoffDifference struct {
	Side string `json:"side"`
	From int    `json:"from_event_ref"`
	To   int    `json:"to_event_ref"`
}

type CaseCoverage struct {
	BundleFormat  string `json:"bundle_format"`
	Revision      int    `json:"revision"`
	AnchorPresent bool   `json:"anchor_present"`
	GapCount      int    `json:"gap_count"`
	RuleResult    string `json:"shadow_result"`
}

// Both counts exact common members, even when the two totals happen to
// agree. A left-only member is not proof of deletion or expiry.
type SetCoverage struct {
	Category  string `json:"category"`
	Left      int    `json:"left"`
	Right     int    `json:"right"`
	Both      int    `json:"both"`
	LeftOnly  int    `json:"left_only"`
	RightOnly int    `json:"right_only"`
}

type ReviewExtension struct {
	Revision          int    `json:"revision"`
	Action            string `json:"action"`
	Event             int    `json:"event_ref"`
	WithdrawnRevision int    `json:"withdrawn_revision,omitempty"`
}

// All indexes are one-based, local to this one comparison. Input positions
// let an authorized reviewer look up the signed record without publishing it.
type EventDifference struct {
	Event      int      `json:"event_ref"`
	Left       string   `json:"left_scope"`
	LeftIndex  int      `json:"left_position,omitempty"`
	Right      string   `json:"right_scope"`
	RightIndex int      `json:"right_position,omitempty"`
	Anchor     bool     `json:"is_anchor,omitempty"`
	Fields     []string `json:"changes"`
}

type factPosition struct {
	fact  Fact
	scope string
	index int
}

type comparisonView struct {
	coverage                            CaseCoverage
	facts                               map[string]factPosition
	primary, reviewed, business, active map[string]bool
	checkpoints                         map[string]BusinessCheckpoint
	gaps                                map[string]map[Gap]bool
}

var compareGapCodes = []string{
	"anchor_missing", "retained_session_missing", "sequence_missing",
	"event_limit", "graph_limit", "handoff_origin_missing", "handoff_destination_missing",
	"handoff_inconsistent", "permission_decision_missing", "sealed_excerpt_unavailable",
	"review_evidence_unavailable",
}

func compareGapSupported(g Gap) bool {
	switch g.Code {
	case "retained_session_missing", "sequence_missing", "event_limit":
		return ValidID(g.Session) && g.Event == ""
	case "graph_limit":
		return g.Session == "" && g.Event == ""
	default:
		return slices.Contains(compareGapCodes, g.Code) && ValidID(g.Event) && g.Session == ""
	}
}

// These are additional *comparison* conditions. In particular, a future
// gap type is not silently ignored or forwarded from a signed document.
func newComparisonView(b Bundle) (comparisonView, string) {
	s := b.Snapshot
	view := comparisonView{
		coverage: CaseCoverage{BundleFormat: b.Format, Revision: s.Case.Revision, GapCount: len(s.Gaps),
			RuleResult: s.Findings[0].Result}, // Verify already ran Evaluate.
		facts: map[string]factPosition{}, primary: map[string]bool{}, reviewed: map[string]bool{},
		business: map[string]bool{}, active: map[string]bool{}, checkpoints: map[string]BusinessCheckpoint{},
		gaps: map[string]map[Gap]bool{},
	}
	for _, code := range compareGapCodes {
		view.gaps[code] = map[Gap]bool{}
	}
	index := func(list []Fact, scope string, ids map[string]bool) {
		for i, f := range list {
			view.facts[f.ID] = factPosition{f, scope, i + 1}
			ids[f.ID] = true
			if f.Business != nil {
				view.business[f.ID] = true
			}
		}
	}
	index(s.Facts, "primary", view.primary)
	index(s.Related, "reviewed", view.reviewed)
	view.coverage.AnchorPresent = view.primary[s.Case.Anchor]
	for _, c := range s.Checkpoints {
		view.checkpoints[c.Event] = c
	}
	for _, e := range s.Edges {
		// The shadow rule operates on primary events only. A reviewed
		// association cannot stand in for a verified handoff endpoint.
		if !view.primary[e.Origin] || !view.primary[e.Destination] {
			return view, "ambiguous_scope"
		}
	}
	associations := map[string]string{}
	activeByEvent := map[string]bool{}
	referenced := map[string]bool{}
	for _, r := range s.Reviews {
		switch r.Action {
		case "associate":
			if r.Event == s.Case.Anchor || activeByEvent[r.Event] || r.Withdraws != "" || r.Decoy != "" || r.DecoyVersion != 0 {
				return view, "ambiguous_scope"
			}
			referenced[r.Event] = true
			associations[r.ID] = r.Event
			view.active[r.ID] = true
			activeByEvent[r.Event] = true
		case "withdraw":
			if r.Event != "" || r.Decoy != "" || r.DecoyVersion != 0 {
				return view, "ambiguous_scope"
			}
			delete(view.active, r.Withdraws)
			delete(activeByEvent, associations[r.Withdraws])
		case "revoke_decoy":
			if r.Withdraws != "" {
				return view, "ambiguous_scope"
			}
			referenced[r.Event] = true
		}
	}
	for _, g := range s.Gaps {
		if !compareGapSupported(g) || view.gaps[g.Code][g] {
			return view, "unsupported_gap"
		}
		if g.Code == "anchor_missing" && (g.Event != s.Case.Anchor || view.coverage.AnchorPresent) ||
			g.Code == "review_evidence_unavailable" && (!referenced[g.Event] || view.facts[g.Event].index != 0) {
			return view, "ambiguous_scope"
		}
		view.gaps[g.Code][g] = true
	}
	if view.reviewed[s.Case.Anchor] {
		return view, "ambiguous_scope"
	}
	return view, ""
}

func intersection[T comparable, V any](category string, a, b map[T]V) SetCoverage {
	r := SetCoverage{Category: category, Left: len(a), Right: len(b)}
	for id := range a {
		if _, ok := b[id]; ok {
			r.Both++
		}
	}
	r.LeftOnly = r.Left - r.Both
	r.RightOnly = r.Right - r.Both
	return r
}
func compareMembers[T comparable](category string, a, b []T) SetCoverage {
	set := func(items []T) map[T]bool {
		seen := make(map[T]bool, len(items))
		for _, item := range items {
			seen[item] = true
		}
		return seen
	}
	return intersection(category, set(a), set(b))
}

// Compare is the only public construction path. Both sides pass the existing
// format, signature, reference and rule checks under the *same* trusted key.
// Nothing from an unverified document reaches a diagnosis.
func Compare(left, right io.Reader, public ed25519.PublicKey) (Comparison, error) {
	a, err := Verify(left, public)
	if err != nil {
		return Comparison{}, ErrLeftVerification
	}
	b, err := Verify(right, public)
	if err != nil {
		return Comparison{}, ErrRightVerification
	}
	result := Comparison{Format: ComparisonFormat, BothVerified: true, Relation: "incomparable"}
	l, r := a.Snapshot, b.Snapshot
	n := min(len(l.Reviews), len(r.Reviews))
	switch {
	case l.Case.ID != r.Case.ID:
		result.Reason = "different_case"
	case l.Case.Anchor != r.Case.Anchor:
		result.Reason = "different_anchor"
	case l.Case.Created != r.Case.Created:
		result.Reason = "different_creation"
	case !slices.Equal(l.Reviews[:n], r.Reviews[:n]):
		result.Reason = "divergent_reviews"
	case l.Case.Revision > r.Case.Revision:
		result.Reason = "reverse_revision"
	}
	if result.Reason != "" {
		return result, nil
	}
	x, reason := newComparisonView(a)
	if reason != "" {
		result.Reason = reason
		return result, nil
	}
	y, reason := newComparisonView(b)
	if reason != "" {
		result.Reason = reason
		return result, nil
	}
	for _, i := range slices.Concat(l.Facts, l.Related) {
		if other, ok := y.facts[i.ID]; ok {
			j := other.fact
			if i.Session != j.Session || i.Received != j.Received || i.Sequence != j.Sequence {
				result.Reason = "event_identity_changed"
				return result, nil
			}
			if i.Business != nil && j.Business != nil && i.BusinessScope() != j.BusinessScope() {
				result.Reason = "business_scope_changed"
				return result, nil
			}
		}
	}
	result.Comparable = true
	switch {
	case a.Digest == b.Digest:
		result.Relation = "identical"
	case l.Case.Revision == r.Case.Revision:
		result.Relation = "same_revision"
	default:
		result.Relation = "review_extension"
	}
	result.Details = &ComparisonDetails{
		Left: x.coverage, Right: y.coverage,
		Sets: []SetCoverage{
			intersection("all_facts", x.facts, y.facts),
			intersection("primary", x.primary, y.primary), intersection("reviewed", x.reviewed, y.reviewed),
			intersection("active_associations", x.active, y.active), compareMembers("handoffs", l.Edges, r.Edges),
			intersection("business_evidence", x.business, y.business), compareMembers("checkpoints", l.Checkpoints, r.Checkpoints),
			compareMembers("support", l.Findings[0].Support, r.Findings[0].Support),
			compareMembers("counterexamples", l.Findings[0].Counter, r.Findings[0].Counter),
		},
		Gaps: []SetCoverage{}, Reviews: []ReviewExtension{}, Events: []EventDifference{}, Handoffs: []HandoffDifference{},
	}
	for _, code := range compareGapCodes {
		g := intersection(code, x.gaps[code], y.gaps[code])
		if g.Left+g.Right > 0 {
			result.Details.Gaps = append(result.Details.Gaps, g)
		}
	}
	result.Details.describe(l, r, x, y)
	return result, nil
}
