package control

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestSwarmAutoExtendAndRestore(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	v := registeredRuntime(t, f, "http")
	v.WorkflowBuild = Version
	v.SetListening(true)
	sync := func() {
		t.Helper()
		if err := v.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	original := []swarmCard{{Node: "edge-01", Generation: 1, X: 123, Y: 76, Language: "fr", Services: []string{"wiki", "supply-replenishment"}}}
	if err := f.server.commitSwarm(ctx, swarmChange{Confirm: true, Cards: original}); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/swarm"
	request := func(body any, want int) swarmAutoResult {
		t.Helper()
		method, url := "PUT", path
		if body == nil {
			method, url = "GET", path+"?view=auto"
		}
		r := f.request(t, method, url, f.admin, body)
		var result swarmAutoResult
		if r.Code != want || want == 200 && json.Unmarshal(r.Body.Bytes(), &result) != nil {
			t.Fatalf("status %d want %d", r.Code, want)
		}
		return result
	}
	sync()
	sync()
	p := request(nil, 200)
	additions := []string{"retail-stock-movement", "logistics-manifest-review"}
	if !p.OK || p.Diff.Mode != "expand" || p.Industry != "commerce" || p.Added != 0 || p.ChangedNodes != 1 || p.AddedServices != 2 || len(p.Diff.Additions) != 1 || !p.Diff.Additions[0].Existing || !slices.Equal(p.Diff.Additions[0].Services, additions) {
		t.Fatalf("extension: %s %v", p.Reason, p.Diff)
	}
	if !sameSwarm(f.server.swarm.current.Cards, original) || len(original[0].Services) != 2 {
		t.Fatal("preview overwrote current plan")
	}
	put := map[string]any{"action": "auto", "expected": 1, "confirm": true, "plan_sha256": p.Digest}
	v.SetListening(false)
	sync()
	request(put, 409)
	v.SetListening(true)
	sync()
	sync()
	if a := request(put, 200); a.Revision != 2 || a.AddedServices != 2 || !sameSwarm(a.Cards, p.Cards) {
		t.Fatal("not published")
	}
	if a := request(put, 200); !a.Replayed || a.ChangedNodes != 1 {
		t.Fatal("retry appended twice")
	}
	sync()
	sync()
	head := request(nil, 200)
	if head.OK || head.Reason != "already_assigned" || len(head.Diff.Rollback) != 1 || !slices.Equal(head.Diff.Rollback[0].Services, additions) {
		t.Fatalf("head %s %v", head.Reason, head.Diff)
	}
	restored := &Server{Store: f.server.Store, Config: f.config}
	if err := restored.loadSwarm(ctx); err != nil || !restored.swarm.autoResult().Rollback {
		t.Fatal("restart", err)
	}
	if a := request(map[string]any{"action": "auto_rollback", "confirm": true, "expected": 2, "plan_sha256": p.Digest}, 200); a.Revision != 3 || !sameSwarm(a.Cards, original) {
		t.Fatal("manual assignment changed")
	}
	restored = &Server{Store: f.server.Store, Config: f.config}
	if err := restored.loadSwarm(ctx); err != nil || !sameSwarm(restored.swarm.current.Cards, original) {
		t.Fatal("rollback restart", err)
	}
	changed := slices.Clone(p.Cards)
	changed[0].X++
	if _, ok := swarmAutoAdditions(original, changed); ok {
		t.Fatal("accepted coordinate overwrite")
	}
}

func TestSwarmAutoExpandVerifiedPeer(t *testing.T) {
	m := swarmManager{current: swarmPlan{Revision: 3, Cards: []swarmCard{{Node: "a", Generation: 1, Services: []string{"factory-quality-inspections"}}}}}
	nodes := []topologyNode{}
	slots := 1
	for _, id := range []string{"a", "b", "c"} {
		nodes = append(nodes, topologyNode{ID: id, Registration: "active", RegistrationVersion: 1, Services: []topologyService{{Name: "http", State: "ready", PolicyStatus: "matched"}}})
		m.exchangeCapacity(id, 1, nil, &slots)
	}
	report := swarm.Report{Generation: 1, Revision: 3, Checks: 1, Counts: map[string]int64{"factory-quality-inspections": 0}}
	m.exchangeCapacity("a", 1, &report, &slots)
	now := time.Now()
	plan := func() swarmAutoResult {
		out := m.autoResult()
		out.Industry = "manufacturing"
		out.Capacity = &swarmAutoCapacity{}
		if !m.expandSwarm(&out, swarmAutoChains(m.current.Cards), nodes, 2, 0, now) {
			t.Fatal("alias skipped")
		}
		return out
	}
	if p := plan(); p.Reason != "chain_capacity" || len(p.Diff.Conflicts) == 0 {
		t.Fatal("assumed common scope", p.Reason)
	}
	m.observeLedgerScope("a", 1, scopeFixtureWire(1), now)
	m.observeLedgerScope("c", 1, scopeFixtureWire(2, 1), now)
	if p := plan(); p.Reason != "chain_capacity" {
		t.Fatal("one-way evidence accepted")
	}
	m.observeLedgerScope("a", 1, scopeFixtureWire(3, 2), now)
	p := plan()
	if p.Reason != "ok" || len(p.Cards) != 2 || p.Cards[1].Node != "c" || !slices.Equal(p.Cards[1].Services, []string{shipmentTarget}) || !p.countAdded(m.current.Cards) || !m.expansionReady(&p, nodes, now) {
		t.Fatal("confirmed peer not selected", p.Reason)
	}
	m.observeLedgerScope("c", 1, "-", now)
	if m.expansionReady(&p, nodes, now) {
		t.Fatal("withdrawn scope reused")
	}
	report.Failures = []string{"factory-quality-inspections"}
	m.exchangeCapacity("a", 1, &report, &slots)
	now = time.Now()
	if p = plan(); p.Reason == "ok" || len(p.Diff.Conflicts) == 0 || p.Diff.Conflicts[0].Reason != "receipt_missing" {
		t.Fatal("failed current check reused", p.Diff)
	}
}

func TestSwarmAutoExpandMinimum(t *testing.T) {
	ids := []string{"production-backlog", "production-work-cell"}
	m := swarmManager{current: swarmPlan{Revision: 1, Cards: []swarmCard{{Node: "a", Generation: 1, Services: ids}}}}
	slots := 5
	m.exchangeCapacity("a", 1, &swarm.Report{Generation: 1, Revision: 1, Checks: 1, Counts: map[string]int64{ids[0]: 0, ids[1]: 0}}, &slots)
	nodes := []topologyNode{{ID: "a", Registration: "active", RegistrationVersion: 1, Services: []topologyService{{Name: "http", State: "ready", PolicyStatus: "matched"}}}}
	for limit, want := range map[int]int{0: 3, 1: 1} {
		p := m.autoResult()
		p.Industry = "manufacturing"
		p.Capacity = &swarmAutoCapacity{}
		m.expandSwarm(&p, swarmAutoChains(m.current.Cards), nodes, 1, limit, time.Now())
		if p.Reason != "ok" || p.Capacity.Minimum != 1 || p.Capacity.Required != want || !p.countAdded(m.current.Cards) || p.AddedServices != want {
			t.Fatal(limit, p.Reason, p.Diff)
		}
		if limit == 1 && (p.Diff.Remaining != 1 || p.Cards[0].Services[2] != "quality-surface") {
			t.Fatal("partial chain")
		}
	}
}
