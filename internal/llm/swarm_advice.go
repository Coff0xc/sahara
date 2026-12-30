package llm

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/Coff0xc/sahara/internal/swarm"
)

// SwarmGroup can express only built-in read-only resources and a placement
// preference. Local node identities and existing assignments stay in control.
type SwarmGroup struct {
	Group     string   `json:"group"`
	Services  []string `json:"services"`
	Copies    int      `json:"copies"`
	Placement string   `json:"placement"`
}

type SwarmProposal struct {
	Groups []SwarmGroup `json:"groups"`
	Model  string       `json:"model"`
	CallID string       `json:"call_id"`
}

const swarmInstruction = `Design a read-only simulation. Return ONLY compact JSON {"groups":[{"group":"...","services":["..."],"copies":1,"placement":"spread"}]}. Choose 1 to 4 distinct groups from catalog. Start with the requested industry. Select distinct exact service IDs within each group to represent a coherent business process. Choose together to keep each copy of a group on one device, spread to balance services over devices. Copies is a positive integer per service, at most the device count. A device cannot repeat a service. Use all devices within the listed slot limits. Total instances (sum of service list lengths times copies) must be between device count and budget. Prefer staying within maintenance (maximum additions). Use concise lists and copies for scale. No other fields or prose.`

// The validator performs the local allocation before managedChoice records
// success. Neither a rejected allocation nor a failed audit yields a preview.
func SwarmAdvice(ctx context.Context, cfg AdviceConfig, industry string, slots []int, budget, maintenance int, accept func([]SwarmGroup) bool) (SwarmProposal, string) {
	catalog := map[string][]string{}
	for _, service := range swarm.Catalog {
		switch service.Group {
		case industry, "identity", "office", "business", "platform", "data":
			catalog[service.Group] = append(catalog[service.Group], service.ID)
		}
	}
	if len(catalog[industry]) == 0 || len(slots) == 0 || budget < len(slots) || maintenance < 0 || accept == nil {
		return SwarmProposal{}, "invalid_input"
	}
	if cfg.Managed == nil || cfg.Managed.Slot != 0 || cfg.Managed.RuleCap != 0 || cfg.Validate() != nil {
		return SwarmProposal{}, "invalid_config"
	}
	facts, err := json.Marshal(map[string]any{
		"industry": industry, "slots": slots, "devices": len(slots), "budget": budget, "maintenance": maintenance, "catalog": catalog,
	})
	if err != nil || len(facts) > MaxAdviceInput {
		return SwarmProposal{}, "invalid_input"
	}
	var out SwarmProposal
	receipt := managedChoice(ctx, cfg.Endpoint, cfg, "swarm_plan", swarmInstruction, facts, func(data []byte) bool {
		var plan struct {
			Groups []json.RawMessage `json:"groups"`
		}
		if _, ok := providerObject(data, "groups"); !ok || !decodeAdvice(data, &plan, true) || len(plan.Groups) < 1 || len(plan.Groups) > 4 {
			return false
		}
		seen := map[string]bool{}
		total := 0
		for i, raw := range plan.Groups {
			var g SwarmGroup
			if _, ok := providerObject(raw, "group", "services", "placement", "copies"); !ok || !decodeAdvice(raw, &g, true) ||
				i == 0 && g.Group != industry || seen[g.Group] || g.Copies < 1 || g.Copies > len(slots) ||
				g.Placement != "spread" && g.Placement != "together" || len(g.Services) == 0 || !swarm.Valid(g.Services) {
				return false
			}
			for _, id := range g.Services {
				if !slices.Contains(catalog[g.Group], id) {
					return false
				}
			}
			total += len(g.Services) * g.Copies
			seen[g.Group] = true
			out.Groups = append(out.Groups, g)
		}
		return total >= len(slots) && total <= budget && accept(out.Groups)
	})
	if receipt.reason != "" {
		return SwarmProposal{}, receipt.reason
	}
	out.Model, out.CallID = cfg.Model, receipt.callID
	return out, ""
}
