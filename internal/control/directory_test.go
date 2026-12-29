package control

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
)

func TestEnterpriseInventoryBinding(t *testing.T) {
	const url = "/api/v1/enterprise/inventory"
	unbound := newControlFixture(t)
	if got := unbound.request(t, "GET", url, unbound.admin, nil); got.Code != 404 {
		t.Fatal(got.Code)
	}
	for _, method := range []string{"GET", "POST", "PUT"} {
		path := url
		if method == "POST" {
			path += "/preview"
		}
		if !permits(operator.Administrator, method, method+" "+path) || permits(operator.Analyst, method, method+" "+path) || permits(operator.Auditor, method, method+" "+path) {
			t.Fatal("wrong role", method)
		}
	}
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.EnterpriseSite = "tenant-a/asia/site-a/local" })
	read := func(method string, body any, code int) enterprise.Inventory {
		t.Helper()
		path := url
		if method == "POST" {
			path += "/preview"
		}
		v := f.request(t, method, path, f.admin, body)
		if v.Code != code {
			t.Fatalf("got %d want %d: %s", v.Code, code, v.Body)
		}
		var result enterprise.Inventory
		if code == 200 && (v.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(v.Body.Bytes(), &result) != nil) {
			t.Fatal(v.Body)
		}
		return result
	}
	if got := f.request(t, http.MethodGet, url, "", nil); got.Code != 401 {
		t.Fatal(got.Code)
	}
	if got := f.request(t, http.MethodGet, url+"?tenant_id=other", f.admin, nil); got.Code != 400 {
		t.Fatal(got.Code)
	}
	if got := read("GET", nil, 200); got.Revision != 0 || len(got.Nodes) != 1 || got.Nodes[0].Zone != "" {
		t.Fatal(got)
	}
	change := enterprise.DirectoryChange{Operation: "bind-one", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	read("PUT", change, 422)
	first := read("POST", change, 200)
	if first.Digest == "" || first.Revision != 1 || read("GET", nil, 200).Revision != 0 {
		t.Fatal(first)
	}
	change.Digest = first.Digest
	change.Assignments[0].Zone = "unknown"
	read("PUT", change, 422)
	change.Assignments[0].Zone = "business"
	read("PUT", change, 409)
	change.Assignments[0].Zone = "office"
	got := read("PUT", change, 200)
	if !got.Changed || got.Nodes[0].Zone != "office" {
		t.Fatal(got)
	}
	if retry := read("PUT", change, 200); retry.Changed || retry.Revision != 1 {
		t.Fatal(retry)
	}
	change.Operation = "bind-two"
	change.Expected = 1
	change.Digest = ""
	change.Digest = read("POST", change, 200).Digest
	if retry := read("PUT", change, 200); retry.Changed || retry.Revision != 1 {
		t.Fatal(retry)
	}
	cards := []swarmCard{{Node: "edge-01", Generation: 1, Services: []string{"erp"}}}
	if err := f.server.commitSwarm(t.Context(), swarmChange{Cards: cards}); err != nil {
		t.Fatal(err)
	}
	read("PUT", change, 409)
	next := read("GET", nil, 200)
	if next.Plan != 1 || len(next.Nodes[0].Instances) != 1 || next.Nodes[0].Instances[0].Service != "erp" {
		t.Fatal(next)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE nodes SET label='renamed' WHERE id='edge-01'"); err != nil {
		t.Fatal(err)
	}
	change.Digest = ""
	change.Plan = 1
	change.Digest = read("POST", change, 200).Digest
	read("PUT", change, 409)
	change.Operation = "renamed"
	change.Digest = ""
	change.Digest = read("POST", change, 200).Digest
	updated := read("PUT", change, 200)
	if updated.Revision != 2 || updated.Nodes[0].Key != got.Nodes[0].Key || updated.Nodes[0].Label != "renamed" {
		t.Fatal(updated)
	}
	var n int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='enterprise_inventory_updated'").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	other, _ := enterprise.ParseBinding("tenant-b/asia/site-a/local")
	if _, err := f.server.Store.Inventory(t.Context(), other, nil, false); err != enterprise.ErrScope {
		t.Fatal(err)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE nodes SET revoked=1 WHERE id='edge-01'"); err != nil {
		t.Fatal(err)
	}
	if v := read("GET", nil, 200); !v.Nodes[0].Revoked || len(v.Nodes[0].Instances) > 0 || v.Nodes[0].Zone != "" {
		t.Fatal(v)
	}
	change.Operation = "bind-three"
	change.Digest = ""
	change.Expected = 2
	read("POST", change, 409)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
