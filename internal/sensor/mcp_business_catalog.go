package sensor

import (
	"maps"
	"slices"
	"strconv"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Only these compiled workflows may be discovered and changed. A new
// reducer is not exposed automatically. The reducer owns dynamic bounds,
// capacity and transitions, including on retries of earlier receipts.
type mcpActionRule struct {
	QuantityMax   int      `json:"quantity_max,omitempty"`
	QuantityLimit string   `json:"quantity_limit,omitempty"`
	Field         string   `json:"field,omitempty"`
	Optional      bool     `json:"optional,omitempty"`
	Values        []string `json:"values,omitempty"`
	CountLimit    string   `json:"count_limit,omitempty"`
}

var mcpBusinessRules = map[string]map[string]mcpActionRule{
	"manufacturing": {
		"create":    {QuantityMax: 200},
		"inspect":   {Field: "defects", CountLimit: "quantity"},
		"rework":    {},
		"reinspect": {Field: "recovered", CountLimit: "fields.defects"},
		"stock":     {},
		"ship":      {QuantityMax: 200, QuantityLimit: "fields.on_hand"},
	},
	"logistics": {
		"create":   {QuantityMax: 60},
		"allocate": {Field: "vehicle", Values: []string{"V1", "V2", "V3"}},
		"depart":   {}, "handover": {}, "sign": {},
		"exception": {Field: "reason", Values: []string{"delay", "damage", "blocked"}},
		"resolve":   {Field: "decision", Values: []string{"resume", "return"}},
	},
	"hospitality": {
		"create": {QuantityMax: 7, Field: "room_type", Optional: true, Values: []string{"standard", "suite"}},
		"assign": {}, "checkin": {}, "extend": {}, "checkout": {}, "clean": {}, "cancel": {},
	},
	"support": {
		"create": {QuantityMax: 1, Field: "priority", Optional: true, Values: []string{"normal", "urgent"}},
		"assign": {}, "escalate": {}, "resolve": {}, "followup": {}, "reopen": {},
	},
}

func mcpWorkflow(id string) string {
	switch bizsim.Canonical(id) {
	case "factory-production-output", "machining-jobs", "electronics-boards", "automotive-sequence":
		return "manufacturing"
	case "logistics-shipment-batches", "coldchain-consignment":
		return "logistics"
	case "hospitality-room-inventory":
		return "hospitality"
	case "hospitality-service-desk", "gov-service-requests":
		return "support"
	}
	return ""
}

func (rule mcpActionRule) valid(cmd bizsim.Command, quantityPresent bool) bool {
	if quantityPresent != (rule.QuantityMax > 0) || quantityPresent && (cmd.Quantity < 1 || cmd.Quantity > rule.QuantityMax) {
		return false
	}
	if len(cmd.Fields) == 0 {
		return rule.Field == "" || rule.Optional
	}
	value, ok := cmd.Fields[rule.Field]
	if !ok || rule.Field == "" || len(cmd.Fields) != 1 {
		return false
	}
	if rule.CountLimit != "" {
		count, err := strconv.Atoi(value)
		return err == nil && count >= 0 && count <= 200 && strconv.Itoa(count) == value
	}
	return slices.Contains(rule.Values, value)
}

type mcpPublication struct {
	generation, revision int
	resources            []string
}

func (v *Runtime) mcpPublication() mcpPublication {
	if !v.Config.MCPEnabled || v.Config.EvidenceKey == "" || v.Paused() {
		return mcpPublication{}
	}
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	age := v.now().Sub(s.seen)
	if age < 0 || age > policyStaleAfter || s.applied.Generation < 1 || s.applied.Revision < 1 {
		return mcpPublication{}
	}
	p := mcpPublication{generation: s.applied.Generation, revision: s.applied.Revision}
	for _, service := range s.routes {
		id := service.ID
		if !bizsim.Registered(id) || mcpWorkflow(id) == "" || s.requirePurchase && swarm.IsPurchaseService(id) ||
			s.requireArtifact && swarm.IsArtifactService(id) || v.purchaseScenario(id) != nil {
			continue
		}
		if _, assigned := s.applied.Counts[id]; assigned {
			p.resources = append(p.resources, id)
		}
	}
	slices.Sort(p.resources)
	return p
}

func (p mcpPublication) catalog() map[string]any {
	services := make(map[string]string)
	rules := make(map[string]map[string]mcpActionRule)
	for _, resource := range p.resources {
		group := mcpWorkflow(resource)
		services[resource] = group
		rules[group] = mcpBusinessRules[group]
	}
	return map[string]any{"simulated": true, "resources": services, "workflows": rules}
}

func (v *Runtime) mcpBusinessTools() []map[string]any {
	p := v.mcpPublication()
	if len(p.resources) == 0 {
		return nil
	}
	actions := map[string]bool{}
	fields := map[string]any{}
	for _, resource := range p.resources {
		for action, rule := range mcpBusinessRules[mcpWorkflow(resource)] {
			actions[action] = true
			if rule.CountLimit != "" {
				fields[rule.Field] = map[string]any{"type": "string", "pattern": "^(0|[1-9][0-9]{0,2})$"}
			} else if rule.Field != "" {
				fields[rule.Field] = map[string]any{"type": "string", "enum": rule.Values}
			}
		}
	}
	resource := map[string]any{"type": "string", "enum": p.resources}
	read := map[string]any{"resource": resource}
	change := map[string]any{
		"resource":          resource,
		"action":            map[string]any{"type": "string", "enum": slices.Sorted(maps.Keys(actions))},
		"workspace_version": map[string]any{"type": "string", "minLength": 1},
		"request_id":        map[string]any{"type": "string", "pattern": mcpFulfillmentRequest.String()},
		"id":                map[string]any{"type": "string", "pattern": "^[a-zA-Z0-9_.-]{1,48}$"},
		"revision":          map[string]any{"type": "integer", "minimum": 1, "maximum": maxFulfillmentRevision},
		"quantity":          map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
		"fields":            map[string]any{"type": "object", "properties": fields, "maxProperties": 1, "additionalProperties": false},
	}
	tool := func(name, description string, props map[string]any, required []string) map[string]any {
		return map[string]any{
			"name": name, "description": description,
			"inputSchema": map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false},
			"annotations": map[string]bool{"readOnlyHint": name != "business_change", "openWorldHint": false},
		}
	}
	return []map[string]any{
		tool("business_catalog", "List published simulation resources and workflow actions. quantity_max requires quantity from 1 to that limit. Supply field in fields as a string unless optional. Count fields start at zero. Dynamic limits refer to the current record.", map[string]any{}, []string{}),
		tool("business_list", "Read simulated records, next_actions, receipt budget and workspace_version. Keep using the requested resource even for aliases. Shared sessions use the fulfillment workspace tools.", read, []string{"resource"}),
		tool("business_history", "Read simulated transitions in this workspace for one published resource.", read, []string{"resource"}),
		tool("business_change", "Apply a simulated action from business_catalog. Use workspace_version from business_list. Except for create, send id, revision and one of the record's next_actions. Retry with identical request_id and arguments. Refresh after conflicts or replay.", change, []string{"resource", "action", "workspace_version", "request_id"}),
	}
}
