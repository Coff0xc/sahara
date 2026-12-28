package control

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestScenarioInventoryReviewAndImport(t *testing.T) {
	f := newControlFixture(t)
	publisher := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Publisher))
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	const path = "/api/v1/scenario-workflow-preview"
	template := syntheticScenarioTemplate{Name: "artifact-search", Site: "northwind", Revision: 1, StartDate: time.Now().UTC().Format(time.DateOnly), Seed: 1, Language: "en"}
	base, err := template.synthesize()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-inventory-r1.json")
	if err != nil {
		t.Fatal(err)
	}
	envelope := map[string]any{"base": base, "input": json.RawMessage(raw)}
	body := map[string]any{"inventory": envelope}
	if r := f.request(t, "POST", path, analyst, body); r.Code != 403 {
		t.Fatal(r.Code)
	}
	r := f.request(t, "POST", path, publisher, body)
	var reviewed struct {
		Approval world.Frozen `json:"approval"`
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &reviewed) != nil || reviewed.Approval.ScenarioRevision != 2 || reviewed.Approval.Inventory.Workflow == nil {
		t.Fatal(r.Code, r.Body.String())
	}
	envelope["approve_sha256"] = strings.Repeat("0", 64)
	if r := f.request(t, "POST", path, publisher, body); r.Code != 409 {
		t.Fatal(r.Code)
	}
	envelope["approve_sha256"] = reviewed.Approval.SHA256
	r = f.request(t, "POST", path, publisher, body)
	var imported struct {
		Spec string `json:"spec"`
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &imported) != nil {
		t.Fatal(r.Code)
	}
	next, err := scenario.DecodeSpec([]byte(imported.Spec))
	if err != nil || next.Revision != 2 || next.Workflow.Enterprise.Inventory.SHA256 != reviewed.Approval.SHA256 {
		t.Fatal(err)
	}
	r = f.request(t, "POST", path, publisher, map[string]any{"spec": next})
	if r.Code != 200 || !strings.Contains(r.Body.String(), "inventory_access") || !strings.Contains(r.Body.String(), "business_calendar") || strings.Contains(r.Body.String(), "artifact-repository") {
		t.Fatal(r.Code, r.Body.String())
	}
}
