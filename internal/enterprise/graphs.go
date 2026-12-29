package enterprise

import (
	"slices"
	"strconv"

	"github.com/Coff0xc/sahara/internal/world"
)

// Relations come from distinct ledgers. A business edge never implies
// observed use. References contain neither original event contents nor
// handoff proof material. Labels and canvas coordinates cannot add an edge.
type Relation struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Kind      string `json:"kind"`
	Reference string `json:"reference"`
	Node      string `json:"node_key,omitempty"`
	Exposure  string `json:"exposure,omitempty"`
}

type Graphs struct {
	Placements            []Relation `json:"placements"`
	Dependencies          []Relation `json:"dependencies"`
	Observations          []Relation `json:"observations"`
	Unassigned            int        `json:"unconfirmed"`
	SampleLimited         bool       `json:"sample_limited"`
	ObservationsAvailable bool       `json:"observations_available"`
}

// Only the intersection with the last confirmed snapshot can be displayed
// as assigned. In particular a new plan is not a new approval.
func SiteGraphs(current Inventory, stored Directory, allowed []string) Graphs {
	out := Graphs{Placements: []Relation{}, Dependencies: []Relation{}, Observations: []Relation{}}
	for _, node := range current.Nodes {
		old, err := stored.Resolve(current.Binding, node.Node, node.Generation)
		if node.Revoked {
			continue
		}
		if stored.Revision == 0 || err != nil || old.Zone != node.Zone || !slices.Contains(allowed, node.Zone) || stored.Plan != current.Plan {
			out.Unassigned += len(node.Instances)
			continue
		}
		seen := map[string]bool{}
		for _, inst := range old.Instances {
			seen[inst.ID] = true
		}
		for _, inst := range node.Instances {
			if !seen[inst.ID] {
				out.Unassigned++
				continue
			}
			exposure := old.Exposure[inst.Service]
			if exposure != "public" && exposure != "internal" {
				exposure = "unknown"
			}
			out.Placements = append(out.Placements, Relation{From: node.Zone, To: inst.ID, Node: node.Key, Kind: "assigned", Reference: "inventory/" + strconv.Itoa(stored.Revision), Exposure: exposure})
		}
	}
	return out
}

// Bind each dependency to the applied, validated scenario and stable asset
// namespace, never the alias. Multi-parent and cyclic dependencies are data.
func (g *Graphs) AddDependencies(b Binding, node DirectoryNode, f world.Frozen) error {
	if f.Validate(b.Site) != nil || node.Revoked || node.Zone == "" || node.Key == "" {
		return ErrScope
	}
	prefix := b.Key() + "/" + f.ScenarioID + "/"
	for _, edge := range f.Inventory.Dependencies {
		g.Dependencies = append(g.Dependencies, Relation{From: prefix + edge.From, To: prefix + edge.To, Node: node.Key, Kind: edge.Kind, Reference: f.SHA256})
	}
	return nil
}

// The old evidence table does not identify a registration generation. Never
// link historical handoffs to a node that could have since been re-enrolled.
func (g *Graphs) AddHandoff(b Binding, origin, redeemed string) {
	if origin == "" || redeemed == "" || origin == redeemed {
		return
	}
	ref := func(id string) string { return digest([2]string{b.Key(), id}) }
	g.Observations = append(g.Observations, Relation{From: ref(origin), To: ref(redeemed), Kind: "redeemed", Reference: digest([3]string{b.Key(), origin, redeemed})})
}
