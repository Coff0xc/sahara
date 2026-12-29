package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestSwarmPreflightChecksBeyondTrialNode(t *testing.T) {
	f := newControlFixture(t)
	v := registeredRuntime(t, f, "http")
	v.WorkflowBuild = Version
	v.SetListening(true)
	if _, err := f.server.Registry.Create(t.Context(), nodes.CreateInput{ID: "edge-02", Label: "B", ControlURL: "https://hub.example"}); err != nil {
		t.Fatal(err)
	}
	cards := []swarmCard{
		{Node: "edge-01", Generation: 1, Services: []string{"crm"}},
		{Node: "edge-02", Generation: 1, Services: []string{"erp"}, RequirePurchase: true},
	}
	const path = "/api/v1/swarm"
	change := swarmChange{Action: "trial", Node: cards[0].Node, Confirm: true, Cards: cards}
	if res := f.request(t, "PUT", path, f.admin, change); res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
	for range 2 {
		if err := v.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	res := f.request(t, "GET", path+"?light=1", f.admin, nil)
	var state struct{ Ready map[string]bool }
	if json.Unmarshal(res.Body.Bytes(), &state) != nil || !state.Ready["edge-01"] {
		t.Fatal("canary not ready", res.Body)
	}
	res = f.request(t, "GET", path+"?view=preflight", f.admin, nil)
	var preview struct{ Checks []store.ReleaseBindingCheck }
	if json.Unmarshal(res.Body.Bytes(), &preview) != nil || len(preview.Checks) != 1 ||
		preview.Checks[0].Reason != "missing_bundle" || preview.Checks[0].Node != "edge-02" {
		t.Fatal(res.Body)
	}
	change.Action, change.Node, change.Expected = "promote", "", 1
	if res = f.request(t, "PUT", path, f.admin, change); res.Code != 409 {
		t.Fatal("missing binding outside canary", res.Code, res.Body)
	}
	change.Action, change.Cards = "rollback", []swarmCard{}
	if res = f.request(t, "PUT", path, f.admin, change); res.Code != 200 {
		t.Fatal("rollback", res.Code, res.Body)
	}
}

func TestSwarmPreflightAndCommitRecheck(t *testing.T) {
	f, runtime, b, digest := reviewTemplateFixture(t, "purchase-review")
	const path = "/api/v1/swarm"
	card := swarmCard{Node: "edge-01", Generation: 1, RequirePurchase: true, Services: []string{"erp", "crm", "wms"}}
	change := swarmChange{Action: "preflight", Cards: []swarmCard{card}}
	check := func(want string, services ...string) {
		t.Helper()
		res := f.request(t, "PUT", path, f.admin, change)
		var got struct {
			OK       bool
			Revision int
			Checks   []store.ReleaseBindingCheck
		}
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &got) != nil ||
			got.OK != (want == "ok") || got.Revision != 0 || len(got.Checks) != len(services) || strings.Contains(res.Body.String(), digest) {
			t.Fatalf("preflight %s: %d %s", want, res.Code, res.Body)
		}
		for i, row := range got.Checks {
			if row.Reason != want || row.Service != services[i] || row.Node != change.Cards[0].Node || row.Template == "" {
				t.Fatal(row)
			}
		}
	}
	check("version_mismatch", "erp", "wms")
	if err := runtime.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("ok", "erp", "wms")
	f.server.Config.EnterpriseSite = "lab/east/other-site/local"
	check("site_mismatch", "erp", "wms")
	if res := f.request(t, "PUT", path, f.admin, swarmChange{Cards: change.Cards, Confirm: true}); res.Code != 409 {
		t.Fatal("foreign site published", res.Code)
	}
	f.server.Config.EnterpriseSite = "lab/west/synthetic-west/local"
	check("ok", "erp", "wms")
	f.server.Config.EnterpriseSite = ""
	change.Cards[0].Generation++
	check("generation_mismatch", "erp", "wms")
	change.Cards[0].Node = "edge-unassigned"
	check("node_unavailable", "erp", "wms")
	change.Cards[0] = swarmCard{Node: card.Node, Generation: 1, RequireArtifact: true, Services: []string{"git"}}
	check("template_mismatch", "git")
	change.Cards[0] = card
	switchReviewPolicy(t, f, "adaptive", 50)
	check("permission_missing", "erp", "wms")
	switchReviewPolicy(t, f, "adaptive", 100)
	check("ok", "erp", "wms")
	if _, err := f.server.Store.RevokeScenarioAssignment(t.Context(), b.Spec.ID, card.Node, 1); err != nil {
		t.Fatal(err)
	}
	// The previous successful preview is no authority to publish.
	publish := swarmChange{Confirm: true, Cards: change.Cards}
	if res := f.request(t, "PUT", path, f.admin, publish); res.Code != 409 {
		t.Fatal("revoked release accepted", res.Code)
	}
	check("missing_bundle", "erp", "wms")
	change.Expected = 1
	if res := f.request(t, "PUT", path, f.admin, change); res.Code != 409 {
		t.Fatal("accepted stale plan", res.Code)
	}
	publish.Action, publish.Node = "trial", card.Node
	if res := f.request(t, "PUT", path, f.admin, publish); res.Code != 200 {
		t.Fatal("failed trial", res.Code)
	}
	if res := f.request(t, "GET", path+"?view=preflight", f.admin, nil); res.Code != 200 ||
		strings.Count(res.Body.String(), "missing_bundle") != 2 {
		t.Fatal("trial checks", res.Code, res.Body)
	}
}
