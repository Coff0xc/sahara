package control

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

func placementFixture(t *testing.T) (*controlFixture, enterprise.SitePolicy, string, string, placementAction) {
	t.Helper()
	f, p := policyFixture(t)
	for i, g := range p.Grants {
		if g.Role == operator.Approver {
			p.Grants[i].Permissions = append(g.Permissions, scopedPermission(reviewPlacementRoute))
		}
	}
	p.Grants = append(p.Grants, enterprise.SiteGrant{Operator: "test-publisher", Role: operator.Publisher, Level: "site", Revision: 1, Permissions: []enterprise.Permission{scopedPermission(publishPlacementRoute)}})
	installSitePolicy(t, f, p)
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	publisher := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Publisher))
	now := time.Now().UTC().Truncate(time.Second)
	request := enterprise.PlanRequest{Binding: p.Binding, Format: enterprise.PlanFormat, Source: "synthetic", Revision: 1,
		Profile: enterprise.SiteProfile{Revision: 1, Approval: "lab", From: now.Add(-time.Minute), Until: now.Add(20 * time.Minute), MinCPU: 1, MinFree: 1,
			Positions: []enterprise.PlanPosition{{Placement: enterprise.Placement{Zone: "office", Position: "lab-1", Approval: "lab-position", Services: []string{"wiki"}}, Node: "edge-01", Generation: 1, Slots: 3, Capabilities: []string{"wiki"}}}},
		Targets: []enterprise.PlanTarget{{Asset: "docs", Zone: "office", Service: "wiki"}}, Withdraw: []string{}}
	body := placementAction{Action: "preview", Request: &request}
	res := placementRequest(t, f, reviewer, true, body, 200)
	var preview enterprise.PlanPreview
	if err := json.Unmarshal(res.Body.Bytes(), &preview); err != nil || len(preview.PlanDigest) != 64 {
		t.Fatal(err, res.Body)
	}
	body.Action = "review"
	body.Digest = preview.PlanDigest
	body.Confirm = true
	return f, p, reviewer, publisher, body
}

func placementRequest(t *testing.T, f *controlFixture, token string, review bool, c placementAction, want int) *httptest.ResponseRecorder {
	t.Helper()
	path := "/api/v1/enterprise/releases"
	if review {
		path += "/review"
	}
	res := f.request(t, "POST", path, token, c)
	if res.Code != want {
		t.Fatalf("%s want %d got %d %s", c.Action, want, res.Code, res.Body)
	}
	return res
}

func reviewedTrial(t *testing.T, f *controlFixture, reviewer string, body placementAction) placementAction {
	t.Helper()
	var a store.PlacementReceipt
	if err := json.Unmarshal(placementRequest(t, f, reviewer, true, body, 201).Body.Bytes(), &a); err != nil || a.Stage != "review" || a.Canary != "edge-01" || a.ID == "" {
		t.Fatal(a, err)
	}
	body.Action = "trial"
	body.Review = a.ID
	return body
}

func TestEnterpriseReleaseReviewAndPromotion(t *testing.T) {
	f, _, reviewer, publisher, c := placementFixture(t)
	runtime := registeredRuntime(t, f, "http")
	runtime.WorkflowBuild = Version
	runtime.SetListening(true)
	placementRequest(t, f, publisher, true, c, 403)
	placementRequest(t, f, f.admin, true, c, 401)
	changed := c
	changed.Digest = strings.Repeat("a", 64)
	placementRequest(t, f, reviewer, true, changed, 409)
	trial := reviewedTrial(t, f, reviewer, c)
	competing := reviewedTrial(t, f, reviewer, c)
	placementRequest(t, f, reviewer, false, trial, 403)
	trial.Request.Profile.Revision++
	placementRequest(t, f, publisher, false, trial, 409)
	trial.Request.Profile.Revision--
	placementRequest(t, f, publisher, false, trial, 200)
	placementRequest(t, f, publisher, false, competing, 409)
	if err := f.server.loadSwarm(t.Context()); err != nil {
		t.Fatal(err)
	}
	placementRequest(t, f, publisher, false, trial, 200)
	if f.server.swarm.current.Revision != 1 || f.server.swarm.trial.Review != trial.Review {
		t.Fatal("trial replay")
	}
	if err := f.server.commitSwarm(t.Context(), swarmChange{Expected: 1, Action: "rollback", Cards: []swarmCard{}}); err != errSwarmConflict {
		t.Fatal("unguarded release", err)
	}
	promote := trial
	promote.Request = nil
	promote.Action = "promote"
	placementRequest(t, f, publisher, false, promote, 409)
	for range 2 {
		if err := runtime.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	saved := f.server.swarm.reports["edge-01"]
	stale := saved
	stale.At -= 30
	f.server.swarm.reports["edge-01"] = stale
	placementRequest(t, f, publisher, false, promote, 409)
	f.server.swarm.reports["edge-01"] = saved
	placementRequest(t, f, publisher, false, promote, 200)
	placementRequest(t, f, publisher, false, promote, 200)
	if f.server.swarm.trial != nil || f.server.swarm.current.Revision != 2 {
		t.Fatal("duplicate promotion")
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestEnterpriseReleaseRollbackAndDrift(t *testing.T) {
	f, p, reviewer, publisher, c := placementFixture(t)
	trial := reviewedTrial(t, f, reviewer, c)
	p.Revision++
	installSitePolicy(t, f, p)
	placementRequest(t, f, publisher, false, trial, 403)
	if f.server.swarm.current.Revision != 0 {
		t.Fatal("drift committed")
	}
	trial = reviewedTrial(t, f, reviewer, c)
	if _, err := f.server.Store.DB.Exec("CREATE TRIGGER reject_release BEFORE INSERT ON audit WHEN NEW.action='swarm_published' BEGIN SELECT RAISE(ABORT,'lab'); END"); err != nil {
		t.Fatal(err)
	}
	placementRequest(t, f, publisher, false, trial, 503)
	if a, err := f.server.Store.Placement(t.Context(), p.Binding, trial.Review); err != nil || a.Stage != "review" || a.Revision != 0 {
		t.Fatal(a, err)
	}
	if _, err := f.server.Store.DB.Exec("DROP TRIGGER reject_release"); err != nil {
		t.Fatal(err)
	}
	placementRequest(t, f, publisher, false, trial, 200)
	p.Revision++
	installSitePolicy(t, f, p)
	trial.Action = "rollback"
	trial.Request = nil
	placementRequest(t, f, publisher, false, trial, 200)
	placementRequest(t, f, publisher, false, trial, 200)
	if f.server.swarm.trial != nil || f.server.swarm.current.Revision != 2 || len(f.server.swarm.current.Cards) != 0 {
		t.Fatal(f.server.swarm.current)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestEnterpriseReleaseConcurrentBase(t *testing.T) {
	f, _, reviewer, publisher, c := placementFixture(t)
	a := reviewedTrial(t, f, reviewer, c)
	other := *c.Request
	other.Targets = []enterprise.PlanTarget{{Asset: "team", Zone: "office", Service: "wiki"}}
	other.Profile.Revision++
	pv := placementRequest(t, f, reviewer, true, placementAction{Action: "preview", Request: &other}, 200)
	var view struct {
		Digest string `json:"plan_sha256"`
	}
	if json.Unmarshal(pv.Body.Bytes(), &view) != nil || view.Digest == "" || view.Digest == a.Digest {
		t.Fatal("expected different plan")
	}
	c.Request = &other
	c.Digest = view.Digest
	b := reviewedTrial(t, f, reviewer, c)
	gate := make(chan struct{})
	results := make(chan int, 2)
	for _, change := range []placementAction{a, b} {
		go func() {
			<-gate
			res := f.request(t, "POST", "/api/v1/enterprise/releases", publisher, change)
			results <- res.Code
		}()
	}
	close(gate)
	first, second := <-results, <-results
	if first+second != 609 || (first != 200 && second != 200) || f.server.swarm.current.Revision != 1 {
		t.Fatal(first, second)
	}
	var advances int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='enterprise_release_advanced'").Scan(&advances); err != nil || advances != 1 {
		t.Fatal(advances, err)
	}
}

func TestEnterpriseReleaseExpiry(t *testing.T) {
	f, _, reviewer, publisher, c := placementFixture(t)
	// Exercise a real clock boundary. The profile can only shorten the approval.
	end := time.Now().UTC().Add(4 * time.Second).Truncate(time.Second)
	c.Request.Profile.Until = end
	pv := placementRequest(t, f, reviewer, true, placementAction{Action: "preview", Request: c.Request}, 200)
	var view enterprise.PlanPreview
	if err := json.Unmarshal(pv.Body.Bytes(), &view); err != nil || view.PlanDigest == "" {
		t.Fatal(err, pv.Body)
	}
	c.Digest = view.PlanDigest
	trial := reviewedTrial(t, f, reviewer, c)
	time.Sleep(time.Until(end) + 10*time.Millisecond)
	placementRequest(t, f, publisher, false, trial, 409)
	if f.server.swarm.current.Revision != 0 {
		t.Fatal("expired approval released")
	}
}

func TestEnterpriseReleaseRecheckOnRotation(t *testing.T) {
	f, _, reviewer, publisher, c := placementFixture(t)
	trial := reviewedTrial(t, f, reviewer, c)
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 1, true); err != nil {
		t.Fatal(err)
	}
	placementRequest(t, f, publisher, false, trial, 409)
	if f.server.swarm.current.Revision != 0 {
		t.Fatal("rotated node released")
	}
}
