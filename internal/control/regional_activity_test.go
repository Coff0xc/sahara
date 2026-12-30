package control

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestSharedTenantRegionalActivityRefused(t *testing.T) {
	makeTenant := func(name string) TenantConfig {
		t.Helper()
		cfg := config.Defaults()
		cfg.StateDir = filepath.Join(t.TempDir(), "private")
		if err := privatefile.Mkdir(cfg.StateDir); err != nil {
			t.Fatal(err)
		}
		cfg.EnterpriseSite = name + "/east/site/east"
		secret := func() string { return uuid.NewString() + uuid.NewString() }
		cfg.AdminToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey = secret(), secret(), secret(), secret()
		return TenantConfig{Host: name + ".sahara.localhost", Config: cfg}
	}
	a, b := makeTenant("tenant-a"), makeTenant("tenant-b")
	binding, _ := enterprise.ParseBinding(a.Config.EnterpriseSite)
	now := time.Now().UTC()
	policy := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: binding, Revision: 1, From: now.Add(-time.Minute), Until: now.Add(time.Hour), Grants: []enterprise.SiteGrant{{
		Operator: "admin-a", Role: operator.Administrator, Revision: 1, Level: "site", Permissions: []enterprise.Permission{{Action: "assign", Class: "inventory"}}}}}
	a.Config.EnterprisePolicyFile = filepath.Join(a.Config.StateDir, "policy.json")
	data, err := json.Marshal(policy)
	if err != nil || privatefile.WriteExclusive(a.Config.EnterprisePolicyFile, data) != nil {
		t.Fatal("policy fixture")
	}
	if err := ValidateTenantConfigs([]TenantConfig{a, b}); err != nil {
		t.Fatal("independent tenant baseline", err)
	}
	regionalConfig := regional.ActivityConfig{ActivityIdentity: regional.ActivityIdentity{Format: regional.ActivityAuthorityFormat, ID: uuid.NewString(), Backend: string(regional.SQLite), Scope: enterprise.EventScope{Binding: binding, Lineage: "synthetic-lineage"}}, SQLitePath: filepath.Join(a.Config.StateDir, "region.db")}
	a.Config.RegionalActivityConfig = filepath.Join(a.Config.StateDir, "region.json")
	data, err = json.Marshal(regionalConfig)
	if err != nil || privatefile.WriteExclusive(a.Config.RegionalActivityConfig, data) != nil {
		t.Fatal("regional fixture")
	}
	if err := a.Config.Validate(); err != nil {
		t.Fatal("valid standalone region configuration", err)
	}
	if err := ValidateTenantConfigs([]TenantConfig{a, b}); !errors.Is(err, ErrTenantCenter) {
		t.Fatal("unverified joint regional/tenant authority accepted", err)
	}
}

func TestRegionalActivityControl(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testRegionalActivityControl(t, regional.SQLite, nil, nil) })
	t.Run("PostgreSQL", func(t *testing.T) {
		portText, password := os.Getenv("SAHARA_TEST_PG_PORT"), os.Getenv("SAHARA_TEST_PG_PASSWORD")
		if portText == "" && password == "" {
			t.Skip("requires disposable PostgreSQL launcher")
		}
		port, err := strconv.ParseUint(portText, 10, 16)
		if err != nil || port < 1024 || len(password) < 20 {
			t.Fatal("invalid disposable test configuration")
		}
		cfg, err := pgx.ParseConfig("host=127.0.0.1 user=sahara_lab dbname=postgres sslmode=disable connect_timeout=5")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Port, cfg.Password, cfg.Fallbacks = uint16(port), password, nil
		admin := stdlib.OpenDB(*cfg)
		defer admin.Close()
		primary := regional.ReviewPostgres{Port: uint16(port), Database: "postgres", User: "sahara_lab", Password: password, Schema: "sahara_activity_" + strings.ReplaceAll(uuid.NewString(), "-", "")}
		older := primary
		older.Schema = "sahara_activity_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		for _, p := range []regional.ReviewPostgres{primary, older} {
			if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+p.Schema); err != nil {
				t.Fatal("disposable test schema", err)
			}
		}
		testRegionalActivityControl(t, regional.Postgres, &primary, &older)
	})
}

func testRegionalActivityControl(t *testing.T, backend regional.Backend, pg, olderPG *regional.ReviewPostgres) {
	t.Helper()
	ctx := t.Context()
	f, idp, certificate := organizationFixture(t, "https://localhost:9650")
	manager := organizationLogin(t, f, idp)
	home := configureNodeLabelDirectory(t, f, idp, manager, "regional-activity/east/store/resident-east")
	analystKey := provisionTestOperator(t, f, operator.Analyst)
	f.config.EnterprisePolicyFile = filepath.Join(f.config.StateDir, "regional-activity-policy.json")
	f.server.Config.EnterprisePolicyFile = f.config.EnterprisePolicyFile
	policy := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: home, Revision: 1, From: time.Now().Add(-time.Minute), Until: time.Now().Add(time.Hour), Grants: []enterprise.SiteGrant{
		{Operator: "staff-auditor", Role: operator.Administrator, Revision: 2, Level: "site", Permissions: []enterprise.Permission{{Action: "assign", Class: "inventory"}}},
		{Operator: "test-analyst", Role: operator.Analyst, Revision: 1, Level: "site", Permissions: []enterprise.Permission{{Action: "investigate", Class: "observations"}}},
	}}
	installSitePolicy(t, f, policy)
	start := func() *httptest.Server {
		s := httptest.NewUnstartedServer(f.server.Handler)
		s.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}
		s.StartTLS()
		t.Cleanup(s.Close)
		return s
	}
	server := start()
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS12}}}
	request := func(method, path, token string, body any) activityHTTPResult {
		return activityHTTP(client, server.URL, method, path, token, body)
	}
	const authPath, inputPath, legacyPath = "/api/v1/enterprise/activity-authorizations", "/internal/v2/activity", "/internal/v1/interact"
	grantFor := func(origin string) store.ActivityAuthorization {
		t.Helper()
		operation := activityOperation(origin)
		result := request("POST", authPath, manager, operation)
		requireActivityStatus(t, result, 200)
		var grant store.ActivityAuthorization
		if json.Unmarshal(result.body, &grant) != nil || !grant.Valid() {
			t.Fatal("invalid durable grant")
		}
		retry := request("POST", authPath, manager, operation)
		requireActivityStatus(t, retry, 200)
		if !bytes.Equal(result.body, retry.body) {
			t.Fatal("grant retry changed immutable authorization")
		}
		operation.Expires--
		requireActivityStatus(t, request("POST", authPath, manager, operation), 409)
		return grant
	}
	readReceipt := func(r activityHTTPResult, code int, status string) enterprise.EventReceipt {
		t.Helper()
		requireActivityStatus(t, r, code)
		var receipt enterprise.EventReceipt
		if json.Unmarshal(r.body, &receipt) != nil || receipt.Status != status {
			t.Fatal("unexpected activity result", string(r.body))
		}
		return receipt
	}
	old := activityObservation(grantFor("inspection"))
	oldReceipt := readReceipt(request("POST", inputPath, f.node, old), 200, "accepted")
	oldDifferent := old
	oldDifferent.Result = "failure"
	readReceipt(request("POST", inputPath, f.node, oldDifferent), 409, "quarantined")
	oldLegacy := activityObservation(grantFor("operations"))
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(oldLegacy)), 200)
	requireActivityStatus(t, request("POST", inputPath, f.node, oldLegacy), 409)
	server.Close()
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	writer, err := store.OpenWriter(ctx, filepath.Join(f.config.StateDir, "control.db"), f.config.AuditKey, "")
	if err != nil {
		t.Fatal(err)
	}
	source, err := writer.RegionalActivitySource(ctx, home)
	if err != nil || len(source.Changes) != 5 {
		t.Fatal("actual old activity migration source", len(source.Changes), err)
	}
	root, err := privatefile.MkdirTemp(t.TempDir(), "region-activity-")
	if err != nil {
		t.Fatal(err)
	}
	config := regional.ActivityConfig{ActivityIdentity: regional.ActivityIdentity{Format: regional.ActivityAuthorityFormat, ID: uuid.NewString(), Backend: string(backend), Scope: source.Scope}, Postgres: pg}
	older := config
	older.Postgres = olderPG
	if backend == regional.SQLite {
		config.SQLitePath = filepath.Join(root, "regional.db")
		older.SQLitePath = filepath.Join(root, "old.db")
	}
	key := []byte(f.config.AuditKey)
	importAuthority := func(c regional.ActivityConfig) regional.ActivityAuthorityStatus {
		t.Helper()
		a, err := regional.OpenConfiguredActivityAuthority(ctx, c, key, true)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		status, err := a.Import(ctx, source.Migration, source.Changes)
		if err != nil || status.Accepted != 1 || status.Grants != 2 || status.Conflicts != 2 || status.Checkpoint.Sequence != 6 {
			t.Fatal("real imported historical state", status, err)
		}
		return status
	}
	imported := importAuthority(config)
	if earlier := importAuthority(older); earlier.Checkpoint != imported.Checkpoint {
		t.Fatal("old coherent authority differs")
	}
	activation := store.RegionalActivityActivation{Checkpoint: imported.Checkpoint, Migration: source.Migration}
	wrong := activation
	wrong.Migration.SourceHead = strings.Repeat("d", 64)
	if err := writer.ActivateRegionalActivity(ctx, home, wrong); !errors.Is(err, store.ErrRegionalActivityChanged) {
		t.Fatal("mismatched source activated", err)
	}
	if unchanged, err := writer.RegionalActivitySource(ctx, home); err != nil || unchanged.Migration != source.Migration {
		t.Fatal("failed activation changed source", err)
	}
	verified, err := regional.VerifyConfiguredActivityAuthority(ctx, config, key, imported.Checkpoint)
	if err != nil || verified.Checkpoint != imported.Checkpoint {
		t.Fatal("independent imported authority", err)
	}
	if err := writer.ActivateRegionalActivity(ctx, home, activation); err != nil {
		t.Fatal(err)
	}
	// These are the ordinary old writer SQL/audit shapes on a disposable DB.
	// The persistent constraints must reject them even without new Go checks.
	if err := writer.Write(ctx, func(tx *sql.Tx) error {
		return writer.Audit(ctx, tx, "enterprise_activity_authorized", map[string]any{"operation_id": uuid.NewString()})
	}); err == nil || !strings.Contains(err.Error(), "regional activity authority required") {
		t.Fatal("old local grant writer was not fenced", err)
	}
	if _, err := writer.DB.ExecContext(ctx, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response,llm_done)
 SELECT ?,session_id,seq+100,created,target,method,signals,state,score,response,llm_done FROM events LIMIT 1`, oldReceipt.Event.ID); err == nil || !strings.Contains(err.Error(), "enterprise activity owns event identity") {
		t.Fatal("old ordinary event writer not fenced", err)
	}
	if _, err := writer.DB.ExecContext(ctx, `INSERT INTO ssh_lifecycle(id,connection_id,stage,created,observed_at,metadata,sealed,fingerprint) VALUES(?,'synthetic','closed',1,1,'{}','','')`, oldReceipt.Event.ID); err == nil || !strings.Contains(err.Error(), "enterprise activity owns event identity") {
		t.Fatal("old SSH identity writer not fenced", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	writeConfig := func(name string, c regional.ActivityConfig) string {
		t.Helper()
		path := filepath.Join(root, name)
		raw, err := json.Marshal(c)
		if err != nil || privatefile.WriteExclusive(path, raw) != nil {
			t.Fatal("private activity configuration")
		}
		return path
	}
	f.config.RegionalActivityConfig = writeConfig("regional.json", config)
	olderPath := writeConfig("older.json", older)
	open := func() {
		t.Helper()
		f.server, err = New(ctx, f.config)
		if err != nil {
			t.Fatal("normal configured control startup", err)
		}
		current := f.server
		t.Cleanup(func() { _ = current.Close() })
		server = start()
	}
	open()
	manager = organizationLogin(t, f, idp)
	analyst := loginTestOperator(t, f, analystKey)
	oldReplay := readReceipt(request("POST", inputPath, f.node, old), 200, "replayed")
	if !reflect.DeepEqual(oldReceipt.Event, oldReplay.Event) {
		t.Fatal("migration changed historical event receipt")
	}
	requireActivityStatus(t, request("GET", "/api/v1/enterprise/events/"+oldReceipt.Event.ID, analyst, nil), 200)
	requireActivityStatus(t, request("POST", authPath, analyst, activityOperation("test")), 403)
	countBusiness := func() [3]int {
		t.Helper()
		var n [3]int
		if err := f.server.Store.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM events), (SELECT COUNT(*) FROM sessions), (SELECT COUNT(*) FROM alerts)`).Scan(&n[0], &n[1], &n[2]); err != nil {
			t.Fatal(err)
		}
		return n
	}
	businessBefore := countBusiness()
	newInput := activityObservation(grantFor("exercise"))
	invalid := newInput
	invalid.Origin = "interaction"
	requireActivityStatus(t, request("POST", inputPath, f.node, invalid), 422)
	invalid = newInput
	invalid.Observation.Respond = true
	requireActivityStatus(t, request("POST", inputPath, f.node, invalid), 422)
	accepted := readReceipt(request("POST", inputPath, f.node, newInput), 200, "accepted")
	newReplay := readReceipt(request("POST", inputPath, f.node, newInput), 200, "replayed")
	if !reflect.DeepEqual(newReplay.Event, accepted.Event) {
		t.Fatal("regional replay changed first receipt")
	}
	changed := newInput
	changed.Result = "failure"
	duplicate := readReceipt(request("POST", inputPath, f.node, changed), 409, "quarantined")
	if again := readReceipt(request("POST", inputPath, f.node, changed), 409, "quarantined"); !reflect.DeepEqual(again, duplicate) {
		t.Fatal("regional quarantine was not idempotent")
	}
	got := request("GET", "/api/v1/enterprise/events/"+accepted.Event.ID, analyst, nil)
	requireActivityStatus(t, got, 200)
	var event enterprise.EventEnvelope
	if json.Unmarshal(got.body, &event) != nil || !reflect.DeepEqual(event, accepted.Event) {
		t.Fatal("normal GET did not use regional receipt")
	}
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(newInput)), 409)
	if countBusiness() != businessBefore {
		t.Fatal("regional internal activity changed visitor/session/alert counts")
	}
	legacyFirst := activityObservation(grantFor("operations"))
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(legacyFirst)), 200)
	requireActivityStatus(t, request("POST", inputPath, f.node, legacyFirst), 409)
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(legacyFirst)), 200)
	// First-wins across the preexisting v1 route and the real regional v2 path.
	concurrent := activityObservation(grantFor("test"))
	ready := make(chan struct{})
	results := make(chan activityHTTPResult, 2)
	go func() { <-ready; results <- request("POST", legacyPath, f.node, activityLegacy(concurrent)) }()
	go func() { <-ready; results <- request("POST", inputPath, f.node, concurrent) }()
	close(ready)
	x, y := <-results, <-results
	if x.err != nil || y.err != nil || !(x.status == 200 && y.status == 409 || x.status == 409 && y.status == 200) {
		t.Fatal("shared ID first winner", x.status, y.status, x.err, y.err)
	}
	revoked := activityObservation(grantFor("operations"))
	if _, ok := f.server.operatorSessions.End(manager); !ok {
		t.Fatal("manager session")
	}
	requireActivityStatus(t, request("POST", inputPath, f.node, revoked), 403)
	manager = organizationLogin(t, f, idp)
	stale := activityObservation(grantFor("inspection"))
	policy.Revision++
	installSitePolicy(t, f, policy)
	requireActivityStatus(t, request("POST", inputPath, f.node, stale), 403)
	failedAck := activityObservation(grantFor("generation"))
	before, err := f.server.Store.RegionalActivityFence(ctx)
	if err != nil || before.Pending != nil {
		t.Fatal("local pre-failure fence", err)
	}
	if _, err := f.server.Store.DB.ExecContext(ctx, `CREATE TRIGGER test_fail_activity_confirmation BEFORE INSERT ON audit WHEN NEW.action='regional_activity_confirmed' BEGIN SELECT RAISE(ABORT,'synthetic confirmation failure'); END`); err != nil {
		t.Fatal(err)
	}
	requireActivityStatus(t, request("POST", inputPath, f.node, failedAck), 503)
	pending, err := f.server.Store.RegionalActivityFence(ctx)
	if err != nil || pending.Pending == nil || pending.Pending.EventID != failedAck.Observation.EventID.String() || pending.Confirmed != before.Confirmed {
		t.Fatal("failed acknowledgement did not preserve local fence", err)
	}
	actual, err := regional.VerifyConfiguredActivityAuthority(ctx, config, key, pending.Confirmed)
	if err != nil || actual.Checkpoint.Sequence != pending.Confirmed.Sequence+1 {
		t.Fatal("region did not actually commit before local failure", actual, err)
	}
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(failedAck)), 409)
	requireActivityStatus(t, request("GET", "/api/v1/enterprise/events/"+failedAck.Observation.EventID.String(), analyst, nil), 503)
	if _, err := f.server.Store.DB.ExecContext(ctx, `DROP TRIGGER test_fail_activity_confirmation`); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	open()
	continued := readReceipt(request("POST", inputPath, f.node, failedAck), 200, "replayed")
	if !reflect.DeepEqual(continued.Event, pending.Pending.Change.Accepted.Receipt.Event) {
		t.Fatal("restart changed actual durable receipt")
	}
	confirmed, err := f.server.Store.RegionalActivityFence(ctx)
	if err != nil || confirmed.Pending != nil || confirmed.Confirmed != actual.Checkpoint {
		t.Fatal("restart did not complete confirmation", err)
	}
	var rawPending, oldLocal, copied int
	if err := f.server.Store.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM regional_activity_pending), (SELECT COUNT(*) FROM audit WHERE action='enterprise_activity_accepted'),
 (SELECT COUNT(*) FROM audit WHERE action IN ('regional_activity_reserved','regional_activity_confirmed') AND (json_type(detail,'$.receipt') IS NOT NULL OR json_type(detail,'$.grant') IS NOT NULL))`).Scan(&rawPending, &oldLocal, &copied); err != nil || rawPending != 0 || oldLocal != 1 || copied != 0 {
		t.Fatal("local authority contains duplicate regional business records", rawPending, oldLocal, copied, err)
	}
	// Stop at the other durable boundary, before sending an already-adopted
	// intent to the region. Real startup must complete it without new input.
	manager = organizationLogin(t, f, idp)
	beforeRegion := activityObservation(grantFor("test"))
	previous, err := f.server.Store.RegionalActivityFence(ctx)
	if err != nil || previous.Pending != nil {
		t.Fatal("pre-commit local fence", err)
	}
	regionState, found, regionStatus, err := f.server.regionalActivity.Read(ctx, beforeRegion.Authorization, "", previous.Confirmed)
	if err != nil || !found || regionState.Accepted != nil {
		t.Fatal("unused regional grant", err)
	}
	preparedReceipt, prepared, err := f.server.Store.PrepareRegionalActivityAdmission(ctx, home, "edge-01", 1, beforeRegion, regionState, found, regionStatus.Checkpoint, func(issuer store.ActivityIssuer, now time.Time) error {
		return f.server.validateActivityIssuer(ctx, home, issuer, now)
	})
	if err != nil || prepared == nil {
		t.Fatal("durable local intent before region I/O", err)
	}
	if unchanged, err := regional.VerifyConfiguredActivityAuthority(ctx, config, key, previous.Confirmed); err != nil || unchanged.Checkpoint != previous.Confirmed {
		t.Fatal("pending local intent already changed region", err)
	}
	server.Close()
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", olderPath} {
		wrong := f.config
		wrong.RegionalActivityConfig = path
		if unexpected, err := New(ctx, wrong); err == nil {
			unexpected.Close()
			t.Fatal("normal startup accepted missing or older regional authority")
		}
	}
	open()
	analyst = loginTestOperator(t, f, analystKey)
	requireActivityStatus(t, request("GET", "/api/v1/enterprise/events/"+continued.Event.ID, analyst, nil), 200)
	if replay := readReceipt(request("POST", inputPath, f.node, beforeRegion), 200, "replayed"); !reflect.DeepEqual(replay.Event, preparedReceipt.Event) {
		t.Fatal("restart changed pre-region adopted intent")
	}
	final, err := f.server.Store.RegionalActivityFence(ctx)
	if err != nil || final.Pending != nil || final.Confirmed.Sequence != previous.Confirmed.Sequence+1 {
		t.Fatal("restart did not commit locally reserved intent", err)
	}
	rotated, err := f.server.Registry.Credential(ctx, "edge-01", 1, true)
	if err != nil || rotated["sensor_token"] == nil {
		t.Fatal("node rotation fixture", err)
	}
	requireActivityStatus(t, request("POST", inputPath, f.node, beforeRegion), 401)
	requireActivityStatus(t, request("POST", inputPath, rotated["sensor_token"].(string), beforeRegion), 403)
	// Model a partial restore of only the first inventory fingerprint in this
	// disposable control database. The unchanged signed audit and region alone
	// cannot establish that its restored site lineage still matches.
	if result, err := f.server.Store.DB.ExecContext(ctx, `UPDATE enterprise_inventory SET digest=? WHERE revision=1`, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	} else if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		t.Fatal("partial local restore fixture", changed, err)
	}
	server.Close()
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	if unexpectedlyReady, err := New(ctx, f.config); err == nil {
		unexpectedlyReady.Close()
		t.Fatal("normal startup accepted a partially restored local lineage")
	}
	t.Logf("actual %s regional authority migrated five old changes, shared event-ID race %d/%d, pre-region and post-region local failure recovery, exact receipts and independent prefix %d, old and absent authority refused", backend, x.status, y.status, final.Confirmed.Sequence)
}
