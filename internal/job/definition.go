package job

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
)

// Definition is data for the fixed read-only workflow, never executable code.
type Definition struct {
	Version     int         `json:"version"`
	Permission  string      `json:"permission"`
	ObjectKind  string      `json:"object_kind"`
	ObjectName  string      `json:"object_name"`
	ReceiptName string      `json:"receipt_name"`
	Roles       []View      `json:"roles"`
	Stages      []Stage     `json:"stages"`
	Links       []Link      `json:"links"`
	Enterprise  *Enterprise `json:"enterprise,omitempty"`
}

type View struct {
	ID           string   `json:"id"`
	Protocol     string   `json:"protocol"`
	Task         string   `json:"task"`
	Metric       string   `json:"metric,omitempty"`
	Capabilities []string `json:"capabilities"`
}

type Stage struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Operation string `json:"operation"`
	Next      string `json:"next,omitempty"`
}

type Link struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Capability string `json:"capability"`
}

type DefinitionError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e *DefinitionError) Error() string { return e.Field + ": " + e.Message }

var safeLabel = regexp.MustCompile(`^\p{L}[\p{L}\p{M}\p{N} _-]{0,47}$`)
var safeName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func invalid(field, message string) error {
	return &DefinitionError{Field: "workflow." + field, Message: message}
}

func ReviewDefinition() Definition {
	d := Definition{Version: 1, Permission: "preview_only", ObjectKind: "review",
		ObjectName: "synthetic replica review", ReceiptName: "replica_review",
		Roles: []View{
			{ID: "web", Protocol: "http", Task: "report export", Metric: "archive_mb", Capabilities: []string{"open", "list", "preview", "submit_denied"}},
			{ID: "terminal", Protocol: "ssh", Task: "replica maintenance", Metric: "load_pct", Capabilities: []string{"open", "list", "preview", "submit_denied"}},
			{ID: "review", Protocol: "mcp", Task: "review receipt", Capabilities: []string{"receipt"}},
		},
		Links: []Link{{"web-preview", "terminal-open", "open"}, {"terminal-preview", "review-receipt", "receipt"}},
	}
	for _, role := range d.Roles {
		for i, op := range role.Capabilities {
			stage := Stage{ID: role.ID + "-" + op, Role: role.ID, Operation: op}
			if i+1 < len(role.Capabilities) {
				stage.Next = role.ID + "-" + role.Capabilities[i+1]
			}
			d.Stages = append(d.Stages, stage)
		}
	}
	return d
}

func (d Definition) View(protocol string) View {
	for _, role := range d.Roles {
		if role.Protocol == protocol {
			return role
		}
	}
	return View{}
}

func (d Definition) Allows(from, to string) bool {
	source, destination := d.View(from).ID, d.View(to).ID
	for _, link := range d.Links {
		if link.From == source+"-preview" && link.To == destination+"-"+link.Capability {
			return true
		}
	}
	return false
}

// Validate compiles against the installed protocol adapters. Each protocol
// has a bounded stage sequence, with the existing one-time preview revision.
func (d Definition) Validate() error {
	switch {
	case d.Version != 1:
		return invalid("version", "unsupported definition version")
	case d.Permission != "preview_only":
		return invalid("permission", "only preview_only is allowed")
	case !safeName.MatchString(d.ObjectKind):
		return invalid("object_kind", "expected a synthetic object kind")
	case !safeLabel.MatchString(d.ObjectName):
		return invalid("object_name", "expected a synthetic object name")
	case !safeName.MatchString(d.ReceiptName):
		return invalid("receipt_name", "expected a synthetic receipt identifier")
	case len(d.Roles) != 3:
		return invalid("roles", "requires HTTP, SSH and MCP roles")
	case len(d.Stages) != 9:
		return invalid("stages", "requires nine bounded stages")
	case len(d.Links) > 2:
		return invalid("links", "at most two protocol handoffs are allowed")
	}
	ops := map[string][]string{"http": {"open", "list", "preview", "submit_denied"}, "ssh": {"open", "list", "preview", "submit_denied"}, "mcp": {"receipt"}}
	roles, stages := map[string]View{}, map[string]Stage{}
	protocols := map[string]bool{}
	for i, role := range d.Roles {
		at := fmt.Sprintf("roles[%d]", i)
		if role.Protocol == "" || ops[role.Protocol] == nil || protocols[role.Protocol] {
			return invalid(at+".protocol", "missing, repeated or unsupported protocol")
		}
		if !safeName.MatchString(role.ID) || roles[role.ID].ID != "" {
			return invalid(at+".id", "invalid or repeated role identifier")
		}
		if !safeLabel.MatchString(role.Task) {
			return invalid(at+".task", "invalid synthetic task label")
		}
		if (role.Protocol != "mcp" && !safeName.MatchString(role.Metric)) || (role.Protocol == "mcp" && role.Metric != "") {
			return invalid(at+".metric", "invalid metric for protocol")
		}
		if !slices.Equal(role.Capabilities, ops[role.Protocol]) {
			return invalid(at+".capabilities", "missing or unauthorized protocol capability")
		}
		roles[role.ID], protocols[role.Protocol] = role, true
	}
	for i, stage := range d.Stages {
		at := fmt.Sprintf("stages[%d]", i)
		role, found := roles[stage.Role]
		if !found {
			return invalid(at+".role", "unknown role")
		}
		step := slices.Index(role.Capabilities, stage.Operation)
		if step < 0 {
			return invalid(at+".operation", "unauthorized operation")
		}
		if stage.ID != role.ID+"-"+stage.Operation || stages[stage.ID].ID != "" {
			return invalid(at+".id", "invalid or repeated stage reference")
		}
		next := ""
		if step+1 < len(role.Capabilities) {
			next = role.ID + "-" + role.Capabilities[step+1]
		}
		if stage.Next != next {
			return invalid(at+".next", "invalid reference or unbounded transition")
		}
		stages[stage.ID] = stage
	}
	seen := map[string]bool{}
	for i, link := range d.Links {
		at := fmt.Sprintf("links[%d]", i)
		src, dst := stages[link.From], stages[link.To]
		if src.Operation != "preview" || seen[link.From] {
			return invalid(at+".from", "unknown or repeated preview stage")
		}
		if dst.ID == "" {
			return invalid(at+".to", "unknown destination stage")
		}
		if link.Capability != dst.Operation {
			return invalid(at+".capability", "destination lacks capability")
		}
		from, to := roles[src.Role].Protocol, roles[dst.Role].Protocol
		if !((from == "http" && to == "ssh" && dst.Operation == "open") ||
			(from == "ssh" && to == "mcp" && dst.Operation == "receipt")) {
			return invalid(at+".to", "unauthorized handoff or unbounded transition")
		}
		seen[link.From] = true
	}
	if d.Enterprise != nil {
		if err := d.Enterprise.Input.validateSteps(d.Roles); err != nil {
			return err
		}
		if domain, ok := FindDomain(d.Enterprise.Input.Template); ok && domain.Reviewer != "" && (d.ObjectKind != domain.Kind || d.ReceiptName != domain.Receipt) {
			return invalid("enterprise", "object and receipt must match the review domain")
		}
		expected, err := CompileEnterpriseForInventory(d.Enterprise.Input, d.Enterprise.Inventory)
		if err != nil {
			return invalid("enterprise", err.Error())
		}
		if !reflect.DeepEqual(expected, d.Enterprise) {
			return invalid("enterprise", "compiled enterprise history does not match its input")
		}
	}
	return nil
}

func (d Definition) Clone() Definition {
	d.Roles = slices.Clone(d.Roles)
	for i := range d.Roles {
		d.Roles[i].Capabilities = slices.Clone(d.Roles[i].Capabilities)
	}
	d.Stages = slices.Clone(d.Stages)
	d.Links = slices.Clone(d.Links)
	if d.Enterprise != nil {
		clone := d.Enterprise.Clone()
		d.Enterprise = &clone
	}
	return d
}
