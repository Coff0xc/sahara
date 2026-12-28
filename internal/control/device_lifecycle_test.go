package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestVerifiedDeviceLifecycle(t *testing.T) {
	f := newControlFixture(t)
	ctx := store.WithActor(t.Context(), "operator:alice", "administrator", "excluded-session")
	for version := 1; version <= 6; version++ {
		if _, err := f.server.Registry.Credential(ctx, "edge-01", version, version < 6); err != nil {
			t.Fatal(err)
		}
	}
	read := func() topologyNode {
		t.Helper()
		res := f.request(t, "GET", "/api/v1/site-topology", f.admin, nil)
		var out struct {
			Sites []struct{ Nodes []topologyNode }
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || len(out.Sites) != 1 || len(out.Sites[0].Nodes) != 1 || strings.Contains(res.Body.String(), "excluded-session") {
			t.Fatal(res.Code, res.Body.String())
		}
		return out.Sites[0].Nodes[0]
	}
	n := read()
	if len(n.Lifecycle) != 5 || n.LifecycleStatus != "verified" || n.Lifecycle[0].Actor != "operator:alice" || n.Lifecycle[0].Version != 7 || n.Lifecycle[0].Action != "node_revoked" || n.Lifecycle[4].Version != 3 {
		t.Fatal(n.Lifecycle, n.LifecycleStatus)
	}
	res := f.request(t, "GET", "/api/v1/audit?node_id=edge-01&action=node_rotated&limit=2", f.admin, nil)
	var page store.AuditPage
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &page) != nil || !page.Valid || len(page.Items) != 2 || page.NextBefore == 0 {
		t.Fatal(res.Code, res.Body.String())
	}
	if res := f.request(t, "GET", "/api/v1/audit?node_id=bad%20name", f.admin, nil); res.Code != 422 {
		t.Fatal(res.Code)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE nodes SET version=version+1 WHERE id='edge-01'"); err != nil {
		t.Fatal(err)
	}
	if n := read(); n.LifecycleStatus != "current_version_unconfirmed" {
		t.Fatal(n)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE audit SET detail='{}' WHERE action='node_revoked'"); err != nil {
		t.Fatal(err)
	}
	if n := read(); n.LifecycleStatus != "unknown" || len(n.Lifecycle) != 0 {
		t.Fatal(n)
	}
}
