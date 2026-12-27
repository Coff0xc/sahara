package casework

import "slices"

func (d *ComparisonDetails) describe(a, b Snapshot, x, y comparisonView) {
	// Number facts in document order. References in a withdrawal can
	// outlive the fact on both sides, so number those separately as needed.
	ids := map[string]int{}
	order := []string{}
	ref := func(event string) int {
		if ids[event] == 0 {
			order = append(order, event)
			ids[event] = len(order)
		}
		return ids[event]
	}
	for _, facts := range [][]Fact{a.Facts, a.Related, b.Facts, b.Related} {
		for _, fact := range facts {
			ref(fact.ID)
		}
	}
	associations := map[string]Review{}
	for _, r := range b.Reviews {
		if r.Action == "associate" {
			associations[r.ID] = r
		}
		if r.Revision <= a.Case.Revision {
			continue
		}
		item := ReviewExtension{Revision: r.Revision, Action: r.Action}
		if r.Action == "withdraw" {
			original := associations[r.Withdraws]
			item.WithdrawnRevision = original.Revision
			item.Event = ref(original.Event)
		} else {
			item.Event = ref(r.Event)
		}
		d.Reviews = append(d.Reviews, item)
	}
	for _, pair := range []struct {
		side        string
		from, other []Edge
	}{{"left", a.Edges, b.Edges}, {"right", b.Edges, a.Edges}} {
		for _, edge := range pair.from {
			if !slices.Contains(pair.other, edge) {
				d.Handoffs = append(d.Handoffs, HandoffDifference{pair.side, ref(edge.Origin), ref(edge.Destination)})
			}
		}
	}
	for _, id := range order {
		l, r := x.facts[id], y.facts[id]
		diff := EventDifference{Event: ids[id], Left: l.scope, LeftIndex: l.index, Right: r.scope, RightIndex: r.index,
			Anchor: id == a.Case.Anchor, Fields: []string{}}
		switch {
		case l.index == 0 && r.index == 0:
			diff.Left, diff.Right = "absent", "absent"
			diff.Fields = append(diff.Fields, "review_reference_only")
		case l.index == 0:
			diff.Left = "absent"
			diff.Fields = append(diff.Fields, "only_right")
		case r.index == 0:
			diff.Right = "absent"
			diff.Fields = append(diff.Fields, "only_left")
		default:
			if l.scope != r.scope {
				diff.Fields = append(diff.Fields, "scope_changed")
			}
			diff.projected(l.fact, r.fact)
		}
		diff.presence("support", slices.Contains(a.Findings[0].Support, id), slices.Contains(b.Findings[0].Support, id))
		diff.presence("counter", slices.Contains(a.Findings[0].Counter, id), slices.Contains(b.Findings[0].Counter, id))
		for _, code := range []string{"sealed_excerpt_unavailable", "permission_decision_missing", "review_evidence_unavailable"} {
			g := Gap{Code: code, Event: id}
			diff.presence(code, x.gaps[code][g], y.gaps[code][g])
		}
		lc, leftOK := x.checkpoints[id]
		rc, rightOK := y.checkpoints[id]
		if leftOK && rightOK && lc != rc {
			diff.Fields = append(diff.Fields, "checkpoint_changed")
		}
		diff.presence("checkpoint", leftOK, rightOK)
		// Include references for reviews or changed handoffs even when
		// the projection of the corresponding fact did not change.
		if len(diff.Fields) > 0 || slices.ContainsFunc(d.Reviews, func(r ReviewExtension) bool { return r.Event == diff.Event }) ||
			slices.ContainsFunc(d.Handoffs, func(e HandoffDifference) bool { return e.From == diff.Event || e.To == diff.Event }) {
			d.Events = append(d.Events, diff)
		}
	}
}

func (d *EventDifference) presence(kind string, left, right bool) {
	switch {
	case left && !right:
		d.Fields = append(d.Fields, kind+"_left")
	case right && !left:
		d.Fields = append(d.Fields, kind+"_right")
	}
}

func (d *EventDifference) projected(a, b Fact) {
	for _, item := range []struct {
		name    string
		changed bool
	}{
		{"protocol", a.Protocol != b.Protocol},
		{"action", a.Action != b.Action},
		{"stages", !slices.Equal(a.Stages, b.Stages) || (a.Stages == nil) != (b.Stages == nil)},
		{"permission_risk", a.Risk != b.Risk},
		{"scenario_version", a.ScenarioVersion != b.ScenarioVersion},
		{"risk_rule_version", a.RiskVersion != b.RiskVersion},
		{"decision", a.Decision != b.Decision},
		{"failure", a.Failure != b.Failure},
		{"business_changed", a.Business != nil && b.Business != nil && *a.Business != *b.Business},
	} {
		if item.changed {
			d.Fields = append(d.Fields, item.name)
		}
	}
	d.presence("business_evidence", a.Business != nil, b.Business != nil)
}
