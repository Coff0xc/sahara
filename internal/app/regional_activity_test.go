package app

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestRegionalActivityAuthorityCLI(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testRegionalActivityAuthorityCLI(t, regional.SQLite, nil) })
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
		p := regional.ReviewPostgres{Port: uint16(port), Database: "postgres", User: "sahara_lab", Password: password, Schema: "sahara_activity_" + strings.ReplaceAll(uuid.NewString(), "-", "")}
		if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+p.Schema); err != nil {
			t.Fatal("disposable test schema", err)
		}
		testRegionalActivityAuthorityCLI(t, regional.Postgres, &p)
	})
}

func testRegionalActivityAuthorityCLI(t *testing.T, backend regional.Backend, pg *regional.ReviewPostgres) {
	t.Helper()
	ctx := t.Context()
	root := siteSnapshotFolder(t)
	targetRoot := siteSnapshotFolder(t)
	profile := filepath.Join(root, ".env")
	path := filepath.Join(root, "control.db")
	if err := Run(ctx, []string{"init", "--output", profile}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	b, _ := enterprise.ParseBinding("synthetic/east/site-a/east")
	policyPath := filepath.Join(root, "policy.json")
	now := time.Now().UTC()
	policy := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: b, Revision: 1, From: now.Add(-time.Minute), Until: now.Add(time.Hour), Grants: []enterprise.SiteGrant{{
		Operator: "admin-a", Role: operator.Administrator, Revision: 1, Level: "site", Permissions: []enterprise.Permission{{Action: "assign", Class: "inventory"}}}}}
	raw, err := json.Marshal(policy)
	if err != nil || privatefile.WriteExclusive(policyPath, raw) != nil {
		t.Fatal("private policy")
	}
	updateWrite(t, profile, append(updateRead(t, profile), []byte("\nTRAP_ENTERPRISE_SITE="+b.Key()+"\nTRAP_ENTERPRISE_POLICY_FILE="+policyPath+"\n")...))
	cfg, err := config.LoadDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	key := []byte(cfg.AuditKey)
	t.Setenv("TRAP_AUDIT_KEY", cfg.AuditKey)
	db, err := store.OpenWriter(ctx, path, cfg.AuditKey, "")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := nodes.New(db, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Create(ctx, nodes.CreateInput{ID: "node-01", Label: "Synthetic node", ControlURL: "https://localhost:9000"}); err != nil {
		t.Fatal(err)
	}
	change := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic-approval", Assignments: []enterprise.Assignment{{Node: "node-01", Generation: 1, Zone: "office"}}}
	preview, err := db.Inventory(ctx, b, &change, false)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = preview.Digest
	if _, err := db.Inventory(ctx, b, &change, true); err != nil {
		t.Fatal(err)
	}
	account := operator.Account{ID: "admin-a", Role: operator.Administrator, Login: operator.OIDC, Revision: 1, Issued: now.Add(-time.Minute).Unix(), Expires: now.Add(time.Hour).Unix(), Status: "active"}
	contextWithActor := store.WithActor(ctx, "operator:admin-a", operator.Administrator, "synthetic-reference")
	approve := func(at time.Time) (store.ActivityIssuer, error) {
		digest, err := policy.Authorize(b, account, enterprise.Permission{Action: "assign", Class: "inventory"}, at)
		return store.ActivityIssuer{Account: account, Session: "synthetic-reference", Policy: digest, Expires: now.Add(10 * time.Minute).Unix()}, err
	}
	op := store.ActivityAuthorizationInput{Operation: uuid.NewString(), Node: "node-01", Generation: 1, Origin: "inspection", Expires: now.Add(time.Minute).Unix()}
	grant, err := db.AuthorizeEnterpriseActivity(contextWithActor, b, op, approve)
	if err != nil {
		t.Fatal(err)
	}
	input := store.ActivitySubmission{Authorization: grant.Operation, EventInput: enterprise.EventInput{Version: 2, Origin: grant.Origin, Observed: time.Now().UTC(), Clock: "unknown", Result: "success",
		Observation: model.Observation{EventID: uuid.MustParse(grant.EventID), SensorID: "node-01-http", Transport: "http", Method: "GET", Target: "status", SessionKey: strings.Repeat("0", 64), PeerRef: strings.Repeat("0", 24)}}}
	if receipt, err := db.AdmitEnterpriseActivity(ctx, b, "node-01", 1, input, func(store.ActivityIssuer, time.Time) error { return nil }); err != nil || receipt.Status != "accepted" {
		t.Fatal("old local activity", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	run := func(ok bool, args ...string) []byte {
		t.Helper()
		var out, diagnostics bytes.Buffer
		err := Run(ctx, append([]string{"regional-activity"}, args...), &out, &diagnostics)
		if (err == nil) != ok || !ok && out.Len() != 0 || strings.Contains(out.String()+diagnostics.String(), cfg.AuditKey) || pg != nil && strings.Contains(out.String()+diagnostics.String(), pg.Password) {
			t.Fatal("CLI outcome", err)
		}
		return out.Bytes()
	}
	oldBytes := updateRead(t, path)
	var source regionalActivityReport
	if json.Unmarshal(run(true, "preview", "--state-dir", root), &source) != nil || source.Scope.Binding != b || source.Migration.SourceHead == "" || source.Grants != 1 || source.Accepted != 1 || source.Conflicts != 0 || source.Activated {
		t.Fatal("actual source preview", source)
	}
	if !bytes.Equal(oldBytes, updateRead(t, path)) {
		t.Fatal("preview modified source")
	}
	target := regional.ActivityConfig{ActivityIdentity: regional.ActivityIdentity{Format: regional.ActivityAuthorityFormat, ID: uuid.NewString(), Backend: string(backend), Scope: source.Scope}, Postgres: pg}
	if backend == regional.SQLite {
		target.SQLitePath = filepath.Join(targetRoot, "region.db")
	}
	configPath := filepath.Join(targetRoot, "activity.json")
	raw, err = json.Marshal(target)
	if err != nil || privatefile.WriteExclusive(configPath, raw) != nil {
		t.Fatal("private regional config")
	}
	updateWrite(t, profile, append(updateRead(t, profile), []byte("\nTRAP_REGIONAL_ACTIVITY_CONFIG="+configPath+"\n")...))
	run(false, "verify", "--config", configPath)
	var initial regional.ActivityAuthorityStatus
	if json.Unmarshal(run(true, "init", "--config", configPath), &initial) != nil || initial.Checkpoint.Sequence != 0 {
		t.Fatal("initial target")
	}
	migrateArgs := []string{"migrate", "--state-dir", root, "--config", configPath, "--expect-source-head"}
	run(false, append(append([]string{}, migrateArgs...), strings.Repeat("a", 64))...)
	if !bytes.Equal(oldBytes, updateRead(t, path)) {
		t.Fatal("wrong expected source mutated primary")
	}
	var unchanged regional.ActivityAuthorityStatus
	if json.Unmarshal(run(true, "verify", "--config", configPath, "--expect-head", initial.Checkpoint.Head), &unchanged) != nil || unchanged.Checkpoint != initial.Checkpoint {
		t.Fatal("wrong source mutated target")
	}
	if backend == regional.SQLite {
		// Both targets are legitimate initialized isolated databases, but the
		// current private on-disk configuration names only the first. A crash
		// or replacement between configuration observation and activation must
		// not bind the source to a different identity.
		alternate := target
		alternate.ID = uuid.NewString()
		alternate.SQLitePath = filepath.Join(targetRoot, "other-region.db")
		a, err := regional.OpenConfiguredActivityAuthority(ctx, alternate, key, true)
		if err != nil {
			t.Fatal(err)
		}
		alternateInitial, err := a.Checkpoint(ctx)
		if err != nil || a.Close() != nil {
			t.Fatal(err)
		}
		if _, err := migrateRegionalActivity(ctx, root, configPath, alternate, source.Migration.SourceHead, true); err == nil {
			t.Fatal("activation accepted a target different from the installed private configuration")
		}
		if !bytes.Equal(oldBytes, updateRead(t, path)) {
			t.Fatal("configuration replacement modified source")
		}
		if actual, err := regional.VerifyConfiguredActivityAuthority(ctx, alternate, key, alternateInitial); err != nil || actual.Checkpoint != alternateInitial {
			t.Fatal("configuration replacement changed unintended target", err)
		}
	}
	var first, replay regionalActivityReport
	if json.Unmarshal(run(true, append(migrateArgs, source.Migration.SourceHead)...), &first) != nil || !first.Activated || first.Checkpoint == nil || first.Checkpoint.Sequence != 3 || first.Migration != source.Migration {
		t.Fatal("CLI activation failed", first)
	}
	if json.Unmarshal(run(true, append(migrateArgs, source.Migration.SourceHead)...), &replay) != nil || replay.Checkpoint == nil || *first.Checkpoint != *replay.Checkpoint {
		t.Fatal("exact migration retry changed authority", replay)
	}
	run(true, "verify", "--config", configPath, "--expect-head", first.Checkpoint.Head)
	t.Setenv("TRAP_AUDIT_KEY", cfg.AuditKey)
	if err := Run(ctx, []string{"control-recovery-verify", "--database", path}, io.Discard, io.Discard); err != nil {
		t.Fatal("actual restored local authority validation", err)
	}
	// Pair the already-activated source, reserve a real next intent, and
	// recover it from the mirrored local data before confirming the region.
	replica := filepath.Join(siteSnapshotFolder(t), "mirror.db")
	paired, err := store.OpenWriter(ctx, path, cfg.AuditKey, replica)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := regional.OpenConfiguredActivityAuthority(ctx, target, key, false)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()
	op.Operation = uuid.NewString()
	state, found, status, err := authority.Read(ctx, op.Operation, "", *first.Checkpoint)
	if err != nil || found {
		t.Fatal("new operation lookup", err)
	}
	_, intent, err := paired.PrepareRegionalActivityGrant(contextWithActor, b, op, state, found, status.Checkpoint, status.Grants, approve)
	if err != nil || intent == nil {
		t.Fatal("real mirrored pending intent", err)
	}
	if err := paired.Close(); err != nil {
		t.Fatal(err)
	}
	restoredPath := filepath.Join(siteSnapshotFolder(t), "restored.db")
	if err := store.MaterializeReplica(ctx, replica, restoredPath, cfg.AuditKey); err != nil {
		t.Fatal("materialize actual pending replica", err)
	}
	restored, err := store.OpenWriter(ctx, restoredPath, cfg.AuditKey, "")
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	fence, err := restored.RegionalActivityFence(ctx)
	if err != nil || fence.Pending == nil || fence.Pending.Change.Key() != intent.Change.Key() || fence.Confirmed != *first.Checkpoint {
		t.Fatal("restored pending or anchor differs", err)
	}
	next, err := authority.Commit(ctx, fence.Pending.Change, fence.Pending.Previous)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := authority.ConfirmChange(ctx, fence.Pending.Change, fence.Pending.Previous, next)
	if err != nil || restored.ConfirmRegionalActivity(ctx, *fence.Pending, next, latest) != nil {
		t.Fatal("recovered intent did not durably confirm", err)
	}
	if actual, err := restored.RegionalActivityFence(ctx); err != nil || actual.Pending != nil || actual.Confirmed != next {
		t.Fatal("recovered confirmation missing", err)
	}
	if _, err := restored.DB.ExecContext(ctx, `DROP TRIGGER regional_activity_no_legacy`); err != nil {
		t.Fatal(err)
	}
	if err := store.VerifyControlAuthority(ctx, restored.DB); err == nil {
		t.Fatal("missing persistent fence was silently accepted")
	}
	t.Logf("actual %s CLI read-only preview, wrong-source atomic refusal, exact import/retry and read-only external checkpoint, paired intent materialization and independent regional confirmation %d", backend, next.Sequence)
}
