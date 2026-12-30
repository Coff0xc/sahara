package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Publish only built-in simulations. The manufacturing workspace hands
// shipments to the freight workspace, so include both before optional views.
var swarmAutoCores = map[string][4]string{
	"commerce":      {"retail-pos-checkouts", "retail-sales-summary", "retail-stock-movement", "retail-pickup-orders"},
	"manufacturing": {"factory-production-output", "logistics-shipment-batches", "factory-quality-inspections", "logistics-fleet-dispatch"},
	"logistics":     {"logistics-shipment-batches", "logistics-fleet-dispatch", "logistics-depot-throughput", "logistics-delivery-performance"},
	"hospitality":   {"hospitality-room-inventory", "hospitality-service-desk", "hospitality-booking-summary", "hospitality-housekeeping"},
	"support":       {"gov-service-requests", "gov-civic-appointments", "gov-permit-register", "gov-records-archive"},
	"operations":    {"datacenter-loads", "datacenter-power", "datacenter-airflow", "datacenter-service"},
}

func swarmAutoServices(industry string) []string {
	core := swarmAutoCores[industry]
	return []string{
		"vpn", "wiki", core[0], "metrics",
		core[1], "sso", "mail", "grafana",
		"directory", "drive", core[2], "search",
		"iam", "itsm", core[3], "backup",
	}
}

// InitialSwarmServices returns a fresh catalog-only draft for an offline
// installation. The live planner still requires an authenticated heartbeat.
func InitialSwarmServices() []string { return swarmAutoServices("manufacturing") }

func swarmAutoIndustry(scene bizsim.Scene, cards []swarmCard) string {
	// Keep an existing business profile when extending a partial plan.
	best := bizsim.Industry{Group: "manufacturing", Capacity: 1}
	counts := make(map[string]int)
	for _, c := range cards {
		for _, id := range c.Services {
			item, ok := swarm.Lookup(id)
			if !ok || swarmAutoTier(item) != 2 {
				continue
			}
			group := swarm.SceneGroup(item)
			if _, ok := swarmAutoCores[group]; ok {
				counts[group]++
				if counts[group] > counts[best.Group] {
					best.Group = group
				}
			}
		}
	}
	if len(counts) == 0 {
		// Compare published demand/capacity ratios without tick-dependent
		// forecasts, which could invalidate a preview every few seconds.
		for _, g := range scene.Industries {
			if _, ok := swarmAutoCores[g.Group]; ok && g.Demand*best.Capacity > best.Demand*g.Capacity {
				best = g
			}
		}
	}
	return best.Group
}

type swarmAutoLayer struct {
	Node    string `json:"node"`
	Service string `json:"service"`
	Layer   string `json:"layer"`
	Name    string `json:"name"`
}
type swarmAutoLink struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

func swarmAutoTier(item swarm.Service) int {
	switch item.Group {
	case "identity":
		return 0
	case "office":
		return 1
	case "data":
		return 3
	}
	if item.ID == "itsm" {
		return 1
	}
	return 2
}

// Logical dependencies only. These edges never authorize a connection and
// must never be presented as an observation of a particular session.
func swarmAutoTopology(cards []swarmCard) ([]swarmAutoLayer, []swarmAutoLink) {
	names := [...]string{"edge", "office", "core", "data"}
	// An ambiguous endpoint on a manually arranged site has no implied
	// peer. In particular, do not infer links from layout or slice order.
	endpoint := make(map[string]string)
	layers, links := []swarmAutoLayer{}, []swarmAutoLink{}
	for _, c := range cards {
		for _, id := range c.Services {
			item, ok := swarm.Lookup(id)
			if !ok {
				continue
			}
			t := swarmAutoTier(item)
			if _, seen := endpoint[id]; seen {
				endpoint[id] = ""
			} else {
				endpoint[id] = c.Node + "/" + id
			}
			layers = append(layers, swarmAutoLayer{c.Node, id, names[t], fmt.Sprintf("%s · %s", c.Node, item.ZH)})
		}
	}
	link := func(from, to, kind string) {
		a, b := endpoint[from], endpoint[to]
		if a != "" && b != "" {
			links = append(links, swarmAutoLink{a, b, kind})
		}
	}
	link("vpn", "wiki", "remote_access")
	link("sso", "mail", "sign_in")
	link("directory", "iam", "access_review")
	link("iam", "drive", "file_access")
	link("wiki", "search", "knowledge_index")
	link("drive", "backup", "file_backup")
	link("metrics", "grafana", "dashboard")
	link("grafana", "itsm", "service_alert")
	// The operations handbook and metrics are common to the primary
	// workload of each supported profile, not to arbitrary catalog items.
	for _, profile := range []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"} {
		primary := swarmAutoCores[profile][0]
		link("wiki", primary, "runbook")
		link(primary, "metrics", "business_metrics")
	}
	link("factory-production-output", "factory-quality-inspections", "workspace_view")
	link("factory-production-output", "logistics-shipment-batches", "shipment_handoff")
	link("logistics-shipment-batches", "logistics-fleet-dispatch", "workspace_view")
	link("logistics-fleet-dispatch", "logistics-depot-throughput", "freight_volume")
	link("logistics-depot-throughput", "logistics-delivery-performance", "delivery_metrics")
	link("hospitality-booking-summary", "hospitality-room-inventory", "workspace_view")
	link("hospitality-room-inventory", "hospitality-housekeeping", "workspace_view")
	link("hospitality-service-desk", "hospitality-housekeeping", "room_service")
	link("gov-service-requests", "gov-civic-appointments", "appointment")
	link("gov-civic-appointments", "gov-permit-register", "permit_review")
	link("gov-permit-register", "gov-records-archive", "archive")
	link("retail-pos-checkouts", "retail-sales-summary", "sales_total")
	link("retail-pos-checkouts", "retail-stock-movement", "stock_change")
	link("retail-stock-movement", "retail-pickup-orders", "pickup_stock")
	link("datacenter-loads", "datacenter-power", "power_demand")
	link("datacenter-power", "datacenter-airflow", "cooling")
	link("datacenter-airflow", "datacenter-service", "maintenance")
	return layers, links
}

type swarmAutoTarget struct {
	card  swarmCard
	slots int
}

// Caller holds the swarm lock. Legacy fallback budgets alone are not
// sufficient evidence of a live listener.
func (m *swarmManager) autoCards(nodes []topologyNode, limit int, industry string, now time.Time) ([]swarmCard, string) {
	prior := m.current.Cards
	occupied := make(map[string]swarmCard)
	used := make(map[string]int)
	live := make(map[string]bool)
	for _, c := range prior {
		occupied[c.Node] = c
		for _, id := range c.Services {
			used[id]++
		}
	}
	var targets []swarmAutoTarget
	active, unassigned := 0, 0
	for _, n := range nodes {
		if n.Registration != "active" {
			continue
		}
		active++
		card, assigned := occupied[n.ID]
		if !assigned {
			unassigned++
		}
		b := m.budgets[n.ID]
		if !m.declared[n.ID] || b.generation != n.RegistrationVersion || b.slots <= 0 || b.slots > swarm.MaxServices || now.Before(b.at) || now.Sub(b.at) >= topologyPolicyFreshFor || n.DesiredPolicy.Mode == "paused" {
			continue
		}
		if !slices.ContainsFunc(n.Services, func(s topologyService) bool {
			return s.Name == "http" && s.State == "ready" && s.PolicyStatus == "matched"
		}) {
			continue
		}
		if assigned {
			if card.Generation == n.RegistrationVersion && len(card.Services) <= b.slots {
				for _, id := range card.Services {
					live[id] = true
				}
			}
			continue
		}
		targets = append(targets, swarmAutoTarget{card: swarmCard{Node: n.ID, Generation: n.RegistrationVersion, Language: "auto"}, slots: b.slots})
	}
	if active == 0 {
		return prior, "no_nodes"
	}
	if unassigned == 0 {
		return prior, "already_assigned"
	}
	// Prefer larger budgets before applying the site's node cap.
	slices.SortFunc(targets, func(a, b swarmAutoTarget) int {
		return cmp.Or(cmp.Compare(b.slots, a.slots), cmp.Compare(a.card.Node, b.card.Node))
	})
	targets = targets[:min(len(targets), max(0, min(limit, enterprise.PlanNodeLimit)-len(prior)))]
	if len(targets) == 0 {
		return prior, "no_capacity"
	}
	services := swarmAutoServices(industry)
	if !swarm.Valid(services) {
		return prior, "preflight_failed"
	}
	next := 0
	for _, id := range services {
		if used[id] > 0 {
			continue
		}
		if len(targets) <= 4 {
			item, _ := swarm.Lookup(id)
			next = swarmAutoTier(item) * len(targets) / 4
		}
		for j := 0; j < len(targets); j++ {
			idx := (next + j) % len(targets)
			t := &targets[idx]
			if len(t.card.Services) >= t.slots {
				continue
			}
			t.card.Services = append(t.card.Services, id)
			used[id]++
			live[id] = true
			next = (idx + 1) % len(targets)
			break
		}
	}
	mandatory := 4
	if industry == "manufacturing" {
		mandatory++
	}
	for _, id := range services[:mandatory] {
		if used[id] == 0 {
			return prior, "insufficient_capacity"
		}
		if used[id] > 1 || !live[id] {
			return prior, "preflight_failed"
		}
	}
	cards := slices.Clone(prior)
	for _, t := range targets {
		if len(t.card.Services) == 0 {
			continue
		}
		c := t.card
		c.X, c.Y = 64+len(cards)%4*300, 64+len(cards)/4*220
		cards = append(cards, c)
	}
	if len(cards) == len(prior) {
		return prior, "already_assigned"
	}
	return cards, "ok"
}
