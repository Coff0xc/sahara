package control

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestArtifactBindingReadinessAndWithdrawal(t *testing.T) {
	f, v, b, digest := reviewTemplateFixture(t, "artifact-search")
	v.WorkflowBuild = Version
	v.SetListening(true)
	ctx := t.Context()
	const path = "/api/v1/swarm"
	card := swarmCard{Node: "edge-01", Generation: 1, RequireArtifact: true, Services: []string{"git", "ci", "registry"}}
	change := swarmChange{Action: "trial", Node: card.Node, Cards: []swarmCard{card}, Confirm: true}
	if res := f.request(t, "PUT", path, f.admin, change); res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
	sync := func() {
		t.Helper()
		if err := v.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	visit := func(id string) *httptest.ResponseRecorder {
		s, _ := swarm.Lookup(id)
		out := httptest.NewRecorder()
		v.Handler().ServeHTTP(out, httptest.NewRequest("GET", s.Path, nil))
		return out
	}
	var build string
	var version int
	for _, id := range card.Services {
		out := visit(id)
		var result struct {
			Resource, Build, Status, Project, Manifest, Result string
			Revision, Edition                                  int
			Effective                                          time.Time `json:"effective_at"`
		}
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &result) != nil ||
			result.Resource != id || result.Edition < 1 || result.Revision < 1 || result.Build == "" ||
			result.Effective.IsZero() || out.Header().Get("Cache-Control") != "no-store" ||
			strings.Contains(out.Body.String(), digest) || strings.Contains(out.Body.String(), "snapshot") {
			t.Fatalf("%s %d: %s", id, out.Code, out.Body)
		}
		if build == "" {
			build, version = result.Build, result.Revision
		}
		ready := result.Status == "approved" || result.Status == "reapproved"
		if build != result.Build || version != result.Revision ||
			(id == "git") != (result.Project != "") || (id == "ci") != (result.Result != "") ||
			(id == "registry" && ready) != (result.Manifest != "") {
			t.Fatalf("inconsistent release: %s", out.Body)
		}
	}
	getStatus := func(want bool) swarm.Report {
		t.Helper()
		sync()
		r := f.request(t, "GET", path+"?light=1", f.admin, nil)
		var status struct {
			Ready   map[string]bool
			Reports map[string]swarm.Report
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &status) != nil || status.Ready[card.Node] != want {
			t.Fatalf("wrong readiness: %s", r.Body)
		}
		return status.Reports[card.Node]
	}
	report := getStatus(true)
	if !report.Valid() || report.Artifact == nil || report.Artifact.Bundle != digest {
		t.Fatalf("missing self-test: %+v", report)
	}
	m := &f.server.swarm
	promote := swarmChange{Expected: 1, Action: "promote", Confirm: true, Cards: change.Cards}
	if old := m.exchange(card.Node, 2, nil); len(old.Services) != 0 || old.RequireArtifact {
		t.Fatal("another generation got this deployment")
	}
	report.Artifact.Digest = strings.Repeat("f", 64)
	m.exchange(card.Node, 1, &report)
	if r := f.request(t, "PUT", path, f.admin, promote); r.Code != 409 {
		t.Fatal("promotion despite inconsistent artifact digest", r.Code)
	}
	getStatus(true)
	if r := f.request(t, "PUT", path, f.admin, promote); r.Code != 200 {
		t.Fatal("promotion failed", r.Code, r.Body)
	}
	sync()
	if _, err := f.server.Store.RevokeScenarioAssignment(ctx, b.Spec.ID, card.Node, 1); err != nil {
		t.Fatal(err)
	}
	for _, id := range card.Services {
		if w := visit(id); w.Code != 404 || strings.Contains(w.Body.String(), "snapshot") {
			t.Fatalf("revoked %s: %d %s", id, w.Code, w.Body)
		}
	}
	getStatus(false)
}

func TestArtifactBindingRequiresEligibleBundle(t *testing.T) {
	f := newControlFixture(t)
	v := registeredRuntime(t, f, "http")
	card := swarmCard{Node: "edge-01", Generation: 1, RequireArtifact: true, Services: []string{"git"}}
	if err := f.server.commitSwarm(t.Context(), swarmChange{Action: "trial", Node: card.Node, Cards: []swarmCard{card}}); err != nil {
		t.Fatal(err)
	}
	if err := v.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	service, _ := swarm.Lookup("git")
	v.Handler().ServeHTTP(w, httptest.NewRequest("GET", service.Path, nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "snapshot") {
		t.Fatalf("unbound artifact fell back: %d %s", w.Code, w.Body)
	}
	card.Services = []string{"erp"}
	if validCards([]swarmCard{card}) {
		t.Fatal("unrelated artifact binding")
	}
	card.Services = append(card.Services, "git")
	card.RequirePurchase = true
	if validCards([]swarmCard{card}) {
		t.Fatal("two dynamic bundles on one node")
	}
}
