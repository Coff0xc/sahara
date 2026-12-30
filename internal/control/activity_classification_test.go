package control

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestActivityClassificationLocalReceiptsAndUnknownCoverage(t *testing.T) {
	f, idp, certificate := organizationFixture(t, "https://localhost:9650")
	manager := organizationLogin(t, f, idp)
	home := configureNodeLabelDirectory(t, f, idp, manager, "classification/east/store/resident-east")
	analystKey := provisionTestOperator(t, f, operator.Analyst)
	analyst := loginTestOperator(t, f, analystKey)
	f.config.EnterprisePolicyFile = filepath.Join(f.config.StateDir, "classification-policy.json")
	f.server.Config.EnterprisePolicyFile = f.config.EnterprisePolicyFile
	policy := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: home, Revision: 1,
		From: time.Now().Add(-time.Minute), Until: time.Now().Add(time.Hour), Grants: []enterprise.SiteGrant{
			{Operator: "staff-auditor", Role: operator.Administrator, Revision: 2, Level: "site", Permissions: []enterprise.Permission{{Action: "assign", Class: "inventory"}}},
			{Operator: "test-analyst", Role: operator.Analyst, Revision: 1, Level: "site", Permissions: []enterprise.Permission{{Action: "investigate", Class: "observations"}}},
		}}
	installSitePolicy(t, f, policy)
	start := func() *httptest.Server {
		ts := httptest.NewUnstartedServer(f.server.Handler)
		ts.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}
		ts.StartTLS()
		t.Cleanup(ts.Close)
		return ts
	}
	server := start()
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS12}}}
	request := func(path, token string, input any) activityHTTPResult {
		return activityHTTP(client, server.URL, "POST", path, token, input)
	}
	const path = "/api/v1/enterprise/activity-classification"
	query := enterprise.ActivityClassificationQuery{From: time.Now().UTC().Truncate(time.Minute)}
	var receipts []enterprise.EventReceipt
	for _, item := range []struct{ origin, result string }{{"operations", "success"}, {"test", "failure"}} {
		issued := request("/api/v1/enterprise/activity-authorizations", manager, activityOperation(item.origin))
		requireActivityStatus(t, issued, 200)
		var grant enterprise.ActivityAuthorization
		if json.Unmarshal(issued.body, &grant) != nil || !grant.Valid() {
			t.Fatal("invalid actual authorization")
		}
		input := activityObservation(grant)
		input.Result = item.result
		accepted := request("/internal/v2/activity", f.node, input)
		requireActivityStatus(t, accepted, 200)
		var receipt enterprise.EventReceipt
		if json.Unmarshal(accepted.body, &receipt) != nil || receipt.Status != "accepted" || receipt.Event.Origin != item.origin {
			t.Fatal("invalid actual acceptance")
		}
		replay := request("/internal/v2/activity", f.node, input)
		requireActivityStatus(t, replay, 200)
		var repeated enterprise.EventReceipt
		if json.Unmarshal(replay.body, &repeated) != nil || repeated.Status != "replayed" {
			t.Fatal("normal retry was not recorded as replay")
		}
		query.EventIDs = append(query.EventIDs, grant.EventID)
		receipts = append(receipts, receipt)
	}
	query.Until = receipts[len(receipts)-1].Event.Observed.Truncate(time.Minute).Add(time.Minute)
	if time.Now().Before(query.Until) {
		requireActivityStatus(t, request(path, analyst, query), 422)
		// This production reader accepts only closed windows. Wait for the
		// genuine clock boundary so the fixture's actual receipts are usable.
		timer := time.NewTimer(time.Until(query.Until))
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	read := func(input enterprise.ActivityClassificationQuery, want string, recorded int) enterprise.ActivityClassificationReport {
		t.Helper()
		result := request(path, analyst, input)
		requireActivityStatus(t, result, 200)
		var report enterprise.ActivityClassificationReport
		if json.Unmarshal(result.body, &report) != nil || report.Version != enterprise.ActivityClassificationVersion || report.SourceStatus != want || report.Requested != len(input.EventIDs) ||
			report.VerifiedAlerts != nil || report.MonitorFailures != nil || report.Replayed != nil || report.Quarantined != nil ||
			len(report.Counts) != 7 || len(report.Gaps) != 7 || len(report.Groups) != recorded {
			t.Fatal("incorrect local sample or false coverage", string(result.body))
		}
		if recorded == 0 && report.Recorded != nil || recorded != 0 && (report.Recorded == nil || *report.Recorded != recorded) {
			t.Fatal("unknown and positive counts were conflated")
		}
		for _, category := range report.Counts {
			if category.Status != "unknown" || category.Total != nil {
				t.Fatal("sample was presented as independent full coverage")
			}
		}
		for _, receipt := range receipts {
			if strings.Contains(string(result.body), receipt.Event.ID) || strings.Contains(string(result.body), receipt.Event.Fingerprint) || strings.Contains(string(result.body), receipt.Event.Node) {
				t.Fatal("response disclosed individual receipt identifiers")
			}
		}
		return report
	}
	// Preserve current site permission, no token-only or other roles.
	requireActivityStatus(t, request(path, f.node, query), 401)
	requireActivityStatus(t, request(path, manager, query), 403)
	requireActivityStatus(t, request(path+"?site=elsewhere", analyst, query), 422)
	duplicate := query
	duplicate.EventIDs = []string{query.EventIDs[0], query.EventIDs[0]}
	requireActivityStatus(t, request(path, analyst, duplicate), 422)
	report := read(query, "sampled", 2)
	for i, g := range report.Groups {
		if g.Category != "management" || g.Layer != "action" || g.Code != "activity_status" || g.Risk != "unknown" || g.Recorded != 1 ||
			g.Timing != "unknown" || g.Origin != receipts[i].Event.Origin || g.Result != receipts[i].Event.Result || !g.First.Equal(receipts[i].Event.Observed) {
			t.Fatal("classification disagrees with the actual accepted receipt")
		}
	}
	if _, err := f.server.Store.DB.ExecContext(t.Context(), `CREATE TRIGGER stop_classification_read BEFORE INSERT ON audit
 WHEN NEW.action='enterprise_activity_classification_read' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	refused := request(path, analyst, query)
	if refused.err != nil || refused.status < 500 || strings.Contains(string(refused.body), "activity_status") {
		t.Fatal("classification disclosed data without recording its audit", refused.status, refused.err)
	}
	if _, err := f.server.Store.DB.ExecContext(t.Context(), `DROP TRIGGER stop_classification_read`); err != nil {
		t.Fatal(err)
	}
	if mismatched, err := f.server.Store.ClassifyLocalActivities(store.WithActor(t.Context(), "operator:test-analyst", operator.Analyst, "classification-test"),
		enterprise.Binding{Tenant: "other", Region: home.Region, Site: home.Site, Residency: home.Residency}, query, time.Now()); err == nil || len(mismatched.Groups) != 0 {
		t.Fatal("classification accepted a different persisted home", err)
	}
	unknownID, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	partial := query
	partial.EventIDs = []string{query.EventIDs[0], unknownID.String()}
	read(partial, "partial", 1)
	partial.EventIDs = []string{unknownID.String()}
	read(partial, "unknown", 0)
	outside := query
	outside.Until, outside.From = query.From, query.From.Add(-time.Minute)
	read(outside, "unknown", 0)
	var auditDetail string
	if err := f.server.Store.DB.QueryRow(`SELECT detail FROM audit WHERE action='enterprise_activity_classification_read' ORDER BY id DESC LIMIT 1`).Scan(&auditDetail); err != nil || strings.Contains(auditDetail, query.EventIDs[0]) || strings.Contains(auditDetail, query.EventIDs[1]) {
		t.Fatal("classification audit missing or unsafe", err)
	}
	revoked := policy
	revoked.Revision++
	revoked.Grants = policy.Grants[:1]
	installSitePolicy(t, f, revoked)
	requireActivityStatus(t, request(path, analyst, query), 403)
	policy.Revision += 2
	installSitePolicy(t, f, policy)
	read(query, "sampled", 2)
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("actual audit chain invalid", err)
	}

	// Perform the established stopped local-to-regional authority migration.
	// The same old known IDs must now be unknown to this local-only report.
	server.Close()
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	writer, err := store.OpenWriter(t.Context(), filepath.Join(f.config.StateDir, "control.db"), f.config.AuditKey, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	source, err := writer.RegionalActivitySource(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	root, err := privatefile.MkdirTemp(t.TempDir(), "classification-region-")
	if err != nil {
		t.Fatal(err)
	}
	region := regional.ActivityConfig{ActivityIdentity: regional.ActivityIdentity{Format: regional.ActivityAuthorityFormat, ID: uuid.NewString(), Backend: string(regional.SQLite), Scope: source.Scope}, SQLitePath: filepath.Join(root, "activity.db")}
	key := []byte(f.config.AuditKey)
	authority, err := regional.OpenConfiguredActivityAuthority(t.Context(), region, key, true)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := authority.Import(t.Context(), source.Migration, source.Changes)
	closeErr := authority.Close()
	if err != nil || closeErr != nil || imported.Accepted != 2 {
		t.Fatal("real source migration", err, closeErr, imported.Accepted)
	}
	if _, err = regional.VerifyConfiguredActivityAuthority(t.Context(), region, key, imported.Checkpoint); err != nil {
		t.Fatal(err)
	}
	activation := store.RegionalActivityActivation{Checkpoint: imported.Checkpoint, Migration: source.Migration}
	if err = writer.ActivateRegionalActivity(t.Context(), home, activation); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	f.config.RegionalActivityConfig = filepath.Join(root, "regional.json")
	encoded, err := json.Marshal(region)
	if err != nil || privatefile.WriteExclusive(f.config.RegionalActivityConfig, encoded) != nil {
		t.Fatal("regional configuration")
	}
	f.server, err = New(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.server.Close() })
	server = start()
	analyst = loginTestOperator(t, f, analystKey)
	read(query, "unknown", 0)
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("post-migration audit chain invalid", err)
	}
}
