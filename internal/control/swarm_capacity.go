package control

import (
	"time"

	"github.com/Coff0xc/sahara/internal/swarm"
)

// All grants belong to one registration generation and are protected by the
// same mutex as release CAS and heartbeat exchange. The plan itself reserves
// each (node, generation, service) once, including across retries and trials.
type swarmBudget struct {
	generation int
	slots      int
	at         time.Time
}

func (m *swarmManager) serviceLimit(id string, generation int, now time.Time) int {
	grant, ok := m.budgets[id]
	if !ok || grant.generation != generation {
		return swarm.LegacyServices
	}
	if now.Before(grant.at) || now.Sub(grant.at) >= 30*time.Second {
		// A stale declaration can never enlarge a smaller budget.
		return min(grant.slots, swarm.LegacyServices)
	}
	return grant.slots
}

func (m *swarmManager) limits(nodes []topologyNode, now time.Time) map[string]int {
	limits := make(map[string]int, len(nodes))
	for _, n := range nodes {
		if n.Registration == "active" {
			limits[n.ID] = m.serviceLimit(n.ID, n.RegistrationVersion, now)
		}
	}
	return limits
}

func (m *swarmManager) fits(cards []swarmCard, maxNodes int, now time.Time) bool {
	if len(cards) > maxNodes {
		return false
	}
	for _, card := range cards {
		if len(card.Services) > m.serviceLimit(card.Node, card.Generation, now) {
			return false
		}
	}
	return true
}
