package sensor

import (
	"slices"
	"sync"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type industryRoute struct {
	bizsim.LinkedRoute
	Name string `json:"name"`
	Path string `json:"path"`
	Unit string `json:"unit,omitempty"`
}

// Index only static catalog facts. Publication and permissions are checked
// on each call, so a withdrawal never needs a cache invalidation.
type handoffIndex struct {
	edges     map[string][]bizsim.LinkedRoute
	paths     map[string]string
	units     map[string]string
	endpoints map[string][]string
}

var industryGraph = sync.OnceValue(func() handoffIndex {
	g := handoffIndex{
		edges:     make(map[string][]bizsim.LinkedRoute),
		paths:     make(map[string]string),
		units:     make(map[string]string),
		endpoints: make(map[string][]string),
	}
	for _, edge := range bizsim.HandoffRoutes() {
		if bizsim.Registered(edge.From) && bizsim.Registered(edge.To) {
			g.edges[edge.From] = append(g.edges[edge.From], edge)
			g.edges[edge.To] = append(g.edges[edge.To], edge)
		}
	}
	for _, service := range swarm.Catalog {
		key := bizsim.Canonical(service.ID)
		if len(g.edges[key]) == 0 {
			continue
		}
		g.paths[service.ID] = service.Path
		if service.ID != key {
			g.endpoints[key] = append(g.endpoints[key], service.ID)
		}
	}
	for key := range g.edges {
		if p, ok := bizsim.Profile(key); ok {
			g.units[key] = p.Unit
		}
		aliases := g.endpoints[key]
		slices.Sort(aliases)
		g.endpoints[key] = append([]string{key}, aliases...)
	}
	return g
})

// Require the exact source grant. For the other end prefer the canonical
// resource, then the first published alias. Never follow a second hop.
func (g handoffIndex) visit(resource string, forward bool, allowed func(string) bool, emit func(bizsim.LinkedRoute, string)) {
	key := bizsim.Canonical(resource)
	if len(g.edges[key]) == 0 || !allowed(resource) {
		return
	}
	for _, edge := range g.edges[key] {
		other := edge.To
		if edge.From != key {
			if forward {
				continue
			}
			other = edge.From
		}
		for _, candidate := range g.endpoints[other] {
			if allowed(candidate) {
				emit(edge, candidate)
				break
			}
		}
	}
}

func (g handoffIndex) targets(resource string, allowed func(string) bool) []string {
	var targets []string
	g.visit(resource, true, allowed, func(edge bizsim.LinkedRoute, _ string) { targets = append(targets, edge.To) })
	return targets
}

func (p mcpPublication) industryTargets(resource string) []string {
	if p.generation < 1 || p.revision < 1 {
		return nil
	}
	return industryGraph().targets(resource, func(id string) bool { return slices.Contains(p.resources, id) })
}

// Caller holds swarm.mu. The original purchase and artifact bindings retain
// priority even when an ID is also registered for industry simulation.
func (v *Runtime) industryPublished(id string) bool {
	s := &v.swarm
	return s.routes[industryGraph().paths[id]].ID == id &&
		!(s.requirePurchase && swarm.IsPurchaseService(id) || s.requireArtifact && swarm.IsArtifactService(id)) &&
		v.purchaseScenario(id) == nil
}

func (v *Runtime) industryTargets(resource string) []string {
	g := industryGraph()
	if g.paths[resource] == "" || v.Config.EvidenceKey == "" || v.Paused() {
		return nil
	}
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	age := v.now().Sub(s.seen)
	if age < 0 || age > policyStaleAfter || s.applied.Generation < 1 || s.applied.Revision < 1 {
		return nil
	}
	return g.targets(resource, func(id string) bool {
		_, assigned := s.applied.Counts[id]
		return assigned && v.industryPublished(id)
	})
}

// A link is navigation, never a grant. Opening it goes through serveSwarm.
func (v *Runtime) industryRoutes(resource string) []industryRoute {
	g := industryGraph()
	if g.paths[resource] == "" {
		return nil
	}
	v.swarm.mu.Lock()
	defer v.swarm.mu.Unlock()
	var routes []industryRoute
	g.visit(resource, false, v.industryPublished, func(edge bizsim.LinkedRoute, id string) {
		service := v.swarm.routes[g.paths[id]]
		route := industryRoute{LinkedRoute: edge, Name: service.ZH, Path: service.Path}
		if edge.From == bizsim.Canonical(resource) {
			route.Unit = g.units[edge.To]
		}
		routes = append(routes, route)
	})
	return routes
}
