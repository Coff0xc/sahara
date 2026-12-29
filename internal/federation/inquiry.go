package federation

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
)

var ErrInquiry = errors.New("unverified synthetic inquiry or approval")

// Only site-local, synthetic ordinal references are allowed here. These are
// retained projections, never account material or original access records.
type InquiryLink struct {
	Index      int
	Ledger     string
	From, To   int
	Start, End time.Time
	ErrorMS    int
}
type InquiryEvidence struct {
	Home, Peer              enterprise.EventScope
	Case, Observation, Exit int
	Observed                time.Time
	ErrorMS                 int
	Links                   []InquiryLink
	UsedBy                  []int
}

func (e InquiryEvidence) Digest() string {
	raw, err := json.Marshal(e)
	if err != nil {
		return ""
	}
	return summaryHash(append([]byte("sahara-inquiry-evidence-v1\n"), raw...))
}

// The custodian pins the case and projections independently of the caller.
// No CLI or HTTP request can install a policy or authority.
type InquiryPermit struct {
	Home, Peer                     enterprise.EventScope
	Policy                         enterprise.SitePolicy
	Analyst, Reviewer, Coordinator operator.Account
	EvidenceSHA, EdgeSHA           string
	Case                           int
	Until                          time.Time
	Share                          bool
}

type InquiryChange struct {
	Revision int
	Link     int
	At       time.Time
	Previous string
}

type InquiryFinding struct {
	Layer      string `json:"layer"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	References []int  `json:"-"`
}

type InquiryResult struct {
	Revision        int              `json:"revision"`
	Audit           string           `json:"local_review_sha256"`
	Levels          []InquiryFinding `json:"levels"`
	Replayed        int              `json:"replayed"`
	Sharing         string           `json:"sharing"`
	Affected        int              `json:"affected_cases"`
	Notify          []int            `json:"-"`
	PersonConfirmed bool             `json:"person_confirmed"`
	issued          time.Time
	notice          *InquiryNotice
}

// InquiryNotice is a separate closed projection. Only the case reference,
// revision, validity and categorical outcomes can cross the lab boundary.
type InquiryNotice struct {
	CaseRef   string `json:"case_ref"`
	Revision  int    `json:"revision"`
	Expires   int64  `json:"expires"`
	Task      string `json:"task"`
	Device    string `json:"managed_device"`
	Session   string `json:"account_session"`
	Withdrawn bool   `json:"withdrawn"`
}

type SignedInquiry struct {
	Notice    InquiryNotice `json:"notice"`
	Signature string        `json:"signature"`
}

func inquiryOrdinal(id int) bool { return id > 0 && id <= 1000000 }

func (p InquiryPermit) validate(e InquiryEvidence, now time.Time) (string, error) {
	if !p.Home.Valid() || !p.Peer.Valid() || p.Home.Tenant != "synthetic" || p.Home.Tenant != p.Peer.Tenant || p.Home.Region == p.Peer.Region ||
		p.Home.Site == p.Peer.Site || e.Home != p.Home || e.Peer != p.Peer || e.Case != p.Case || !inquiryOrdinal(e.Case) || !inquiryOrdinal(e.Observation) || !inquiryOrdinal(e.Exit) ||
		!hashPattern.MatchString(p.EvidenceSHA) || p.EvidenceSHA != e.Digest() || !hashPattern.MatchString(p.EdgeSHA) ||
		e.Observed.IsZero() || e.Observed.After(now) || e.ErrorMS < -1 || e.ErrorMS > 60000 || !now.Before(p.Until) || p.Until.After(p.Policy.Until) ||
		len(e.Links) > 256 || len(e.UsedBy) > 128 || p.Analyst.ID == p.Reviewer.ID {
		return "", ErrInquiry
	}
	policy, err := p.Policy.Authorize(p.Home.Binding, p.Analyst, enterprise.Permission{Action: "investigate", Class: "observations"}, now)
	if err != nil {
		return "", ErrInquiry
	}
	if _, err = p.Policy.Authorize(p.Home.Binding, p.Reviewer, enterprise.Permission{Action: "review", Class: "evidence"}, now); err != nil {
		return "", ErrInquiry
	}
	seen := map[int]bool{}
	for _, l := range e.Links {
		if !inquiryOrdinal(l.Index) || seen[l.Index] || !inquiryOrdinal(l.From) || !inquiryOrdinal(l.To) || l.Start.IsZero() || !l.End.After(l.Start) ||
			l.ErrorMS < -1 || l.ErrorMS > 60000 || !slices.Contains([]string{"mapping", "gateway", "endpoint", "session", "account"}, l.Ledger) {
			return "", ErrInquiry
		}
		seen[l.Index] = true
	}
	consumers := map[int]bool{}
	for _, id := range e.UsedBy {
		if !inquiryOrdinal(id) || id == p.Case || consumers[id] {
			return "", ErrInquiry
		}
		consumers[id] = true
	}
	return policy, nil
}

func inquiryHash(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return summaryHash(append([]byte("sahara-inquiry-revision-v1\n"), data...))
}

// A match must cover the complete uncertainty interval. A second plausible
// mapping is a conflict even if its clock is less precise than the first.
func (e InquiryEvidence) follow(ledger string, from int, removed map[int]bool) (int, []int, string) {
	if e.ErrorMS < 0 {
		return 0, nil, "unknown_clock"
	}
	margin := time.Duration(e.ErrorMS) * time.Millisecond
	lo, hi := e.Observed.Add(-margin), e.Observed.Add(margin)
	var dest int
	var refs []int
	uncertain, withdrawn := false, false
	for _, l := range e.Links {
		if l.Ledger != ledger || l.From != from {
			continue
		}
		if removed[l.Index] {
			withdrawn = true
			continue
		}
		if l.ErrorMS < 0 {
			uncertain = true
			continue
		}
		d := time.Duration(l.ErrorMS) * time.Millisecond
		if hi.Before(l.Start.Add(-d)) || !lo.Before(l.End.Add(d)) {
			continue
		}
		refs = append(refs, l.Index)
		if lo.Before(l.Start.Add(d)) || !hi.Before(l.End.Add(-d)) {
			uncertain = true
			continue
		}
		if dest != 0 && dest != l.To {
			return 0, refs, "conflicting_" + ledger
		}
		dest = l.To
	}
	if uncertain {
		return 0, refs, "clock_boundary"
	}
	if dest == 0 {
		if withdrawn {
			return 0, nil, "withdrawn_" + ledger
		}
		return 0, nil, "missing_" + ledger
	}
	return dest, refs, ""
}

// ReviewInquiry replays a local withdrawal journal. The agency reviewing
// a remote request has no control over whether local analysis can proceed.
func ReviewInquiry(p InquiryPermit, e InquiryEvidence, edge enterprise.AssociationEdge, changes []InquiryChange, now time.Time) (InquiryResult, error) {
	var zero InquiryResult
	policy, err := p.validate(e, now)
	if err != nil || len(changes) > 512 {
		return zero, ErrInquiry
	}
	head := inquiryHash([]any{policy, p.EvidenceSHA, p.EdgeSHA, p.Case, p.Until, p.Share, p.Analyst.ID, p.Reviewer.ID})
	if head == "" {
		return zero, ErrInquiry
	}
	out := InquiryResult{Revision: 1, Audit: head, Sharing: "denied"}
	prior := e.Observed
	removed := map[int]bool{}
	seen := map[int]InquiryChange{}
	for _, change := range changes {
		if duplicate, ok := seen[change.Revision]; ok {
			if duplicate != change {
				return zero, ErrInquiry
			}
			out.Replayed++
			continue
		}
		if change.Revision != out.Revision+1 || change.Previous != out.Audit || change.At.Before(prior) || change.At.After(now) ||
			removed[change.Link] || !slices.ContainsFunc(e.Links, func(l InquiryLink) bool { return l.Index == change.Link }) {
			return zero, ErrInquiry
		}
		if _, err := p.Policy.Authorize(p.Home.Binding, p.Reviewer, enterprise.Permission{Action: "review", Class: "evidence"}, change.At); err != nil {
			return zero, ErrInquiry
		}
		seen[change.Revision] = change
		removed[change.Link] = true
		prior = change.At
		out.Audit = inquiryHash(change)
		if out.Audit == "" {
			return zero, ErrInquiry
		}
		out.Revision = change.Revision
	}
	out.Levels = []InquiryFinding{
		{"access", "observed", "retained_local_reference", []int{e.Observation}},
		{"task", "unknown", "handoff_not_verified", nil},
		{"managed_device", "unknown", "missing_mapping", nil},
		{"account_session", "unknown", "no_unique_device", nil},
	}
	verified := !e.Observed.Before(edge.ValidFrom) && e.Observed.Before(edge.ValidUntil) && edge.InScope(p.Home, p.Peer) && edge.VerifiedAt(now) && edge.Reference() == p.EdgeSHA
	if verified {
		out.Levels[1] = InquiryFinding{"task", "linked", "verified_handoff", nil}
	}
	cursor := e.Exit
	for _, kind := range []string{"mapping", "gateway", "endpoint", "session"} {
		cell := &out.Levels[2]
		if kind == "session" {
			cell = &out.Levels[3]
		}
		to, refs, reason := e.follow(kind, cursor, removed)
		cell.References = append(cell.References, refs...)
		if reason != "" {
			cell.Reason = reason
			break
		}
		cursor = to
		if kind == "endpoint" || kind == "session" {
			cell.Status = "linked"
			cell.Reason = "retained_chain"
		}
	}
	if !verified || len(removed) > 0 {
		out.Notify = slices.Clone(e.UsedBy)
		out.Affected = len(out.Notify)
	}
	if !p.Share || p.Coordinator.ID == p.Analyst.ID || p.Coordinator.ID == p.Reviewer.ID {
		return out, nil
	}
	for _, perm := range []enterprise.Permission{{Action: "handoff", Class: "cases"}, {Action: "export", Class: "summary"}} {
		if _, err := p.Policy.Authorize(p.Home.Binding, p.Coordinator, perm, now); err != nil {
			return out, nil
		}
	}
	out.Sharing = "summary_only"
	if !verified {
		out.Sharing = "withheld"
		return out, nil
	}
	deadline := min(p.Until.Unix(), edge.ValidUntil.Unix(), p.Analyst.Expires, p.Reviewer.Expires, p.Coordinator.Expires)
	if deadline <= now.Unix() {
		out.Sharing = "withheld"
		return out, nil
	}
	out.issued = now
	out.notice = &InquiryNotice{p.CaseReference(), out.Revision, deadline, out.Levels[1].Status, out.Levels[2].Status, out.Levels[3].Status, len(removed) > 0}
	return out, nil
}

func (p InquiryPermit) CaseReference() string {
	return inquiryHash([]any{"case", p.Home, p.Peer, p.Case, p.EdgeSHA})
}

func (n InquiryNotice) message() []byte {
	data, _ := json.Marshal(n)
	return append([]byte("sahara-inquiry-summary-v1\n"), data...)
}

func (r InquiryResult) SignNotice(key ed25519.PrivateKey, now time.Time) (SignedInquiry, error) {
	if r.notice == nil || now.Before(r.issued) || len(key) != ed25519.PrivateKeySize || now.Unix() >= r.notice.Expires {
		return SignedInquiry{}, ErrInquiry
	}
	return SignedInquiry{*r.notice, hex.EncodeToString(ed25519.Sign(key, r.notice.message()))}, nil
}

// The receiver supplies its own case pin, trusted key and prior revision.
func (s SignedInquiry) Verify(key ed25519.PublicKey, reference string, previous int, now time.Time) error {
	n := s.Notice
	valid := func(v string) bool { return v == "linked" || v == "unknown" }
	sig, err := hex.DecodeString(s.Signature)
	if err != nil || len(key) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize || hex.EncodeToString(sig) != s.Signature ||
		!hashPattern.MatchString(reference) || n.CaseRef != reference || n.Expires <= now.Unix() || previous < 0 || previous > 256 || n.Revision != previous+1 ||
		n.Withdrawn != (previous > 0) || n.Task != "linked" || !valid(n.Device) || !valid(n.Session) || n.Session == "linked" && n.Device != "linked" ||
		!ed25519.Verify(key, n.message(), sig) {
		return ErrInquiry
	}
	return nil
}
