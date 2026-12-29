package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

func TestEnterpriseEventAPI(t *testing.T) {
	const route = "GET /api/v1/enterprise/events/{event_id}"
	if scopedPermission(route) != (enterprise.Permission{Action: "investigate", Class: "observations"}) {
		t.Fatal("wrong grant")
	}
	for role, allowed := range map[string]bool{operator.Analyst: true, operator.Administrator: true, operator.Auditor: false, operator.Publisher: false, operator.Approver: false, operator.Evidence: false} {
		if permits(role, "GET", route) != allowed {
			t.Fatal(role)
		}
	}
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.EnterpriseSite = "synthetic/apac/site-a/local" })
	b, err := enterprise.ParseBinding(f.config.EnterpriseSite)
	if err != nil {
		t.Fatal(err)
	}
	v := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", Transport: "http", Method: "GET", Target: "status",
		SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24)}
	base := "/api/v1/enterprise/events/"
	url := base + v.EventID.String()
	get := func(path, token string, code int) string {
		t.Helper()
		res := f.request(t, "GET", path, token, nil)
		if res.Code != code {
			t.Fatalf("got %d want %d: %s", res.Code, code, res.Body)
		}
		if code == 200 && res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable event")
		}
		return res.Body.String()
	}
	get(url, "", 401)
	get(url, f.admin, 403)
	d := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	view, err := f.server.Store.Inventory(t.Context(), b, &d, false)
	if err != nil {
		t.Fatal(err)
	}
	d.Digest = view.Digest
	if _, err = f.server.Store.Inventory(t.Context(), b, &d, true); err != nil {
		t.Fatal(err)
	}
	get(base+"invalid", f.admin, 422)
	get(url+"?region_id=elsewhere", f.admin, 400)
	get(url, f.admin, 404)
	if res := f.request(t, "POST", "/internal/v1/interact", f.node, v); res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
	raw := get(url, f.admin, 200)
	var e enterprise.EventEnvelope
	if json.Unmarshal([]byte(raw), &e) != nil || e.ID != v.EventID.String() || e.Binding != b || !e.EventScope.Valid() || e.Origin != "unknown" || e.Action != "status" || len(e.Fingerprint) != 64 || e.Node != "" || strings.Contains(raw, v.PeerRef) || strings.Contains(raw, v.SessionKey) {
		t.Fatal("unexpected metadata")
	}
	var detail string
	if err = f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='enterprise_event_read'").Scan(&detail); err != nil || strings.Contains(detail, e.ID) || strings.Contains(detail, e.Fingerprint) {
		t.Fatal("invalid event audit", err)
	}
	f.server.Config.EnterpriseSite = "other/apac/site-a/local"
	get(url, f.admin, 403)
	f.server.Config.EnterpriseSite = f.config.EnterpriseSite
	if _, err = f.server.Store.DB.Exec("CREATE TRIGGER stop_event_read BEFORE INSERT ON audit WHEN NEW.action='enterprise_event_read' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	res := f.request(t, "GET", url, f.admin, nil)
	if res.Code < 500 || strings.Contains(res.Body.String(), e.Fingerprint) {
		t.Fatal("unaudited disclosure", res.Code)
	}
	if _, err = f.server.Store.DB.Exec("DROP TRIGGER stop_event_read"); err != nil {
		t.Fatal(err)
	}
	if get(url, f.admin, 200) != raw {
		t.Fatal("read changed following rollback")
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
