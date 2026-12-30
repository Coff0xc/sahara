package control

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// The compiled routes are immutable. Follow the business direction even
// when the only installed resource is an intermediate or a terminal view.
type swarmRoute struct {
	group string
	ids   []string
}

var swarmRouteIndex = sync.OnceValue(func() []swarmRoute {
	next := map[string]string{}
	incoming := map[string]int{}
	routes := swarmBusinessRoutes()
	for _, r := range routes {
		next[r.From] = r.To
		incoming[r.To]++
	}
	var index []swarmRoute
	for _, r := range routes {
		if incoming[r.From] != 0 {
			continue
		}
		item, ok := swarmAutoCatalog()[r.From]
		if !ok {
			continue
		}
		path := swarmRoute{group: swarm.SceneGroup(item)}
		for id := r.From; id != "" && !slices.Contains(path.ids, id); id = next[id] {
			path.ids = append(path.ids, id)
		}
		index = append(index, path)
	}
	return index
})

type swarmInstalled struct {
	card      swarmCard
	service   string
	ambiguous bool
}
type swarmExisting struct {
	endpoints map[string]swarmInstalled
	routes    []swarmRoute
}

func swarmAutoChains(cards []swarmCard) swarmExisting {
	e := swarmExisting{endpoints: map[string]swarmInstalled{}}
	if len(cards) == 0 {
		return e
	}
	for _, c := range cards {
		for _, id := range c.Services {
			key := bizsim.Canonical(id)
			old, ok := e.endpoints[key]
			if ok && old.card.Node != c.Node {
				old.ambiguous = true
				e.endpoints[key] = old
			} else if !ok || id == key && !old.ambiguous {
				e.endpoints[key] = swarmInstalled{card: c, service: id}
			}
		}
	}
	for _, route := range swarmRouteIndex() {
		for _, id := range route.ids {
			// A freight manifest alone cannot identify the production line.
			if _, ok := e.endpoints[id]; ok && id != shipmentTarget {
				e.routes = append(e.routes, route)
				break
			}
		}
	}
	return e
}

func (e swarmExisting) suggest(fallback string) string {
	best, score := fallback, 0
	for _, route := range e.routes {
		rank := 1
		for _, id := range route.ids {
			if _, ok := e.endpoints[id]; !ok {
				rank = 3
				break
			}
		}
		if route.group == fallback {
			rank++
		}
		if rank > score {
			score, best = rank, route.group
		}
	}
	return best
}

func (out *swarmAutoResult) conflict(node, id, reason string) {
	problem := swarmAutoConflict{node, id, reason}
	if !slices.Contains(out.Diff.Conflicts, problem) {
		out.Diff.Conflicts = append(out.Diff.Conflicts, problem)
	}
}

// Existing cards are eligible only after the node has acknowledged this
// precise release. A healthy listener by itself cannot confirm an assignment.
func (m *swarmManager) expansionTargets(nodes []topologyNode, now time.Time) []swarmAutoTarget {
	ready := swarmReadiness(m.current, nodes, m.reports, now)
	prior := make(map[string]swarmCard, len(m.current.Cards))
	for _, c := range m.current.Cards {
		prior[c.Node] = c
	}
	targets := make([]swarmAutoTarget, 0, len(nodes))
	for _, n := range nodes {
		t := m.autoTarget(n, now)
		if c, ok := prior[n.ID]; ok {
			t.card = c
			if t.Reason == "available" {
				switch {
				case n.RegistrationVersion != c.Generation:
					t.Reason = "generation_mismatch"
				case len(c.Services) > t.Slots:
					t.Reason = "disabled"
				case !ready[n.ID]:
					t.Reason = "receipt_missing"
				default:
					t.Reason = "assigned"
					t.Slots -= len(c.Services)
				}
				if t.Reason != "assigned" {
					t.Slots = 0
				}
			}
		}
		targets = append(targets, t)
	}
	slices.SortFunc(targets, func(a, b swarmAutoTarget) int {
		return cmp.Or(cmp.Compare(b.Slots, a.Slots), cmp.Compare(a.Node, b.Node))
	})
	return targets
}

func (m *swarmManager) expandSwarm(out *swarmAutoResult, e swarmExisting, nodes []topologyNode, limit, maxAdd int, now time.Time) bool {
	if len(m.current.Cards) == 0 {
		return false
	}
	missing := out.selectGaps(e, maxAdd)
	if out.Reason != "" {
		return true
	}
	out.planExpansion(m, e, nodes, min(limit, enterprise.PlanNodeLimit), maxAdd, now, missing)
	return true
}

func (out *swarmAutoResult) selectGaps(e swarmExisting, maxAdd int) []string {
	var missing []string
	var shortest []string
	required := map[string][]string{}
	for _, route := range e.routes {
		if route.group != out.Industry {
			continue
		}
		chain := slices.Clone(route.ids)
		var need []string
		for i, id := range chain {
			if owner, ok := e.endpoints[id]; ok {
				chain[i] = owner.service
			} else {
				need = append(need, id)
				if !slices.Contains(missing, id) {
					missing = append(missing, id)
				}
			}
		}
		if len(need) > 0 && (shortest == nil || len(need) < len(required[shortest[0]])) {
			shortest = chain
		}
		required[chain[0]] = need
		out.Diff.Chains = append(out.Diff.Chains, chain)
	}
	if len(out.Diff.Chains) == 0 {
		if _, ok := e.endpoints[shipmentTarget]; ok && out.Industry == "manufacturing" {
			out.conflict("", shipmentTarget, "ambiguous_source")
			out.Reason = "preflight_failed"
			return nil
		}
		// An established office may have no business routes yet. Add only
		// the selected chain and missing foundation services; do not
		// replace an operator's existing dashboard or language choices.
		core := swarmAutoCores[out.Industry]
		for _, route := range swarmRouteIndex() {
			if route.ids[0] == core[0] {
				out.Diff.Chains = append(out.Diff.Chains, route.ids)
				missing = slices.Clone(route.ids)
				break
			}
		}
		if len(missing) == 0 {
			out.Reason = "chain_unavailable"
			return nil
		}
		for _, id := range []string{"vpn", "wiki", "metrics"} {
			if _, exists := e.endpoints[id]; !exists {
				missing = append(missing, id)
			}
		}
		out.Capacity.Minimum = len(missing)
	}
	out.Diff.Mode = "expand"
	budget := out.Capacity
	if shortest != nil {
		budget.Minimum = len(required[shortest[0]])
		if maxAdd >= budget.Minimum && maxAdd < len(missing) {
			for _, chain := range out.Diff.Chains {
				if len(required[chain[0]]) > 0 && chain[0] != shortest[0] {
					out.Diff.Remaining++
				}
			}
			out.Diff.Chains = [][]string{shortest}
			missing = required[shortest[0]]
		}
	}
	budget.Required = len(missing)
	return missing
}

func (out *swarmAutoResult) planExpansion(m *swarmManager, e swarmExisting, nodes []topologyNode, limit, maxAdd int, now time.Time, missing []string) {
	budget := out.Capacity
	budget.Targets = m.expansionTargets(nodes, now)
	byNode := map[string]*swarmAutoTarget{}
	spare := limit - len(m.current.Cards)
	for i := range budget.Targets {
		t := &budget.Targets[i]
		byNode[t.Node] = t
		if t.Reason == "assigned" {
			budget.Available += t.Slots
		}
		if t.Reason == "available" {
			if spare > 0 {
				spare--
				budget.Available += t.Slots
			} else {
				t.Reason = "site_limit"
			}
		}
	}
	budget.Effective = budget.Available
	if maxAdd > 0 {
		budget.Effective = min(maxAdd, budget.Available)
	}
	budget.Shortfall = max(0, budget.Required-budget.Effective)
	if !m.checkChainOwners(out, e, byNode, now) {
		out.Reason = "chain_capacity"
		return
	}
	if len(missing) == 0 {
		out.Diff.Mode = "complete"
		out.Reason = "already_assigned"
		return
	}
	if budget.Shortfall > 0 {
		out.Reason = "insufficient_capacity"
		for _, id := range missing {
			out.conflict("", id, out.Reason)
		}
		return
	}
	out.placeGaps(m, e, limit, now, missing)
}

func (out *swarmAutoResult) placeGaps(m *swarmManager, e swarmExisting, limit int, now time.Time, missing []string) {
	budget := out.Capacity
	// Place each missing ID beside its existing peers. Cross-host options
	// must be confirmed against every participant, never transitively.
	additions := map[string][]string{}
	opened := 0
	for _, id := range missing {
		peers := map[string]swarmCard{}
		siblings := 1
		for _, chain := range out.Diff.Chains {
			if !slices.Contains(chain, id) {
				continue
			}
			need := 0
			for _, member := range chain {
				if p, ok := e.endpoints[bizsim.Canonical(member)]; ok {
					peers[p.card.Node] = p.card
				} else {
					need++
				}
			}
			siblings = max(siblings, need)
		}
		best, score := -1, 0
		for i, t := range budget.Targets {
			if t.Slots <= len(additions[t.Node]) {
				continue
			}
			if t.Reason == "available" || t.Reason == "site_limit" {
				if len(additions[t.Node]) == 0 && len(m.current.Cards)+opened >= limit {
					continue
				}
			} else if t.Reason != "assigned" {
				continue
			}
			rank := 1
			if t.Reason == "assigned" || len(additions[t.Node]) > 0 {
				rank = 2
			}
			if _, local := peers[t.Node]; local {
				rank = 3
			}
			if len(peers) == 0 && len(additions[t.Node]) > 0 {
				rank = 3
			}
			// Prefer a single compatible node that can hold the entire
			// outstanding segment over splitting it across partial hosts.
			if t.Slots-len(additions[t.Node]) >= siblings {
				rank += 3
			}
			if rank <= score {
				continue
			}
			for _, peer := range peers {
				if !m.relatedTargets(peer, t.card, now) {
					rank = 0
					break
				}
			}
			if rank > score {
				best, score = i, rank
			}
		}
		if best < 0 {
			out.conflict("", id, "scope_unconfirmed")
			out.Reason = "chain_capacity"
			return
		}
		t := &budget.Targets[best]
		if t.Reason != "assigned" && len(additions[t.Node]) == 0 {
			opened++
		}
		additions[t.Node] = append(additions[t.Node], id)
		e.endpoints[id] = swarmInstalled{card: t.card, service: id}
	}
	out.Cards = slices.Clone(m.current.Cards)
	for i, c := range out.Cards {
		if ids := additions[c.Node]; len(ids) > 0 {
			out.Cards[i].Services = append(slices.Clone(c.Services), ids...)
		}
	}
	for i := range budget.Targets {
		t := &budget.Targets[i]
		t.Planned = len(additions[t.Node])
		if t.Planned == 0 || t.Reason == "assigned" {
			continue
		}
		t.Reason = "available"
		c := t.card
		c.Services = additions[t.Node]
		c.X, c.Y = 64+len(out.Cards)%4*300, 64+len(out.Cards)/4*220
		out.Cards = append(out.Cards, c)
	}
	out.Reason = "ok"
}

func (m *swarmManager) checkChainOwners(out *swarmAutoResult, e swarmExisting, targets map[string]*swarmAutoTarget, now time.Time) bool {
	for _, chain := range out.Diff.Chains {
		var peers []swarmCard
		for _, id := range chain {
			owner, ok := e.endpoints[bizsim.Canonical(id)]
			if !ok {
				continue
			}
			c := owner.card
			if owner.ambiguous {
				out.conflict(c.Node, id, "ambiguous_source")
			}
			t := targets[c.Node]
			switch {
			case t == nil || t.card.Generation != c.Generation:
				out.conflict(c.Node, id, "generation_mismatch")
			case t.Reason != "assigned" && t.Reason != "available":
				out.conflict(c.Node, id, t.Reason)
			case t.Reason == "available" && len(c.Services) > t.Slots:
				out.conflict(c.Node, id, "insufficient_capacity")
			}
			for _, peer := range peers {
				if !m.relatedTargets(c, peer, now) {
					out.conflict(c.Node, id, "scope_unconfirmed")
				}
			}
			peers = append(peers, c)
		}
	}
	return len(out.Diff.Conflicts) == 0
}

func (m *swarmManager) expansionReady(out *swarmAutoResult, nodes []topologyNode, now time.Time) bool {
	targets := map[string]*swarmAutoTarget{}
	for _, t := range m.expansionTargets(nodes, now) {
		targets[t.Node] = &t
	}
	for _, change := range out.Diff.Additions {
		t := targets[change.Node]
		if t == nil || len(change.Services) > t.Slots {
			out.conflict(change.Node, change.Services[0], "insufficient_capacity")
		}
	}
	return m.checkChainOwners(out, swarmAutoChains(out.Cards), targets, now)
}
