package enterprise

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/swarm"
)

// Targets are synthetic service roles. Only a matching current instance can
// be moved. An omitted instance is always kept. Withdrawal is a separate list.
type PlanTarget struct {
	Asset     string   `json:"asset_id"`
	Zone      string   `json:"zone_id"`
	Service   string   `json:"service"`
	From      string   `json:"from_instance_id,omitempty"`
	Requires  []string `json:"requires,omitempty"`
	With      string   `json:"co_locate_with,omitempty"`
	Suggested string   `json:"suggested_node_id,omitempty"`
}

type PlanDelta struct {
	Action  string `json:"action"`
	Asset   string `json:"asset_id,omitempty"`
	Zone    string `json:"zone_id"`
	Service string `json:"service"`
	From    string `json:"from_instance_id,omitempty"`
	To      string `json:"to_instance_id,omitempty"`
}

type ZoneCheck struct {
	Zone   string    `json:"zone_id"`
	Status string    `json:"status"`
	Gaps   []string  `json:"gaps"`
	Slots  *SlotCost `json:"slots,omitempty"`
}

// A cost is a count of catalog assignments within the declared positions.
// It does not estimate throughput or measured utilization.
type SlotCost struct {
	Capacity int `json:"capacity"`
	Current  int `json:"current"`
	Planned  int `json:"planned"`
}

type PlanPreview struct {
	Format          string      `json:"format"`
	Source          string      `json:"source"`
	Binding         Binding     `json:"scope,omitzero"`
	Revision        int         `json:"directory_revision"`
	Plan            int         `json:"plan_revision"`
	DirectoryDigest string      `json:"directory_sha256,omitempty"`
	FieldAuthorized bool        `json:"field_authorized"`
	InputDigest     string      `json:"input_sha256,omitempty"`
	PlanDigest      string      `json:"plan_sha256,omitempty"`
	Blockers        []string    `json:"blockers"`
	Zones           []ZoneCheck `json:"zones"`
	Changes         []PlanDelta `json:"changes"`
}

// ValidFor checks consistency of a locally compiled preview with a particular
// directory. This is not a signature or authority to act. A publication must
// recompile against the trusted directory and check its independent approval.
func (p PlanPreview) ValidFor(d Directory) bool {
	if p.Format != "sahara-plan-preview-v1" || (p.Source != "synthetic" && p.Source != "proposal") || p.Binding != d.Binding ||
		p.Revision < 1 || p.Revision != d.Revision || p.Plan != d.Plan || len(p.Blockers) > 0 || len(p.Changes) == 0 ||
		p.DirectoryDigest != digest(d) || len(p.InputDigest) != 64 || len(p.PlanDigest) != 64 {
		return false
	}
	expected := p.PlanDigest
	p.PlanDigest = ""
	return expected == digest(p)
}

// IsolatedDemo has no position, registration, authorizing digest or address.
func IsolatedDemo() PlanPreview {
	return PlanPreview{Format: "sahara-plan-preview-v1", Source: "isolated_demo", Blockers: []string{}, Zones: []ZoneCheck{},
		Changes: []PlanDelta{{Action: "simulate", Asset: "demo-knowledge", Zone: "isolated", Service: "wiki"}}}
}

type planHost struct {
	node     DirectoryNode
	position *PlanPosition
	load     map[string]bool
}
type placementDraft struct {
	hosts    map[string]*planHost
	current  map[string]PlanDelta
	assigned map[string]*planHost
	claimed  map[string]bool
	zones    map[string]*ZoneCheck
	preview  PlanPreview
}

func (c *placementDraft) zone(id string) *ZoneCheck {
	if c.zones[id] == nil {
		c.zones[id] = &ZoneCheck{Zone: id, Status: "ready", Gaps: []string{}}
	}
	return c.zones[id]
}

func (c *placementDraft) gap(zone, code string) {
	z := c.zone(zone)
	if code != "position_missing" {
		z.Status = "unavailable"
	} else if z.Status == "ready" {
		z.Status = "needs_position"
	}
	if !slices.Contains(z.Gaps, code) {
		z.Gaps = append(z.Gaps, code)
	}
}

func (c *placementDraft) index(d Directory, profile SiteProfile, limits map[string]int) error {
	for _, n := range d.Nodes {
		if c.hosts[n.Node] != nil || !planNodeID.MatchString(n.Node) || n.Generation < 1 ||
			(n.Zone != "" && !validID(n.Zone)) || len(n.Instances) > swarm.MaxServices ||
			n.Key != fmt.Sprintf("%s/%s/%s/%d", d.Tenant, d.Site, n.Node, n.Generation) {
			return ErrPlanInput
		}
		h := &planHost{node: n, load: map[string]bool{}}
		c.hosts[n.Node] = h
		for _, inst := range n.Instances {
			if _, ok := swarm.Lookup(inst.Service); !ok || h.load[inst.Service] || inst.ID != n.Key+"/"+inst.Service || n.Revoked {
				return ErrPlanInput
			}
			h.load[inst.Service] = true
			c.current[inst.ID] = PlanDelta{Action: "keep", Zone: n.Zone, Service: inst.Service, From: inst.ID, To: inst.ID}
			c.assigned[inst.ID] = h
		}
		for service, exposure := range n.Exposure {
			if !h.load[service] || exposure != "public" && exposure != "internal" {
				return ErrPlanInput
			}
		}
	}
	for i := range profile.Positions {
		x := &profile.Positions[i]
		c.zone(x.Zone)
		h := c.hosts[x.Node]
		switch {
		case !validID(x.Approval):
			c.gap(x.Zone, "position_unapproved")
		case h == nil || h.node.Generation != x.Generation || h.node.Revoked:
			c.gap(x.Zone, "registration_unavailable")
		case h.node.Zone != x.Zone:
			c.gap(x.Zone, "zone_mismatch")
		case x.Slots == 0 || x.Slots > swarm.MaxServices:
			c.gap(x.Zone, "invalid_capacity")
		case !slices.ContainsFunc(x.Services, func(id string) bool { return slices.Contains(x.Capabilities, id) }):
			c.gap(x.Zone, "capability_missing")
		default:
			// Keep the approved request immutable. A disabled node
			// can still release its existing assignments.
			position := *x
			if limits != nil {
				position.Slots = min(position.Slots, max(0, limits[x.Node]))
			}
			h.position = &position
		}
	}
	return nil
}

// Keep dependency traversal independent of input order. Cycles and references
// to absent assets are invalid, even if another zone already has a blocker.
func targetOrder(targets []PlanTarget) ([]PlanTarget, error) {
	byID := map[string]PlanTarget{}
	ids := []string{}
	for _, t := range targets {
		if _, ok := byID[t.Asset]; ok {
			return nil, ErrPlanInput
		}
		byID[t.Asset] = t
		ids = append(ids, t.Asset)
	}
	slices.Sort(ids)
	state := map[string]int{}
	var ordered []PlanTarget
	var visit func(string) bool
	visit = func(id string) bool {
		if state[id] == 2 {
			return true
		}
		t, ok := byID[id]
		if !ok || state[id] == 1 {
			return false
		}
		state[id] = 1
		deps := slices.Clone(t.Requires)
		slices.Sort(deps)
		for _, dep := range deps {
			if !visit(dep) {
				return false
			}
		}
		state[id] = 2
		ordered = append(ordered, t)
		return true
	}
	for _, id := range ids {
		if !visit(id) {
			return nil, ErrPlanInput
		}
	}
	return ordered, nil
}

func (c *placementDraft) claim(id string) (*planHost, error) {
	h := c.assigned[id]
	if h == nil || c.claimed[id] {
		return nil, ErrPlanInput
	}
	c.claimed[id] = true
	return h, nil
}

func (c *placementDraft) withdraw(id string) error {
	h, err := c.claim(id)
	if err != nil {
		return err
	}
	old := c.current[id]
	if h.position == nil || !slices.Contains(h.position.Services, old.Service) {
		c.gap(old.Zone, "withdrawal_unapproved")
		return nil
	}
	delete(h.load, old.Service)
	old.Action, old.To = "withdraw", ""
	c.current[id] = old
	return nil
}

func (c *placementDraft) place(t PlanTarget) error {
	z := c.zone(t.Zone)
	var old *planHost
	if t.From != "" {
		var err error
		old, err = c.claim(t.From)
		if err != nil || c.current[t.From].Service != t.Service {
			return ErrPlanInput
		}
		if old.position == nil || old.node.Zone != t.Zone || !slices.Contains(old.position.Services, t.Service) {
			c.gap(t.Zone, "migration_unapproved")
			return nil
		}
	}
	related := map[*planHost]int{}
	for _, dep := range t.Requires {
		h := c.assigned[dep]
		if h == nil {
			c.gap(t.Zone, "dependency_unavailable")
			return nil
		}
		related[h]++
	}
	required := c.assigned[t.With]
	if required != nil && required.node.Zone != t.Zone {
		c.gap(t.Zone, "cross_zone_colocation")
		return nil
	}
	if t.Suggested != "" {
		h := c.hosts[t.Suggested]
		if h == nil || h.node.Zone != t.Zone || h.position == nil || required != nil && required != h {
			c.gap(t.Zone, "suggestion_outside_scope")
			return nil
		}
		required = h
	}

	var candidates []*planHost
	present, capable := false, false
	for _, h := range c.hosts {
		x := h.position
		if x == nil || x.Zone != t.Zone || required != nil && h != required {
			continue
		}
		present = true
		if !slices.Contains(x.Services, t.Service) || !slices.Contains(x.Capabilities, t.Service) {
			continue
		}
		capable = true
		if h != old && (h.load[t.Service] || len(h.load) >= x.Slots) {
			continue
		}
		candidates = append(candidates, h)
	}
	if len(candidates) == 0 {
		switch {
		case !present && z.Status == "ready":
			c.gap(t.Zone, "position_missing")
		case !present: // The position-specific issue already explains the failure.
		case !capable:
			c.gap(t.Zone, "service_not_allowed_or_supported")
		default:
			c.gap(t.Zone, "insufficient_slots")
		}
		return nil
	}
	slices.SortFunc(candidates, func(a, b *planHost) int {
		if n := cmp.Compare(related[b], related[a]); n != 0 {
			return n
		}
		if a == old && b != old {
			return -1
		}
		if b == old && a != old {
			return 1
		}
		if n := cmp.Compare(len(a.load)*b.position.Slots, len(b.load)*a.position.Slots); n != 0 {
			return n
		}
		return cmp.Compare(a.node.Node, b.node.Node)
	})
	chosen := candidates[0]
	delta := PlanDelta{Action: "add", Asset: t.Asset, Zone: t.Zone, Service: t.Service, From: t.From, To: chosen.node.Key + "/" + t.Service}
	if c.current[delta.To].Action == "withdraw" {
		return ErrPlanInput
	}
	if old != nil {
		delete(old.load, t.Service)
		delete(c.current, t.From)
		delta.Action = "move"
		if old == chosen {
			delta.Action = "keep"
		}
	}
	chosen.load[t.Service] = true
	c.assigned[t.Asset] = chosen
	c.preview.Changes = append(c.preview.Changes, delta)
	return nil
}

// CompilePlan never writes the directory or a release. The caller owns the
// directory and local readings. Even the successful digest is for review only.
func CompilePlan(p PlanRequest, d Directory, local LocalResources, now time.Time) (PlanPreview, error) {
	if err := p.validate(d); err != nil {
		return PlanPreview{}, err
	}
	ordered, err := targetOrder(p.Targets)
	if err != nil {
		return PlanPreview{}, err
	}
	c := placementDraft{
		hosts: map[string]*planHost{}, current: map[string]PlanDelta{}, assigned: map[string]*planHost{}, claimed: map[string]bool{}, zones: map[string]*ZoneCheck{},
		preview: PlanPreview{Format: "sahara-plan-preview-v1", Source: p.Source, Blockers: p.Profile.check(local, now), Zones: []ZoneCheck{}, Changes: []PlanDelta{}},
	}
	if err = c.index(d, p.Profile, local.ServiceLimits); err != nil {
		return PlanPreview{}, err
	}
	for _, id := range p.Withdraw {
		if err = c.withdraw(id); err != nil {
			return PlanPreview{}, err
		}
	}
	for _, t := range ordered {
		if err = c.place(t); err != nil {
			return PlanPreview{}, err
		}
	}
	for _, h := range c.hosts {
		if h.position != nil && len(h.load) > h.position.Slots {
			c.gap(h.node.Zone, "insufficient_slots")
		}
	}
	for _, v := range c.current {
		c.preview.Changes = append(c.preview.Changes, v)
	}
	result := c.preview
	result.Binding, result.Revision, result.Plan, result.DirectoryDigest = d.Binding, d.Revision, d.Plan, digest(d)
	result.InputDigest = digest(struct {
		Request         PlanRequest
		DirectoryDigest string
	}{p, result.DirectoryDigest})
	for _, z := range c.zones {
		if len(result.Blockers) > 0 {
			z.Status = "unavailable"
		}
		slices.Sort(z.Gaps)
		result.Zones = append(result.Zones, *z)
	}
	slices.SortFunc(result.Zones, func(a, b ZoneCheck) int { return cmp.Compare(a.Zone, b.Zone) })
	for _, z := range result.Zones {
		if len(z.Gaps) > 0 {
			result.Blockers = append(result.Blockers, "zone_gaps")
			break
		}
	}
	if len(result.Blockers) > 0 {
		result.Changes = []PlanDelta{}
		return result, nil
	}
	for i := range result.Zones {
		z := &result.Zones[i]
		z.Slots = &SlotCost{}
		for _, h := range c.hosts {
			if h.position != nil && h.node.Zone == z.Zone {
				z.Slots.Capacity += h.position.Slots
				z.Slots.Current += len(h.node.Instances)
				z.Slots.Planned += len(h.load)
			}
		}
	}
	slices.SortFunc(result.Changes, func(a, b PlanDelta) int {
		return cmp.Or(cmp.Compare(a.Zone, b.Zone), cmp.Compare(a.Service, b.Service), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	result.PlanDigest = digest(result)
	return result, nil
}
