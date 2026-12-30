package sensor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"sync"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// The original hand-written reducers predate declarative recipes. Keep
// their wire format and rules separate from new resources in the same group.
type mcpActionRule struct {
	QuantityOptional bool     `json:"quantity_optional,omitempty"`
	QuantityMax      int      `json:"quantity_max,omitempty"`
	QuantityLimit    string   `json:"quantity_limit,omitempty"`
	Field            string   `json:"field,omitempty"`
	Optional         bool     `json:"optional,omitempty"`
	Values           []string `json:"values,omitempty"`
	CountLimit       string   `json:"count_limit,omitempty"`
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
		"depart":   {}, "handover": {}, "sign": {QuantityOptional: true, QuantityMax: 60, QuantityLimit: "fields.loaded"},
		"exception": {Field: "reason", Values: []string{"delay", "damage", "blocked"}},
		"resolve":   {Field: "decision", Values: []string{"resume", "return"}},
	},
	"hospitality": {
		"create": {QuantityMax: 7, Field: "room_type", Optional: true, Values: []string{"standard", "suite"}},
		"assign": {}, "rework": {}, "checkin": {}, "extend": {}, "checkout": {}, "clean": {}, "cancel": {},
	},
	"support": {
		"create": {QuantityMax: 1, Field: "priority", Optional: true, Values: []string{"normal", "urgent"}},
		"assign": {}, "escalate": {}, "resolve": {}, "followup": {}, "reopen": {},
	},
}

func init() {
	cold := maps.Clone(mcpBusinessRules["logistics"])
	cold["exception"] = mcpActionRule{Field: "reason", Values: []string{"delay", "damage", "blocked", "temperature"}}
	mcpBusinessRules["coldchain"] = cold
	civic := maps.Clone(mcpBusinessRules["support"])
	civic["handover"] = mcpActionRule{}
	mcpBusinessRules["civic"] = civic
	hotel := maps.Clone(mcpBusinessRules["support"])
	hotel["depart"] = mcpActionRule{}
	mcpBusinessRules["hotel_desk"] = hotel
}

type mcpRecipe struct {
	*bizsim.Recipe
	version string
}

type mcpServiceIndex struct {
	paths, groups map[string]string
	profiles      map[string]func() *mcpRecipe
}

// Cache immutable compiled metadata only. Never cache a publication, a
// record or a workspace grant. Unrequested recipes need no copy.
var mcpBusinessServices = sync.OnceValue(func() mcpServiceIndex {
	idx := mcpServiceIndex{map[string]string{}, map[string]string{}, map[string]func() *mcpRecipe{}}
	for _, svc := range swarm.Catalog {
		id := svc.ID
		if !bizsim.Registered(id) {
			continue
		}
		idx.paths[svc.Path] = id
		idx.groups[id] = swarm.SceneGroup(svc)
		switch bizsim.Canonical(id) {
		case "coldchain-consignment":
			idx.groups[id] = "coldchain"
		case "gov-service-requests":
			idx.groups[id] = "civic"
		case "hospitality-service-desk":
			idx.groups[id] = "hotel_desk"
		}
		idx.profiles[id] = sync.OnceValue(func() *mcpRecipe {
			recipe, ok := bizsim.Profile(id)
			if !ok {
				return nil
			}
			data, _ := json.Marshal(recipe)
			hash := sha256.Sum256(data)
			return &mcpRecipe{&recipe, hex.EncodeToString(hash[:16])}
		})
	}
	return idx
})

func mcpProfile(id string) *mcpRecipe {
	if get := mcpBusinessServices().profiles[id]; get != nil {
		return get()
	}
	return nil
}

func legacyMCPGroup(id string) string { return mcpBusinessServices().groups[id] }

func validMCPChange(cmd bizsim.Command, quantityPresent bool) bool {
	if recipe := mcpProfile(cmd.Resource); recipe != nil {
		// Only check the shape here. The ledger checks the receipt before
		// matching From, When and remaining capacity against current facts.
		for _, step := range recipe.Steps {
			if step.Action == cmd.Action && quantityPresent == (step.Max > 0) && validMCPStep(step, cmd) {
				return true
			}
		}
		return false
	}
	rule, allowed := mcpBusinessRules[legacyMCPGroup(cmd.Resource)][cmd.Action]
	return allowed && rule.valid(cmd, quantityPresent)
}

func validMCPStep(step bizsim.Step, cmd bizsim.Command) bool {
	if cmd.Quantity < step.Min || cmd.Quantity > step.Max || len(cmd.Fields) != len(step.Fields) {
		return false
	}
	for _, field := range step.Fields {
		value, found := cmd.Fields[field.Key]
		if !found {
			return false
		}
		if len(field.Options) > 0 {
			if !slices.Contains(field.Options, value) {
				return false
			}
		} else if n, err := strconv.Atoi(value); err != nil || n < field.Min || n > field.Max || strconv.Itoa(n) != value {
			return false
		}
	}
	return true
}

func (rule mcpActionRule) valid(cmd bizsim.Command, quantityPresent bool) bool {
	if !quantityPresent && rule.QuantityMax > 0 && !rule.QuantityOptional || quantityPresent && (cmd.Quantity < 1 || cmd.Quantity > rule.QuantityMax) {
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
		if !bizsim.Registered(id) || s.requirePurchase && swarm.IsPurchaseService(id) ||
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

func (p mcpPublication) catalog(selected string) map[string]any {
	services := make(map[string]string)
	rules := make(map[string]map[string]mcpActionRule)
	result := map[string]any{"simulated": true, "resources": services, "workflows": rules}
	summaries := make(map[string]map[string]string)
	for _, resource := range p.resources {
		if selected != "" && selected != resource {
			continue
		}
		if recipe, ok := bizsim.ProfileSummary(resource); ok {
			services[resource] = "recipe"
			if selected != "" {
				profile := mcpProfile(resource)
				result["recipe"] = profile.Recipe
				result["recipe_version"] = profile.version
			} else {
				summaries[resource] = map[string]string{"name": recipe.Name, "group": recipe.Group, "object": recipe.Object, "unit": recipe.Unit}
			}
			continue
		}
		group := legacyMCPGroup(resource)
		services[resource] = group
		rules[group] = mcpBusinessRules[group]
	}
	if len(summaries) > 0 {
		result["recipes"] = summaries
	}
	return result
}

func (v *Runtime) mcpBusinessTools() []map[string]any {
	p := v.mcpPublication()
	if len(p.resources) == 0 {
		return nil
	}
	actions := map[string]bool{}
	fields := map[string]any{}
	var maxQuantity, maxFields int
	hasRecipes := false
	for _, resource := range p.resources {
		if recipe := mcpProfile(resource); recipe != nil {
			hasRecipes = true
			for _, step := range recipe.Steps {
				actions[step.Action] = true
				maxQuantity = max(maxQuantity, step.Max)
				maxFields = max(maxFields, len(step.Fields))
			}
			continue
		}
		for action, rule := range mcpBusinessRules[legacyMCPGroup(resource)] {
			actions[action] = true
			maxQuantity = max(maxQuantity, rule.QuantityMax)
			if rule.Field != "" {
				maxFields = max(maxFields, 1)
			}
			if rule.CountLimit != "" {
				fields[rule.Field] = map[string]any{"type": "string", "pattern": "^(0|[1-9][0-9]{0,2})$"}
			} else if rule.Field != "" && (rule.Field != "reason" || fields["reason"] == nil || legacyMCPGroup(resource) == "coldchain") {
				fields[rule.Field] = map[string]any{"type": "string", "enum": rule.Values}
			}
		}
	}
	// A field name can have different enums or ranges on different
	// resources and steps. Publish those only with the selected recipe.
	fieldSchema := map[string]any{"type": "object", "maxProperties": maxFields}
	if hasRecipes {
		fieldSchema["additionalProperties"] = map[string]any{"type": "string", "maxLength": 96}
	} else {
		fieldSchema["properties"], fieldSchema["additionalProperties"] = fields, false
	}
	resource := map[string]any{"type": "string", "enum": p.resources}
	catalog := map[string]any{"resource": resource}
	if len(p.resources) > 16 {
		resource = map[string]any{"type": "string", "description": "Published ID from business_catalog."}
	}
	read := map[string]any{"resource": resource,
		"id":    map[string]any{"type": "string", "pattern": mcpRowID.String()},
		"after": map[string]any{"type": "integer", "minimum": 0, "maximum": mcpMaxOffset},
		"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": mcpPageSize},
	}
	read["dispatch_ref"] = map[string]any{"type": "string", "pattern": mcpDispatchRef.String()}
	list := maps.Clone(read)
	list["source_id"] = read["id"]
	list["recipe_version"] = map[string]any{"type": "string", "pattern": receiptPattern.String()}
	change := map[string]any{
		"resource":          resource,
		"action":            map[string]any{"type": "string", "enum": slices.Sorted(maps.Keys(actions))},
		"workspace_version": map[string]any{"type": "string", "minLength": 1},
		"request_id":        map[string]any{"type": "string", "pattern": mcpFulfillmentRequest.String()},
		"id":                map[string]any{"type": "string", "pattern": "^[a-zA-Z0-9_.-]{1,48}$"},
		"revision":          map[string]any{"type": "integer", "minimum": 1, "maximum": maxFulfillmentRevision},
		"quantity":          map[string]any{"type": "integer", "minimum": 1, "maximum": maxQuantity},
		"fields":            fieldSchema,
	}
	tool := func(name, description string, props map[string]any, required []string) map[string]any {
		return map[string]any{
			"name": name, "description": description,
			"inputSchema": map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false},
			"annotations": map[string]bool{"readOnlyHint": name != "business_change", "openWorldHint": false},
		}
	}
	return []map[string]any{
		tool("business_catalog", "List published simulations or select one resource for its recipe. Match steps by action, from state and when fields. Send quantity within min..max only if max is positive. Send every step field as an option or decimal integer string. Legacy workflows use quantity_max and optional fields.", catalog, []string{}),
		tool("business_list", "Read simulated records and current actions. Use one of id, source_id or dispatch_ref for lookup. Follow routes[].resource in this workspace. Pass next_after as after. Reuse recipe_version to omit unchanged recipes. actions uses zero-based step indexes into recipe.steps and per-record limits. Keep the requested alias.", list, []string{"resource"}),
		tool("business_history", "Read simulated transitions, optionally by id or dispatch_ref. Pass next_after as after.", read, []string{"resource"}),
		tool("business_change", "Apply a simulated action from business_catalog. Use workspace_version from business_list. Except for create, send id, revision and one of the record's next_actions. Retry with identical request_id and arguments. Refresh after conflicts or replay.", change, []string{"resource", "action", "workspace_version", "request_id"}),
	}
}
