package sensor

import (
	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type industryRoute struct {
	bizsim.LinkedRoute
	Name string `json:"name"`
	Path string `json:"path"`
}

// Only publish edges of the current resource with a local, active endpoint.
// An edge is navigation, never a grant. Opening it goes through serveSwarm.
func (v *Runtime) industryRoutes(resource string) []industryRoute {
	id := bizsim.Canonical(resource)
	var routes []industryRoute
	v.swarm.mu.Lock()
	defer v.swarm.mu.Unlock()
	for _, edge := range bizsim.LinkedRoutes() {
		var other string
		switch id {
		case edge.From:
			other = edge.To
		case edge.To:
			other = edge.From
		default:
			continue
		}
		// Keep the canonical edge for matching stored facts, but navigate
		// only to a published endpoint. Pick a stable alias when necessary.
		var service swarm.Service
		for _, candidate := range v.swarm.routes {
			if bizsim.Canonical(candidate.ID) != other || !bizsim.Registered(candidate.ID) {
				continue
			}
			if candidate.ID == other {
				service = candidate
				break
			}
			if service.ID == "" || candidate.ID < service.ID {
				service = candidate
			}
		}
		if service.ID == "" {
			continue
		}
		routes = append(routes, industryRoute{edge, service.ZH, service.Path})
	}
	return routes
}
