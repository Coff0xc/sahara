package swarm

import (
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestIndustryCatalogCapabilities(t *testing.T) {
	items := Capabilities()
	index, err := NewCatalogSnapshot(items, len(Catalog))
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range items {
		if info, projected := bizsim.Resource(view.ID); projected {
			if !bizsim.Registered(view.ID) || view.BusinessResource == "" || view.SceneGroup != info.SceneGroup {
				t.Errorf("projected service %s missing its business workflow or load group", view.ID)
			}
			if profile, ok := bizsim.Profile(view.ID); ok && (profile.Resource != view.BusinessResource || profile.Group != view.Group || profile.SceneGroup != view.SceneGroup) {
				t.Errorf("recipe and published catalog disagree for %s", view.ID)
			}
		}
	}
	for _, id := range bizsim.Resources() {
		got, ok := index.Detail(id)
		if !ok || got.BusinessResource != bizsim.Canonical(id) || got.SceneGroup == "" || got.Body != "" {
			t.Fatalf("missing industry mapping or exposed body for %s", id)
		}
	}
	for _, tc := range []struct{ id, mode, group, resource string }{
		{"factory-quality-inspections", "snapshot", "manufacturing", "factory-production-output"},
		{"hospitality-service-desk", "snapshot", "support", "hospitality-service-desk"},
		{"fulfillment-orders", "snapshot", "", ""},
		{"mes", "snapshot", "manufacturing", "mes"},
		{"wms", "workflow_capable", "logistics", "wms"},
		{"finance", "workflow_capable", "commerce", "finance"},
		{"crm", "snapshot", "commerce", ""},
		{"erp", "workflow_capable", "commerce", ""},
	} {
		got, ok := index.Detail(tc.id)
		if !ok || got.Mode != tc.mode || got.SceneGroup != tc.group || got.BusinessResource != tc.resource {
			t.Errorf("incorrect capability for %s", tc.id)
		}
	}
}
