package scenario

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestReviewProjectionHistoryAndAccess(t *testing.T) {
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-artifact-search.json")
	if err != nil {
		t.Fatal(err)
	}
	var input job.EnterpriseInput
	if err = json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile("../../docs/scenarios/enterprise-inventory-r1.json")
	if err != nil {
		t.Fatal(err)
	}
	var inventory world.Input
	if err = json.Unmarshal(raw, &inventory); err != nil {
		t.Fatal(err)
	}
	input.Rolling = true
	input.ScheduleDays = 1
	input.PlacementUntil = time.Date(2027, 4, 14, 14, 0, 0, 0, time.UTC)
	spec, err := SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	approved, _, err := PrepareInventory(spec, inventory, "northwind")
	if err != nil {
		t.Fatal(err)
	}
	e := approved.Workflow.Enterprise
	if p := ProjectReview(e, e.Events[0].At); p == nil || p.Current.Status != "pending" || len(p.Previous) != 0 {
		t.Fatal("pre-publication state")
	}
	asOf := time.Date(2027, 3, 18, 16, 0, 0, 0, time.UTC)
	p := ProjectReview(e, asOf)
	if p == nil || !p.Valid() || len(p.Previous) != ReviewHistoryLimit {
		t.Fatal("rolling projection")
	}
	at := asOf
	for _, r := range append([]ReviewRevision{p.Current}, p.Previous...) {
		http, n := e.ProjectAt("http", at)
		mcp, m := e.ProjectAt("mcp", at)
		if n != r.Revision || m != n || http.Status != r.Status || http.Edition != r.Edition || http.ContentSHA256 != mcp.ContentSHA256 || !http.EffectiveAt.Equal(*r.Effective) {
			t.Fatal("historical state")
		}
		at = r.Effective.Add(-time.Nanosecond)
	}
	if ProjectReview(e, e.HistoryEnd) != nil {
		t.Fatal("expired projection")
	}
	for _, permissions := range [][]string{{"read_metadata"}, {"preview_object"}} {
		inventory.Roles[0].Permissions = permissions
		restricted, _, err := PrepareInventory(spec, inventory, "northwind")
		if err != nil {
			t.Fatal(err)
		}
		if ProjectReview(restricted.Workflow.Enterprise, asOf) != nil {
			t.Fatal("disclosed restricted projection")
		}
	}
}
