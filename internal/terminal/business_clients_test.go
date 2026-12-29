package terminal

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/world"
)

// Use the first business day, well inside the reapproval window, including
// when the host clock crosses an hour during the run. No wall clock changes.
func businessReviewBundle(t *testing.T, template string) *scenario.Bundle {
	t.Helper()
	now := time.Now().UTC()
	zone, err := time.LoadLocation(fmt.Sprintf("Etc/GMT%+d", now.Hour()-11))
	if err != nil {
		t.Fatal(err)
	}
	day := now.In(zone)
	in := job.EnterpriseInput{
		Version: job.EnterpriseVersion, Site: "workshop", Organization: "Synthetic Workshop",
		Industry: "software", Size: "medium", Region: "local", Language: "zh-CN", Template: template,
		Seed: 37, TimeZone: zone.String(), StartDate: day.Format(time.DateOnly),
		BusinessDays: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"},
		ScheduleDays: 1, SnapshotMins: 6, MaxEvents: 16, PlacementUntil: day.AddDate(0, 0, 2),
	}
	inventoryFile := "../../docs/scenarios/enterprise-inventory-r1.json"
	switch template {
	case "purchase-review":
		in.Purchase = job.DefaultPurchase()
		in.Steps = job.PurchaseSteps()
		in.Seed = 67
		inventoryFile = "../../docs/scenarios/enterprise-purchase-review-inventory.json"
	case "artifact-search":
	default:
		t.Fatal("unexpected review template")
	}
	spec, err := scenario.SynthesizeEnterprise(in, 1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(inventoryFile)
	if err != nil {
		t.Fatal(err)
	}
	var inventory world.Input
	if err := json.Unmarshal(raw, &inventory); err != nil {
		t.Fatal(err)
	}
	inventory.Site = in.Site
	spec, _, err = scenario.PrepareInventory(spec, inventory, in.Site)
	if err != nil {
		t.Fatal(err)
	}
	b, err := scenario.Generate(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (site reviewStation) management(t *testing.T, method, path string, body any, want int) []byte {
	t.Helper()
	hub := deviceEndpoints{webPort: site.hubPort}
	c := deviceHTTP(t, hub, false)
	defer c.CloseIdleConnections()
	h := make(http.Header)
	h.Set("Authorization", "Bearer "+site.center.Config.AdminToken)
	data, _ := deviceRequest(t, site.ctx, c, hub.web()+path, method, h, body, want)
	return data
}

func (site reviewStation) sync(t *testing.T) {
	t.Helper()
	if err := site.web.Synchronize(site.ctx); err != nil {
		t.Fatal(err)
	}
	if err := site.terminal.Synchronize(site.ctx); err != nil {
		t.Fatal(err)
	}
}

func runBusinessLine(t *testing.T, template string, check func(reviewStation, []string)) {
	t.Helper()
	runReviewFixture(t, true, nil, businessReviewBundle(t, template), func(site reviewStation) {
		card := store.ReleaseCard{Node: deviceNode, Generation: 1}
		switch template {
		case "purchase-review":
			card.RequirePurchase = true
			card.Services = []string{"erp", "finance", "oa", "wms", "supply-receipts"}
		case "artifact-search":
			card.RequireArtifact = true
			card.Services = []string{"git", "ci", "registry"}
		}
		change := map[string]any{"expected": 0, "cards": []store.ReleaseCard{card}, "action": "preflight"}
		var pre struct {
			OK     bool
			Checks []struct{ Reason, Service string }
		}
		raw := site.management(t, "PUT", "/api/v1/swarm", change, 200)
		if err := json.Unmarshal(raw, &pre); err != nil || !pre.OK || len(pre.Checks) != len(card.Services) {
			t.Fatal("binding preflight", err, pre)
		}
		change["action"], change["confirm"], change["node"] = "trial", true, deviceNode
		site.management(t, "PUT", "/api/v1/swarm", change, 200)
		site.sync(t)
		site.sync(t)
		delete(change, "node")
		change["action"], change["expected"] = "promote", 1
		site.management(t, "PUT", "/api/v1/swarm", change, 200)
		site.sync(t)
		check(site, card.Services)
	})
}
