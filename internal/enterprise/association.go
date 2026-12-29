package enterprise

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
)

const AssociationFormat = "sahara-synthetic-association-v1"

var ErrAssociation = errors.New("invalid synthetic association approval or revision")

// This local permit is supplied separately from any evidence declaration.
// The CLI can only construct constrained rehearsal fixtures. No event IDs,
// evidence bodies, counterparties, directory identities or URLs are accepted.
type AssociationPlan struct {
	From, To            EventScope
	Origin, Destination string
	FromStep, ToStep    string
	Start, Until        time.Time
	ApprovedSHA         string
}

type AssociationChange struct {
	Revision  int       `json:"revision"`
	Operation string    `json:"operation"`
	Recorded  time.Time `json:"recorded_at"`
	Previous  string    `json:"previous_sha256,omitempty"`
}

type AssociationRevision struct {
	AssociationChange
	Digest string `json:"sha256"`
}

type AssociationGap struct {
	Needed      string    `json:"needed"`
	Recoverable bool      `json:"recoverable"`
	Owner       string    `json:"responsible_role"`
	Due         time.Time `json:"due"`
}

type AssociationEdge struct {
	Version        string                `json:"format"`
	Basis          string                `json:"basis"`
	FromSite       string                `json:"from_site"`
	ToSite         string                `json:"to_site"`
	ValidFrom      time.Time             `json:"valid_from"`
	ValidUntil     time.Time             `json:"valid_until"`
	EvidenceState  string                `json:"evidence_state"`
	RevokedAt      int                   `json:"revocation_revision,omitempty"`
	History        []AssociationRevision `json:"history"`
	Replayed       int                   `json:"replayed"`
	Decision       string                `json:"decision"`
	SameSourceHint bool                  `json:"same_source_hint"`
	NearTimeHint   bool                  `json:"near_time_hint"`
	Gap            *AssociationGap       `json:"gap,omitempty"`
	// Local evidence index. Never include the key or event identifiers in a
	// transferable projection. This report is not an E16 summary.
	OriginRef, DestinationRef, RootRef, RevisionSHA string `json:"-"`
	fromProtocol, toProtocol, seal                  string
	fromScope, toScope                              EventScope
}

// A decoded display row carries no authority. A local consumer must retain
// the result of ReviewAssociation and obtain a fresh result after revocation.
func (e AssociationEdge) proofHash() string {
	if _, err := json.Marshal(e); err != nil {
		return ""
	}
	return digest(struct {
		Display AssociationEdge
		Refs    [6]string
		Scopes  [2]EventScope
	}{e, [6]string{e.OriginRef, e.DestinationRef, e.RootRef, e.RevisionSHA, e.fromProtocol, e.toProtocol}, [2]EventScope{e.fromScope, e.toScope}})
}

func (e AssociationEdge) InScope(from, to EventScope) bool {
	return e.fromScope == from && e.toScope == to && e.Reference() != ""
}

func (e AssociationEdge) Reference() string {
	if e.seal == "" || e.Decision != "linked" || e.EvidenceState != "confirmed" || e.RevokedAt != 0 ||
		len(e.History) != 1 || e.History[0].Operation != "supplement" || e.seal != e.proofHash() {
		return ""
	}
	return e.History[0].Digest
}

func (e AssociationEdge) VerifiedAt(at time.Time) bool {
	return e.Reference() != "" && !at.Before(e.History[0].Recorded) && !at.Before(e.ValidFrom) && at.Before(e.ValidUntil)
}

func associationMaterial(plan AssociationPlan, batch ReviewBatch) string {
	plan.ApprovedSHA = ""
	return digest(struct {
		Version string
		Plan    AssociationPlan
		Batch   ReviewBatch
	}{AssociationFormat, plan, batch})
}

func associationRevision(approved string, c AssociationChange) string {
	return digest(struct {
		Version, Approved string
		Change            AssociationChange
	}{AssociationFormat, approved, c})
}

func associationEndpoint(view ClassificationReport, id string, known time.Time) (ClassificationReference, bool) {
	var endpoint ClassificationReference
	if !view.From.Before(view.Until) || view.Until.After(known) {
		return endpoint, false
	}
	measured := false
	for _, c := range view.Counts {
		if c.Category == "business" && c.Total != nil && *c.Total > 0 && c.Status == "complete" {
			measured = true
		}
	}
	for _, group := range view.Groups {
		for _, index := range group.Index {
			if index.EventID != id {
				continue
			}
			if endpoint.EventID != "" || index.EvidenceRef != id || index.Received.After(known) || group.Conflict ||
				index.Observed.Before(view.From) || !index.Observed.Before(view.Until) || index.Received.Before(index.Observed) ||
				group.Category != "business" || group.Layer != "observation" || group.Origin != "exercise" ||
				(group.Timing != "on_time" && group.Timing != "late") || group.Result != "success" {
				return ClassificationReference{}, false
			}
			endpoint = index
		}
	}
	return endpoint, measured && endpoint.EventID != ""
}

// ReviewAssociation never treats a time or source match as a transfer.
// Replay the approved E26 batch against its own business calendar. E32
// retains independently scoped local evidence indices for both endpoints.
func ReviewAssociation(plan AssociationPlan, source, target ClassificationReport, p CalendarPackage, batch ReviewBatch, changes []AssociationChange, known time.Time) (AssociationEdge, error) {
	var bad AssociationEdge
	from, to := plan.From, plan.To
	if !from.Valid() || !to.Valid() || from.Tenant != "synthetic" || to.Tenant != from.Tenant ||
		!calendarLabel(from.Site) || !calendarLabel(to.Site) || !calendarLabel(from.Lineage) || !calendarLabel(to.Lineage) ||
		from.Site == to.Site || from.Region == to.Region || source.Scope != from || target.Scope != to || p.Binding != from.Binding ||
		source.Version != ClassificationVersion || target.Version != ClassificationVersion {
		return bad, ErrScope
	}
	left, ok := reviewRoles[plan.FromStep]
	right, ok2 := reviewRoles[plan.ToStep]
	if !ok || !ok2 || left.template != right.template || plan.Origin == plan.Destination || plan.Start.Year() < 1970 ||
		plan.Until.Year() > 9999 || !plan.Start.Before(plan.Until) || plan.Until.Sub(plan.Start) > 24*time.Hour ||
		known.Before(plan.Start) || len(changes) > 64 || !calendarDigest(plan.ApprovedSHA) ||
		len(batch.Events) == 0 || len(batch.Events) > 2048 {
		return bad, ErrAssociation
	}
	if _, err := json.Marshal(batch); err != nil || associationMaterial(plan, batch) != plan.ApprovedSHA {
		return bad, ErrAssociation
	}
	out := AssociationEdge{Version: AssociationFormat, FromSite: from.Site, ToSite: to.Site, ValidFrom: plan.Start.UTC(), ValidUntil: plan.Until.UTC(), History: []AssociationRevision{}, Decision: "unknown", Basis: "none"}
	gap := func(reason, needed, owner string, can bool) (AssociationEdge, error) {
		out.EvidenceState = reason
		out.Gap = &AssociationGap{Needed: needed, Owner: owner, Recoverable: can && known.Before(out.ValidUntil), Due: out.ValidUntil}
		return out, nil
	}
	var prev AssociationRevision
	seen := map[int]AssociationChange{}
	for _, change := range changes {
		change.Recorded = change.Recorded.UTC()
		if old, found := seen[change.Revision]; found {
			if old != change {
				return bad, ErrAssociation
			}
			if !change.Recorded.After(known) {
				out.Replayed++
			}
			continue
		}
		if change.Revision != prev.Revision+1 || change.Previous != prev.Digest || change.Recorded.Before(plan.Start) || change.Recorded.Year() > 9999 ||
			change.Recorded.Before(prev.Recorded) || change.Revision > 2 ||
			change.Revision == 1 && (change.Operation != "supplement" || !change.Recorded.Before(plan.Until) || batch.Watermark.After(change.Recorded)) ||
			change.Revision == 2 && change.Operation != "withdraw" {
			return bad, ErrAssociation
		}
		seen[change.Revision] = change
		prev = AssociationRevision{change, associationRevision(plan.ApprovedSHA, change)}
		if change.Recorded.After(known) {
			continue
		}
		out.History = append(out.History, prev)
		if change.Operation == "withdraw" {
			out.RevokedAt = change.Revision
		}
	}
	if out.RevokedAt > 0 {
		return gap("withdrawn", "independent_review", "regional_reviewer", false)
	}
	if !known.Before(plan.Until) {
		return gap("expired", "new_approval", "regional_reviewer", false)
	}
	a, hasOrigin := associationEndpoint(source, plan.Origin, known)
	b, hasDestination := associationEndpoint(target, plan.Destination, known)
	if !hasOrigin {
		return gap("origin_missing", "retained_origin_event", "origin_custodian", true)
	}
	if !hasDestination {
		return gap("destination_missing", "retained_destination_event", "destination_custodian", true)
	}
	out.NearTimeHint = !b.Observed.Before(a.Observed) && b.Observed.Sub(a.Observed) <= time.Minute
	if len(out.History) == 0 {
		return gap("missing", "verified_handoff", "origin_custodian", true)
	}
	if a.Observed.Before(plan.Start) || b.Observed.Before(a.Observed) || !b.Observed.Before(plan.Until) ||
		right.prior != plan.FromStep || left.protocol == right.protocol {
		return gap("unsupported_edge", "adjacent_business_steps", "business_reviewer", false)
	}
	result, err := ReviewChain(from.Binding, p, batch)
	if err != nil {
		return bad, ErrAssociation
	}
	// The E26 read ledger uses a typed prefix around the exact E09 event ID.
	lID, rID := "synthetic-"+plan.Origin, "synthetic-"+plan.Destination
	var origin, destination ReviewRead
	for _, read := range batch.Events {
		if read.Received.After(batch.Watermark) {
			continue
		}
		if read.ID == lID {
			origin = read
		}
		if read.ID == rID {
			destination = read
		}
	}
	if origin.Step != plan.FromStep || destination.Step != plan.ToStep || destination.Parent != lID ||
		!a.Observed.Equal(origin.Observed) || !b.Observed.Equal(destination.Observed) ||
		!a.Received.Equal(origin.Received) || !b.Received.Equal(destination.Received) {
		return gap("unmatched", "bound_endpoints", "business_reviewer", true)
	}
	var x, y ReviewProjection
	for _, row := range result.Rows {
		if row.ID == lID {
			x = row
		}
		if row.ID == rID {
			y = row
		}
	}
	if x.State != "matched" || y.State != "matched" && y.State != "synthetic_receipt" || x.Root == "" || x.Root != y.Root ||
		x.RevisionSHA != y.RevisionSHA || x.Object != y.Object || x.Edition != y.Edition {
		return gap("unconfirmed", "consistent_revision_and_receipt", "business_reviewer", true)
	}
	out.OriginRef, out.DestinationRef, out.RootRef, out.RevisionSHA = a.EvidenceRef, b.EvidenceRef, x.Root, x.RevisionSHA
	out.Decision, out.EvidenceState, out.Basis = "linked", "confirmed", "verified_business_handoff"
	out.fromProtocol, out.toProtocol = left.protocol, right.protocol
	out.fromScope, out.toScope = from, to
	out.seal = out.proofHash()
	return out, nil
}

// AssociationGraphDecision uses production workflow behavior for cycle,
// ambiguity, missing origin and root handling after evidence normalization.
func AssociationGraphDecision(events []workflow.Event, edges []workflow.Edge, missing map[string]bool, left, right string) string {
	var a, b string
	retained := 0
	for _, t := range workflow.Build(events, edges, missing) {
		retained += len(t.Events)
		for _, s := range t.Sessions {
			if s == left {
				a = t.ID
			}
			if s == right {
				b = t.ID
			}
		}
	}
	if retained != len(events) || a == "" || b == "" {
		return "unknown"
	}
	if a == b {
		return "linked"
	}
	return "separate"
}

// AssociationPair projects an approved pair using only local evidence refs.
// An unconfirmed link is not proof of two independent task roots.
func (e AssociationEdge) AssociationPair(from, to string) string {
	if e.Reference() == "" || e.fromProtocol != from || e.toProtocol != to {
		return "unknown"
	}
	issued, joined, action := job.SSHOffered, job.SSHJoined, job.Open
	if to == "mcp" {
		issued, joined, action = job.MCPOffered, job.MCPJoined, job.Receipt
	}
	events := []workflow.Event{
		{ID: e.OriginRef, Session: e.FromSite, Protocol: from, Action: job.Open, Signals: []string{job.Offered, issued}},
		{ID: e.DestinationRef, Session: e.ToSite, Protocol: to, Action: action, Signals: []string{joined}},
	}
	edges := []workflow.Edge{{OriginEvent: e.OriginRef, DestinationEvent: e.DestinationRef, OriginSession: e.FromSite, DestinationSession: e.ToSite, Destination: to, Association: "verified_reference"}}
	return AssociationGraphDecision(events, edges, nil, e.FromSite, e.ToSite)
}
