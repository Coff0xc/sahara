package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/url"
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
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestRegionalActivityAuthorityCLI(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		t.Run("standalone", func(t *testing.T) { testRegionalActivityAuthorityCLI(t, regional.SQLite, nil, false) })
		t.Run("paired", func(t *testing.T) { testRegionalActivityAuthorityCLI(t, regional.SQLite, nil, true) })
	})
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
		for _, tc := range []struct {
			name   string
			paired bool
		}{{"standalone", false}, {"paired", true}} {
			t.Run(tc.name, func(t *testing.T) {
				p := regional.ReviewPostgres{Port: uint16(port), Database: "postgres", User: "sahara_lab", Password: password, Schema: "sahara_activity_" + strings.ReplaceAll(uuid.NewString(), "-", "")}
				if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+p.Schema); err != nil {
					t.Fatal("disposable test schema", err)
				}
				testRegionalActivityAuthorityCLI(t, regional.Postgres, &p, tc.paired)
			})
		}
	})
}

func testRegionalActivityAuthorityCLI(t *testing.T, backend regional.Backend, pg *regional.ReviewPostgres, pairedSource bool) {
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
	var sourceReplica string
	if pairedSource {
		sourceReplica = filepath.Join(siteSnapshotFolder(t), "source-recovery.db")
		paired, err := store.OpenWriter(ctx, path, cfg.AuditKey, sourceReplica)
		if err != nil || paired.Close() != nil {
			t.Fatal("existing paired source", err)
		}
		updateWrite(t, profile, append(updateRead(t, profile), []byte("\nTRAP_RECOVERY_REPLICA="+sourceReplica+"\n")...))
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
	var oldReplicaBytes []byte
	if pairedSource {
		oldReplicaBytes = updateRead(t, sourceReplica)
	}
	var source regionalActivityReport
	if json.Unmarshal(run(true, "preview", "--state-dir", root), &source) != nil || source.Scope.Binding != b || source.Migration.SourceHead == "" || source.Grants != 1 || source.Accepted != 1 || source.Conflicts != 0 || source.Activated {
		t.Fatal("actual source preview", source)
	}
	if !bytes.Equal(oldBytes, updateRead(t, path)) {
		t.Fatal("preview modified source")
	}
	if pairedSource {
		if source.SourcePair.CommitID == "" || source.SourcePair.AuditHead != source.Migration.SourceHead || !bytes.Equal(oldReplicaBytes, updateRead(t, sourceReplica)) {
			t.Fatal("preview did not independently establish the closed pair", source.SourcePair)
		}
		// Preserve the genuine pair. In a disposable recovery-only copy,
		// change an ordinary stored policy row without changing its manifest
		// or signed audit. Full bidirectional row comparison must refuse it.
		badReplica := filepath.Join(siteSnapshotFolder(t), "different-recovery.db")
		if err := privatefile.WriteExclusive(badReplica, oldReplicaBytes); err != nil {
			t.Fatal(err)
		}
		dsn, err := sqliteutil.DSN(badReplica, url.Values{"mode": {"rw"}})
		if err != nil {
			t.Fatal(err)
		}
		badDB, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := badDB.ExecContext(ctx, `UPDATE copy_policy SET value='{}' WHERE id=1`); err != nil {
			t.Fatal(err)
		}
		if err := badDB.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := store.PreviewRegionalActivityPair(ctx, path, badReplica, cfg.AuditKey, b); err == nil {
			t.Fatal("manifest-preserving differing recovery row accepted")
		}
		badLayout := filepath.Join(siteSnapshotFolder(t), "unexpected-recovery-layout.db")
		if err := privatefile.WriteExclusive(badLayout, oldReplicaBytes); err != nil {
			t.Fatal(err)
		}
		dsn, err = sqliteutil.DSN(badLayout, url.Values{"mode": {"rw"}})
		if err != nil {
			t.Fatal(err)
		}
		badDB, err = sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := badDB.ExecContext(ctx, `CREATE TABLE unexpected_copy(id INTEGER PRIMARY KEY)`); err != nil {
			t.Fatal(err)
		}
		if err := badDB.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := store.PreviewRegionalActivityPair(ctx, path, badLayout, cfg.AuditKey, b); err == nil {
			t.Fatal("manifest-preserving unrelated recovery object accepted")
		}
		badMode := filepath.Join(siteSnapshotFolder(t), "recovery-mode-drift.db")
		if err := privatefile.WriteExclusive(badMode, oldReplicaBytes); err != nil {
			t.Fatal(err)
		}
		dsn, err = sqliteutil.DSN(badMode, url.Values{"mode": {"rw"}})
		if err != nil {
			t.Fatal(err)
		}
		badDB, err = sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		var changedMode string
		if err := badDB.QueryRowContext(ctx, `PRAGMA journal_mode=DELETE`).Scan(&changedMode); err != nil || changedMode != "delete" || badDB.Close() != nil {
			t.Fatal("synthetic journal-mode drift", err)
		}
		badModeBefore := updateRead(t, badMode)
		if _, _, _, err := store.PreviewRegionalActivityPair(ctx, path, badMode, cfg.AuditKey, b); err == nil || !bytes.Equal(badModeBefore, updateRead(t, badMode)) {
			t.Fatal("paired preview accepted or repaired a journal-mode-drifted source")
		}
	} else if source.SourcePair != (store.RegionalActivityPairProof{}) {
		t.Fatal("standalone source reported an invented pair")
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
	migrateArgs := []string{"migrate", "--state-dir", root, "--config", configPath}
	if pairedSource {
		run(false, append(append([]string{}, migrateArgs...), "--expect-source-head", source.Migration.SourceHead, "--expect-pair-commit", uuid.NewString())...)
		migrateArgs = append(migrateArgs, "--expect-pair-commit", source.SourcePair.CommitID)
	}
	migrateArgs = append(migrateArgs, "--expect-source-head")
	run(false, append(append([]string{}, migrateArgs...), strings.Repeat("a", 64))...)
	if !bytes.Equal(oldBytes, updateRead(t, path)) || pairedSource && !bytes.Equal(oldReplicaBytes, updateRead(t, sourceReplica)) {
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
		if _, err := migrateRegionalActivity(ctx, root, configPath, alternate, source.Migration.SourceHead, source.SourcePair.CommitID, true); err == nil {
			t.Fatal("activation accepted a target different from the installed private configuration")
		}
		if !bytes.Equal(oldBytes, updateRead(t, path)) {
			t.Fatal("configuration replacement modified source")
		}
		if actual, err := regional.VerifyConfiguredActivityAuthority(ctx, alternate, key, alternateInitial); err != nil || actual.Checkpoint != alternateInitial {
			t.Fatal("configuration replacement changed unintended target", err)
		}
	}
	if pairedSource {
		// Fail the same local mirrored activation transaction after the regional
		// import. The original pair commit, local authority and table layout
		// must remain intact on both old databases.
		primary, err := store.Open(ctx, path, cfg.AuditKey)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := primary.DB.ExecContext(ctx, `CREATE TRIGGER test_fail_paired_activity_activation BEFORE INSERT ON audit WHEN NEW.action='regional_activity_activated' BEGIN SELECT RAISE(ABORT,'synthetic paired activation failure'); END`); err != nil || primary.Close() != nil {
			t.Fatal("paired activation failure fixture", err)
		}
		failedSourceBytes, failedReplicaBytes := updateRead(t, path), updateRead(t, sourceReplica)
		run(false, append(append([]string{}, migrateArgs...), source.Migration.SourceHead)...)
		if !bytes.Equal(failedSourceBytes, updateRead(t, path)) || !bytes.Equal(failedReplicaBytes, updateRead(t, sourceReplica)) {
			t.Fatal("failed paired activation changed original databases")
		}
		if still, fence, proof, err := store.PreviewRegionalActivityPair(ctx, path, sourceReplica, cfg.AuditKey, b); err != nil || fence != nil || proof != source.SourcePair || still.Migration != source.Migration {
			t.Fatal("failed activation changed old pair authority", proof, err)
		}
		if actual, err := regional.VerifyConfiguredActivityAuthority(ctx, target, key); err != nil || actual.Checkpoint.Sequence != 3 || actual.Migration == nil || *actual.Migration != source.Migration {
			t.Fatal("failure did not occur after actual regional import", actual, err)
		}
		t.Log("actual committed regional import followed by aborted mirrored activation preserved both original paired database bytes, signed commit and source authority")
		primary, err = store.Open(ctx, path, cfg.AuditKey)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := primary.DB.ExecContext(ctx, `DROP TRIGGER test_fail_paired_activity_activation`); err != nil || primary.Close() != nil {
			t.Fatal("remove disposable failure fixture", err)
		}
	}
	var first, replay regionalActivityReport
	if json.Unmarshal(run(true, append(migrateArgs, source.Migration.SourceHead)...), &first) != nil || !first.Activated || first.Checkpoint == nil || first.Checkpoint.Sequence != 3 || first.Migration != source.Migration {
		t.Fatal("CLI activation failed", first)
	}
	if json.Unmarshal(run(true, append(migrateArgs, source.Migration.SourceHead)...), &replay) != nil || replay.Checkpoint == nil || *first.Checkpoint != *replay.Checkpoint {
		t.Fatal("exact migration retry changed authority", replay)
	}
	if pairedSource && (first.SourcePair != source.SourcePair || first.CurrentPair.CommitID == source.SourcePair.CommitID || first.CurrentPair.Tables != source.SourcePair.Tables+1 || first.CurrentPair != replay.CurrentPair) {
		t.Fatal("paired activation did not sign exactly one shared table and new commit", first, replay)
	}
	if pairedSource {
		t.Logf("verified original pair advanced once at activation with unchanged event/watermark and mirrored table count %d->%d; replay did not advance pair", first.SourcePair.Tables, first.CurrentPair.Tables)
	}
	run(true, "verify", "--config", configPath, "--expect-head", first.Checkpoint.Head)
	t.Setenv("TRAP_AUDIT_KEY", cfg.AuditKey)
	if err := Run(ctx, []string{"control-recovery-verify", "--database", path}, io.Discard, io.Discard); err != nil {
		t.Fatal("actual restored local authority validation", err)
	}
	// Pair the already-activated source, reserve a real next intent, and
	// recover it from the mirrored local data before confirming the region.
	replica := sourceReplica
	if replica == "" {
		replica = filepath.Join(siteSnapshotFolder(t), "mirror.db")
	}
	paired, err := store.OpenWriter(ctx, path, cfg.AuditKey, replica)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := paired.DB.ExecContext(ctx, `INSERT INTO regional_activity_pending VALUES(1,'{}')`); err == nil || !strings.Contains(err.Error(), "protected control writer required") {
		t.Fatal("ordinary writer bypassed paired pending protection", err)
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
	if err != nil || fence.Pending == nil || fence.Pending.Change.Key() != intent.Change.Key() || fence.Confirmed != *first.Checkpoint || fence.Activation.Pair != first.SourcePair {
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
	t.Logf("actual %s CLI paired_source=%t read-only preview, wrong-source atomic refusal, exact import/retry and read-only external checkpoint, paired intent materialization and independent regional confirmation %d", backend, pairedSource, next.Sequence)
}
