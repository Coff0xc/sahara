package control

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func enterpriseMergeFixture(t testing.TB) ([]swarmCard, enterprise.Directory, enterprise.PlanRequest) {
	t.Helper()
	b := enterprise.Binding{Tenant: "synthetic", Region: "east", Site: "work", Residency: "home"}
	before := []swarmCard{
		{Node: "edge-d", Generation: 2, X: 10, Y: 15, Language: "fr", Services: []string{"oa"}},
		{Node: "edge-b", Generation: 1, X: 30, Y: 40, Language: "zh", RequirePurchase: true, Services: []string{"finance", "erp"}},
		{Node: "edge-a", Generation: 3, X: 20, Y: 25, Language: "ja", Services: []string{"wiki", "mail", "drive"}},
	}
	change := enterprise.DirectoryChange{Operation: "assign", Approval: "lab", Plan: 5}
	p := enterprise.PlanRequest{Binding: b, Format: enterprise.PlanFormat, Source: "synthetic", Revision: 1, Plan: 5,
		Profile: enterprise.SiteProfile{Revision: 2, Approval: "approved", From: time.Unix(100, 0).UTC(), Until: time.Unix(1000, 0).UTC(), MinCPU: 1, MinFree: 1},
		Targets: []enterprise.PlanTarget{
			{Asset: "message", Zone: "office", Service: "mail", From: "synthetic/work/edge-a/3/mail", Suggested: "edge-c"},
			{Asset: "space", Zone: "office", Service: "drive", Suggested: "edge-d"},
		},
		Withdraw: []string{"synthetic/work/edge-a/3/wiki"},
	}
	var live []enterprise.Registration
	for _, card := range append(slices.Clone(before), swarmCard{Node: "edge-c", Generation: 7}) {
		zone := "office"
		if card.Node == "edge-b" {
			zone = "business"
		}
		live = append(live, enterprise.Registration{ID: card.Node, Generation: card.Generation, Services: card.Services})
		change.Assignments = append(change.Assignments, enterprise.Assignment{Node: card.Node, Generation: card.Generation, Zone: zone})
		if zone == "business" {
			continue
		}
		allowed := []string{"mail", "wiki", "oa", "drive", "erp"}
		p.Profile.Positions = append(p.Profile.Positions, enterprise.PlanPosition{
			Placement: enterprise.Placement{Zone: zone, Position: "slot-" + card.Node, Approval: "synthetic", Services: allowed},
			Node:      card.Node, Generation: card.Generation, Slots: 6, Capabilities: allowed,
		})
	}
	view, err := enterprise.Project(b, enterprise.Directory{}, 5, live, &change)
	if err != nil {
		t.Fatal(err)
	}
	return before, view.Directory, p
}

func enterpriseMergeCompile(t testing.TB, d enterprise.Directory, p enterprise.PlanRequest) enterprise.PlanPreview {
	t.Helper()
	v, err := enterprise.CompilePlan(p, d, enterprise.LocalResources{CPUs: 2, FreeMiB: 256}, time.Unix(500, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestEnterpriseMergePreservesUnselected(t *testing.T) {
	before, d, req := enterpriseMergeFixture(t)
	plan := enterpriseMergeCompile(t, d, req)
	if !plan.ValidFor(d) {
		t.Fatal(plan)
	}
	saved, _ := json.Marshal(before)
	for range 3 {
		desired, node, err := mergeEnterprisePlan(before, d, plan)
		if err != nil || node != "edge-c" || len(desired) != 4 {
			t.Fatal(desired, node, err)
		}
		if !reflect.DeepEqual(desired[1], before[1]) || !slices.Equal(desired[0].Services, []string{"oa", "drive"}) ||
			!slices.Equal(desired[2].Services, []string{"drive"}) || desired[3].Generation != 7 || !slices.Equal(desired[3].Services, []string{"mail"}) {
			t.Fatal(desired)
		}
		if desired[2].Language != "ja" || desired[0].X != 10 || desired[0].Y != 15 {
			t.Fatal("presentation drift")
		}
		trial := swarmTrial{Node: node, Before: before, Desired: desired}
		batch := trial.firstBatch()
		if !sameSwarm(batch[:3], before) || !reflect.DeepEqual(batch[3], desired[3]) {
			t.Fatal(batch)
		}
		desired[1].Services[0] = "unrelated"
		if raw, _ := json.Marshal(before); string(raw) != string(saved) {
			t.Fatal("mutation of existing snapshot")
		}
	}
}

func TestEnterpriseMergeFailsClosed(t *testing.T) {
	for name, edit := range map[string]func([]swarmCard, *enterprise.Directory, *enterprise.PlanPreview){
		"digest": func(_ []swarmCard, _ *enterprise.Directory, p *enterprise.PlanPreview) { p.PlanDigest = "" },
		"changed_target": func(_ []swarmCard, _ *enterprise.Directory, p *enterprise.PlanPreview) {
			p.Changes[0].To = "synthetic/work/edge-b/1/wiki"
		},
		"implicit_delete":        func(_ []swarmCard, _ *enterprise.Directory, p *enterprise.PlanPreview) { p.Changes = p.Changes[1:] },
		"stale_revision":         func(_ []swarmCard, d *enterprise.Directory, _ *enterprise.PlanPreview) { d.Plan++ },
		"binding":                func(_ []swarmCard, d *enterprise.Directory, _ *enterprise.PlanPreview) { d.Tenant = "another" },
		"revoked":                func(_ []swarmCard, d *enterprise.Directory, _ *enterprise.PlanPreview) { d.Nodes[2].Revoked = true },
		"rotation":               func(v []swarmCard, _ *enterprise.Directory, _ *enterprise.PlanPreview) { v[0].Generation++ },
		"unexpected_old_service": func(v []swarmCard, _ *enterprise.Directory, _ *enterprise.PlanPreview) { v[1].Services[0] = "mail" },
		"bad_card":               func(v []swarmCard, _ *enterprise.Directory, _ *enterprise.PlanPreview) { v[1].Language = "unknown" },
		"duplicate_card":         func(v []swarmCard, _ *enterprise.Directory, _ *enterprise.PlanPreview) { v[1].Node = v[0].Node },
	} {
		t.Run(name, func(t *testing.T) {
			before, d, req := enterpriseMergeFixture(t)
			plan := enterpriseMergeCompile(t, d, req)
			edit(before, &d, &plan)
			if result, node, err := mergeEnterprisePlan(before, d, plan); !errors.Is(err, errSwarmConflict) || result != nil || node != "" {
				t.Fatal(result, node, err)
			}
		})
	}
	for name, edit := range map[string]func(*enterprise.PlanRequest){
		"withdraw_only": func(r *enterprise.PlanRequest) { r.Targets = []enterprise.PlanTarget{} },
		"cross_zone":    func(r *enterprise.PlanRequest) { r.Targets[0].Suggested = "edge-b" },
		"missing_node":  func(r *enterprise.PlanRequest) { r.Targets[0].Suggested = "edge-z" },
		"no_change": func(r *enterprise.PlanRequest) {
			r.Withdraw = []string{}
			r.Targets = r.Targets[:1]
			r.Targets[0].Suggested = "edge-a"
		},
	} {
		t.Run(name, func(t *testing.T) {
			before, d, req := enterpriseMergeFixture(t)
			edit(&req)
			plan := enterpriseMergeCompile(t, d, req)
			if _, _, err := mergeEnterprisePlan(before, d, plan); !errors.Is(err, errSwarmConflict) {
				t.Fatal(err)
			}
		})
	}
}

func TestEnterpriseMergeFirstRelease(t *testing.T) {
	_, d, p := enterpriseMergeFixture(t)
	d.Plan = 0
	p.Plan = 0
	for i := range d.Nodes {
		d.Nodes[i].Instances = []enterprise.Instance{}
	}
	p.Withdraw = []string{}
	p.Targets[0].From = ""
	plan := enterpriseMergeCompile(t, d, p)
	desired, node, err := mergeEnterprisePlan([]swarmCard{}, d, plan)
	if err != nil || node != "edge-c" || len(desired) != 2 || desired[0].Node != "edge-c" || desired[1].Node != "edge-d" {
		t.Fatal(desired, node, err)
	}
}

func BenchmarkEnterpriseMerge(b *testing.B) {
	before, d, p := enterpriseMergeFixture(b)
	plan := enterpriseMergeCompile(b, d, p)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := mergeEnterprisePlan(before, d, plan); err != nil {
			b.Fatal(err)
		}
	}
}
