package store

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestBindingDependencyIsNotAnObservation(t *testing.T) {
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-purchase-review-inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	var in world.Input
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	e := &job.Enterprise{Input: job.EnterpriseInput{Template: "purchase-review", Purchase: job.DefaultPurchase(), PlacementUntil: now.Add(time.Hour)}, HistoryEnd: now.Add(time.Hour)}
	b, err := enterprise.ParseBinding("one/east/training-site/east")
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string, expected int) {
		t.Helper()
		frozen, err := world.Freeze(in, b.Site, "review", 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		var g enterprise.Graphs
		if err := g.AddDependencies(b, enterprise.DirectoryNode{Key: "edge-01", Assignment: enterprise.Assignment{Zone: "dmz"}}, frozen); err != nil ||
			len(g.Dependencies) != expected || len(g.Observations) != 0 {
			t.Fatal(g, err)
		}
		e.Inventory = &frozen
		if got := bindingProblem(e, "purchase-review", now); got != want {
			t.Fatalf("binding: got %q want %q", got, want)
		}
	}
	deps := in.Dependencies
	in.Dependencies = deps[:1]
	check("missing_asset", 1)
	if dep := missingBindingAsset(e.Inventory.WorkflowState()); dep != "snapshot" {
		t.Fatal(dep)
	}
	in.Dependencies = deps
	check("ok", 2)
	in.Dependencies = deps[1:]
	check("missing_asset", 1)
	if dep := missingBindingAsset(e.Inventory.WorkflowState()); dep != "upstream_data" {
		t.Fatal(dep)
	}
	in.Dependencies = deps
	in.Assignments = append(in.Assignments[:1], in.Assignments[2:]...)
	check("permission_missing", 2)
	e.HistoryEnd = now
	check("expired", 2)
}
