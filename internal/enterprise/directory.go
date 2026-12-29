package enterprise

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var ErrScope = errors.New("enterprise scope unavailable")
var ErrRevision = errors.New("inventory revision or registration changed")
var ErrAssignment = errors.New("invalid zone assignment")

// Binding is set by the local control operator, never taken from an HTTP body.
// One independent control database has one home. Region != residency is valid.
type Binding struct {
	Tenant    string `json:"tenant_id"`
	Region    string `json:"region_id"`
	Site      string `json:"site_id"`
	Residency string `json:"owner_region"`
}

func ParseBinding(raw string) (Binding, error) {
	parts := strings.Split(raw, "/")
	if len(parts) != 4 {
		return Binding{}, ErrScope
	}
	for _, part := range parts {
		if !validID(part) {
			return Binding{}, ErrScope
		}
	}
	return Binding{parts[0], parts[1], parts[2], parts[3]}, nil
}

func (b Binding) Key() string {
	return strings.Join([]string{b.Tenant, b.Region, b.Site, b.Residency}, "/")
}

// Zones lists administrative labels allowed for this site. Membership is
// never a placement permit. A supplied list replaces all defaults.
func Zones(config string) ([]string, error) {
	if config == "" {
		config = "dmz,office,business,identity"
	}
	zones := strings.Split(config, ",")
	if len(zones) > 128 || !uniqueIDs(zones) {
		return nil, ErrAssignment
	}
	slices.Sort(zones)
	return zones, nil
}

type Assignment struct {
	Exposure   map[string]string `json:"exposure,omitempty"`
	Node       string            `json:"node_id"`
	Generation int               `json:"generation"`
	Zone       string            `json:"zone_id"`
}
type DirectoryChange struct {
	AllowedZones []string     `json:"-"`
	Expected     int          `json:"expected_revision"`
	Plan         int          `json:"plan_revision"`
	Assignments  []Assignment `json:"assignments"`
	Approval     string       `json:"approval_ref"`
	Operation    string       `json:"operation_id"`
	Digest       string       `json:"digest"`
}
type Registration struct {
	ID         string
	Label      string
	Generation int
	Revoked    bool
	Services   []string
}

type Instance struct {
	ID      string `json:"instance_id"`
	Service string `json:"service"`
}

type DirectoryNode struct {
	Assignment
	Key       string     `json:"key"`
	Label     string     `json:"label"`
	Revoked   bool       `json:"revoked"`
	Instances []Instance `json:"instances"`
}

type Directory struct {
	Binding
	Revision int             `json:"revision"`
	Plan     int             `json:"plan_revision"`
	Nodes    []DirectoryNode `json:"nodes"`
}

type Inventory struct {
	Graphs *Graphs  `json:"graphs,omitempty"`
	Zones  []string `json:"zones,omitempty"`
	Directory
	Digest  string `json:"digest"`
	Changed bool   `json:"changed"`
}

// Resolve uses an authenticated binding plus the generation. Zone and display
// names are not part of the identity, so renaming cannot fork the history.
func (d Directory) Resolve(b Binding, id string, generation int) (DirectoryNode, error) {
	if d.Binding != b || generation < 1 {
		return DirectoryNode{}, ErrScope
	}
	for _, n := range d.Nodes {
		if n.Node == id && n.Generation == generation && !n.Revoked && n.Zone != "" {
			return n, nil
		}
	}
	return DirectoryNode{}, ErrScope
}

func digest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	} // Closed types: no interfaces, floats or recursive fields.
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Project folds a bounded, explicit zone patch into the current registration
// set. Parents are fixed by type; no arbitrary parent references or graph
// cycles can be supplied. An unknown location is the empty zone.
func Project(b Binding, prior Directory, plan int, live []Registration, change *DirectoryChange) (Inventory, error) {
	if parsed, err := ParseBinding(b.Key()); err != nil || parsed != b || prior.Revision > 0 && prior.Binding != b {
		return Inventory{}, ErrScope
	}
	if change != nil && (change.Expected != prior.Revision || change.Plan != plan) {
		return Inventory{}, ErrRevision
	}
	patch := map[string]Assignment{}
	if change != nil {
		if !validID(change.Operation) || !validID(change.Approval) || len(change.Assignments) == 0 {
			return Inventory{}, ErrAssignment
		}
		for _, a := range change.Assignments {
			if _, dup := patch[a.Node]; dup || !validID(a.Zone) || (change.AllowedZones != nil && !slices.Contains(change.AllowedZones, a.Zone)) || a.Generation < 1 || a.Node == "" {
				return Inventory{}, ErrAssignment
			}
			patch[a.Node] = a
		}
	}
	d := Directory{Binding: b, Revision: prior.Revision, Plan: plan, Nodes: []DirectoryNode{}}
	seen := map[string]bool{}
	for _, r := range live {
		if r.ID == "" || strings.Contains(r.ID, "/") || seen[r.ID] || r.Generation < 1 {
			return Inventory{}, ErrRevision
		}
		seen[r.ID] = true
		n := DirectoryNode{Assignment: Assignment{Node: r.ID, Generation: r.Generation}, Label: r.Label, Revoked: r.Revoked, Instances: []Instance{}}
		n.Key = fmt.Sprintf("%s/%s/%s/%d", b.Tenant, b.Site, r.ID, r.Generation)
		if !r.Revoked {
			if old, err := prior.Resolve(b, r.ID, r.Generation); err == nil {
				n.Zone = old.Zone
				if prior.Plan == plan {
					n.Exposure = old.Exposure
				}
			}
			for _, service := range r.Services {
				if service == "" || strings.Contains(service, "/") {
					return Inventory{}, ErrRevision
				}
				n.Instances = append(n.Instances, Instance{ID: n.Key + "/" + service, Service: service})
			}
			slices.SortFunc(n.Instances, func(a, b Instance) int { return strings.Compare(a.ID, b.ID) })
			for i := 1; i < len(n.Instances); i++ {
				if n.Instances[i-1].ID == n.Instances[i].ID {
					return Inventory{}, ErrRevision
				}
			}
		}
		if a, ok := patch[r.ID]; ok {
			if n.Revoked || r.Generation != a.Generation {
				return Inventory{}, ErrRevision
			}
			for service, exposure := range a.Exposure {
				if !slices.Contains(r.Services, service) || (exposure != "public" && exposure != "internal") {
					return Inventory{}, ErrAssignment
				}
			}
			n.Exposure = a.Exposure
			n.Zone = a.Zone
			delete(patch, r.ID)
		}
		d.Nodes = append(d.Nodes, n)
	}
	if len(patch) != 0 {
		return Inventory{}, ErrRevision
	}
	slices.SortFunc(d.Nodes, func(a, b DirectoryNode) int { return strings.Compare(a.Node, b.Node) })
	changed := digest(d) != digest(prior)
	out := Inventory{Directory: d, Changed: changed}
	if change != nil {
		if changed {
			out.Revision++
		}
		out.Digest = digest(struct {
			Snapshot            Directory
			Base                int
			Approval, Operation string
			Patch               []Assignment
			Zones               []string
		}{out.Directory, prior.Revision, change.Approval, change.Operation, change.Assignments, change.AllowedZones})
	}
	return out, nil
}
