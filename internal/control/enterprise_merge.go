package control

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Only call with a fresh, locally compiled preview. The digest detects drift,
// not authorization. The release transaction still owns approval and CAS.
func mergeEnterprisePlan(before []swarmCard, d enterprise.Directory, p enterprise.PlanPreview) ([]swarmCard, string, error) {
	binding, err := enterprise.ParseBinding(d.Key())
	if err != nil || binding != d.Binding || !p.ValidFor(d) || !validCards(before) || len(d.Nodes) > enterprise.PlanNodeLimit ||
		d.Plan < 0 || d.Plan == 0 && len(before) > 0 {
		return nil, "", errSwarmConflict
	}
	members := map[string]enterprise.DirectoryNode{}
	byKey := map[string]string{}
	old := map[string]swarmCard{}
	existing := map[string]string{}
	for _, n := range d.Nodes {
		if _, dup := members[n.Node]; dup || !config.ValidNodeID(n.Node) || n.Generation < 1 ||
			n.Key != fmt.Sprintf("%s/%s/%s/%d", d.Tenant, d.Site, n.Node, n.Generation) || n.Revoked && len(n.Instances) > 0 {
			return nil, "", errSwarmConflict
		}
		members[n.Node], byKey[n.Key] = n, n.Node
		for _, inst := range n.Instances {
			if existing[inst.ID] != "" || inst.ID != n.Key+"/"+inst.Service {
				return nil, "", errSwarmConflict
			}
			existing[inst.ID] = n.Node
		}
	}
	// Compare complete sets, independent of presentation order in the old cards.
	count := 0
	for _, card := range before {
		n, ok := members[card.Node]
		if !ok || n.Revoked || card.Generation != n.Generation || len(n.Instances) != len(card.Services) {
			return nil, "", errSwarmConflict
		}
		for _, service := range card.Services {
			if existing[n.Key+"/"+service] != n.Node {
				return nil, "", errSwarmConflict
			}
			count++
		}
		old[card.Node] = card
	}
	if count != len(existing) {
		return nil, "", errSwarmConflict
	}

	reviewed := map[string]bool{}
	for _, z := range p.Zones {
		if z.Zone == "" || reviewed[z.Zone] || z.Status != "ready" || len(z.Gaps) > 0 {
			return nil, "", errSwarmConflict
		}
		reviewed[z.Zone] = true
	}
	seen := map[string]bool{}
	next := map[string]map[string]bool{}
	for _, v := range p.Changes {
		if _, ok := swarm.Lookup(v.Service); !ok || v.Action != "keep" && !reviewed[v.Zone] {
			return nil, "", errSwarmConflict
		}
		switch v.Action {
		case "keep":
			if v.From == "" || v.To != v.From {
				return nil, "", errSwarmConflict
			}
		case "withdraw":
			if v.From == "" || v.To != "" {
				return nil, "", errSwarmConflict
			}
		case "move":
			if v.From == "" || v.To == "" || v.To == v.From {
				return nil, "", errSwarmConflict
			}
		case "add":
			if v.From != "" || v.To == "" {
				return nil, "", errSwarmConflict
			}
		default:
			return nil, "", errSwarmConflict
		}
		if v.From != "" {
			source := existing[v.From]
			if source == "" || seen[v.From] || members[source].Zone != v.Zone || members[source].Key+"/"+v.Service != v.From {
				return nil, "", errSwarmConflict
			}
			seen[v.From] = true
		}
		if v.To == "" {
			continue
		}
		key, ok := strings.CutSuffix(v.To, "/"+v.Service)
		id := byKey[key]
		n := members[id]
		if !ok || id == "" || n.Revoked || n.Zone != v.Zone || next[id][v.Service] {
			return nil, "", errSwarmConflict
		}
		// A node-bound business check cannot be silently transferred or disabled.
		if v.Action == "move" && swarm.IsPurchaseService(v.Service) && old[existing[v.From]].RequirePurchase && !old[id].RequirePurchase {
			return nil, "", errSwarmConflict
		}
		if v.Action == "move" && swarm.IsArtifactService(v.Service) && old[existing[v.From]].RequireArtifact && !old[id].RequireArtifact {
			return nil, "", errSwarmConflict
		}
		if next[id] == nil {
			next[id] = map[string]bool{}
		}
		next[id][v.Service] = true
	}
	if len(seen) != len(existing) {
		return nil, "", errSwarmConflict
	}

	// Preserve all metadata, as well as the order of unchanged cards and
	// services. Allocate new slices so a caller cannot mutate the old snapshot.
	ids := []string{}
	for id := range next {
		if _, ok := old[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	base := slices.Clone(before)
	for _, id := range ids {
		base = append(base, swarmCard{Node: id, Generation: members[id].Generation})
	}
	result := make([]swarmCard, 0, len(next))
	trial := ""
	for _, card := range base {
		desired := next[card.Node]
		if len(desired) == 0 {
			continue
		}
		services := make([]string, 0, len(desired))
		for _, service := range card.Services {
			if desired[service] {
				services = append(services, service)
				delete(desired, service)
			}
		}
		additions := []string{}
		for service := range desired {
			additions = append(additions, service)
		}
		slices.Sort(additions)
		if len(additions) > 0 && (trial == "" || card.Node < trial) {
			trial = card.Node
		}
		card.Services = append(services, additions...)
		result = append(result, card)
	}
	if trial == "" || !validCards(result) {
		return nil, "", errSwarmConflict
	}
	batch := (swarmTrial{Node: trial, Before: before, Desired: result}).firstBatch()
	if !validCards(batch) || sameSwarm(before, batch) {
		return nil, "", errSwarmConflict
	}
	return result, trial, nil
}
