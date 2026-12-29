package federation

import (
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
)

// The lab owns all authorities and uses synthetic ordinal records only.
// The public command can select a comparison, never supply its authorization.
type InquiryLab struct {
	associations enterprise.AssociationLaboratory
}

func NewInquiryLab() (InquiryLab, error) {
	l, err := enterprise.NewAssociationLaboratory()
	return InquiryLab{l}, err
}

func (l InquiryLab) fixture(slot int, variant string) (InquiryPermit, InquiryEvidence, enterprise.AssociationEdge, time.Time, error) {
	from := enterprise.EventScope{Binding: enterprise.Binding{Tenant: "synthetic", Region: "synthetic-east", Site: "synthetic-east", Residency: "synthetic-east"}, Lineage: "synthetic-initial"}
	peer := enterprise.EventScope{Binding: enterprise.Binding{Tenant: "synthetic", Region: "synthetic-west", Site: "synthetic-west", Residency: "synthetic-west"}, Lineage: "synthetic-initial"}
	start := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	now := start.Add(4 * time.Minute)
	until := start.Add(10 * time.Minute)
	account := func(id, role string) operator.Account {
		return operator.Account{ID: id, Role: role, Status: "active", Revision: 1, Issued: start.Unix(), Expires: until.Unix()}
	}
	p := InquiryPermit{Home: from, Peer: peer, Case: slot, Share: true, Until: until,
		Analyst: account("lab-analyst", operator.Analyst), Reviewer: account("lab-reviewer", operator.Approver),
		Coordinator: account("lab-coordinator", operator.Administrator)}
	grant := func(a operator.Account, level string, permissions ...enterprise.Permission) enterprise.SiteGrant {
		return enterprise.SiteGrant{Operator: a.ID, Role: a.Role, Revision: a.Revision, Level: level, Permissions: permissions}
	}
	p.Policy = enterprise.SitePolicy{Format: enterprise.PolicyFormat, Revision: 1, Binding: from.Binding, From: start, Until: until, Grants: []enterprise.SiteGrant{
		grant(p.Analyst, "site", enterprise.Permission{Action: "investigate", Class: "observations"}),
		grant(p.Reviewer, "region", enterprise.Permission{Action: "review", Class: "evidence"}),
		grant(p.Coordinator, "region", enterprise.Permission{Action: "handoff", Class: "cases"}, enterprise.Permission{Action: "export", Class: "summary"}),
	}}
	trial := enterprise.AssociationTrial{Slot: slot, Template: "artifact-search", Route: "http_ssh", Variant: "confirmed"}
	edge, err := l.associations.Reconcile(trial)
	if err != nil || edge.Reference() == "" {
		return p, InquiryEvidence{}, edge, now, ErrInquiry
	}
	p.EdgeSHA = edge.Reference()
	e := InquiryEvidence{Home: from, Peer: peer, Case: slot, Observation: slot, Exit: 11, Observed: start.Add(time.Second), ErrorMS: 50, UsedBy: []int{slot + 10000, slot + 20000},
		Links: []InquiryLink{
			{1, "mapping", 11, 21, start, until, 20},
			{2, "gateway", 21, 31, start, until, 30},
			{3, "endpoint", 31, 41, start, until, 10},
			{4, "session", 41, 51, start, until, 10},
		}}
	switch variant {
	case "complete", "withdrawn":
	case "shared_exit":
		e.Links = append(e.Links, InquiryLink{5, "mapping", 11, 22, start, until, 10})
	case "changed_address":
		e.Links = append(e.Links, InquiryLink{5, "mapping", 12, 21, start.Add(-time.Minute), start, 10})
	case "shared_account":
		// Two different device-session pairs with the same synthetic account.
		// The account ordinal cannot serve as a correlation key.
		e.Links = append(e.Links, InquiryLink{5, "session", 42, 52, start, until, 10},
			InquiryLink{6, "account", 51, 61, start, until, 10}, InquiryLink{7, "account", 52, 61, start, until, 10})
	case "clock_skew":
		e.Links[1].ErrorMS = 1500
	case "missing":
		e.Links = append(e.Links[:1:1], e.Links[2:]...)
	case "denied":
		p.Share = false
	case "handoff_revoked":
		trial.Variant = "withdrawn"
		edge, err = l.associations.Reconcile(trial)
	default:
		return p, e, edge, now, ErrInquiry
	}
	p.EvidenceSHA = e.Digest()
	return p, e, edge, now, err
}

func (l InquiryLab) Review(slot int, variant string) (InquiryResult, error) {
	p, e, edge, now, err := l.fixture(slot, variant)
	if err != nil {
		return InquiryResult{}, err
	}
	first, err := ReviewInquiry(p, e, edge, nil, now)
	if err != nil || variant != "withdrawn" {
		return first, err
	}
	change := InquiryChange{Revision: 2, Link: 3, At: now, Previous: first.Audit}
	return ReviewInquiry(p, e, edge, []InquiryChange{change, change}, now)
}
