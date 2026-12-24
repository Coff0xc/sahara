package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestScenarioDeploymentDesiredAndAuthenticatedAppliedReport(t *testing.T) {
	f := newControlFixture(t)
	base := "/api/v1/scenarios/atlas/nodes/edge-01/deployment"
	assignment := map[string]any{"revision": 1, "sha256": strings.Repeat("a", 64), "expected_version": 0}
	if response := f.request(t, http.MethodPut, base, "", assignment); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated admin assignment: %d %s", response.Code, response.Body.String())
	}
	if response := f.request(t, http.MethodPut, base, f.node, assignment); response.Code != http.StatusUnauthorized {
		t.Fatalf("node assigned desired state: %d %s", response.Code, response.Body.String())
	}
	created := f.request(t, http.MethodPut, base, f.admin, assignment)
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), `"desired_revision":1`) || !strings.Contains(created.Body.String(), `"verified":false`) {
		t.Fatalf("desired assignment: %d %s", created.Code, created.Body.String())
	}
	missingCAS := f.request(t, http.MethodPut, base, f.admin, map[string]any{"revision": 2, "sha256": strings.Repeat("c", 64)})
	if missingCAS.Code != http.StatusUnprocessableEntity {
		t.Fatalf("assignment without CAS version accepted: %d %s", missingCAS.Code, missingCAS.Body.String())
	}
	for _, stale := range []map[string]any{
		{"revision": 1, "sha256": strings.Repeat("a", 64), "expected_version": 0},
		{"revision": 0, "sha256": strings.Repeat("b", 64), "expected_version": 1},
		{"revision": 2, "sha256": "bad", "expected_version": 1},
	} {
		response := f.request(t, http.MethodPut, base, f.admin, stale)
		want := http.StatusConflict
		if stale["revision"] == 0 || stale["sha256"] == "bad" {
			want = http.StatusUnprocessableEntity
		}
		if response.Code != want {
			t.Fatalf("invalid/stale desired assignment: %d %s want=%d", response.Code, response.Body.String(), want)
		}
	}

	reportURL := "/internal/v1/scenario/report"
	report := map[string]any{"scenario_id": "atlas", "revision": 1, "sha256": strings.Repeat("a", 64)}
	if response := f.request(t, http.MethodPost, reportURL, "", report); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated node report: %d %s", response.Code, response.Body.String())
	}
	if response := f.request(t, http.MethodPost, reportURL, f.admin, report); response.Code != http.StatusUnauthorized {
		t.Fatalf("admin token accepted as node: %d %s", response.Code, response.Body.String())
	}
	spoofed := map[string]any{"scenario_id": "atlas", "node_id": "edge-02", "revision": 1, "sha256": strings.Repeat("a", 64)}
	if response := f.request(t, http.MethodPost, reportURL, f.node, spoofed); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("node ID spoof field was accepted: %d %s", response.Code, response.Body.String())
	}

	wrong := map[string]any{"scenario_id": "atlas", "revision": 1, "sha256": strings.Repeat("b", 64)}
	if response := f.request(t, http.MethodPost, reportURL, f.node, wrong); response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"applied":true`) {
		t.Fatalf("wrong digest marked applied: %d %s", response.Code, response.Body.String())
	}
	matched := f.request(t, http.MethodPost, reportURL, f.node, report)
	if matched.Code != http.StatusOK || !strings.Contains(matched.Body.String(), `"applied":true`) || !strings.Contains(matched.Body.String(), `"verified":false`) {
		t.Fatalf("matching authenticated report: %d %s", matched.Code, matched.Body.String())
	}
	var first struct {
		Assignment struct {
			AppliedAt float64 `json:"applied_at"`
			Verified  bool    `json:"verified"`
		} `json:"assignment"`
	}
	if err := json.Unmarshal(matched.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Assignment.AppliedAt <= 0 || first.Assignment.Verified {
		t.Fatalf("report evidence overstated: %+v", first.Assignment)
	}
	replay := f.request(t, http.MethodPost, reportURL, f.node, report)
	var replayed struct {
		Assignment struct {
			AppliedAt float64 `json:"applied_at"`
			NodeID    string  `json:"node_id"`
		} `json:"assignment"`
	}
	if replay.Code != http.StatusOK || json.Unmarshal(replay.Body.Bytes(), &replayed) != nil || replayed.Assignment.AppliedAt != first.Assignment.AppliedAt || replayed.Assignment.NodeID != "edge-01" {
		t.Fatalf("idempotent report replay: %d %s", replay.Code, replay.Body.String())
	}
	listing := f.request(t, http.MethodGet, "/api/v1/scenario-deployments?scenario_id=atlas", f.admin, nil)
	if listing.Code != http.StatusOK || !strings.Contains(listing.Body.String(), `"applied":true`) || !strings.Contains(listing.Body.String(), `"verification_available":false`) {
		t.Fatalf("admin deployment status: %d %s", listing.Code, listing.Body.String())
	}
	if response := f.request(t, http.MethodGet, "/api/v1/scenario-deployments", f.node, nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("node read admin deployment state: %d %s", response.Code, response.Body.String())
	}

	// A same-revision hash mismatch never counts as applied. A matching replay
	// remains idempotent and restores the reported applied state.
	wrongSameRevision := map[string]any{"scenario_id": "atlas", "revision": 1, "sha256": strings.Repeat("b", 64)}
	wrongSame := f.request(t, http.MethodPost, reportURL, f.node, wrongSameRevision)
	if wrongSame.Code != http.StatusConflict {
		t.Fatalf("delayed same-revision digest changed current report: %d %s", wrongSame.Code, wrongSame.Body.String())
	}
	if response := f.request(t, http.MethodPost, reportURL, f.node, report); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"applied":true`) {
		t.Fatalf("matching report did not recover: %d %s", response.Code, response.Body.String())
	}

	updated := map[string]any{"revision": 2, "sha256": strings.Repeat("c", 64), "expected_version": 1}
	if response := f.request(t, http.MethodPut, base, f.admin, updated); response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"applied":true`) {
		t.Fatalf("new desired revision retained old applied state: %d %s", response.Code, response.Body.String())
	}
	current := map[string]any{"scenario_id": "atlas", "revision": 2, "sha256": strings.Repeat("c", 64)}
	if response := f.request(t, http.MethodPost, reportURL, f.node, current); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"applied":true`) {
		t.Fatalf("new desired revision was not applied: %d %s", response.Code, response.Body.String())
	}
	oldReport := map[string]any{"scenario_id": "atlas", "revision": 1, "sha256": strings.Repeat("a", 64)}
	if response := f.request(t, http.MethodPost, reportURL, f.node, oldReport); response.Code != http.StatusConflict {
		t.Fatalf("delayed older report regressed current state: %d %s", response.Code, response.Body.String())
	}
	listing = f.request(t, http.MethodGet, "/api/v1/scenario-deployments?scenario_id=atlas", f.admin, nil)
	if listing.Code != http.StatusOK || !strings.Contains(listing.Body.String(), `"reported_revision":2`) || !strings.Contains(listing.Body.String(), `"applied_revision":2`) || !strings.Contains(listing.Body.String(), `"applied":true`) {
		t.Fatalf("stale report changed current admin state: %d %s", listing.Code, listing.Body.String())
	}
	wrongCurrent := map[string]any{"scenario_id": "atlas", "revision": 2, "sha256": strings.Repeat("b", 64)}
	if response := f.request(t, http.MethodPost, reportURL, f.node, wrongCurrent); response.Code != http.StatusConflict {
		t.Fatalf("delayed digest at current revision changed applied state: %d %s", response.Code, response.Body.String())
	}
}

func TestScenarioDeploymentRevokeAndCleanupLifecycle(t *testing.T) {
	f := newControlFixture(t)
	base := "/api/v1/scenarios/atlas/nodes/edge-01"
	digest := strings.Repeat("a", 64)
	created := f.request(t, http.MethodPut, base+"/deployment", f.admin, map[string]any{"revision": 1, "sha256": digest, "expected_version": 0})
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), `"state":"active"`) {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	revoked := f.request(t, http.MethodPost, base+"/revoke", f.admin, map[string]any{"expected_version": 1})
	if revoked.Code != http.StatusOK || !strings.Contains(revoked.Body.String(), `"state":"revoked"`) {
		t.Fatalf("revoke: %d %s", revoked.Code, revoked.Body.String())
	}
	report := map[string]any{"scenario_id": "atlas", "revision": 1, "sha256": digest}
	blocked := f.request(t, http.MethodPost, "/internal/v1/scenario/report", f.node, report)
	if blocked.Code != http.StatusConflict || !strings.Contains(blocked.Body.String(), "scenario_assignment_revoked") {
		t.Fatalf("revoked report: %d %s", blocked.Code, blocked.Body.String())
	}
	requested := f.request(t, http.MethodPost, base+"/cleanup", f.admin, map[string]any{"expected_version": 2})
	if requested.Code != http.StatusOK || !strings.Contains(requested.Body.String(), `"state":"cleanup_requested"`) {
		t.Fatalf("cleanup request: %d %s", requested.Code, requested.Body.String())
	}
	falseCleanup := f.request(t, http.MethodPost, "/internal/v1/scenario/cleanup-report", f.node, map[string]any{"scenario_id": "atlas", "revision": 1, "removed": false})
	if falseCleanup.Code != http.StatusConflict {
		t.Fatalf("false cleanup report: %d %s", falseCleanup.Code, falseCleanup.Body.String())
	}
	confirmed := f.request(t, http.MethodPost, "/internal/v1/scenario/cleanup-report", f.node, map[string]any{"scenario_id": "atlas", "revision": 1, "removed": true})
	if confirmed.Code != http.StatusOK || !strings.Contains(confirmed.Body.String(), `"state":"cleaned"`) || !strings.Contains(confirmed.Body.String(), `"cleanup":true`) {
		t.Fatalf("cleanup report: %d %s", confirmed.Code, confirmed.Body.String())
	}
	listing := f.request(t, http.MethodGet, "/api/v1/scenario-deployments?scenario_id=atlas", f.admin, nil)
	if listing.Code != http.StatusOK || !strings.Contains(listing.Body.String(), `"state":"cleaned"`) {
		t.Fatalf("cleaned listing: %d %s", listing.Code, listing.Body.String())
	}
	updated := f.request(t, http.MethodPut, base+"/deployment", f.admin, map[string]any{"revision": 2, "sha256": strings.Repeat("b", 64), "expected_version": 4})
	if updated.Code != http.StatusOK || !strings.Contains(updated.Body.String(), `"state":"active"`) {
		t.Fatalf("reassign after cleanup: %d %s", updated.Code, updated.Body.String())
	}
}
