package enterprise

import (
	"strings"
	"testing"
)

func TestPlanServiceLimits(t *testing.T) {
	p, d, l, now := planStation(t, 2)
	p.Targets = []PlanTarget{{Asset: "a", Zone: "office", Service: "wiki"}}
	l.ServiceLimits = map[string]int{"edge-00": 0, "edge-01": 1}
	first := p.Profile.Positions[0].Slots
	v, err := CompilePlan(p, d, l, now)
	if err != nil || len(v.Changes) != 1 || !strings.Contains(v.Changes[0].To, "/edge-01/") || v.Zones[0].Slots.Capacity != 1 || first != p.Profile.Positions[0].Slots {
		t.Fatal("budget not respected", err)
	}
	p.Targets = append(p.Targets, PlanTarget{Asset: "b", Zone: "office", Service: "mail"})
	if v, err := CompilePlan(p, d, l, now); err != nil || len(v.Blockers) == 0 || len(v.Changes) != 0 {
		t.Fatal("oversubscription accepted", err)
	}
	p.Targets = p.Targets[:1]
	p.Withdraw = []string{d.Nodes[0].Key + "/mail"}
	d.Nodes[0].Instances = []Instance{{ID: p.Withdraw[0], Service: "mail"}}
	v, err = CompilePlan(p, d, l, now)
	if err != nil || len(v.Changes) != 2 || len(v.Blockers) != 0 {
		t.Fatal("withdrawal blocked", err)
	}
}
