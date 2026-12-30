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
		{"mes", "snapshot", "manufacturing", ""},
		{"erp", "workflow_capable", "commerce", ""},
	} {
		got, ok := index.Detail(tc.id)
		if !ok || got.Mode != tc.mode || got.SceneGroup != tc.group || got.BusinessResource != tc.resource {
			t.Errorf("incorrect capability for %s", tc.id)
		}
	}
}
