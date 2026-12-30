package control

import (
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/world"
)

const impactPath = "/api/v1/scenario-workflow-preview"

func impactRequest(t *testing.T, f *controlFixture, who string, q store.ScenarioComparison, status int) store.ScenarioImpact {
	t.Helper()
	response := f.request(t, "POST", impactPath, who, map[string]any{"comparison": q})
	if response.Code != status {
		t.Fatalf("comparison returned %d, expected %d", response.Code, status)
	}
	var out store.ScenarioImpact
	if status == 200 {
		if response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &out) != nil ||
			out.ObservedAt.IsZero() || out.VerificationAvailable || out.ScenarioID != q.ScenarioID || out.After.Revision != q.To || out.Changed == nil {
			t.Fatal("invalid impact envelope")
		}
		for _, forbidden := range []string{"asset-orders", "inspection-register", "shift-review", "never-render", "operator_name", "project_name", "object_id", "credentials", "synthetic replica review", "Edge fixture", "sk-sahara-", "\"events\":"} {
			if strings.Contains(response.Body.String(), forbidden) {
				t.Fatal("unexpected raw or private fields in impact")
			}
		}
	}
	return out
}

func impactPair(t *testing.T, f *controlFixture) (store.WorkflowRelease, store.WorkflowRelease) {
	t.Helper()
	// Use a future shift so real clock transitions cannot race the assertions.
	base, err := (syntheticScenarioTemplate{Name: "device-handoff", Site: "workshop", Language: "zh-CN", Revision: 1, Seed: 12, StartDate: time.Now().UTC().AddDate(0, 0, 14).Format(time.DateOnly)}).synthesize()
	if err != nil {
		t.Fatal(err)
	}
	var inventory world.Input
	b, err := os.ReadFile("../../docs/scenarios/enterprise-device-inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &inventory); err != nil {
		t.Fatal(err)
	}
	first, _, err := scenario.PrepareInventory(base, inventory, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	inventory.Revision++
	inventory.Roles[1].Permissions = []string{"read_metadata"}
	second, _, err := scenario.PrepareInventory(first, inventory, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	a, err := f.server.Store.PublishWorkflow(t.Context(), first, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	z, err := f.server.Store.PublishWorkflow(t.Context(), second, strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	return a, z
}

func TestScenarioImpactReviewedRollback(t *testing.T) {
	f := newControlFixture(t)
	publisher := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Publisher))
	other := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	a, b := impactPair(t, f)
	request := store.ScenarioComparison{ScenarioID: a.ScenarioID, From: a.Revision, To: b.Revision}
	impactRequest(t, f, other, request, 403)
	impactRequest(t, f, f.node, request, 401)
	result := impactRequest(t, f, publisher, request, 200)
	if result.Before == nil || result.Footprint == nil || result.Footprint.Total != 0 || result.PreviewSHA256 != "" || result.Node != nil ||
		result.Before.Kind != job.DeviceOrderKind || result.After.Permission != "preview_only" || !result.After.HTTPToSSH || !result.After.SSHToMCP ||
		result.Before.Calendar == nil || result.Before.Calendar.SnapshotMinutes != 5 || result.After.Calendar == nil || result.After.Calendar.State != "pending" ||
		result.Before.Access == nil || result.Before.Access.DeviceGrant == nil || !*result.Before.Access.DeviceGrant ||
		result.After.Access == nil || result.After.Access.DeviceGrant == nil || *result.After.Access.DeviceGrant || result.After.Access.Receipt ||
		!result.After.Access.Preview || !result.After.Access.Metadata || !result.After.Access.Snapshot || !result.After.Access.Upstream ||
		result.After.Access.Roles != 3 || result.After.Access.Binding != "bound" || !slices.Contains(result.Changed, "access") || !slices.Contains(result.Changed, "inventory") ||
		result.InventoryRelationship != "direct" || result.InventoryChanges["permission_revoked"] != 1 || len(result.InventoryChanges) != 1 {
		t.Fatal("authorization, window or dependency impact is incomplete")
	}
	const node = "edge-01"
	api := "/api/v1/scenarios/" + a.ScenarioID + "/nodes/" + node + "/deployment"
	commit := func(q store.ScenarioComparison, digest any, status int) {
		t.Helper()
		body := map[string]any{"expected_version": *q.ExpectedVersion, "revision": q.To, "sha256": q.Bundle, "rollback": q.Rollback, "preview_sha256": digest}
		if r := f.request(t, "PUT", api, publisher, body); r.Code != status {
			t.Fatalf("commit got %d, expected %d", r.Code, status)
		}
	}
	preview := func(target store.WorkflowRelease, version int, rollback bool) store.ScenarioComparison {
		return store.ScenarioComparison{ScenarioID: a.ScenarioID, NodeID: node, To: target.Revision, Bundle: target.BundleSHA256, ExpectedVersion: &version, Rollback: rollback}
	}
	first := preview(b, 0, false)
	initial := impactRequest(t, f, publisher, first, 200)
	if initial.Before != nil || initial.Node == nil || initial.Node.Confirmation != "unassigned" || initial.Footprint != nil ||
		initial.Action != "assign" || len(initial.PreviewSHA256) != 64 || initial.Node.RegistrationVersion != 1 {
		t.Fatal("first assignment has an invalid baseline")
	}
	if items, err := f.server.Store.ScenarioAssignments(t.Context(), a.ScenarioID); err != nil || len(items) != 0 {
		t.Fatal("preview changed assignments")
	}
	for _, bad := range []any{nil, "", true, strings.Repeat("C", 64)} {
		commit(first, bad, 422)
	}
	commit(first, strings.Repeat("0", 64), 409)
	commit(first, initial.PreviewSHA256, 200)
	commit(first, initial.PreviewSHA256, 409)
	impactRequest(t, f, publisher, preview(a, 1, false), 409)
	q := preview(a, 1, true)
	review := impactRequest(t, f, publisher, q, 200)
	if review.Action != "rollback" || review.Before == nil || review.Before.Bundle != b.BundleSHA256 || review.Node == nil || review.Node.Confirmation != "waiting" ||
		review.InventoryRelationship != "reverse" || review.InventoryChanges["permission_granted"] != 1 || len(review.InventoryChanges) != 1 {
		t.Fatal("wrong rollback baseline")
	}
	report := func() {
		t.Helper()
		r := f.request(t, "POST", "/internal/v1/scenario/report", f.node, map[string]any{"scenario_id": b.ScenarioID, "revision": b.Revision, "sha256": b.BundleSHA256, "workflow_sha256": b.WorkflowSHA256})
		if r.Code != 200 {
			t.Fatalf("local report got %d", r.Code)
		}
	}
	report()
	// Same assignment generation, changed report. Never apply the old preview.
	commit(q, review.PreviewSHA256, 409)
	matching := impactRequest(t, f, publisher, q, 200)
	if matching.Node.Confirmation != "matched" || matching.Node.Version != 1 || matching.PreviewSHA256 == review.PreviewSHA256 {
		t.Fatal("report did not invalidate review")
	}
	report()
	same := impactRequest(t, f, publisher, q, 200)
	if same.PreviewSHA256 != matching.PreviewSHA256 {
		t.Fatal("identical reports spuriously invalidated a review")
	}
	if _, err := f.server.Registry.Credential(t.Context(), node, 1, true); err != nil {
		t.Fatal(err)
	}
	commit(q, matching.PreviewSHA256, 409)
	final := impactRequest(t, f, publisher, q, 200)
	if final.PreviewSHA256 == matching.PreviewSHA256 || final.Node.RegistrationVersion != 2 {
		t.Fatal("current registration not bound")
	}
	if final.Node.Confirmation != "unknown" || final.Node.Reported != b.Revision || final.Node.ReportedAt <= 0 {
		t.Fatalf("old report cannot confirm current registration: confirmation=%s reported=%d registration=%d", final.Node.Confirmation, final.Node.Reported, final.Node.RegistrationVersion)
	}
	footprint := impactRequest(t, f, publisher, request, 200).Footprint
	if footprint == nil || footprint.Total != 1 || footprint.Active != 1 || footprint.Matched != 0 || footprint.Unknown != 1 {
		t.Fatalf("old report counted as current match: %+v", footprint)
	}
	commit(q, final.PreviewSHA256, 200)
	commit(q, final.PreviewSHA256, 409)
	items, err := f.server.Store.ScenarioAssignments(t.Context(), a.ScenarioID)
	if err != nil || len(items) != 1 || items[0].Version != 2 || items[0].DesiredRevision != a.Revision || items[0].Applied || items[0].ReportedRevision != 0 {
		t.Fatal("rollback did not reset reports")
	}
	entries, err := f.server.Store.AuditEntries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	writes, reviewed := 0, false
	for _, entry := range entries {
		if entry["action"] == "scenario_desired_assigned" {
			writes++
			if strings.Contains(entry["detail"].(string), final.PreviewSHA256) {
				reviewed = true
			}
		}
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok || writes != 2 || !reviewed {
		t.Fatal("reviewed assignment audit incomplete")
	}
}

func TestScenarioImpactNodeFootprint(t *testing.T) {
	f := newControlFixture(t)
	a, b := impactPair(t, f)
	ctx := t.Context()
	s := f.server.Store
	for i, id := range []string{"edge-01", "edge-02", "edge-03", "edge-04", "edge-05", "edge-06"} {
		if i != 0 {
			if _, err := f.server.Registry.Create(ctx, nodes.CreateInput{ID: id, Label: "never-render", ControlURL: "http://127.0.0.1:9000"}); err != nil {
				t.Fatal(err)
			}
		}
		desired := a
		if i == 1 {
			desired = b
		}
		if _, err := s.AssignScenarioDesired(ctx, a.ScenarioID, id, desired.Revision, desired.BundleSHA256, 0); err != nil {
			t.Fatal(err)
		}
		switch id {
		case "edge-01", "edge-02", "edge-04", "edge-06":
			if _, err := s.ReportScenarioWorkflowLoaded(ctx, a.ScenarioID, id, a.Revision, a.BundleSHA256, a.WorkflowSHA256); err != nil {
				t.Fatal(err)
			}
		case "edge-05":
			if _, err := s.RevokeScenarioAssignment(ctx, a.ScenarioID, id, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A historical row lacking an observation time must not count as a match.
	err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE scenario_assignments SET reported_at=0 WHERE node_id='edge-04'")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Registry.Credential(ctx, "edge-06", 1, false); err != nil {
		t.Fatal(err)
	}
	q := store.ScenarioComparison{ScenarioID: a.ScenarioID, From: a.Revision, To: b.Revision, Limit: 2}
	var confirmations []string
	for offset := 0; offset <= 6; offset += 2 {
		q.Offset = offset
		page := impactRequest(t, f, f.admin, q, 200).Footprint
		if page == nil || page.Total != 6 || page.Active != 4 || page.From != 3 || page.To != 1 || page.Matched != 1 || page.Waiting != 1 || page.Mismatched != 1 ||
			page.Unknown != 1 || page.Unregistered != 1 || page.Offset != offset || page.Limit != 2 || len(page.Items) != min(6-offset, 2) {
			t.Fatal("wrong impact denominator or page")
		}
		for _, v := range page.Items {
			confirmations = append(confirmations, v.Confirmation)
		}
	}
	if !slices.Equal(confirmations, []string{"matched", "mismatched", "waiting", "unknown", "inactive", "unregistered"}) {
		t.Fatal(confirmations)
	}
	version := 1
	impactRequest(t, f, f.admin, store.ScenarioComparison{ScenarioID: a.ScenarioID, NodeID: "edge-06", ExpectedVersion: &version, To: b.Revision, Bundle: b.BundleSHA256}, 404)
	// Inject damage only into the isolated test database. The read must fail
	// closed instead of returning a profile backed by a different definition.
	err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE scenario_workflow_releases SET definition='{}' WHERE revision=?", b.Revision)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	impactRequest(t, f, f.admin, q, 409)
}

func TestScenarioImpactLegacyAndInvalidRequests(t *testing.T) {
	f := newControlFixture(t)
	raw, err := os.ReadFile("../../docs/scenarios/artifact-search.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := scenario.DecodeSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Store.PublishWorkflow(t.Context(), spec, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	next := spec.Clone()
	next.Revision++
	next.Workflow.ObjectKind = "review"
	next.Workflow.ObjectName = "never-render"
	if _, err := f.server.Store.PublishWorkflow(t.Context(), next, strings.Repeat("d", 64)); err != nil {
		t.Fatal(err)
	}
	q := store.ScenarioComparison{ScenarioID: spec.ID, From: spec.Revision, To: next.Revision}
	out := impactRequest(t, f, f.admin, q, 200)
	if out.Before == nil || out.Before.Calendar != nil || out.Before.Access != nil || out.After.Calendar != nil || out.After.Access != nil ||
		!slices.Contains(out.Changed, "object") || out.After.Kind != "review" {
		t.Fatal("legacy release gained invented calendar or permissions")
	}
	if r := f.request(t, "POST", impactPath, f.admin, map[string]any{"spec": spec, "comparison": q}); r.Code != 422 {
		t.Fatal("mixed request")
	}
	v := 0
	for _, bad := range []store.ScenarioComparison{
		{ScenarioID: spec.ID, To: 1}, {ScenarioID: spec.ID, From: 1, To: 2, Limit: 101}, {ScenarioID: spec.ID, From: 1, To: 2, Offset: -1},
		{ScenarioID: spec.ID, From: 1, To: 2, Rollback: true}, {ScenarioID: spec.ID, From: 1, To: 2, ExpectedVersion: &v},
		{ScenarioID: spec.ID, From: 1, To: 2, NodeID: "edge-01", ExpectedVersion: &v, Bundle: strings.Repeat("d", 64)},
		{ScenarioID: spec.ID, To: 2, NodeID: "edge-01", ExpectedVersion: &v, Bundle: "not-a-digest"},
		{ScenarioID: spec.ID, To: 2, NodeID: "edge-01", ExpectedVersion: &v, Bundle: strings.Repeat("d", 64), Limit: 1},
	} {
		impactRequest(t, f, f.admin, bad, 422)
	}
	impactRequest(t, f, f.admin, store.ScenarioComparison{ScenarioID: spec.ID, From: 1, To: 5}, 404)
	standalone := store.ScenarioComparison{ScenarioID: "offline", NodeID: "edge-01", To: 1, Bundle: strings.Repeat("d", 64), ExpectedVersion: &v}
	impactRequest(t, f, f.admin, standalone, 409)
	standalone.Standalone = true
	result := impactRequest(t, f, f.admin, standalone, 200)
	if result.After.Published || result.After.Workflow != "" || result.After.Access != nil || result.After.Calendar != nil {
		t.Fatal("standalone bundle gained a workflow")
	}
	body := map[string]any{"revision": 1, "sha256": standalone.Bundle, "expected_version": 0, "standalone": true, "preview_sha256": result.PreviewSHA256}
	if r := f.request(t, "PUT", "/api/v1/scenarios/offline/nodes/edge-01/deployment", f.admin, body); r.Code != 200 {
		t.Fatalf("standalone got %d", r.Code)
	}
	// No new field at all preserves the prior endpoint's contract.
	if r := f.request(t, "PUT", "/api/v1/scenarios/"+spec.ID+"/nodes/edge-01/deployment", f.admin, map[string]any{"revision": 1, "sha256": strings.Repeat("c", 64), "expected_version": 0}); r.Code != 200 {
		t.Fatalf("legacy got %d", r.Code)
	}
	standalone.ScenarioID = spec.ID
	*standalone.ExpectedVersion = 1
	standalone.To = 3
	impactRequest(t, f, f.admin, standalone, 409)
}
