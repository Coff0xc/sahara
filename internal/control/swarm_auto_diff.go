package control

import "slices"

type swarmAutoAddition struct {
	Node     string   `json:"node"`
	Services []string `json:"services"`
	Existing bool     `json:"existing"`
}

type swarmAutoConflict struct {
	Node    string `json:"node"`
	Service string `json:"service"`
	Reason  string `json:"reason"`
}

type swarmAutoDiff struct {
	Remaining int                 `json:"remaining"`
	Mode      string              `json:"mode"`
	Additions []swarmAutoAddition `json:"additions"`
	Rollback  []swarmAutoAddition `json:"rollback"`
	Conflicts []swarmAutoConflict `json:"conflicts"`
	Chains    [][]string          `json:"chains"`
}

// A release may only append services or append cards. Comparing every
// pre-existing prefix also protects language, canvas position, workflow
// requirements, registration and order across recovery and rollback.
func swarmAutoAdditions(before, after []swarmCard) ([]swarmAutoAddition, bool) {
	if len(after) < len(before) {
		return nil, false
	}
	changes := []swarmAutoAddition{}
	for i, c := range after {
		services := c.Services
		existing := i < len(before)
		if existing {
			n := len(before[i].Services)
			if n > len(services) {
				return nil, false
			}
			c.Services = services[:n]
			if !sameSwarm(before[i:i+1], []swarmCard{c}) {
				return nil, false
			}
			services = services[n:]
		}
		if len(services) > 0 {
			changes = append(changes, swarmAutoAddition{c.Node, slices.Clone(services), existing})
		}
	}
	return changes, true
}

func (out *swarmAutoResult) countAdded(before []swarmCard) bool {
	changes, ok := swarmAutoAdditions(before, out.Cards)
	if !ok || len(changes) == 0 {
		return false
	}
	out.Diff.Additions = changes
	out.ChangedNodes = len(changes)
	out.Added = len(out.Cards) - len(before)
	for _, c := range changes {
		out.AddedServices += len(c.Services)
	}
	return true
}
