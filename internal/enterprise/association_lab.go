package enterprise

import (
	"encoding/binary"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

type AssociationTrial struct {
	Slot       int    `json:"slot"`
	Template   string `json:"template"`
	Route      string `json:"route"`
	Variant    string `json:"variant"`
	SameSource bool   `json:"same_source_hint,omitempty"`
}

type AssociationLaboratory struct {
	calendar CalendarPackage
	from, to EventScope
}

func NewAssociationLaboratory() (AssociationLaboratory, error) {
	scope := func(site string) EventScope {
		return EventScope{Binding{"synthetic", site, site, site}, "synthetic-initial"}
	}
	l := AssociationLaboratory{from: scope("synthetic-east"), to: scope("synthetic-west")}
	p, err := CompileCalendar(l.from.Binding, SyntheticCalendar(l.from.Binding))
	if err != nil {
		return AssociationLaboratory{}, err
	}
	l.calendar = p
	return l, nil
}

type associationFixture struct {
	permit         AssociationPlan
	source, target ClassificationReport
	batch          ReviewBatch
	revisions      []AssociationChange
	known          time.Time
}

func associationSample(scope EventScope, t AssociationTrial, at time.Time, read ReviewRead, omitted bool) (ClassificationReport, error) {
	w := ClassificationWindow{Version: ClassificationVersion, Scope: scope, From: at, Until: at.Add(time.Minute), Coverage: []ClassificationCoverage{{"business", "complete"}}}
	var samples []ClassificationSample
	if !omitted {
		id, err := uuid.Parse(strings.TrimPrefix(read.ID, "synthetic-"))
		if err != nil {
			return ClassificationReport{}, ErrAssociation
		}
		transport, method := "http", model.Method("GET")
		if read.Protocol == "ssh" {
			transport, method = "ssh", "SSH"
		}
		actor := EventAuthority{Node: "node-01", Generation: 1, Origin: "exercise", Directory: Directory{Binding: scope.Binding, Revision: 1, Nodes: []DirectoryNode{{Assignment: Assignment{Node: "node-01", Generation: 1, Zone: "business"}}}}}
		observation := model.Observation{EventID: id, SensorID: actor.Node + "-" + transport, Transport: transport, Method: method, Target: "projects",
			SessionKey: digest([2]string{scope.Site, read.ID}), PeerRef: strings.Repeat("b", 24), Evidence: "synthetic-local-only"}
		if !t.SameSource && scope.Site == "synthetic-west" {
			observation.PeerRef = strings.Repeat("c", 24)
		}
		zero := int64(0)
		e := EventInput{Version: 2, Origin: actor.Origin, Observed: read.Observed, Received: read.Received, Clock: "synchronized", ErrorMS: &zero, ObjectRevision: read.Revision, Result: "success", Observation: observation}
		samples = append(samples, ClassificationSample{Code: "interaction", Risk: "low", Activity: e, Authority: &actor})
	}
	return ClassifyEvents(w, samples, w.Until)
}

func (l AssociationLaboratory) prepare(t AssociationTrial) (associationFixture, error) {
	var f associationFixture
	if t.Slot < 1 || t.Slot > 65535 {
		return f, ErrAssociation
	}
	type steps struct{ http, ssh, mcp string }
	var s steps
	switch t.Template {
	case "purchase-review":
		s = steps{"approval", "inventory", "budget"}
	case "artifact-search":
		s = steps{"search", "manifest", "artifact_receipt"}
	default:
		return f, ErrAssociation
	}
	var from, to string
	switch t.Route {
	case "http_ssh":
		from, to = s.http, s.ssh
	case "ssh_mcp":
		from, to = s.ssh, s.mcp
	case "http_mcp":
		from, to = s.http, s.mcp
	default:
		return f, ErrAssociation
	}
	start := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	rev, ok := l.calendar.At(t.Template, start, start)
	if !ok {
		return f, ErrAssociation
	}
	f.known = start.Add(4 * time.Minute)
	f.batch = ReviewBatch{Format: "sahara-synthetic-review-v1", Package: l.calendar.SHA256, Watermark: start.Add(time.Minute)}
	var a, b ReviewRead
	prior := ""
	for _, op := range CapabilityOperations() {
		if op.Template != t.Template {
			continue
		}
		index := reviewRoles[op.Step].position + 1
		var id uuid.UUID
		binary.BigEndian.PutUint16(id[0:2], uint16(t.Slot))
		id[6], id[8], id[15] = 0x40, 0x80, byte(index)
		if t.Template == "artifact-search" {
			id[14] = 1
		}
		observed := start.Add(time.Duration(index) * time.Second)
		read := ReviewRead{ID: "synthetic-" + id.String(), Template: t.Template, Object: rev.ObjectID, Revision: rev.Revision, Edition: rev.Edition, Digest: rev.SHA256, Step: op.Step, Protocol: op.Protocol, Parent: prior, Outcome: "ok", Observed: observed, Received: observed.Add(time.Second)}
		if op.Step == from {
			a = read
		}
		if op.Step == to {
			b = read
			switch t.Variant {
			case "bad_revision":
				read.Revision++
			case "denied":
				read.Outcome = "denied"
			case "removed":
				read.Removed = start.Add(30 * time.Second)
			}
		}
		f.batch.Events = append(f.batch.Events, read)
		prior = read.ID
	}
	var err error
	f.source, err = associationSample(l.from, t, start, a, t.Variant == "lost_origin")
	if err != nil {
		return f, err
	}
	f.target, err = associationSample(l.to, t, start, b, t.Variant == "lost_destination")
	if err != nil {
		return f, err
	}
	f.permit = AssociationPlan{From: l.from, To: l.to, Origin: strings.TrimPrefix(a.ID, "synthetic-"), Destination: strings.TrimPrefix(b.ID, "synthetic-"),
		FromStep: from, ToStep: to, Start: start, Until: start.Add(10 * time.Minute)}
	f.permit.ApprovedSHA = associationMaterial(f.permit, f.batch)
	update := AssociationChange{Revision: 1, Operation: "supplement", Recorded: start.Add(2 * time.Minute)}
	f.revisions = []AssociationChange{update}
	switch t.Variant {
	case "confirmed", "denied", "removed", "lost_origin", "lost_destination", "bad_revision":
	case "missing":
		f.revisions = nil
	case "late_before", "late_after":
		f.revisions[0].Recorded = start.Add(5 * time.Minute)
		if t.Variant == "late_after" {
			f.known = f.revisions[0].Recorded
		}
	case "expired":
		f.known = f.permit.Until
	case "repeated":
		f.revisions = append(f.revisions, update)
	case "withdrawn":
		f.revisions = append(f.revisions, AssociationChange{Revision: 2, Operation: "withdraw", Recorded: start.Add(3 * time.Minute), Previous: associationRevision(f.permit.ApprovedSHA, update)})
	default:
		return associationFixture{}, ErrAssociation
	}
	return f, nil
}

func (l AssociationLaboratory) Reconcile(t AssociationTrial) (AssociationEdge, error) {
	f, err := l.prepare(t)
	if err != nil {
		return AssociationEdge{}, err
	}
	result, err := ReviewAssociation(f.permit, f.source, f.target, l.calendar, f.batch, f.revisions, f.known)
	if err != nil {
		return AssociationEdge{}, err
	}
	result.SameSourceHint = t.SameSource
	if result.seal != "" {
		result.seal = result.proofHash()
	}
	if result.Decision == "linked" && result.AssociationPair(reviewRoles[f.permit.FromStep].protocol, reviewRoles[f.permit.ToStep].protocol) != "linked" {
		return AssociationEdge{}, ErrAssociation
	}
	return result, nil
}
