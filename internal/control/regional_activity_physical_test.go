package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// The physical launcher runs each phase in a new process. This private fixture
// retains only synthetic credentials and the expected immutable receipt.
type activityPhysicalFixture struct {
	Config        config.Config
	Identity      enterprise.ActivityAuthorityIdentity
	NodeToken     string
	Input         store.ActivitySubmission
	ReceiptSHA256 string
}

type activityPhysicalProof struct {
	Region        enterprise.ActivityCheckpoint `json:"region"`
	Confirmed     enterprise.ActivityCheckpoint `json:"confirmed"`
	Pending       bool                          `json:"pending"`
	PendingSHA256 string                        `json:"pending_change_sha256"`
	Grants        int                           `json:"grants"`
	Accepted      int                           `json:"accepted"`
	Conflicts     int                           `json:"conflicts"`
	ReceiptSHA256 string                        `json:"expected_receipt_sha256"`
}

func activityPhysicalWrite(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		err = privatefile.WriteExclusive(path, raw)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := privatefile.StatRegular(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func activityPhysicalDigest(t *testing.T, receipt enterprise.EventReceipt) string {
	t.Helper()
	receipt.Status = "accepted"
	raw, err := json.Marshal(receipt)
	if err != nil || receipt.ContentDigest == "" {
		t.Fatal("missing authoritative receipt")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (f *activityPhysicalFixture) regionConfig(root string, pg *regional.ReviewPostgres) regional.ActivityConfig {
	c := regional.ActivityConfig{ActivityIdentity: f.Identity}
	if pg == nil {
		c.SQLitePath = filepath.Join(root, "region.db")
	} else {
		copy := *pg
		copy.Schema = "sahara_activity_" + strings.ReplaceAll(f.Identity.ID, "-", "")
		c.Postgres = &copy
	}
	return c
}

func activityPhysicalSeed(t *testing.T, root string, pg *regional.ReviewPostgres) activityPhysicalFixture {
	t.Helper()
	ctx := t.Context()
	secret := func() string { return uuid.NewString() + uuid.NewString() }
	cfg := config.Defaults()
	cfg.StateDir = filepath.Join(root, "state")
	cfg.AdminToken, cfg.SensorToken, cfg.AuditKey, cfg.PrivacyKey = secret(), secret(), secret(), secret()
	cfg.AllowLegacy = false
	cfg.EnterpriseSite = "regional-activity/east/store/resident-east"
	binding, err := enterprise.ParseBinding(cfg.EnterpriseSite)
	if err != nil {
		t.Fatal(err)
	}
	// The normal account registry and sessions are used with a provisioned
	// synthetic OIDC subject. No provider request is made in this storage test.
	const issuer = "https://127.0.0.1:1"
	cfg.ControlURL = "https://localhost:9650"
	cfg.OperatorOIDCFile = filepath.Join(root, "staff.oidc.json")
	cfg.ControlTLSCert, cfg.ControlTLSKey = "httptest.pem", "httptest.key"
	activityPhysicalWrite(t, cfg.OperatorOIDCFile, map[string]any{"origin": cfg.ControlURL, "issuer": issuer,
		"authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
		"client_id": fixtureClient, "client_secret": secret(), "required_acr": "urn:fixture:staff"})
	s, err := New(ctx, cfg)
	if err != nil {
		t.Fatal("initial private control", err)
	}
	defer s.Close()
	created, err := s.Registry.Create(ctx, nodes.CreateInput{ID: "edge-01", Label: "Synthetic control node", ControlURL: cfg.ControlURL})
	if err != nil {
		t.Fatal(err)
	}
	f := activityPhysicalFixture{Config: cfg}
	deployment, _ := created["deployment_env"].(string)
	for _, line := range strings.Split(deployment, "\n") {
		if token, ok := strings.CutPrefix(line, "TRAP_SENSOR_TOKEN="); ok {
			f.NodeToken = token
		}
	}
	if f.NodeToken == "" {
		t.Fatal("missing private node token")
	}
	change := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic-confirmation", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	view, err := s.Store.Inventory(ctx, binding, &change, false)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = view.Digest
	if _, err := s.Store.Inventory(ctx, binding, &change, true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := s.operatorRegistry().Apply(ctx, operator.Mutation{ID: "admin-a", Action: "enroll", Role: operator.Administrator, Lifetime: time.Hour,
		Identity: operator.Identity{Issuer: issuer, ClientID: fixtureClient, Subject: fixtureSubject}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.operatorRegistry().Apply(ctx, operator.Mutation{ID: "analyst-a", Action: "enroll", Role: operator.Analyst, Lifetime: time.Hour,
		Identity: operator.Identity{Issuer: issuer, ClientID: fixtureClient, Subject: "synthetic-analyst"}}, now); err != nil {
		t.Fatal(err)
	}
	f.Config.EnterprisePolicyFile = filepath.Join(root, "policy.json")
	activityPhysicalWrite(t, f.Config.EnterprisePolicyFile, enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: binding, Revision: 1, From: now.Add(-time.Minute), Until: now.Add(time.Hour), Grants: []enterprise.SiteGrant{
		{Operator: "admin-a", Role: operator.Administrator, Revision: 1, Level: "site", Permissions: []enterprise.Permission{{Action: "assign", Class: "inventory"}}},
		{Operator: "analyst-a", Role: operator.Analyst, Revision: 1, Level: "site", Permissions: []enterprise.Permission{{Action: "investigate", Class: "observations"}}},
	}})
	source, err := s.Store.RegionalActivitySource(ctx, binding)
	if err != nil || len(source.Changes) != 0 {
		t.Fatal("unexpected source history", err)
	}
	backend := regional.SQLite
	if pg != nil {
		backend = regional.Postgres
	}
	f.Identity = enterprise.ActivityAuthorityIdentity{Format: enterprise.ActivityAuthorityFormat, ID: uuid.NewString(), Backend: string(backend), Scope: source.Scope}
	c := f.regionConfig(root, pg)
	if c.Postgres != nil {
		p, err := pgx.ParseConfig("host=127.0.0.1 user=sahara_lab dbname=postgres sslmode=disable connect_timeout=5")
		if err != nil {
			t.Fatal(err)
		}
		p.Port, p.Password, p.Fallbacks = pg.Port, pg.Password, nil
		admin := stdlib.OpenDB(*p)
		_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+c.Postgres.Schema)
		admin.Close()
		if err != nil {
			t.Fatal("private activity schema", err)
		}
	}
	a, err := regional.OpenConfiguredActivityAuthority(ctx, c, []byte(cfg.AuditKey), true)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := a.Import(ctx, source.Migration, source.Changes)
	closeErr := a.Close()
	if err != nil || closeErr != nil || imported.Checkpoint.Sequence != 1 {
		t.Fatal("empty authority migration", err, closeErr)
	}
	if _, err := regional.VerifyConfiguredActivityAuthority(ctx, c, []byte(cfg.AuditKey), imported.Checkpoint); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.ActivateRegionalActivity(ctx, binding, store.RegionalActivityActivation{Checkpoint: imported.Checkpoint, Migration: source.Migration}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f.Config.RegionalActivityConfig = filepath.Join(root, "region.json")
	return f
}

func activityPhysicalInspect(t *testing.T, root string, f activityPhysicalFixture, pg *regional.ReviewPostgres, stale bool) activityPhysicalProof {
	t.Helper()
	ctx := t.Context()
	dsn, err := sqliteutil.DSN(filepath.Join(f.Config.StateDir, "control.db"), url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	local := &store.Store{DB: db, AuditKey: []byte(f.Config.AuditKey)}
	fence, err := local.RegionalActivityFence(ctx)
	if err != nil || fence == nil {
		t.Fatal("independent signed local fence", err)
	}
	var events, sessions, alerts int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM events),(SELECT COUNT(*) FROM sessions),(SELECT COUNT(*) FROM alerts)`).Scan(&events, &sessions, &alerts); err != nil || events+sessions+alerts != 0 {
		t.Fatal("unrelated visitor accounting changed", err)
	}
	c := f.regionConfig(root, pg)
	status, err := regional.VerifyConfiguredActivityAuthority(ctx, c, []byte(f.Config.AuditKey), fence.Activation.Checkpoint, fence.Confirmed)
	if stale {
		if err == nil {
			t.Fatal("stale physical replica met the independently confirmed prefix")
		}
		status, err = regional.VerifyConfiguredActivityAuthority(ctx, c, []byte(f.Config.AuditKey), fence.Activation.Checkpoint)
		if err != nil || status.Checkpoint.Sequence >= fence.Confirmed.Sequence {
			t.Fatal("missing independently valid stale snapshot", err)
		}
	}
	if err != nil || status.Migration == nil || *status.Migration != fence.Activation.Migration {
		t.Fatal("independent regional checkpoint", err)
	}
	var pending string
	if fence.Pending != nil {
		if fence.Pending.Change.Accepted == nil || activityPhysicalDigest(t, fence.Pending.Change.Accepted.Receipt) != f.ReceiptSHA256 {
			t.Fatal("pending intent receipt changed")
		}
		pending, err = fence.Pending.Change.SHA256()
		if err != nil || pending != fence.Pending.ChangeSHA256 {
			t.Fatal("pending signed change digest changed", err)
		}
	}
	return activityPhysicalProof{Region: status.Checkpoint, Confirmed: fence.Confirmed, Pending: fence.Pending != nil, PendingSHA256: pending, Grants: status.Grants, Accepted: status.Accepted, Conflicts: status.Conflicts, ReceiptSHA256: f.ReceiptSHA256}
}

func activityPhysicalPhase(t *testing.T, root, phase string, pg *regional.ReviewPostgres) activityPhysicalProof {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(root, "fixture.json")
	var f activityPhysicalFixture
	if phase == "seed" {
		f = activityPhysicalSeed(t, root, pg)
	} else {
		if _, err := privatefile.StatRegular(path); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(raw, &f) != nil || !f.Identity.Valid() || f.Config.StateDir != filepath.Join(root, "state") || f.Config.RegionalActivityConfig != filepath.Join(root, "region.json") {
			t.Fatal("invalid private fixture")
		}
	}
	if phase == "inspect" || phase == "stale" {
		return activityPhysicalInspect(t, root, f, pg, phase == "stale")
	}
	activityPhysicalWrite(t, f.Config.RegionalActivityConfig, f.regionConfig(root, pg))
	s, err := New(ctx, f.Config)
	if err != nil {
		t.Fatal("normal configured control startup", err)
	}
	defer s.Close()
	server := httptest.NewTLSServer(s.Handler)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	request := func(token string, method string, route string, body any) activityHTTPResult {
		return activityHTTP(client, server.URL, method, route, token, body)
	}
	now := time.Now()
	a, err := s.operatorRegistry().Active(ctx, "admin-a", now)
	if err != nil {
		t.Fatal(err)
	}
	_, manager, err := s.operatorSessions.StartOIDC(a, now, now.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	const inputPath = "/internal/v2/activity"
	readReceipt := func(result activityHTTPResult, status string) enterprise.EventReceipt {
		t.Helper()
		requireActivityStatus(t, result, http.StatusOK)
		var receipt enterprise.EventReceipt
		if json.Unmarshal(result.body, &receipt) != nil || receipt.Status != status {
			t.Fatal("receipt status", status)
		}
		return receipt
	}
	switch phase {
	case "seed", "postcommit", "precommit":
		issued := request(manager, "POST", "/api/v1/enterprise/activity-authorizations", activityOperation("inspection"))
		requireActivityStatus(t, issued, http.StatusOK)
		var grant store.ActivityAuthorization
		if json.Unmarshal(issued.body, &grant) != nil || !grant.Valid() {
			t.Fatal("invalid normal grant")
		}
		f.Input = activityObservation(grant)
		switch phase {
		case "seed":
			f.ReceiptSHA256 = activityPhysicalDigest(t, readReceipt(request(f.NodeToken, "POST", inputPath, f.Input), "accepted"))
		case "postcommit":
			if _, err := s.Store.DB.ExecContext(ctx, `CREATE TRIGGER test_activity_physical_confirm BEFORE INSERT ON audit WHEN NEW.action='regional_activity_confirmed' BEGIN SELECT RAISE(ABORT,'synthetic confirmation interrupted'); END`); err != nil {
				t.Fatal(err)
			}
			requireActivityStatus(t, request(f.NodeToken, "POST", inputPath, f.Input), http.StatusServiceUnavailable)
			if _, err := s.Store.DB.ExecContext(ctx, `DROP TRIGGER test_activity_physical_confirm`); err != nil {
				t.Fatal(err)
			}
			fence, err := s.Store.RegionalActivityFence(ctx)
			if err != nil || fence == nil || fence.Pending == nil || fence.Pending.Change.Accepted == nil {
				t.Fatal("missing durable postcommit intent", err)
			}
			f.ReceiptSHA256 = activityPhysicalDigest(t, fence.Pending.Change.Accepted.Receipt)
		case "precommit":
			fence, err := s.Store.RegionalActivityFence(ctx)
			if err != nil || fence == nil || fence.Pending != nil {
				t.Fatal("preparation fence", err)
			}
			state, found, status, err := s.regionalActivity.Read(ctx, f.Input.Authorization, "", fence.Confirmed)
			if err != nil || status.Checkpoint != fence.Confirmed {
				t.Fatal("preparation checkpoint", err)
			}
			receipt, intent, err := s.Store.PrepareRegionalActivityAdmission(ctx, f.Identity.Scope.Binding, "edge-01", 1, f.Input, state, found, fence.Confirmed, func(issuer store.ActivityIssuer, at time.Time) error {
				return s.validateActivityIssuer(ctx, f.Identity.Scope.Binding, issuer, at)
			})
			if err != nil || intent == nil || receipt.Status != "accepted" {
				t.Fatal("actual local durable preparation", err)
			}
			f.ReceiptSHA256 = activityPhysicalDigest(t, receipt)
		}
	case "takeover", "return":
		// Normal startup completes only the already signed intent. An actual
		// authenticated replay must return the exact first immutable receipt.
		replay := readReceipt(request(f.NodeToken, "POST", inputPath, f.Input), "replayed")
		if activityPhysicalDigest(t, replay) != f.ReceiptSHA256 {
			t.Fatal("restart changed immutable activity receipt")
		}
		// Verify the normal authorized read uses the same authority. The site
		// administrator has inventory approval, so read as an independently
		// provisioned analyst in the contract's fixed policy.
		if replay.Event.ID != f.Input.Observation.EventID.String() {
			t.Fatal("wrong recovered activity identity")
		}
		analyst, err := s.operatorRegistry().Active(ctx, "analyst-a", now)
		if err != nil {
			t.Fatal(err)
		}
		_, reader, err := s.operatorSessions.StartOIDC(analyst, now, now.Add(10*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		got := request(reader, "GET", "/api/v1/enterprise/events/"+replay.Event.ID, nil)
		requireActivityStatus(t, got, http.StatusOK)
		var read enterprise.EventEnvelope
		if json.Unmarshal(got.body, &read) != nil || !reflect.DeepEqual(read, replay.Event) {
			t.Fatal("normal read changed recovered envelope")
		}
	default:
		t.Fatal("unexpected private phase")
	}
	server.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	activityPhysicalWrite(t, path, f)
	return activityPhysicalInspect(t, root, f, pg, false)
}

func TestRegionalActivityPhysicalFixture(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "activity-physical-")
	if err != nil {
		t.Fatal(err)
	}
	older, err := privatefile.MkdirTemp(t.TempDir(), "activity-stale-")
	if err != nil {
		t.Fatal(err)
	}
	var seed activityPhysicalProof
	for _, step := range []struct {
		phase               string
		regional, confirmed int64
		pending             bool
		grants, accepted    int
	}{
		{"seed", 3, 3, false, 1, 1}, {"postcommit", 5, 4, true, 2, 2}, {"takeover", 5, 5, false, 2, 2}, {"precommit", 6, 6, true, 3, 2}, {"return", 7, 7, false, 3, 3},
	} {
		p := activityPhysicalPhase(t, root, step.phase, nil)
		if p.Region.Sequence != step.regional || p.Confirmed.Sequence != step.confirmed || p.Pending != step.pending || p.Grants != step.grants || p.Accepted != step.accepted || p.Conflicts != 0 {
			t.Fatal("physical contract fixture state", step.phase, p)
		}
		if got := activityPhysicalPhase(t, root, "inspect", nil); got != p {
			t.Fatal("independent reopened proof changed", step.phase)
		}
		switch step.phase {
		case "seed":
			// Snapshot the closed synthetic region. The independent old-prefix
			// rejection below exercises the same observer as the PG standby.
			seed = p
			raw, err := os.ReadFile(filepath.Join(root, "region.db"))
			if err != nil || privatefile.WriteExclusive(filepath.Join(older, "region.db"), raw) != nil {
				t.Fatal("cannot preserve closed seed snapshot", err)
			}
		case "postcommit":
			var f activityPhysicalFixture
			raw, err := os.ReadFile(filepath.Join(root, "fixture.json"))
			if err != nil || json.Unmarshal(raw, &f) != nil {
				t.Fatal("cannot read private expected receipt", err)
			}
			stale := activityPhysicalInspect(t, older, f, nil, true)
			if stale.Region != seed.Region || stale.Confirmed != p.Confirmed || stale.PendingSHA256 != p.PendingSHA256 || stale.ReceiptSHA256 != p.ReceiptSHA256 {
				t.Fatal("old snapshot evidence differs", stale)
			}
		}
	}
}

// Invoked only by the existing private disposable PostgreSQL launcher; no
// system database, host, schema, or source path may be supplied to the helper.
func TestRegionalActivityPhysical(t *testing.T) {
	phase := os.Getenv("SAHARA_ACTIVITY_PHASE")
	if phase == "" {
		t.Skip("requires disposable physical PostgreSQL launcher")
	}
	root := os.Getenv("SAHARA_ACTIVITY_ROOT")
	parent := filepath.Dir(root)
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || parent != filepath.Clean(os.TempDir()) || !strings.HasPrefix(filepath.Base(parent), "sahara-regional-") ||
		(filepath.Base(root) != "activity-r1" && filepath.Base(root) != "activity-r2" && filepath.Base(root) != "activity-r3") || privatefile.CheckDirectory(root) != nil || privatefile.CheckDirectory(parent) != nil {
		t.Fatal("invalid disposable activity fixture directory")
	}
	port, err := strconv.ParseUint(os.Getenv("SAHARA_TEST_PG_PORT"), 10, 16)
	password := os.Getenv("SAHARA_TEST_PG_PASSWORD")
	if err != nil || port < 1024 || len(password) < 20 {
		t.Fatal("invalid disposable PostgreSQL configuration")
	}
	switch phase {
	case "seed", "inspect", "stale", "postcommit", "takeover", "precommit", "return":
	default:
		t.Fatal("invalid private activity phase")
	}
	pg := regional.ReviewPostgres{Port: uint16(port), Database: "postgres", User: "sahara_lab", Password: password}
	p := activityPhysicalPhase(t, root, phase, &pg)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("ACTIVITY %s\n", raw)
}
