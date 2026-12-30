package sensor

import (
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestIndustryHandoffGrants(t *testing.T) {
	rt := newSensorFixture(t, true, 60).runtime
	const production = "factory-production-output"
	const alias = "factory-quality-inspections"
	const freight = "logistics-shipment-batches"
	const tracking = "logistics-parcel-tracking"
	const dispatch = "logistics-fleet-dispatch"
	publish := func(revision int, services ...string) {
		rt.swarm.apply(&swarm.Program{Generation: 1, Revision: revision, Services: services}, rt.now())
	}
	publish(1, alias, tracking, dispatch)
	routes := rt.industryRoutes(alias)
	svc, _ := swarm.Lookup(dispatch)
	if len(routes) != 1 || routes[0].State != "" || routes[0].From != production || routes[0].To != freight || routes[0].Path != svc.Path {
		t.Fatal("per-dispatch navigation did not choose the first published alias")
	}
	if !slices.Equal(rt.industryTargets(alias), []string{freight}) || len(rt.industryTargets(production)) != 0 || len(rt.industryTargets(tracking)) != 0 {
		t.Fatal("HTTP progress must only flow from a published source to the immediate destination")
	}
	grant := rt.mcpPublication()
	if !slices.Equal(grant.industryTargets(alias), []string{freight}) || len(grant.industryTargets(production)) != 0 || len(grant.industryTargets(tracking)) != 0 {
		t.Fatal("MCP destination grant differs from HTTP")
	}
	grant.resources = []string{alias}
	if len(grant.industryTargets(alias)) != 0 {
		t.Fatal("missing MCP destination was authorized by an HTTP route")
	}
	publish(2, alias, dispatch, freight)
	svc, _ = swarm.Lookup(freight)
	if rows := rt.industryRoutes(alias); len(rows) != 1 || rows[0].Path != svc.Path {
		t.Fatal("canonical destination did not take priority")
	}
	publish(3, alias)
	if len(rt.industryRoutes(alias)) != 0 || len(rt.industryTargets(alias)) != 0 || len(rt.mcpPublication().industryTargets(alias)) != 0 {
		t.Fatal("withdrawn endpoint still grants navigation or progress")
	}
	publish(4, freight, production, "machining-jobs", "electronics-boards", "automotive-sequence")
	for _, resource := range []string{production, "machining-jobs", "electronics-boards", "automotive-sequence"} {
		if !slices.Contains(rt.industryTargets(resource), freight) {
			t.Fatalf("no dispatch grant for %s", resource)
		}
	}
	publish(5, "production-backlog", "production-lot-transfer", "quality-inspection-plan")
	if !slices.Equal(rt.industryTargets("production-backlog"), []string{"production-lot-transfer"}) {
		t.Fatal("grandchild granted by accident")
	}
	rt.swarm.mu.Lock()
	rt.swarm.seen = rt.now().Add(-policyStaleAfter - time.Second)
	rt.swarm.mu.Unlock()
	if len(rt.industryTargets("production-backlog")) != 0 || len(rt.mcpPublication().industryTargets("production-backlog")) != 0 {
		t.Fatal("expired policy still grants downstream progress")
	}
}
