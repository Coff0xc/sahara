package control

import (
	"crypto/tls"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func dutyFixture(t *testing.T) (*controlFixture, string, string) {
	f, token, id, _ := dutyFixtureAt(t, "https://localhost:9443")
	return f, token, id
}
func dutyFixtureAt(t *testing.T, origin string) (f *controlFixture, adminKey string, id string, pair tls.Certificate) {
	t.Helper()
	// Administrators require an enrolled identity. Use the existing isolated
	// TLS provider and the normal authorization code exchange.
	f, issuer, pair := organizationFixture(t, origin)
	b, _ := enterprise.ParseBinding("tenant-a/asia/site-a/local")
	f.config.EnterpriseSite = b.Key()
	f.config.EnterprisePolicyFile = filepath.Join(f.config.StateDir, "shift.json")
	f.server.Config.EnterpriseSite = f.config.EnterpriseSite
	f.server.Config.EnterprisePolicyFile = f.config.EnterprisePolicyFile
	provisionTestOperator(t, f, operator.Analyst)
	p := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Revision: 1, Binding: b, From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour),
		Grants: []enterprise.SiteGrant{
			{Operator: "staff-auditor", Role: operator.Administrator, Level: "region", Revision: 2, Permissions: []enterprise.Permission{scopedPermission(dutyRead)}},
			{Operator: "test-analyst", Role: operator.Analyst, Level: "site", Revision: 1, Permissions: []enterprise.Permission{scopedPermission("GET /api/v1/sessions")}},
		}}
	installSitePolicy(t, f, p)
	if err := f.server.applyEnterprisePolicy(t.Context()); err != nil {
		t.Fatal(err)
	}
	patch := enterprise.DirectoryChange{Approval: "lab", Operation: "assign", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	view, err := f.server.Store.Inventory(t.Context(), b, &patch, false)
	if err != nil {
		t.Fatal(err)
	}
	patch.Digest = view.Digest
	if _, err = f.server.Store.Inventory(t.Context(), b, &patch, true); err != nil {
		t.Fatal(err)
	}
	adminKey = organizationLogin(t, f, issuer)
	id = queueCase(t, f).ID
	return
}
func TestEnterpriseDuty(t *testing.T) {
	f, admin, id := dutyFixture(t)
	path := f.config.ControlURL + "/api/v1/enterprise/duty"
	get := func() store.DutyItem {
		t.Helper()
		res := f.request(t, "GET", path+"?offset=0", admin, nil)
		var result struct {
			Items    []store.DutyItem
			Analysts []string
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &result) != nil || len(result.Items) != 1 || len(result.Analysts) != 1 || result.Analysts[0] != "test-analyst" || strings.Contains(res.Body.String(), "anchor") {
			t.Fatal(res.Code, res.Body)
		}
		return result.Items[0]
	}
	if x := get(); x.Case != id || x.Version != 0 {
		t.Fatal(x)
	}
	v := 0
	input := store.DutyChange{Duty: store.Duty{Case: id, Task: "verify", Due: time.Now().Unix() + 600}, Version: &v, Operation: uuid.NewString(), Assignee: "test-analyst"}
	send := func(status int) {
		t.Helper()
		res := f.request(t, "POST", path, admin, input)
		if res.Code != status {
			t.Fatal(status, res.Code, res.Body)
		}
	}
	input.Assignee = "test-administrator"
	send(422)
	input.Assignee = "test-analyst"
	if _, err := f.server.Store.DB.Exec("CREATE TRIGGER stop_duty BEFORE INSERT ON audit WHEN NEW.action='enterprise_duty_assigned' BEGIN SELECT RAISE(ABORT,'lab'); END"); err != nil {
		t.Fatal(err)
	}
	send(503)
	if x := get(); x.Owner != "" || x.Version != 0 {
		t.Fatal("half assignment")
	}
	if _, err := f.server.Store.DB.Exec("DROP TRIGGER stop_duty"); err != nil {
		t.Fatal(err)
	}
	send(200)
	send(200)
	if x := get(); x.Owner != input.Assignee || x.Task != input.Task || x.Due != input.Due || x.Version != 1 {
		t.Fatal(x)
	}
	input.Due++
	send(409)
	input.Operation = uuid.NewString()
	send(409)
	v = 1
	input.Due = 1
	send(422)
	if got := f.request(t, "GET", path, f.admin, nil); got.Code != 401 {
		t.Fatal(got.Code)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
