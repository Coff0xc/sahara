package enterprise

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/swarm"
)

const PlanFormat = "sahara-placement-v1"

// Shared ceiling for site registration, placement and release snapshots.
const PlanNodeLimit = 64

var ErrPlanInput = errors.New("invalid enterprise placement input")

var planNodeID = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,31}$")

// An imported proposal can constrain a simulation further. It never expands
// the site directory, proves a capability, or grants deployment permission.
type PlanPosition struct {
	Placement
	Node         string   `json:"node_id"`
	Generation   int      `json:"generation"`
	Slots        int      `json:"slots"`
	Capabilities []string `json:"capabilities"`
}

type SiteProfile struct {
	Revision  int            `json:"revision"`
	Approval  string         `json:"approval_ref"`
	From      time.Time      `json:"valid_from"`
	Until     time.Time      `json:"expires_at"`
	MinCPU    int            `json:"minimum_cpus"`
	MinFree   int64          `json:"minimum_free_mib"`
	Positions []PlanPosition `json:"positions"`
}

// The caller obtains these directly from the current machine. No filename,
// volume, address or resource measurement is taken from the request.
type LocalResources struct {
	CPUs         int
	FreeMiB      int64
	DiskFloorMiB int64
	// Optional trusted, generation-matched HTTP budgets from the control plane.
	ServiceLimits map[string]int
}

type PlanRequest struct {
	Binding
	Format   string       `json:"format"`
	Source   string       `json:"source"`
	Revision int          `json:"directory_revision"`
	Plan     int          `json:"plan_revision"`
	Profile  SiteProfile  `json:"profile"`
	Targets  []PlanTarget `json:"targets"`
	Withdraw []string     `json:"withdraw"`
}

// PlanReplay is confined to offline input. Control APIs accept PlanRequest
// only and supply their own stored directory.
type PlanReplay struct {
	Request   PlanRequest `json:"request"`
	Directory Directory   `json:"directory"`
}

func (p *PlanReplay) UnmarshalJSON(raw []byte) error {
	type plain PlanReplay
	var v plain
	var shape map[string]any
	if Decode(bytes.NewReader(raw), &v) != nil || json.Unmarshal(raw, &shape) != nil || !metadataKeys(shape, false) {
		return ErrPlanInput
	}
	if v.Directory.Nodes == nil {
		return ErrPlanInput
	}
	for _, n := range v.Directory.Nodes {
		if n.Label != "" || n.Instances == nil {
			return ErrPlanInput
		}
	}
	*p = PlanReplay(v)
	return nil
}

// Reject aliases like "SLOTS" that encoding/json accepts case-insensitively,
// and nulls which could otherwise turn a missing restriction into its zero value.
func (p *PlanRequest) UnmarshalJSON(raw []byte) error {
	type plain PlanRequest
	var v plain
	var shape map[string]any
	if Decode(bytes.NewReader(raw), &v) != nil || json.Unmarshal(raw, &shape) != nil || !metadataKeys(shape, false) || shape["plan_revision"] == nil {
		return ErrPlanInput
	}
	*p = PlanRequest(v)
	return nil
}

func (p PlanRequest) validate(d Directory) error {
	if b, err := ParseBinding(p.Key()); err != nil || b != p.Binding || p.Binding != d.Binding {
		return ErrScope
	}
	if p.Revision < 1 || p.Plan < 0 || d.Revision != p.Revision || d.Plan != p.Plan {
		return ErrRevision
	}
	f := p.Profile
	// Some offset spellings parse as a time but cannot be serialized. Reject
	// them before calculating a digest over the typed input.
	if _, err := f.From.MarshalJSON(); err != nil {
		return ErrPlanInput
	}
	if _, err := f.Until.MarshalJSON(); err != nil {
		return ErrPlanInput
	}
	if p.Format != PlanFormat || (p.Source != "synthetic" && p.Source != "proposal") ||
		f.Revision < 1 || f.From.IsZero() || !f.Until.After(f.From) ||
		f.MinCPU < 1 || f.MinFree < 1 || f.Positions == nil || len(f.Positions) > PlanNodeLimit ||
		p.Targets == nil || p.Withdraw == nil || len(p.Targets)+len(p.Withdraw) == 0 ||
		len(p.Targets) > PlanNodeLimit*swarm.MaxServices || len(p.Withdraw) > PlanNodeLimit*swarm.MaxServices ||
		len(d.Nodes) > PlanNodeLimit {
		return ErrPlanInput
	}
	positions, nodes := map[string]bool{}, map[string]bool{}
	for _, x := range f.Positions {
		if !validID(x.Position) || !validID(x.Zone) || !planNodeID.MatchString(x.Node) ||
			positions[x.Position] || nodes[x.Node] || x.Generation < 1 || x.Slots < 0 ||
			!uniqueIDs(x.Services) || !uniqueIDs(x.Capabilities) || x.Services == nil || x.Capabilities == nil {
			return ErrPlanInput
		}
		for _, list := range [][]string{x.Services, x.Capabilities} {
			for _, id := range list {
				if _, ok := swarm.Lookup(id); !ok {
					return ErrPlanInput
				}
			}
		}
		positions[x.Position], nodes[x.Node] = true, true
	}
	for _, n := range d.Nodes {
		nodes[n.Node] = true
	}
	for _, target := range p.Targets {
		if !validID(target.Asset) || positions[target.Asset] || nodes[target.Asset] || !validID(target.Zone) ||
			!uniqueIDs(target.Requires) || (target.Suggested != "" && !planNodeID.MatchString(target.Suggested)) ||
			(target.With != "" && !slices.Contains(target.Requires, target.With)) {
			return ErrPlanInput
		}
		if _, ok := swarm.Lookup(target.Service); !ok {
			return ErrPlanInput
		}
	}
	return nil
}

func (f SiteProfile) check(local LocalResources, now time.Time) []string {
	issues := []string{}
	if !validID(f.Approval) {
		issues = append(issues, "approval_missing")
	}
	if now.Before(f.From) || !now.Before(f.Until) {
		issues = append(issues, "authorization_window_invalid")
	}
	if local.CPUs < f.MinCPU {
		issues = append(issues, "local_cpu_insufficient")
	}
	if local.FreeMiB < max(f.MinFree, local.DiskFloorMiB) {
		issues = append(issues, "local_disk_insufficient")
	}
	return issues
}
