package control

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestScenarioWorkflowCatalogHistoryIntegrity(t *testing.T) {
	const catalog = "/api/v1/scenario-workflow-releases"
	for _, fault := range []string{"definition", "metadata", "missing", "audit"} {
		t.Run(fault, func(t *testing.T) {
			f := newControlFixture(t)
			publisher := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Publisher))
			preview := f.request(t, "POST", "/api/v1/scenario-workflow-preview", publisher, map[string]any{
				"template": syntheticScenarioTemplate{Name: "artifact-search", Site: "history-test", Language: "zh-CN", Revision: 1,
					Seed: 1, StartDate: time.Now().UTC().Format(time.DateOnly)},
			})
			var generated struct {
				ID         string          `json:"scenario_id"`
				Workflow   string          `json:"workflow_sha256"`
				SpecDigest string          `json:"spec_sha256"`
				Spec       json.RawMessage `json:"spec"`
			}
			if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &generated) != nil || generated.ID == "" {
				t.Fatal("existing template preview failed", preview.Code)
			}
			bundle := strings.Repeat("a", 64)
			publish := func(digest string) int {
				t.Helper()
				res := f.request(t, "POST", catalog, publisher, map[string]any{"spec": generated.Spec,
					"bundle_sha256": digest, "spec_sha256": generated.SpecDigest})
				return res.Code
			}
			initial := publish(bundle)
			if initial != 200 {
				t.Fatalf("normal registration failed: status=%d", initial)
			}
			retry := publish(bundle)
			if retry != 200 {
				t.Fatalf("exact registration retry failed: status=%d", retry)
			}
			query := catalog + "?scenario_id=" + generated.ID + "&revision=1"
			checkOriginal := func() {
				t.Helper()
				res := f.request(t, "GET", query, publisher, nil)
				var page store.WorkflowCatalog
				if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &page) != nil || page.Total != 1 || len(page.Items) != 1 ||
					page.Items[0].BundleSHA256 != bundle || page.Items[0].WorkflowSHA256 != generated.Workflow || strings.Contains(res.Body.String(), `"workflow":`) {
					t.Fatal("original history not independently readable")
				}
			}
			checkOriginal()
			var originalDefinition, originalAudit string
			if err := f.server.Store.DB.QueryRow(`SELECT definition FROM scenario_workflow_releases WHERE scenario_id=? AND revision=1`, generated.ID).Scan(&originalDefinition); err != nil {
				t.Fatal(err)
			}
			if err := f.server.Store.DB.QueryRow(`SELECT detail FROM audit WHERE action='scenario_workflow_published'`).Scan(&originalAudit); err != nil {
				t.Fatal(err)
			}
			// Corrupt only this disposable local database, after the real
			// authorized registration and signed audit receipt have committed.
			var mutation string
			var args []any
			changedBundle := strings.Repeat("b", 64)
			switch fault {
			case "definition":
				mutation = `UPDATE scenario_workflow_releases SET definition='{}' WHERE scenario_id=? AND revision=1`
				args = []any{generated.ID}
			case "metadata":
				mutation = `UPDATE scenario_workflow_releases SET bundle_sha256=? WHERE scenario_id=? AND revision=1`
				args = []any{changedBundle, generated.ID}
			case "missing":
				mutation = `DELETE FROM scenario_workflow_releases WHERE scenario_id=? AND revision=1`
				args = []any{generated.ID}
			case "audit":
				mutation = `UPDATE audit SET detail='{}' WHERE action='scenario_workflow_published'`
			}
			if _, err := f.server.Store.DB.Exec(mutation, args...); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{query, catalog + "?limit=1"} {
				if res := f.request(t, "GET", path, publisher, nil); res.Code < 500 || strings.Contains(res.Body.String(), generated.Workflow) {
					t.Errorf("damaged history returned as available: status=%d", res.Code)
				}
			}
			retryDigest := bundle
			if fault == "metadata" || fault == "missing" {
				retryDigest = changedBundle
			}
			if code := publish(retryDigest); code < 500 {
				t.Errorf("registration accepted or ordinarily conflicted against invalid history: status=%d", code)
			}
			var registrations int
			if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='scenario_workflow_published'`).Scan(&registrations); err != nil || registrations != 1 {
				t.Fatalf("invalid history created a second registration: count=%d err=%v", registrations, err)
			}
			// Restore the exact original, locally retained row or receipt for
			// this fixture; it must resume normal history and exact retry.
			switch fault {
			case "definition", "metadata":
				mutation = `UPDATE scenario_workflow_releases SET definition=?,bundle_sha256=? WHERE scenario_id=? AND revision=1`
				args = []any{originalDefinition, bundle, generated.ID}
			case "missing":
				mutation = `INSERT INTO scenario_workflow_releases(scenario_id,revision,bundle_sha256,workflow_sha256,definition) VALUES(?,1,?,?,?)`
				args = []any{generated.ID, bundle, generated.Workflow, originalDefinition}
			case "audit":
				mutation = `UPDATE audit SET detail=? WHERE action='scenario_workflow_published'`
				args = []any{originalAudit}
			}
			if _, err := f.server.Store.DB.Exec(mutation, args...); err != nil {
				t.Fatal(err)
			}
			checkOriginal()
			if publish(bundle) != 200 || publish(changedBundle) != 409 {
				t.Fatal("restored history lost normal duplicate/conflict semantics")
			}
			if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
				t.Fatal("restored signed history cannot be verified", err)
			}
		})
	}
}
