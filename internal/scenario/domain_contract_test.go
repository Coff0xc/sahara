package scenario

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestIndependentDomainContracts(t *testing.T) {
	for _, tc := range []struct{ name, kind, owner, location, ready string }{
		{"purchase-review", "purchase_order", "procurement", "purchasing/42/allocations.json", "budget_reserved"},
		{"shipment-review", "shipment_batch", "dispatch", "dispatch/42/packing-list.json", "packing_verified"},
		{"training-review", "training_plan", "learning", "training/42/capacity.json", "seats_allocated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := func(suffix string, v any) {
				t.Helper()
				raw, err := os.ReadFile("../../docs/scenarios/enterprise-" + tc.name + suffix + ".json")
				if err != nil || json.Unmarshal(raw, v) != nil {
					t.Fatal("invalid independent fixture", err)
				}
			}
			var in job.EnterpriseInput
			var inventory world.Input
			read("", &in)
			read("-inventory", &inventory)
			base, err := SynthesizeEnterprise(in, 1)
			if err != nil || base.Workflow.ObjectKind != tc.kind {
				t.Fatal("unexpected object", err)
			}
			next, frozen, err := PrepareInventory(base, inventory, in.Site)
			if err != nil || next.Revision != 2 || next.ID != base.ID || base.Workflow.Enterprise.Inventory != nil || next.Workflow.Enterprise.Events[4].Kind != tc.ready {
				t.Fatal("publication identity or prerequisite", err)
			}
			e := next.Workflow.Enterprise
			instant := time.Date(2027, 3, 12, 14, 4, 0, 0, time.UTC)
			live, revision := e.ProjectAt("http", instant)
			receipt, mcpRevision := e.ProjectAt("mcp", instant)
			old, sshRevision := e.ProjectAt("ssh", instant)
			if revision != 2 || sshRevision != 1 || mcpRevision != revision || live.CanPreview() || live.Status != "withdrawn" ||
				live.ContentSHA256 == "" || live.ContentSHA256 != receipt.ContentSHA256 || old.ContentSHA256 == live.ContentSHA256 ||
				old.Status != "approved" || !old.CanPreview() || !old.SnapshotAt.Equal(instant.Add(-4*time.Minute)) {
				t.Fatal("visibility mismatch", live, old)
			}
			for _, view := range []job.BusinessView{live, receipt, old} {
				if view.Record == nil || view.Record.OwnerGroup != tc.owner || view.Record.Location != tc.location || view.InventorySHA256 != frozen.SHA256 || view.Record.Permission != "preview_only" {
					t.Fatal("record mismatch", view)
				}
			}
			expired, _ := e.ProjectAt("ssh", e.HistoryEnd)
			if expired.CanPreview() || expired.Status != "unavailable" || ProjectReview(e, e.HistoryEnd) != nil {
				t.Fatal("expired role still available")
			}
			// Combining receipt and preview in one role must not authorize a
			// second independent review. The previous release stays unchanged.
			inventory.Roles[0].Permissions = append(inventory.Roles[0].Permissions, "review_receipt")
			inventory.Roles[1].Permissions = []string{"read_metadata"}
			if _, _, err := PrepareInventory(base, inventory, in.Site); err == nil || !strings.Contains(err.Error(), "workflow binding") || next.Validate() != nil {
				t.Fatal("single role was accepted or prior release changed", err)
			}
		})
	}
}
