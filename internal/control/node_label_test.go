package control

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const nodeLabelPath = "/api/v1/nodes/edge-01/label"

func nodeLabelFixtureRequest(t *testing.T, f *controlFixture, p *fixtureIDP, token, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, p.origin+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	result := httptest.NewRecorder()
	f.server.Handler.ServeHTTP(result, req)
	return result
}

func requireNodeLabelStatus(t *testing.T, result *httptest.ResponseRecorder, want int) {
	t.Helper()
	if result.Code != want {
		t.Fatalf("node label status %d want %d: %s", result.Code, want, result.Body.String())
	}
}

func nodeLabelDetails(t *testing.T, f *controlFixture, p *fixtureIDP, token string) store.NodeLabelDetails {
	t.Helper()
	res := nodeLabelFixtureRequest(t, f, p, token, "GET", nodeLabelPath, nil)
	requireNodeLabelStatus(t, res, 200)
	var details store.NodeLabelDetails
	if res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &details) != nil {
		t.Fatal("invalid label details")
	}
	return details
}

func newNodeLabelRequest(current store.NodeLabelState, label string) store.NodeLabelMutation {
	return store.NodeLabelMutation{RequestID: uuid.NewString(), ExpectedGeneration: current.Generation, ExpectedRevision: current.Revision, ExpectedLabel: current.Label, Label: label}
}

func TestNamedNodeLabelLifecycle(t *testing.T) {
	f, p, _ := organizationFixture(t, "https://localhost:9650")
	manager := organizationLogin(t, f, p)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	// A standalone site's pre-existing empty directory table is legitimate
	// until an enterprise home has actually been recorded.
	if _, err := f.server.Store.DB.Exec(`CREATE TABLE enterprise_inventory(revision INTEGER PRIMARY KEY CHECK(revision>0),binding TEXT NOT NULL,operation TEXT NOT NULL UNIQUE,digest TEXT NOT NULL,approval TEXT NOT NULL,created INTEGER NOT NULL,body BLOB NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	initial := nodeLabelDetails(t, f, p, manager)
	if initial.Current.Label != "Edge fixture" || initial.Current.Generation != 1 || initial.Current.Revision != 0 || len(initial.History) != 0 {
		t.Fatal("initial registration")
	}
	first := newNodeLabelRequest(initial.Current, "Operations desk")
	post := func(req store.NodeLabelMutation, want int) *httptest.ResponseRecorder {
		t.Helper()
		res := nodeLabelFixtureRequest(t, f, p, manager, "POST", nodeLabelPath, req)
		requireNodeLabelStatus(t, res, want)
		return res
	}
	for _, credential := range []struct {
		token  string
		status int
	}{{f.admin, 401}, {analyst, 403}} {
		requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, credential.token, "POST", nodeLabelPath, first), credential.status)
	}
	bad := first
	bad.Label = "unsafe\nlabel"
	post(bad, 422)
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, manager, "POST", nodeLabelPath, map[string]any{"request_id": first.RequestID, "expected_generation": 1, "expected_label_revision": nil, "expected_label": initial.Current.Label, "label": first.Label}), 422)
	identity, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok {
		t.Fatal("baseline node credential", err)
	}
	res := post(first, 200)
	var changed store.NodeLabelOutcome
	if json.Unmarshal(res.Body.Bytes(), &changed) != nil || changed.Replayed || changed.Current.Revision != 1 || changed.Current.Generation != 1 || changed.Change.Before != initial.Current.Label || changed.Change.ManagerID != "operator:staff-auditor" || changed.Change.ManagerRevision != 2 {
		t.Fatal("invalid committed rename")
	}
	still, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok || identity != still {
		t.Fatal("rename altered credentials or generation", err)
	}
	manager = organizationLogin(t, f, p)
	var replayed store.NodeLabelOutcome
	if json.Unmarshal(post(first, 200).Body.Bytes(), &replayed) != nil || !replayed.Replayed || replayed.Change != changed.Change || replayed.Current.Revision != 1 {
		t.Fatal("replay was not the original signed receipt")
	}
	bad = first
	bad.Label = "Different request"
	post(bad, 409)
	bad = first
	bad.RequestID = uuid.NewString()
	post(bad, 409)
	// Two simultaneous amendments to the same label revision cannot both win.
	var wg sync.WaitGroup
	results := make(chan int, 2)
	for _, label := range []string{"Desk east", "Desk west"} {
		req := newNodeLabelRequest(changed.Current, label)
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- nodeLabelFixtureRequest(t, f, p, manager, "POST", nodeLabelPath, req).Code
		}()
	}
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for status := range results {
		switch status {
		case 200:
			success++
		case 409:
			conflict++
		default:
			t.Fatal("unexpected competing status", status)
		}
	}
	current := nodeLabelDetails(t, f, p, manager)
	if success != 1 || conflict != 1 || current.Current.Revision != 2 || len(current.History) != 2 || current.History[0] != changed.Change {
		t.Fatal("concurrent label history")
	}
	audit := nodeLabelFixtureRequest(t, f, p, manager, "GET", "/api/v1/audit?node_id=edge-01&action=node_renamed", nil)
	requireNodeLabelStatus(t, audit, 200)
	var page store.AuditPage
	if json.Unmarshal(audit.Body.Bytes(), &page) != nil || !page.Valid || len(page.Items) != 2 || !bytes.Contains(audit.Body.Bytes(), []byte(first.RequestID)) {
		t.Fatal("filtered independent audit history")
	}
	// Local synthetic storage faults are refused before claiming a rename.
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER fixture_label_audit BEFORE INSERT ON audit WHEN NEW.action='node_renamed' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	next := newNodeLabelRequest(current.Current, "Next label")
	post(next, 503)
	if _, err := f.server.Store.DB.Exec("DROP TRIGGER fixture_label_audit"); err != nil {
		t.Fatal(err)
	}
	if got := nodeLabelDetails(t, f, p, manager); got.Current != current.Current || len(got.History) != 2 {
		t.Fatal("audit failure committed label")
	}
	var auditID int
	var auditDetail string
	if err := f.server.Store.DB.QueryRow("SELECT id,detail FROM audit WHERE action='node_renamed' ORDER BY id LIMIT 1").Scan(&auditID, &auditDetail); err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE audit SET detail='{}' WHERE id=?", auditID); err != nil {
		t.Fatal(err)
	}
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, manager, "GET", nodeLabelPath, nil), 503)
	post(next, 503)
	if _, err := f.server.Store.DB.Exec("UPDATE audit SET detail=? WHERE id=?", auditDetail, auditID); err != nil {
		t.Fatal(err)
	}
	if got := nodeLabelDetails(t, f, p, manager); got.Current != current.Current {
		t.Fatal("damaged history altered label")
	}
	if _, err := f.server.Store.DB.Exec("UPDATE nodes SET label='synthetic projection drift' WHERE id='edge-01'"); err != nil {
		t.Fatal(err)
	}
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, manager, "GET", nodeLabelPath, nil), 503)
	post(next, 503)
	if _, err := f.server.Store.DB.Exec("UPDATE nodes SET label=? WHERE id='edge-01'", current.Current.Label); err != nil {
		t.Fatal(err)
	}
	// Formal registration revocation rejects even a replay of a historic
	// successful rename and preserves its audit history.
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, manager, "DELETE", "/api/v1/nodes/edge-01/credentials?expected_version=1", nil), 200)
	post(first, 409)
	revoked := nodeLabelDetails(t, f, p, manager)
	if !revoked.Current.Revoked || revoked.Current.Generation != 2 || revoked.Current.Revision != 2 || len(revoked.History) != 2 {
		t.Fatal("revoked history")
	}
	post(newNodeLabelRequest(revoked.Current, "Revoked label"), 409)
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{ID: "staff-auditor", Action: "suspend", Revision: 2}, time.Now()); err != nil {
		t.Fatal(err)
	}
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, manager, "GET", nodeLabelPath, nil), 401)
	post(first, 401)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("audit chain", err)
	}
}

func configureNodeLabelDirectory(t *testing.T, f *controlFixture, p *fixtureIDP, manager, scope string) enterprise.Binding {
	t.Helper()
	b, err := enterprise.ParseBinding(scope)
	if err != nil {
		t.Fatal(err)
	}
	f.config.EnterpriseSite = scope
	f.server.Config.EnterpriseSite = scope
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, manager, "GET", nodeLabelPath, nil), 403)
	c := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic-confirmation", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	res := nodeLabelFixtureRequest(t, f, p, manager, "POST", "/api/v1/enterprise/inventory/preview", c)
	requireNodeLabelStatus(t, res, 200)
	var view enterprise.Inventory
	if json.Unmarshal(res.Body.Bytes(), &view) != nil || view.Digest == "" {
		t.Fatal("preview binding")
	}
	c.Digest = view.Digest
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, f, p, manager, "PUT", "/api/v1/enterprise/inventory", c), 200)
	return b
}

func TestNodeLabelEnterpriseScope(t *testing.T) {
	a, pa, _ := organizationFixture(t, "https://localhost:9650")
	ma := organizationLogin(t, a, pa)
	b, pb, _ := organizationFixture(t, "https://localhost:9651")
	mb := organizationLogin(t, b, pb)
	ha := configureNodeLabelDirectory(t, a, pa, ma, "enterprise-one/east/store/resident-east")
	hb := configureNodeLabelDirectory(t, b, pb, mb, "enterprise-two/east/store/resident-west")
	for _, site := range []struct {
		f    *controlFixture
		home enterprise.Binding
	}{{a, ha}, {b, hb}} {
		site.f.config.EnterprisePolicyFile = filepath.Join(site.f.config.StateDir, "label-policy.json")
		site.f.server.Config.EnterprisePolicyFile = site.f.config.EnterprisePolicyFile
		policy := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: site.home, Revision: 1, From: time.Now().Add(-time.Minute), Until: time.Now().Add(time.Hour), Grants: []enterprise.SiteGrant{{Operator: "staff-auditor", Role: operator.Administrator, Revision: 2, Level: "site", Permissions: []enterprise.Permission{{Action: "read", Class: "inventory"}}}}}
		installSitePolicy(t, site.f, policy)
	}
	initial := nodeLabelDetails(t, a, pa, ma)
	other := nodeLabelDetails(t, b, pb, mb)
	req := newNodeLabelRequest(initial.Current, "Enterprise one operations")
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, a, pa, ma, "POST", nodeLabelPath, req), 403)
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, a, pa, mb, "GET", nodeLabelPath, nil), 401)
	policy, err := enterprise.LoadSitePolicy(a.config.EnterprisePolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	policy.Revision++
	policy.Grants[0].Permissions = append(policy.Grants[0].Permissions, enterprise.Permission{Action: "assign", Class: "inventory"})
	installSitePolicy(t, a, policy)
	res := nodeLabelFixtureRequest(t, a, pa, ma, "POST", nodeLabelPath, req)
	requireNodeLabelStatus(t, res, 200)
	var result store.NodeLabelOutcome
	if json.Unmarshal(res.Body.Bytes(), &result) != nil || result.Change.Scope != ha.Key() || len(result.Change.PolicyDigest) != 64 || result.Current.Generation != 1 {
		t.Fatal("scoped rename receipt")
	}
	if got := nodeLabelDetails(t, b, pb, mb); got.Current != other.Current || len(got.History) != 0 {
		t.Fatal("cross-center label drift")
	}
	// The standard directory review confirms the new displayed name while
	// preserving the original snapshot and stable registration key.
	read := nodeLabelFixtureRequest(t, a, pa, ma, "GET", "/api/v1/enterprise/inventory", nil)
	requireNodeLabelStatus(t, read, 200)
	var view enterprise.Inventory
	if json.Unmarshal(read.Body.Bytes(), &view) != nil || view.Nodes[0].Label != req.Label || view.Nodes[0].Key != "enterprise-one/store/edge-01/1" {
		t.Fatal("directory label projection")
	}
	c := enterprise.DirectoryChange{Expected: 1, Operation: "confirm-label", Approval: "synthetic-confirmation", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	res = nodeLabelFixtureRequest(t, a, pa, ma, "POST", "/api/v1/enterprise/inventory/preview", c)
	requireNodeLabelStatus(t, res, 200)
	if json.Unmarshal(res.Body.Bytes(), &view) != nil || view.Revision != 2 {
		t.Fatal("directory rename preview")
	}
	c.Digest = view.Digest
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, a, pa, ma, "PUT", "/api/v1/enterprise/inventory", c), 200)
	var historical []byte
	if err := a.server.Store.DB.QueryRow("SELECT body FROM enterprise_inventory WHERE revision=1").Scan(&historical); err != nil || !bytes.Contains(historical, []byte(initial.Current.Label)) || bytes.Contains(historical, []byte(req.Label)) {
		t.Fatal("directory history", err)
	}
	a.server.Config.EnterpriseSite = hb.Key()
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, a, pa, ma, "GET", nodeLabelPath, nil), 403)
	a.server.Config.EnterpriseSite = ha.Key()
	// A previously bound site cannot become a standalone naming authority
	// merely by removing its configured binding or its short directory row.
	a.server.Config.EnterprisePolicyFile = ""
	a.server.Config.EnterpriseSite = ""
	if _, err := a.server.Store.DB.Exec("DELETE FROM enterprise_inventory_receipts; DELETE FROM enterprise_inventory"); err != nil {
		t.Fatal(err)
	}
	requireNodeLabelStatus(t, nodeLabelFixtureRequest(t, a, pa, ma, "GET", nodeLabelPath, nil), 403)
}

func TestNodeLabelBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for synthetic node label console")
	}
	hub := httptest.NewUnstartedServer(nil)
	origin := "https://" + strings.Replace(hub.Listener.Addr().String(), "127.0.0.1", "localhost", 1)
	f, p, pair := organizationFixture(t, origin)
	manager := organizationLogin(t, f, p)
	configureNodeLabelDirectory(t, f, p, manager, "enterprise-one/east/store/resident-east")
	f.config.RequireOperatorOIDC = true
	organizationRestart(t, f, f.config)
	hub.Config.Handler = f.server.Handler
	hub.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	hub.StartTLS()
	defer hub.Close()
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/node_label.py")
	cmd.Stdin = strings.NewReader(origin + "\n" + p.URL + "\n")
	if output, err := cmd.CombinedOutput(); err != nil {
		stage := strings.TrimSpace(string(output))
		if len(stage) > 40 || strings.Trim(stage, "abcdefghijklmnopqrstuvwxyz0123456789_ ") != "" {
			stage = "browser"
		}
		t.Fatal("node label browser failed at", stage)
	}
	home, _ := enterprise.ParseBinding(f.config.EnterpriseSite)
	detail, err := f.server.Store.NodeLabel(t.Context(), &home, "edge-01")
	if err != nil || detail.Current.Label != "Directory label" || detail.Current.Revision != 2 || detail.Current.Generation != 1 || len(detail.History) != 2 {
		t.Fatal("browser label history", err)
	}
}
