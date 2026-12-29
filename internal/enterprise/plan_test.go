package enterprise

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/swarm"
)

func planStation(t testing.TB, nodes int) (PlanRequest, Directory, LocalResources, time.Time) {
	t.Helper()
	b := Binding{Tenant: "lab", Region: "eu", Site: "one", Residency: "eu"}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := PlanRequest{Binding: b, Format: PlanFormat, Source: "synthetic", Revision: 1,
		Profile: SiteProfile{Revision: 1, Approval: "sample", From: now, Until: now.Add(time.Hour), MinCPU: 1, MinFree: 1}, Withdraw: []string{}}
	var live []Registration
	change := DirectoryChange{Operation: "assign", Approval: "sample"}
	services := []string{}
	for _, item := range swarm.Catalog[:swarm.MaxServices] {
		services = append(services, item.ID)
	}
	for i := range nodes {
		id := fmt.Sprintf("edge-%02d", i)
		live = append(live, Registration{ID: id, Generation: 1})
		change.Assignments = append(change.Assignments, Assignment{Zone: "office", Node: id, Generation: 1})
		p.Profile.Positions = append(p.Profile.Positions, PlanPosition{Placement: Placement{
			Position: fmt.Sprintf("location-%02d", i), Zone: "office", Approval: "scope", Services: services},
			Node: id, Generation: 1, Slots: swarm.MaxServices, Capabilities: services})
	}
	snapshot, err := Project(b, Directory{}, 0, live, &change)
	if err != nil {
		t.Fatal(err)
	}
	return p, snapshot.Directory, LocalResources{CPUs: 1, FreeMiB: 1}, now
}

func TestPlanRanking(t *testing.T) {
	p, d, local, now := planStation(t, 2)
	p.Targets = []PlanTarget{{Asset: "a", Zone: "office", Service: "mail"}, {Asset: "b", Zone: "office", Service: "wiki"}}
	check := func() PlanPreview {
		t.Helper()
		v, err := CompilePlan(p, d, local, now)
		if err != nil || len(v.Blockers) > 0 || len(v.Changes) != 2 {
			t.Fatal(v, err)
		}
		return v
	}
	first := check()
	if !strings.Contains(first.Changes[0].To, "/edge-00/") || !strings.Contains(first.Changes[1].To, "/edge-01/") {
		t.Fatal(first)
	}
	slices.Reverse(p.Profile.Positions)
	slices.Reverse(p.Targets)
	slices.Reverse(d.Nodes)
	if second := check(); !reflect.DeepEqual(first.Changes, second.Changes) {
		t.Fatal(first, second)
	}
	p.Targets[0].Requires = []string{"a"}
	dep := check()
	if !strings.Contains(dep.Changes[1].To, "/edge-00/") {
		t.Fatal(dep)
	}
	p.Targets[0].Requires = nil
	current := Instance{ID: d.Nodes[0].Key + "/mail", Service: "mail"}
	d.Nodes[0].Instances = []Instance{current}
	d.Plan = 1
	p.Plan = 1
	p.Targets[1].From = current.ID
	if keep := check(); keep.Changes[0].Action != "keep" || keep.Changes[0].To != current.ID {
		t.Fatal(keep)
	}
	p.Targets[1].From = ""
	p.Withdraw = []string{current.ID}
	p.Targets[1].Suggested = d.Nodes[0].Node
	if _, err := CompilePlan(p, d, local, now); err == nil {
		t.Fatal("withdraw and re-add the same instance")
	}
}

func fullStation(t testing.TB) (PlanRequest, Directory, LocalResources, time.Time) {
	p, d, l, now := planStation(t, PlanNodeLimit)
	for i, x := range p.Profile.Positions {
		for j, service := range x.Services {
			p.Targets = append(p.Targets, PlanTarget{Asset: fmt.Sprintf("service-%02d-%02d", i, j), Zone: x.Zone, Service: service})
		}
	}
	return p, d, l, now
}

func TestPlanStationCeiling(t *testing.T) {
	p, d, l, now := fullStation(t)
	var first string
	for range 3 {
		result, err := CompilePlan(p, d, l, now)
		if err != nil || len(result.Changes) != PlanNodeLimit*swarm.MaxServices || len(result.Blockers) > 0 || result.PlanDigest == "" {
			t.Fatal(len(result.Changes), result.Blockers, err)
		}
		if first != "" && first != result.PlanDigest {
			t.Fatal("plan not deterministic")
		}
		first = result.PlanDigest
		assignments := map[string]bool{}
		for _, v := range result.Changes {
			if v.Action != "add" || assignments[v.To] {
				t.Fatal(v)
			}
			assignments[v.To] = true
		}
	}
	p.Targets = append(p.Targets, PlanTarget{Asset: "extra", Zone: "office", Service: "mail"})
	if _, err := CompilePlan(p, d, l, now); err == nil {
		t.Fatal("accepted one more than maximum")
	}
}

func BenchmarkPlacementStationCeiling(b *testing.B) {
	p, d, l, now := fullStation(b)
	b.ReportAllocs()
	for b.Loop() {
		if result, err := CompilePlan(p, d, l, now); err != nil || len(result.Blockers) > 0 {
			b.Fatal(result.Blockers, err)
		}
	}
}
