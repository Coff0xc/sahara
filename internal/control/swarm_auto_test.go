package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestSwarmAutoProfiles(t *testing.T) {
	now := time.Now()
	n := topologyNode{ID: "edge-01", RegistrationVersion: 1, Registration: "active", Services: []topologyService{{Name: "http", State: "ready", PolicyStatus: "matched"}}}
	nodes := []topologyNode{n}
	m := swarmManager{current: swarmPlan{Cards: []swarmCard{}}}
	for group, core := range swarmAutoCores {
		scene := bizsim.Scene{Industries: []bizsim.Industry{{Group: "operations", Demand: 5, Capacity: 10}, {Group: group, Demand: 40, Capacity: 50}}}
		if swarmAutoIndustry(scene, nil) != group {
			t.Fatalf("industry %s", group)
		}
		services := swarmAutoServices(group)
		if !swarm.Valid(services) || len(services) > swarm.LegacyServices {
			t.Fatalf("catalog %s", group)
		}
		for _, id := range services {
			item, _ := swarm.Lookup(id)
			if swarmAutoTier(item) == 2 && !slices.Contains(core[:], id) {
				t.Fatalf("unrelated %s in %s", id, group)
			}
			if swarmAutoTier(item) == 2 && swarm.SceneGroup(item) != group && !(group == "manufacturing" && item.Group == "logistics") && !(group == "hospitality" && id == "hospitality-service-desk") {
				t.Fatalf("mixed profile %s in %s", id, group)
			}
		}
		slots := 4
		if group == "manufacturing" {
			slots++
		}
		m.exchangeCapacity(n.ID, 1, nil, &slots)
		cards, reason := m.autoCards(nodes, 1, group, time.Now())
		if reason != "ok" || !slices.Equal(cards[0].Services, services[:slots]) {
			t.Fatalf("minimal %s: %s", group, reason)
		}
		layers, links := swarmAutoTopology(cards)
		if len(layers) != slots || len(links) < slots-1 {
			t.Fatalf("disconnected %s", group)
		}
		for _, pair := range [][2]string{{"vpn", "wiki"}, {"wiki", core[0]}, {core[0], "metrics"}} {
			if !slices.ContainsFunc(links, func(l swarmAutoLink) bool { return l.From == n.ID+"/"+pair[0] && l.To == n.ID+"/"+pair[1] }) {
				t.Fatalf("missing dependency %s %v", group, pair)
			}
		}
		slots--
		m.exchangeCapacity(n.ID, 1, nil, &slots)
		if _, reason = m.autoCards(nodes, 1, group, time.Now()); reason != "insufficient_capacity" {
			t.Fatal("partial profile", group)
		}
	}
	_, links := swarmAutoTopology([]swarmCard{{Node: "a", Services: []string{"vpn", "mail", "crm", "backup"}}})
	if len(links) != 0 {
		t.Fatal("inferred links between unrelated services")
	}
	_, links = swarmAutoTopology([]swarmCard{{Node: "a", Services: []string{"vpn", "wiki"}}, {Node: "b", Services: []string{"vpn"}}})
	if len(links) != 0 {
		t.Fatal("ambiguous endpoint")
	}
	if _, reason := m.autoCards(nodes, 1, "support", now.Add(time.Minute)); reason != "no_capacity" {
		t.Fatal("stale grant")
	}
	slots := 24
	m.exchangeCapacity(n.ID, 2, nil, &slots)
	if _, reason := m.autoCards(nodes, 1, "support", time.Now()); reason != "no_capacity" {
		t.Fatal("wrong generation")
	}
}

func TestSwarmAutoPlacement(t *testing.T) {
	m := swarmManager{current: swarmPlan{Revision: 8, Cards: []swarmCard{{Node: "keep", Generation: 1, X: 14, Y: 29, Language: "fr", Services: []string{"crm"}}}}}
	var nodes []topologyNode
	slots := 4
	for _, id := range []string{"node-d", "node-a", "node-b", "node-c", "keep"} {
		m.exchangeCapacity(id, 1, nil, &slots)
		nodes = append(nodes, topologyNode{ID: id, RegistrationVersion: 1, Registration: "active", Services: []topologyService{{Name: "http", State: "ready", PolicyStatus: "matched"}}})
	}
	cards, reason := m.autoCards(nodes, 5, "commerce", time.Now())
	if reason != "ok" || len(cards) != 5 || !sameSwarm(cards[:1], m.current.Cards) {
		t.Fatal("existing card changed")
	}
	slices.Reverse(nodes)
	again, _ := m.autoCards(nodes, 5, "commerce", time.Now())
	if !sameSwarm(cards, again) {
		t.Fatal("unstable order")
	}
	for i, c := range cards[1:] {
		if len(c.Services) != slots {
			t.Fatal("capacity")
		}
		for _, id := range c.Services {
			item, _ := swarm.Lookup(id)
			if swarmAutoTier(item) != i {
				t.Fatal("split tier", id)
			}
		}
	}
	nodes[1].DesiredPolicy.Mode = "paused"
	nodes[2].Services[0].PolicyStatus = "mismatched"
	nodes[3].Registration = "revoked"
	nodes[4].Services[0].State = "stale"
	if _, reason = m.autoCards(nodes, 5, "commerce", time.Now()); reason != "no_capacity" {
		t.Fatal("unavailable target")
	}
	m.current.Cards[0].Services = []string{"vpn"}
	nodes[0].DesiredPolicy.Mode = "paused"
	nodes[1].DesiredPolicy.Mode = "observe"
	if _, reason = m.autoCards(nodes, 5, "commerce", time.Now()); reason != "preflight_failed" {
		t.Fatal("paused dependency")
	}
}

func TestSwarmAutoRelease(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	const path = "/api/v1/swarm"
	call := func(body any, code int) swarmAutoResult {
		t.Helper()
		method, url := "PUT", path
		if body == nil {
			method, url = "GET", path+"?view=auto"
		}
		res := f.request(t, method, url, f.admin, body)
		var out swarmAutoResult
		if res.Code != code || code == 200 && json.Unmarshal(res.Body.Bytes(), &out) != nil {
			t.Fatalf("%s status %d want %d", method, res.Code, code)
		}
		return out
	}
	if r := call(nil, 200); r.OK || r.Reason != "no_capacity" {
		t.Fatal("accepted registration without heartbeat")
	}
	v := registeredRuntime(t, f, "http")
	v.WorkflowBuild = Version
	v.SetListening(true)
	sync := func() {
		t.Helper()
		if err := v.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	p := call(nil, 200)
	if !p.OK || p.Revision != 0 || p.Added != 1 || p.Industry != "manufacturing" || !slices.Equal(p.Cards[0].Services, InitialSwarmServices()) || len(p.Digest) != 64 {
		t.Fatal("initial proposal", p.Reason)
	}
	if !slices.ContainsFunc(p.Links, func(l swarmAutoLink) bool { return l.Kind == "shipment_handoff" }) {
		t.Fatal("missing freight handoff")
	}
	put := map[string]any{"action": "auto", "confirm": true, "expected": 0, "plan_sha256": p.Digest}
	if res := f.request(t, "PUT", path, f.node, put); res.Code != 401 && res.Code != 403 {
		t.Fatal("node granted admin release", res.Code)
	}
	put["cards"] = p.Cards
	call(put, 422)
	delete(put, "cards")
	put["plan_sha256"] = strings.Repeat("0", 64)
	call(put, 409)
	put["plan_sha256"] = p.Digest
	v.Config.SwarmSlots = 4
	sync()
	call(put, 409)
	if small := call(nil, 200); !small.OK || small.Industry != "logistics" || small.AddedServices != 4 {
		t.Fatal("compact profile")
	}
	v.Config.SwarmSlots = 24
	sync()
	published := call(put, 200)
	if published.Replayed || published.Revision != 1 || !published.Rollback || published.Digest != p.Digest || !sameSwarm(p.Cards, published.Cards) {
		t.Fatal("release response")
	}
	sync()
	sync()
	var status struct{ Ready map[string]bool }
	res := f.request(t, "GET", path+"?light=1", f.admin, nil)
	if json.Unmarshal(res.Body.Bytes(), &status) != nil || !status.Ready["edge-01"] {
		t.Fatal("node did not apply plan")
	}
	if again := call(put, 200); !again.Replayed || again.Revision != 1 {
		t.Fatal("publish replay")
	}
	if current := call(nil, 200); current.OK || current.Reason != "already_assigned" || current.RollbackDigest != p.Digest {
		t.Fatal("existing assignment")
	}
	restored := &Server{Store: f.server.Store, Config: f.config}
	if err := restored.loadSwarm(ctx); err != nil || restored.swarm.trial != nil || !restored.swarm.autoResult().Rollback {
		t.Fatal("reload", err)
	}
	retry := &swarmAutoRequest{swarmChange: swarmChange{Action: "auto", Expected: 0, Confirm: true}, Digest: p.Digest}
	if result, err := restored.runSwarmAuto(ctx, retry); err != nil || !result.Replayed || result.Revision != 1 {
		t.Fatal("replay after restart", err)
	}
	put["action"], put["expected"] = "auto_rollback", 1
	if r := call(put, 200); r.Revision != 2 || r.Rollback || len(r.Cards) != 0 {
		t.Fatal("rollback")
	}
	if r := call(put, 200); !r.Replayed || r.Revision != 2 {
		t.Fatal("rollback replay")
	}
	restored = &Server{Store: f.server.Store, Config: f.config}
	if err := restored.loadSwarm(ctx); err != nil || restored.swarm.autoResult().Rollback {
		t.Fatal("rollback reload", err)
	}
	put["action"], put["expected"] = "auto", 0
	call(put, 409)
	trial := swarmChange{Action: "trial", Node: "edge-01", Expected: 2, Confirm: true, Cards: p.Cards}
	if err := f.server.commitSwarm(ctx, trial); err != nil {
		t.Fatal("legacy trial", err)
	}
	if blocked := call(nil, 200); blocked.OK || blocked.Reason != "trial_active" || blocked.Rollback {
		t.Fatal("trial overlay")
	}
	put["expected"] = 3
	call(put, 409)
	if ok, err := f.server.Store.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("release audit", err)
	}
}
