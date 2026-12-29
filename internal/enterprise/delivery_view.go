package enterprise

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/google/uuid"
)

const DeliveryFormat = "sahara-synthetic-delivery-v1"

var ErrDelivery = errors.New("invalid or unverified synthetic delivery")

// These projections are local attachments to a signed case. The sequence
// represents evidence watermarks. It never invents investigator actions or
// advances the independent revision of a casework.Snapshot.
type DeliveryView struct {
	Scenario   string             `json:"scenario"`
	Scope      Binding            `json:"scope"`
	Case       string             `json:"case_id"`
	Anchor     string             `json:"event_id"`
	Source     string             `json:"source_id"`
	Version    int                `json:"evidence_revision"`
	Known      int64              `json:"known_unix_ms"`
	Previous   string             `json:"previous_view_sha256,omitempty"`
	Basis      string             `json:"evidence_sha256"`
	Events     []string           `json:"retained_events"`
	Rows       []ReviewProjection `json:"business_observations"`
	Gaps       []casework.Gap     `json:"gaps"`
	Replayed   int                `json:"replayed"`
	Receipts   int                `json:"business_receipts"`
	UnitCNY    int                `json:"unit_cny,omitempty"`
	Conclusion string             `json:"conclusion"`
}

type DeliveryLaboratory struct {
	slot     int
	calendar CalendarPackage
}

func NewDeliveryLaboratory(slot int) (DeliveryLaboratory, error) {
	if slot < 1 || slot > 6 {
		return DeliveryLaboratory{}, ErrScope
	}
	region := []string{"apac", "eu", "na"}[(slot-1)/2]
	site := []string{"site-1", "site-2", "eu-1", "eu-2", "na-1", "na-2"}[slot-1]
	b := Binding{"synthetic", region, site, region}
	// The last observation in this bounded experiment is on February 23.
	// Keep the approval window, timezone and calendar validation intact,
	// while avoiding repeated compilation of unused future observations.
	spec := SyntheticCalendar(b)
	spec.Through = "2027-02-23"
	p, err := CompileCalendar(b, spec)
	return DeliveryLaboratory{slot, p}, err
}

type deliveryEvidence struct {
	view     DeliveryView
	snapshot casework.Snapshot
}

type deliveryScenario struct {
	site, number   int
	template, code string
}

// Independent ordinal namespaces prevent coincident numbers in another
// site or branch from identifying the same synthetic record.
func (s deliveryScenario) id(kind, group, index int) string {
	return uuid.UUID{0: 35, 1: byte(s.site), 2: byte(s.number), 6: 0x40, 8: 0x80, 13: byte(kind), 14: byte(group), 15: byte(index)}.String()
}

func (s deliveryScenario) reads(p CalendarPackage, at time.Time, group int) ([]ReviewRead, error) {
	var result []ReviewRead
	parent := ""
	for _, op := range CapabilityOperations() {
		if op.Template != s.template {
			continue
		}
		snapshot := at
		if op.Protocol == "ssh" {
			snapshot = at.Truncate(6 * time.Minute)
		}
		r, ok := p.At(op.Template, snapshot, snapshot)
		if !ok {
			return nil, ErrDelivery
		}
		id := "synthetic-" + s.id(1, group, len(result)+1)
		result = append(result, ReviewRead{ID: id, Template: op.Template, Object: r.ObjectID, Revision: r.Revision, Edition: r.Edition, Digest: r.SHA256, Step: op.Step, Protocol: op.Protocol, Parent: parent, Outcome: "ok", Observed: at, Received: at})
		parent = id
	}
	if len(result) < 3 {
		return nil, ErrDelivery
	}
	return result, nil
}

// Section 7 uses the E26 time model: 14:00 UTC is 09:00 at the
// synthetic business location on this date, independent of logical site.
func (s deliveryScenario) batches(p CalendarPackage) ([]ReviewBatch, error) {
	start := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }
	events, err := s.reads(p, start, 1)
	if err != nil {
		return nil, err
	}
	var batches []ReviewBatch
	push := func(minute int) {
		// Freeze only rows that were visible at that watermark. A new copy
		// with late arrivals cannot alter the digest of the earlier view.
		var visible []ReviewRead
		for _, e := range events {
			if e.Received.After(at(minute)) {
				continue
			}
			if e.Removed.After(at(minute)) {
				e.Removed = time.Time{}
			}
			visible = append(visible, e)
		}
		batches = append(batches, ReviewBatch{Format: "sahara-synthetic-review-v1", Package: p.SHA256, Watermark: at(minute), Events: visible})
	}
	switch (s.number-1)%6 + 1 {
	case 1:
		push(1)
	case 2:
		events[1].Outcome = "denied"
		push(1)
	case 3:
		if s.template == "purchase-review" {
			// Keep both the original chain observed via the 09:00 inventory
			// snapshot and the newly withdrawn live order at 09:04.
			events = events[:4]
			events[3].Observed, events[3].Received = at(4), at(4)
			for g, m := range []int{4, 6} {
				live, err := s.reads(p, at(m), 2+g)
				if err != nil {
					return nil, err
				}
				events = append(events, live...)
				push(m)
			}
		} else {
			events[0].Received = at(2)
			slices.Reverse(events)
			push(1)
			push(2)
		}
	case 4:
		minute := 60
		if s.template == "purchase-review" {
			minute = 24*60 + 30
		}
		other, err := s.reads(p, at(minute), 2)
		if err != nil {
			return nil, err
		}
		if other[0].Digest == events[0].Digest || s.template == "purchase-review" && other[0].Edition == events[0].Edition {
			return nil, ErrDelivery
		}
		other[0], other[1].Parent = events[0], events[0].ID
		if s.template == "purchase-review" {
			other[1].Parent = ""
		}
		events = other
		push(minute + 1)
	case 5:
		events[0].Removed = at(2)
		push(1)
		push(3)
	case 6:
		retry := events[len(events)-1]
		events = append(events, retry)
		retry.ID = "synthetic-" + s.id(1, 1, 99)
		retry.Received = at(1)
		events = append(events, retry)
		push(2)
	}
	return batches, nil
}

func deliveryFact(e ReviewRead) (casework.Fact, error) {
	id := strings.TrimPrefix(e.ID, "synthetic-")
	action := job.Open
	if strings.HasSuffix(e.Step, "_receipt") {
		action = job.Receipt
	}
	var signals []string
	if e.Outcome == "denied" {
		signals = []string{job.Denied}
	}
	// There is no transport session in the synthetic E26 ledger. Assign a
	// separate deterministic local session per read; never infer a handoff
	// or an issued credential from a role name or a close timestamp.
	session, err := uuid.Parse(id)
	if err != nil {
		return casework.Fact{}, ErrDelivery
	}
	session[13] = 2
	return casework.ProjectEvent(id, session.String(), e.Protocol, 1, e.Received.UnixMilli(), action, signals), nil
}

func (s deliveryScenario) render(p CalendarPackage) ([]deliveryEvidence, error) {
	batches, err := s.batches(p)
	if err != nil {
		return nil, err
	}
	var versions []deliveryEvidence
	previous := ""
	created := batches[0].Watermark.UnixMilli()
	anchor := ""
	for i, batch := range batches {
		assessed, err := ReviewChain(p.Binding, p, batch)
		if err != nil || len(assessed.Rows) < 2 {
			return nil, ErrDelivery
		}
		reads := map[string]ReviewRead{}
		for _, e := range batch.Events {
			reads[e.ID] = e
		}
		if i == 0 {
			// A retained second step remains the anchor even when the origin
			// arrives late or is subsequently removed.
			for _, e := range batch.Events {
				if reviewRoles[e.Step].position == 1 {
					anchor = strings.TrimPrefix(e.ID, "synthetic-")
					break
				}
			}
			if anchor == "" {
				return nil, ErrDelivery
			}
		}
		snapshot := casework.Snapshot{Case: casework.Case{ID: s.id(3, 0, 0), Anchor: anchor, Created: created, Revision: 1}, Facts: []casework.Fact{}, Related: []casework.Fact{}, Edges: []casework.Edge{}, Gaps: []casework.Gap{}, Reviews: []casework.Review{}}
		view := DeliveryView{Scenario: s.code, Scope: p.Binding, Case: snapshot.Case.ID, Anchor: anchor, Source: s.id(4, 0, i+1), Version: i + 1, Known: batch.Watermark.UnixMilli(), Previous: previous, Basis: digest(batch), Rows: assessed.Rows, Events: []string{}, Replayed: assessed.Replayed, Receipts: assessed.Receipts}
		if s.template == "purchase-review" {
			for _, o := range p.Objects {
				if o.Template == s.template && o.Input.Purchase != nil {
					view.UnitCNY = o.Input.Purchase.UnitCNY
				}
			}
		}
		denied, withdrawn, conflict := false, false, false
		for _, row := range assessed.Rows {
			read := reads[row.ID]
			if row.State != "origin_removed" {
				fact, err := deliveryFact(read)
				if err != nil {
					return nil, err
				}
				snapshot.Facts = append(snapshot.Facts, fact)
				view.Events = append(view.Events, fact.ID)
			}
			if row.Approval == "withdrawn" {
				withdrawn = true
			}
			switch row.State {
			case "matched", "synthetic_receipt", "repeat_receipt":
				continue
			case "denied":
				denied = true
			case "revision_conflict", "object_conflict":
				conflict = true
			}
			snapshot.Gaps = append(snapshot.Gaps, casework.Gap{Code: row.State, Event: strings.TrimPrefix(row.ID, "synthetic-")})
		}
		snapshot.Findings = casework.Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
		view.Gaps = snapshot.Gaps
		switch {
		case denied:
			view.Conclusion = "denied"
		case withdrawn:
			view.Conclusion = "withdrawn"
		case conflict:
			view.Conclusion = "conflicting_revision"
		case len(view.Gaps) != 0 || view.Receipts != 1:
			view.Conclusion = "unknown"
		default:
			view.Conclusion = "confirmed_business_receipt"
		}
		previous = digest(view)
		versions = append(versions, deliveryEvidence{view, snapshot})
	}
	return versions, nil
}

func (l DeliveryLaboratory) evidence(index int) ([]deliveryEvidence, error) {
	if l.slot < 1 || l.slot > 6 || index < 0 || index >= 12 {
		return nil, ErrDelivery
	}
	code := fmt.Sprintf("case-%s-%02d", []string{"purchase", "build"}[index/6], index%6+1)
	return (deliveryScenario{l.slot, index + 1, capabilityLines[index/6], code}).render(l.calendar)
}
