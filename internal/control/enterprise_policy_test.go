package control

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func policyFixture(t *testing.T) (*controlFixture, enterprise.SitePolicy) {
	t.Helper()
	b, _ := enterprise.ParseBinding("tenant-a/asia/site-a/local")
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.EnterpriseSite = b.Key()
		c.EnterprisePolicyFile = filepath.Join(c.StateDir, "grant.json")
		c.ApproverToken = strings.Repeat("t", 48)
	})
	change := enterprise.DirectoryChange{Operation: "import", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	change.AllowedZones = []string{"office"}
	view, err := f.server.Store.Inventory(t.Context(), b, &change, false)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = view.Digest
	if _, err = f.server.Store.Inventory(t.Context(), b, &change, true); err != nil {
		t.Fatal(err)
	}
	policy := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: b, Revision: 1, From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour)}
	for role, spec := range map[string][]string{
		"auditor":  {"headquarters", summaryRoute, exportRoute},
		"approver": {"region", holdRoute, "GET /api/v1/approvals/evidence"},
		"evidence": {"site", "GET /api/v1/evidence-requests", "POST /api/v1/agent-events/{event_id}/evidence"},
		"analyst":  {"site", "GET /api/v1/sessions"},
	} {
		g := enterprise.SiteGrant{Operator: "test-" + role, Role: role, Revision: 1, Level: spec[0]}
		for _, route := range spec[1:] {
			g.Permissions = append(g.Permissions, scopedPermission(route))
		}
		policy.Grants = append(policy.Grants, g)
	}
	installSitePolicy(t, f, policy)
	return f, policy
}

func installSitePolicy(t *testing.T, f *controlFixture, p enterprise.SitePolicy) {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	path := f.config.EnterprisePolicyFile
	if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err = privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
	} else if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestEnterprisePolicySummary(t *testing.T) {
	f, p := policyFixture(t)
	key := provisionTestOperator(t, f, operator.Auditor)
	actor := loginTestOperator(t, f, key)
	other := loginTestOperator(t, f, key)
	get := func(token, path string, code int) *httptest.ResponseRecorder {
		t.Helper()
		got := f.request(t, "GET", path, token, nil)
		if got.Code != code {
			t.Fatalf("GET %s wanted %d, got %d %s", path, code, got.Code, got.Body)
		}
		return got
	}
	const summary = "/api/v1/enterprise/summary"
	get(f.admin, "/api/v1/enterprise/inventory", 403)
	get(f.admin, "/api/v1/events/export", 403)
	get(f.config.ApproverToken, "/api/v1/approvals", 403)
	get(actor, "/api/v1/audit", 403)
	get(actor, summary+"?tenant_id=other", 400)
	check := func(res *httptest.ResponseRecorder) {
		var counts siteTotals
		if json.Unmarshal(res.Body.Bytes(), &counts) != nil || counts.Registered != 1 || counts.Home != p.Binding || strings.Contains(res.Body.String(), "edge-01") || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(res.Body)
		}
	}
	check(get(actor, summary, 200))
	issued := f.request(t, "POST", summary+"/exports", actor, nil)
	var out struct{ ID string }
	if issued.Code != 202 || json.Unmarshal(issued.Body.Bytes(), &out) != nil || out.ID == "" {
		t.Fatal(issued.Code, issued.Body)
	}
	path := summary + "/exports/" + out.ID
	get(other, path, 404)
	deadline := time.Now().Add(4 * time.Second)
	for {
		res := f.request(t, "GET", path, actor, nil)
		if res.Code == 200 {
			check(res)
			break
		}
		if res.Code != 202 || time.Now().After(deadline) {
			t.Fatal(res.Code, res.Body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	session, err := f.server.operatorSessions.Verify(t.Context(), f.server.operatorRegistry(), actor, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.server.checkSiteGrant(t.Context(), session, scopedPermission(exportRoute))
	if err != nil {
		t.Fatal(err)
	}
	q := &summaryExports{server: f.server, workers: make(chan struct{}, 1)}
	q.workers <- struct{}{}
	job := &summaryJob{grant: grant, session: session, end: time.Now().Add(time.Minute), ready: make(chan struct{})}
	go q.run(job)
	p.Revision++
	p.Grants = nil
	installSitePolicy(t, f, p)
	<-q.workers
	<-job.ready
	if !errors.Is(job.err, enterprise.ErrPolicy) || job.totals.Registered != 0 {
		t.Fatal("revoked export completed", job.err)
	}
	get(actor, path, 403)
	get(actor, summary, 403)
	get(actor, operatorSessionURL, 200)
	if err = os.WriteFile(f.config.EnterprisePolicyFile, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	get(actor, summary, 403)
	get(f.admin, "/api/v1/enterprise/inventory", 403)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestEnterprisePolicyRestartRequiresConfiguration(t *testing.T) {
	f, _ := policyFixture(t)
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*config.Config){
		func(c *config.Config) { c.EnterprisePolicyFile = "" },
		func(c *config.Config) { c.EnterpriseSite = "other/asia/site-a/local" },
	} {
		cfg := f.config
		change(&cfg)
		reopened, err := New(t.Context(), cfg)
		if reopened != nil {
			reopened.Close()
		}
		if !errors.Is(err, errEnterprisePolicyOmitted) {
			t.Fatalf("configuration omission: %v", err)
		}
	}
	server, err := New(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	var n int
	if err = server.Store.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM audit WHERE action='enterprise_policy_enabled'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestEnterprisePolicyEvidence(t *testing.T) {
	f, p := policyFixture(t)
	pushApprovalFixture(t, f)
	actor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Evidence))
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	call := func(method, path, token string, input any, want int) *httptest.ResponseRecorder {
		t.Helper()
		res := f.request(t, method, path, token, input)
		if res.Code != want {
			t.Fatalf("%s %s want %d got %d %s", method, path, want, res.Code, res.Body)
		}
		return res
	}
	const endpoint = "/api/v1/agent-events/" + testApprovalEvent + "/evidence"
	const hold = "/api/v1/enterprise/evidence-holds"
	call("GET", "/api/v1/sessions", analyst, nil, 200)
	call("GET", "/api/v1/sessions", actor, nil, 403)
	call("POST", endpoint, analyst, nil, 403)
	call("POST", endpoint, actor, nil, 403)
	call("POST", endpoint, f.admin, nil, 403)
	var grant store.EvidenceRequest
	req := store.AccessInput{Object: testApprovalEvent, Resource: "agent", Reason: "triage"}
	if err := json.Unmarshal(call("POST", "/api/v1/evidence-requests", actor, req, 200).Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/approvals/evidence/" + grant.ID
	call("POST", path+"/approve", reviewer, map[string]int{"expected_version": 1}, 200)
	call("POST", endpoint, actor, nil, 200)
	input := store.EnterpriseHold{Object: testApprovalEvent, Resource: "agent", Until: time.Now().Add(time.Hour).Unix()}
	call("PUT", hold, actor, input, 403)
	call("PUT", hold, reviewer, input, 204)
	call("PUT", hold, reviewer, input, 204)
	input.Until--
	call("PUT", hold, reviewer, input, 409)
	call("POST", path+"/revoke", reviewer, map[string]int{"expected_version": 2}, 200)
	call("POST", endpoint, actor, nil, 403)
	if _, err := f.server.Store.DB.Exec("UPDATE agent_events SET created=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Store.Prune(t.Context(), 7); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM agent_events").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='enterprise_hold_set' AND instr(detail,?)=0", testApprovalEvent).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	p.Binding.Tenant = "other"
	installSitePolicy(t, f, p)
	call("GET", "/api/v1/sessions", analyst, nil, 403)
	f.server.Config.EnterpriseSite = p.Binding.Key()
	call("GET", "/api/v1/sessions", analyst, nil, 403)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); !ok || err != nil {
		t.Fatal(ok, err)
	}
}
