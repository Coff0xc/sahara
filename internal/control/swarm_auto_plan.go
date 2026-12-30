package control

import (
	"fmt"
	"strings"
	"sync"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Index the read-only built-in catalog once, rather than scanning all
// services for every card on each full-size preview.
var swarmAutoCatalog = sync.OnceValue(func() map[string]swarm.Service {
	items := make(map[string]swarm.Service, len(swarm.Catalog))
	for _, item := range swarm.Catalog {
		items[item.ID] = item
	}
	return items
})

// Publish only built-in simulations. The manufacturing workspace hands
// shipments to the freight workspace, so include both before optional views.
var swarmAutoCores = map[string][4]string{
	"commerce":      {"retail-stock-movement", "supply-replenishment", "logistics-manifest-review", "retail-sales-summary"},
	"manufacturing": {"factory-production-output", "logistics-shipment-batches", "factory-quality-inspections", "logistics-fleet-dispatch"},
	"logistics":     {"supply-allocation", "supply-packing", "supply-dispatch", "supply-stock"},
	"hospitality":   {"hospitality-room-inventory", "hospitality-linen-inventory", "hospitality-booking-summary", "hospitality-housekeeping"},
	"support":       {"gov-civic-appointments", "gov-permit-register", "gov-records-archive", "gov-service-requests"},
	"operations":    {"backup-database", "backup-checks", "backup-copies", "backup-compression"},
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
			item, ok := swarmAutoCatalog()[id]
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
			item, ok := swarmAutoCatalog()[id]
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
	for _, profile := range swarmAutoGroups {
		core := swarmAutoCores[profile]
		link("wiki", core[0], "runbook")
		link(core[1], "metrics", "business_metrics")
	}
	installed := swarmAutoChains(cards)
	for _, r := range swarmBusinessRoutes() {
		from, to := installed.endpoints[r.From], installed.endpoints[r.To]
		if from.ambiguous || to.ambiguous {
			continue
		}
		kind := "business_handoff"
		if r.To == shipmentTarget {
			kind = "shipment_handoff"
		}
		link(from.service, to.service, kind)
	}
	// An alias is a view of the same business record, never a separate
	// downstream object. Avoid conflating two independent workspaces.
	for _, layer := range layers {
		id := layer.Service
		primary := bizsim.Canonical(id)
		if id != primary && strings.HasPrefix(endpoint[primary], layer.Node+"/") {
			link(primary, id, "workspace_view")
		}
	}
	link("retail-stock-movement", "retail-sales-summary", "sales_total")
	link("supply-stock", "supply-allocation", "available_stock")
	link("gov-service-requests", "gov-civic-appointments", "appointment")
	link("backup-database", "backup-copies", "replication")
	link("backup-copies", "backup-compression", "compression")
	return layers, links
}
