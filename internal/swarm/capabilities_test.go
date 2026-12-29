package swarm

import "testing"

func TestResourceCapabilities(t *testing.T) {
	expected := map[string]string{
		"erp": "purchase-review", "finance": "purchase-review", "oa": "purchase-review",
		"wms": "purchase-review", "supply-receipts": "purchase-review",
		"git": "artifact-search", "ci": "artifact-search", "registry": "artifact-search",
	}
	items := Capabilities()
	seen := make(map[string]bool)
	for _, item := range items {
		mode := "snapshot"
		if expected[item.ID] != "" {
			mode = "workflow_capable"
		}
		if item.ID == "" || seen[item.ID] || item.Mode != mode || item.Template != expected[item.ID] {
			t.Fatalf("invalid capability for %q: %q %q", item.ID, item.Mode, item.Template)
		}
		seen[item.ID] = true
	}
	if len(seen) != len(Catalog) {
		t.Fatalf("coverage: %d/%d", len(seen), len(Catalog))
	}
	for _, svc := range Catalog {
		if !seen[svc.ID] {
			t.Fatalf("missing capability for %s", svc.ID)
		}
	}
	for id := range expected {
		if !seen[id] {
			t.Fatalf("missing business resource %s", id)
		}
	}
	t.Logf("catalog=%d workflows=%d snapshot=%d", len(items), len(expected), len(items)-len(expected))
}
