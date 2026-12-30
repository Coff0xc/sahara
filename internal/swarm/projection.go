package swarm

import (
	"strings"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

// A projection is a read-only view of the catalogue's fictional entities.
// Never use it as order state, or derive it from an individual node's reads.
type projectionFrame struct {
	bizsim.Pulse
	arrivals, done int64 // cumulative, including this tick
	load, pressure int   // current activity and queue pressure, 0..100
	seed           int   // stable opening mix within this version
	seconds        int64
}

type projectionValues map[string]any

// progress advances a finite batch by one unit per work completed requests.
// Keep fixed IDs at their final state instead of silently restarting each cycle.
func (f projectionFrame) progress(limit, work int) int {
	return int(min(int64(limit), f.done/int64(work)))
}

func (f projectionFrame) intake(limit, work int) int {
	return int(min(int64(limit), f.arrivals/int64(work)))
}

func projectionPercent(part, total int) float64 {
	return float64((part*10000+total/2)/total) / 100
}

// Validate numeric paths before writing so a catalogue schema change
// cannot yield half a record. The sole list edit is the tracking prefix.
func projectScene(item Service, record map[string]any, scene bizsim.Scene, tick int64, group string, pulse bizsim.Pulse) bool {
	if item.Group == "fulfillment" || pulse.Capacity <= 0 || tick < 0 || scene.Version < 1 {
		return false
	}
	arrivals := scene.Arrivals(group, tick)
	if arrivals <= 0 || arrivals < int64(pulse.Backlog) {
		return false
	}
	f := projectionFrame{
		Pulse: pulse, arrivals: arrivals, done: arrivals - int64(pulse.Backlog),
		load:     min(100, (pulse.Demand+pulse.Completed+1)/2),
		pressure: min(pulse.Capacity, pulse.Backlog) * 100 / pulse.Capacity,
		seed:     int((scene.Seed + int64(scene.Version)*17) % 101),
		seconds:  tick * int64(scene.TickSeconds),
	}
	values := f.values(item)
	if len(values) == 0 {
		return false
	}
	type update struct {
		obj   map[string]any
		key   string
		value any
	}
	updates := make([]update, 0, len(values))
	changed := false
	for path, value := range values {
		obj := record
		for {
			key, rest, nested := strings.Cut(path, ".")
			if !nested {
				break
			}
			child := obj[key]
			if rows, ok := child.([]any); ok {
				if len(rows) == 0 {
					return false
				}
				child = rows[0]
			}
			obj, _ = child.(map[string]any)
			path = rest
		}
		old, ok := obj[path].(float64)
		if !ok {
			return false
		}
		var number float64
		switch v := value.(type) {
		case int:
			number = float64(v)
		case int64:
			number = float64(v)
		case float64:
			number = v
		default:
			return false
		}
		if number < 0 {
			return false
		}
		changed = changed || number != old
		updates = append(updates, update{obj, path, number})
	}
	if !changed {
		return false
	}
	if item.ID == "logistics-parcel-tracking" {
		phases, ok := record["phases"].([]any)
		count := values["events"].(int)
		if !ok || len(phases) != 3 || count < 1 || count > len(phases) {
			return false
		}
		record["phases"] = phases[:count]
	}
	for _, u := range updates {
		u.obj[u.key] = u.value
	}
	return true
}

func (f projectionFrame) values(item Service) projectionValues {
	switch item.Group {
	case "business":
		switch item.ID {
		case "wms":
			return f.freight(item.ID)
		case "mes":
			return f.production(item.ID)
		case "finance":
			return projectionValues{"items.approved": 3100 + f.progress(1900, 10)}
		case "hr":
			return projectionValues{"open.headcount": 3 - f.progress(2, 1200)}
		}
	case "internet", "retail", "media":
		return f.commerce(item.ID)
	case "payments", "finance", "web3":
		return f.settlement(item.ID)
	case "healthcare", "education", "gov", "hospitality":
		return f.services(item.ID)
	case "telecom", "edge", "iot", "localstack", "desktop", "devtools", "developer", "ci", "packages":
		return f.enterprise(item.ID)
	case "messaging", "streaming", "warehouse", "cache", "database", "backup":
		return f.data(item.ID)
	case "kernel", "scheduler", "memory", "netstack", "filesystem", "blockio", "performance", "isolation":
		return f.system(item.ID)
	case "logistics", "transport", "supply", "ports", "maritime", "rail", "aviation", "coldchain":
		return f.freight(item.ID)
	case "cloud", "cloudops", "objectstore", "k8s", "kubeops", "mesh", "middleware", "observability", "runtime", "docker", "vm":
		return f.cloud(item.ID)
	case "aiasset", "compute", "accelerator", "datacenter", "rag", "mlops", "inference":
		return f.compute(item.ID)
	case "agriculture", "construction", "research":
		return f.projects(item.ID)
	case "energy", "grid", "utilities", "water", "building":
		return f.utilities(item.ID)
	case "factory", "production", "quality", "ics", "historian", "maintenance", "robotics", "process":
		return f.production(item.ID)
	case "machining", "additive", "electronics", "semiconductor", "textile", "automotive", "packaging", "metals", "mining", "paper":
		return f.materials(item.ID)
	}
	return nil
}
