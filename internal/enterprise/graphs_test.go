package enterprise

import (
	"github.com/Coff0xc/sahara/internal/world"
	"testing"
)

func TestSiteGraphs(t *testing.T) {
	b, _ := ParseBinding("tenant/east/workshop/east")
	live := []Registration{{ID: "edge-01", Generation: 1, Services: []string{"portal"}}}
	zones, _ := Zones("")
	c := DirectoryChange{AllowedZones: zones, Operation: "op", Approval: "lab", Assignments: []Assignment{{Node: "edge-01", Generation: 1, Zone: "dmz", Exposure: map[string]string{"portal": "public"}}}}
	v, err := Project(b, Directory{}, 0, live, &c)
	if err != nil {
		t.Fatal(err)
	}
	g := SiteGraphs(v, v.Directory, zones)
	if len(g.Placements) != 1 || g.Placements[0].From != "dmz" || g.Placements[0].Exposure != "public" || len(g.Observations) > 0 {
		t.Fatal(g)
	}
	custom, _ := Zones("research,office")
	if h := SiteGraphs(v, v.Directory, custom); len(h.Placements) != 0 || h.Unassigned != 1 {
		t.Fatal(h)
	}
	for _, bad := range []string{",", "dmz,dmz", "a, b", "public.iot"} {
		if _, err := Zones(bad); err == nil {
			t.Fatal(bad)
		}
	}
	c.Assignments[0].Exposure = map[string]string{"different": "public"}
	if _, err := Project(b, Directory{}, 0, live, &c); err != ErrAssignment {
		t.Fatal(err)
	}
	input := world.Input{Version: 1, Revision: 1, Site: b.Site}
	for _, id := range []string{"front", "office", "business", "identity", "custom"} {
		input.Assets = append(input.Assets, world.Asset{ID: "asset-" + id, Alias: id, Kind: "service"})
	}
	for _, p := range [][2]string{{"front", "office"}, {"office", "business"}, {"business", "identity"}, {"custom", "identity"}, {"identity", "front"}} {
		input.Dependencies = append(input.Dependencies, world.Dependency{From: "asset-" + p[0], To: "asset-" + p[1], Kind: "calls"})
	}
	f, err := world.Freeze(input, b.Site, "test", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = g.AddDependencies(b, v.Nodes[0], f); err != nil || len(g.Dependencies) != 5 || len(g.Observations) != 0 {
		t.Fatal(g, err)
	}
	f.SHA256 = "bad"
	if g.AddDependencies(b, v.Nodes[0], f) == nil || len(g.Dependencies) != 5 {
		t.Fatal(g)
	}
	g.AddHandoff(b, "a", "")
	if len(g.Observations) != 0 {
		t.Fatal(g)
	}
	g.AddHandoff(b, "a", "b")
	if len(g.Observations) != 1 || g.Observations[0].Node != "" {
		t.Fatal(g)
	}
}
