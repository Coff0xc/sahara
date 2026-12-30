package control

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
)

func TestEnterprisePlanPreview(t *testing.T) {
	const route = "/api/v1/enterprise/plan/preview"
	if !permits(operator.Administrator, "POST", "POST "+route) || permits(operator.Analyst, "POST", "POST "+route) || permits(operator.Auditor, "POST", "POST "+route) {
		t.Fatal("unexpected preview permissions")
	}
	b, _ := enterprise.ParseBinding("synthetic/region/site/local")
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.EnterpriseSite = b.Key() })
	if got := newControlFixture(t); got.request(t, "POST", route, got.admin, nil).Code != 404 {
		t.Fatal("unbound site accessible")
	}
	now := time.Now().UTC().Truncate(time.Second)
	body := enterprise.PlanRequest{
		Binding: b, Format: enterprise.PlanFormat, Source: "synthetic", Revision: 1,
		Profile: enterprise.SiteProfile{Revision: 1, Approval: "proposal", From: now.Add(-time.Hour), Until: now.Add(time.Hour),
			MinCPU: 1, MinFree: 1, Positions: []enterprise.PlanPosition{{
				Placement: enterprise.Placement{Zone: "office", Position: "slot-1", Approval: "position", Services: []string{"wiki"}},
				Node:      "edge-01", Generation: 1, Slots: 1, Capabilities: []string{"wiki"},
			}}},
		Targets: []enterprise.PlanTarget{{Asset: "docs", Zone: "office", Service: "wiki"}}, Withdraw: []string{},
	}
	send := func(want int) enterprise.PlanPreview {
		t.Helper()
		res := f.request(t, "POST", route, f.admin, body)
		if res.Code != want || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got %d want %d: %s", res.Code, want, res.Body)
		}
		var p enterprisePlanPreviewResponse
		if want == 200 && (json.Unmarshal(res.Body.Bytes(), &p) != nil || p.FieldAuthorized || p.VerificationAvailable ||
			p.VerificationReason != "planning_constraints_only" || strings.Contains(res.Body.String(), "Edge fixture")) {
			t.Fatal(res.Body)
		}
		return p.PlanPreview
	}
	if got := f.request(t, "POST", route, "", body); got.Code != 401 {
		t.Fatal(got.Code)
	}
	if got := f.request(t, "POST", route+"?site_id=other", f.admin, body); got.Code != 400 {
		t.Fatal(got.Code)
	}
	if got := f.request(t, "POST", route, f.admin, map[string]any{"request": body, "directory": map[string]any{"site_id": "other"}}); got.Code != 422 || !strings.Contains(got.Body.String(), "validation_failed") {
		t.Fatal(got.Code, got.Body)
	}
	send(409)
	confirm := func(op string, rev int) {
		t.Helper()
		c := enterprise.DirectoryChange{Operation: op, Expected: rev, Approval: "owner", Assignments: []enterprise.Assignment{{Node: "edge-01", Zone: "office", Generation: 1}}, AllowedZones: []string{"office"}}
		v, err := f.server.Store.Inventory(t.Context(), b, &c, false)
		if err != nil {
			t.Fatal(err)
		}
		c.Digest = v.Digest
		if _, err = f.server.Store.Inventory(t.Context(), b, &c, true); err != nil {
			t.Fatal(err)
		}
	}
	confirm("bind", 0)
	p := send(200)
	if len(p.Changes) != 1 || p.Changes[0].To != "synthetic/site/edge-01/1/wiki" || len(p.PlanDigest) != 64 ||
		len(p.Zones) != 1 || p.Zones[0].Status != "ready" {
		t.Fatal(p)
	}
	body.Revision = 2
	send(409)
	body.Revision = 1
	body.Plan = 1
	send(409)
	body.Plan = 0
	body.Tenant = "wrong"
	send(403)
	body.Tenant = b.Tenant
	body.Profile.Positions[0].Zone = "custom"
	send(403)
	body.Profile.Positions[0].Zone = "office"
	body.Targets[0].Zone = "custom"
	send(403)
	body.Targets[0].Zone = "office"
	body.Targets[0].Service = "unknown"
	send(422)
	body.Targets[0].Service = "wiki"
	for _, edit := range []func(*enterprise.PlanPosition){
		func(x *enterprise.PlanPosition) { x.Generation++ },
		func(x *enterprise.PlanPosition) { x.Zone = "dmz" },
		func(x *enterprise.PlanPosition) { x.Node = "made-up" },
		func(x *enterprise.PlanPosition) { x.Approval = "" },
	} {
		base := body.Profile.Positions[0]
		edit(&body.Profile.Positions[0])
		if result := send(200); len(result.Blockers) == 0 || result.PlanDigest != "" || len(result.Changes) > 0 {
			t.Fatal(result)
		}
		body.Profile.Positions[0] = base
	}
	if !reflect.DeepEqual(p, send(200)) {
		t.Fatal("preview changed its own input")
	}
	view, err := f.server.Store.Inventory(t.Context(), b, nil, false)
	if err != nil || view.Changed || view.Revision != 1 || view.Plan != 0 || len(view.Nodes[0].Instances) != 0 {
		t.Fatal(view, err)
	}
	if _, err = f.server.Store.DB.Exec("UPDATE nodes SET label='changed' WHERE id='edge-01'"); err != nil {
		t.Fatal(err)
	}
	send(409)
	confirm("reconfirm", 1)
	body.Revision = 2
	if recovered := send(200); recovered.PlanDigest == p.PlanDigest || len(recovered.Changes) != 1 {
		t.Fatal(recovered)
	}
	if _, err = f.server.Store.DB.Exec("UPDATE nodes SET revoked=1 WHERE id='edge-01'"); err != nil {
		t.Fatal(err)
	}
	send(409)
}
