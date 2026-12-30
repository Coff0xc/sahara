package sensor

import (
	"maps"
	"slices"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

// Apply the same rule to HTTP responses and to MCP before filtering or
// paging. A destination is still actionable without its source. Keep its
// local identifier, inherited facts and opaque dispatch reference.
func visibleIndustryRecord(row bizsim.Record, allowed func(string) bool) bizsim.Record {
	source := row.Fields["source_resource"]
	if source == "" && row.Fields["source_id"] == "" {
		return row
	}
	g := industryGraph()
	target := bizsim.Canonical(row.Resource)
	for _, edge := range g.edges[target] {
		if edge.To == target && edge.From == source && slices.ContainsFunc(g.endpoints[source], allowed) {
			return row
		}
	}
	row.Fields = maps.Clone(row.Fields)
	delete(row.Fields, "source_resource")
	delete(row.Fields, "source_id")
	return row
}

// Recheck the local publication at response time, without modifying any
// maps or slices borrowed from the stored history or an idempotent receipt.
func (v *Runtime) restrictIndustrySources(resource string, reply *bizsim.Result) {
	g := industryGraph()
	if g.paths[resource] == "" {
		return
	}
	s := &v.swarm
	fresh := v.Config.EvidenceKey != "" && !v.Paused()
	s.mu.Lock()
	age := v.now().Sub(s.seen)
	fresh = fresh && age >= 0 && age <= policyStaleAfter && s.applied.Generation > 0 && s.applied.Revision > 0
	var sources, targets []string
	if fresh {
		g.visit(resource, false, func(id string) bool {
			_, ok := s.applied.Counts[id]
			return ok && v.industryPublished(id)
		}, func(edge bizsim.LinkedRoute, id string) {
			if edge.From == bizsim.Canonical(resource) {
				targets = append(targets, edge.To)
			} else {
				sources = append(sources, id)
			}
		})
	}
	s.mu.Unlock()
	if len(reply.Progress) > 0 {
		reply.Progress = slices.DeleteFunc(slices.Clone(reply.Progress), func(p bizsim.LinkedProgress) bool {
			return !slices.Contains(targets, p.TargetResource)
		})
	}
	allowed := func(id string) bool { return slices.Contains(sources, id) }
	if reply.Record != nil {
		row := visibleIndustryRecord(*reply.Record, allowed)
		reply.Record = &row
	}
	reply.Records = slices.Clone(reply.Records)
	for i, row := range reply.Records {
		reply.Records[i] = visibleIndustryRecord(row, allowed)
	}
	reply.History = slices.Clone(reply.History)
	for i, event := range reply.History {
		reply.History[i].Record = visibleIndustryRecord(event.Record, allowed)
	}
}
