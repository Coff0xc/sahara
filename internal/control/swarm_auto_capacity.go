package control

import (
	"cmp"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type swarmAutoCapacity struct {
	Minimum   int               `json:"minimum"`
	Available int               `json:"available"`
	Required  int               `json:"required"`
	Effective int               `json:"effective"`
	Shortfall int               `json:"shortfall"`
	Targets   []swarmAutoTarget `json:"targets"`
}
type swarmAutoTarget struct {
	Node    string `json:"node"`
	Slots   int    `json:"slots"`
	Reason  string `json:"reason"`
	Planned int    `json:"planned"`
	card    swarmCard
}

// An implicit legacy allowance is not a declaration of free slots.
func (m *swarmManager) autoTarget(n topologyNode, now time.Time) swarmAutoTarget {
	t := swarmAutoTarget{Node: n.ID, card: swarmCard{Node: n.ID, Generation: n.RegistrationVersion, Language: "auto"}}
	b, ok := m.budgets[n.ID]
	switch {
	case n.Registration != "active":
		t.Reason = "revoked"
	case n.DesiredPolicy.Mode == "paused":
		t.Reason = "paused"
	case !ok || !m.declared[n.ID]:
		t.Reason = "no_heartbeat"
	case b.generation != n.RegistrationVersion:
		t.Reason = "generation_mismatch"
	case now.Before(b.at) || now.Sub(b.at) >= topologyPolicyFreshFor:
		t.Reason = "stale"
	case b.slots <= 0 || b.slots > swarm.MaxServices:
		t.Reason = "disabled"
	default:
		t.Reason = "not_ready"
		for _, svc := range n.Services {
			if svc.Name != "http" || svc.State != "ready" {
				continue
			}
			if svc.PolicyStatus != "matched" {
				t.Reason = "policy_mismatch"
				break
			}
			t.Reason, t.Slots = "available", b.slots
		}
	}
	return t
}

func (m *swarmManager) relatedTargets(a, b swarmCard, now time.Time) bool {
	if a.Node == b.Node {
		return a.Generation == b.Generation
	}
	return m.sameLedger(a, b, now)
}

// Recheck the actual endpoints immediately after binding preflight. Shared
// scope can expire even while the release lock protects both observations.
func (m *swarmManager) autoChainReady(cards []swarmCard, group string, now time.Time) bool {
	core := swarmAutoCores[group]
	var peers []swarmCard
	first, second := false, false
	for _, c := range cards {
		if !slices.ContainsFunc(c.Services, func(id string) bool { return slices.Contains(core[:], id) }) {
			continue
		}
		first = first || slices.Contains(c.Services, core[0])
		second = second || slices.Contains(c.Services, core[1])
		grant := m.budgets[c.Node]
		if !m.declared[c.Node] || c.Generation != grant.generation || now.Before(grant.at) || now.Sub(grant.at) >= topologyPolicyFreshFor || len(c.Services) > grant.slots {
			return false
		}
		for _, peer := range peers {
			if !m.relatedTargets(c, peer, now) {
				return false
			}
		}
		peers = append(peers, c)
	}
	return first && second
}

// Caller holds the swarm lock. Existing assignments are immutable, including
// unused slots on those nodes. Reserve a compatible business pair before
// spending capacity on the other layers and optional services.
func (m *swarmManager) autoCards(nodes []topologyNode, limit int, industry string, now time.Time, serviceLimit int, cap *swarmAutoCapacity) ([]swarmCard, string) {
	prior := m.current.Cards
	occupied := map[string]swarmCard{}
	placement := map[string]swarmCard{}
	duplicate := map[string]bool{}
	for _, c := range prior {
		occupied[c.Node] = c
		for _, id := range c.Services {
			if _, ok := placement[id]; ok {
				duplicate[id] = true
			}
			placement[id] = c
		}
	}
	*cap = swarmAutoCapacity{Targets: make([]swarmAutoTarget, 0, len(nodes))}
	active, unassigned := 0, 0
	for _, n := range nodes {
		t := m.autoTarget(n, now)
		c, used := occupied[n.ID]
		if n.Registration == "active" {
			active++
			if !used {
				unassigned++
			}
		}
		if used && t.Reason == "available" {
			switch {
			case c.Generation != n.RegistrationVersion:
				t.Reason = "generation_mismatch"
			case len(c.Services) > t.Slots:
				t.Reason = "disabled"
			default:
				t.Reason = "assigned"
			}
		}
		cap.Targets = append(cap.Targets, t)
	}
	slices.SortFunc(cap.Targets, func(a, b swarmAutoTarget) int {
		return cmp.Or(cmp.Compare(b.Slots, a.Slots), cmp.Compare(a.Node, b.Node))
	})
	live := map[string]bool{}
	var targets []*swarmAutoTarget
	for i := range cap.Targets {
		t := &cap.Targets[i]
		if t.Reason == "assigned" {
			live[t.Node] = true
		}
		if t.Reason != "available" {
			continue
		}
		if len(targets)+len(prior) >= min(limit, enterprise.PlanNodeLimit) {
			t.Reason = "site_limit"
			continue
		}
		targets = append(targets, t)
		cap.Available += t.Slots
	}
	services := swarmAutoServices(industry)
	blocked := false
	for _, id := range services[:swarmAutoMinimum] {
		c, ok := placement[id]
		if !ok {
			cap.Required++
		} else if duplicate[id] || !live[c.Node] {
			blocked = true
		}
	}
	cap.Effective = cap.Available
	cap.Minimum = cap.Required
	if serviceLimit > 0 {
		cap.Effective = min(cap.Effective, serviceLimit)
	}
	cap.Shortfall = max(0, cap.Required-cap.Effective)
	switch {
	case active == 0:
		return prior, "no_nodes"
	case unassigned == 0:
		return prior, "already_assigned"
	case len(targets) == 0:
		return prior, "no_capacity"
	case blocked:
		return prior, "preflight_failed"
	case cap.Shortfall > 0:
		return prior, "insufficient_capacity"
	}
	core := swarmAutoCores[industry]
	if !swarm.Valid(services) || !slices.ContainsFunc(swarmBusinessRoutes(), func(r bizsim.LinkedRoute) bool { return r.From == core[0] && r.To == core[1] }) {
		return prior, "chain_unavailable"
	}
	// Prefer a single host. Only explicit, fresh mutual evidence permits
	// splitting a handoff across two active registrations.
	anchor, hasFirst := placement[core[0]]
	other, hasSecond := placement[core[1]]
	if hasFirst && hasSecond && !m.relatedTargets(anchor, other, now) {
		return prior, "chain_capacity"
	}
	if !hasFirst && hasSecond {
		anchor = other
	}
	preferred := 0
	if len(targets) <= 4 {
		preferred = len(targets) / 2
	}
	first, second := -1, -1
	if !hasFirst && !hasSecond {
		for j := range targets {
			i := (preferred + j) % len(targets)
			if targets[i].Slots >= 2 {
				first, second = i, i
				break
			}
		}
		if first < 0 {
			for i, a := range targets {
				for j := i + 1; j < len(targets); j++ {
					if m.relatedTargets(a.card, targets[j].card, now) {
						first, second = i, j
						break
					}
				}
				if first >= 0 {
					break
				}
			}
		}
		if first < 0 {
			return prior, "chain_capacity"
		}
	} else if !hasFirst || !hasSecond {
		for i, t := range targets {
			if m.relatedTargets(t.card, anchor, now) {
				first, second = i, i
				break
			}
		}
		if first < 0 {
			return prior, "chain_capacity"
		}
	}
	// Reserve locations first, then emit services in stable catalog order
	// so a fresh, single-node plan exactly matches its offline draft.
	chosen := map[string]int{}
	reserve := func(id string, i int) {
		chosen[id] = i
		targets[i].Planned++
		placement[id] = targets[i].card
	}
	// For multi-step chains verify each participant directly. Two peers
	// sharing with a third do not necessarily share with one another.
	compatible := func(card swarmCard) bool {
		for _, id := range core {
			if peer, ok := placement[id]; ok && !m.relatedTargets(peer, card, now) {
				return false
			}
		}
		return true
	}
	if !hasFirst {
		reserve(core[0], first)
	}
	if !hasSecond {
		reserve(core[1], second)
	}
	next := 0
	for _, id := range services {
		if len(chosen) >= cap.Effective {
			break
		}
		if _, ok := placement[id]; ok {
			continue
		}
		if _, ok := chosen[id]; ok {
			continue
		}
		item, _ := swarm.Lookup(id)
		tier := swarmAutoTier(item)
		if len(targets) <= 4 {
			next = tier * len(targets) / 4
		}
		if tier == 2 && first >= 0 {
			next = first
		}
		for j := range targets {
			i := (next + j) % len(targets)
			t := targets[i]
			if t.Planned >= t.Slots || tier == 2 && !compatible(t.card) {
				continue
			}
			reserve(id, i)
			next = (i + 1) % len(targets)
			break
		}
	}
	for _, id := range services {
		if i, ok := chosen[id]; ok {
			c := &targets[i].card
			c.Services = append(c.Services, id)
		}
	}
	cards := slices.Clone(prior)
	for _, t := range targets {
		if t.Planned == 0 {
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
