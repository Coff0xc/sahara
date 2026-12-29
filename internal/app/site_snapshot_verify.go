package app

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/terminal"
	"github.com/Coff0xc/sahara/internal/trial"
	"golang.org/x/crypto/ssh"
)

const snapshotExternalLedger = "control/external-observations/external-observations.db"

var snapshotAccount = regexp.MustCompile(`^control/service-accounts/account-[a-z][a-z0-9-]{0,31}\.json(\.revoked)?$`)

func snapshotScope(root string, m siteManifest) (map[string]config.Config, error) {
	return checkSiteFiles(root, m, false)
}

func checkSiteFiles(root string, m siteManifest, recovery bool) (map[string]config.Config, error) {
	known := map[string]bool{
		"site.json": true, "control/.env": true, "sensor/.env": true, "terminal/.env": true,
		"terminal/ssh_host_ed25519_key": true, "terminal/terminal-state/lib/ssh_host_rsa_key": true,
		"terminal/policy-cache.json": true, "sensor/policy-cache.json": true, "terminal/terminal-health.json": true,
		"terminal/" + terminal.NodeBootFile:     true,
		"control/control-backup-rehearsal.json": true,
		"control/" + restartFile:                true,
	}
	present := map[string]int64{}
	for _, entry := range m.Files {
		present[entry.Name] = entry.Size
	}
	for _, db := range []string{"control/control.db", "control/operators.db", "sensor/outbox.db", "terminal/terminal-outbox.db"} {
		if _, ok := present[db]; !ok {
			continue
		}
		hot := recovery && recoverableWAL(db+"-wal") && present[db+"-wal"] > 0
		if !hot && !cleanLocalDatabase(filepath.Join(root, filepath.FromSlash(db))) {
			return nil, errSnapshotScope
		}
		known[db] = true
		if db != "control/operators.db" {
			known[db+"-wal"] = true
			known[db+"-shm"] = true
		}
	}
	if _, ok := present["control/trials.db"]; ok {
		if !cleanLocalDatabase(filepath.Join(root, "control", "trials.db")) {
			return nil, errSnapshotScope
		}
		known["control/trials.db"] = true
	}
	if size, ok := present[snapshotExternalLedger]; ok {
		if size < 1 || !cleanLocalDatabase(filepath.Join(root, filepath.FromSlash(snapshotExternalLedger))) {
			return nil, errSnapshotScope
		}
		known[snapshotExternalLedger] = true
	}
	if present["control/control.db"] < 1 {
		return nil, errSnapshotScope
	}
	site, err := readLocalSite(root)
	if err != nil {
		return nil, errSnapshotScope
	}
	configs := map[string]config.Config{}
	for _, role := range localRoles {
		cfg, err := site.roleConfig(root, role)
		if err != nil || cfg.RecoveryReplica != "" || cfg.TrialTLSCert != "" || cfg.TrialTLSKey != "" {
			return nil, errSnapshotScope
		}
		original, err := config.LoadDirectory(filepath.Join(root, role))
		if err != nil {
			return nil, errSnapshotScope
		}
		for _, ref := range []string{original.ControlCA, original.ControlTLSCert, original.ControlTLSKey, original.SensorTLSCert, original.SensorTLSKey, original.SensorTLSCA, original.CaseSigningKeyFile, original.ScenarioBundle} {
			if ref == "" {
				continue
			}
			if filepath.IsAbs(ref) || filepath.VolumeName(ref) != "" || strings.Contains(ref, "\\") {
				return nil, errSnapshotScope
			}
			rel, err := filepath.Rel(root, filepath.Join(root, role, ref))
			name := filepath.ToSlash(rel)
			if err != nil || !safeSnapshotName(name) || present[name] < 1 || present[name] > 8<<20 || strings.HasSuffix(strings.ToLower(name), ".token") {
				return nil, errSnapshotScope
			}
			known[name] = true
		}
		if cfg.CaseSigningKeyFile != "" {
			if _, err := casework.ReadKey(cfg.CaseSigningKeyFile, ed25519.SeedSize); err != nil {
				return nil, errSnapshotVerify
			}
		}
		if _, err := loadScenarioBundle(cfg.ScenarioBundle); err != nil {
			return nil, errSnapshotVerify
		}
		configs[role] = cfg
	}
	for name, size := range present {
		if snapshotAccount.MatchString(name) {
			if size < 1 || size > 2048 || present[strings.TrimSuffix(name, ".revoked")] < 1 {
				return nil, errSnapshotScope
			}
			continue
		}
		if !known[name] {
			return nil, errSnapshotScope
		}
		switch name {
		case "terminal/" + terminal.NodeBootFile:
			if _, err := terminal.ReadNodeBoot(filepath.Join(root, "terminal")); err != nil {
				return nil, errSnapshotVerify
			}
		case "control/" + restartFile:
			journal, err := loadRestartJournal(root, configs["control"].AuditKey)
			if err != nil || len(journal.Events) == 0 {
				return nil, errRestartJournal
			}
		case "terminal/ssh_host_ed25519_key", "terminal/terminal-state/lib/ssh_host_rsa_key":
			if size < 1 || size > 64<<10 {
				return nil, errSnapshotVerify
			}
			raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				return nil, errSnapshotVerify
			}
			if _, err := ssh.ParsePrivateKey(raw); err != nil {
				return nil, errSnapshotVerify
			}
		case "control/control-backup-rehearsal.json":
			cfg := configs["control"]
			if backup.LastRehearsal(cfg.StateDir, cfg.AuditKey, time.Now()).State != "recorded" {
				return nil, errSnapshotVerify
			}
		}
	}
	return configs, nil
}

func snapshotDatabase(path string) (*sql.DB, error) {
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)", "temp_store(MEMORY)"}})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func validateSnapshotSite(ctx context.Context, root string, m siteManifest) error {
	return validateSnapshotWithDoctor(ctx, root, m, &doctorReport{})
}

func validateSnapshotWithDoctor(ctx context.Context, root string, m siteManifest, checks *doctorReport) error {
	configs, err := snapshotScope(root, m)
	if err != nil {
		return err
	}
	checks.Passed, checks.ControlSchema = true, m.Schema
	checks.inspectLocal(ctx, root, false)
	if !checks.Passed {
		return errSnapshotVerify
	}
	hub := configs["control"]
	db, err := snapshotDatabase(filepath.Join(hub.StateDir, "control.db"))
	if err != nil {
		return errSnapshotVerify
	}
	defer db.Close()
	var paired, active, tables int
	if db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM recovery_pair),(SELECT COUNT(*) FROM nodes WHERE revoked=0),
	(SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name IN ('investigation_case_assignments','investigation_case_assignment_history','evidence_access_requests'))`).Scan(&paired, &active, &tables) != nil || paired != 0 || active != 1 || (m.Schema == previousSiteSchema && tables != 0) || (m.Schema == store.SchemaVersion && tables != 3) {
		return errSnapshotScope
	}
	if _, err := verifyControlVersion(ctx, db, hub.AuditKey, m.Schema); err != nil {
		return errSnapshotVerify
	}
	registry, err := nodes.New(&store.Store{DB: db, AuditKey: []byte(hub.AuditKey)}, hub.MaxNodes)
	if err != nil {
		return errSnapshotVerify
	}
	keys, err := registry.EvidenceKeys(ctx, configs["sensor"].NodeID)
	if err != nil || len(keys) == 0 {
		return errSnapshotVerify
	}
	for _, entry := range m.Files {
		switch entry.Name {
		case snapshotExternalLedger:
			ledger, err := snapshotDatabase(filepath.Join(root, filepath.FromSlash(snapshotExternalLedger)))
			if err != nil {
				return errSnapshotScope
			}
			err = siemimport.VerifySnapshot(ctx, ledger)
			if ledger.Close() != nil || err != nil {
				return errSnapshotScope
			}
		case "control/trials.db":
			ledger, err := snapshotDatabase(filepath.Join(hub.StateDir, "trials.db"))
			if err != nil {
				return errSnapshotScope
			}
			err = trial.VerifySnapshot(ctx, ledger, []byte(hub.AuditKey))
			if ledger.Close() != nil || err != nil {
				return errSnapshotScope
			}
		case "control/operators.db":
			if err := verifySnapshotOperators(ctx, hub); err != nil {
				return err
			}
		case "sensor/outbox.db", "terminal/terminal-outbox.db":
			role, base, _ := strings.Cut(entry.Name, "/")
			if err := verifySnapshotQueue(ctx, configs[role], base, keys); err != nil {
				return err
			}
		}
	}
	services := serviceaccount.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	if _, err := services.List(time.Now()); err != nil {
		return errSnapshotVerify
	}
	return ctx.Err()
}

func verifySnapshotQueue(ctx context.Context, cfg config.Config, name string, keys []string) error {
	db, err := snapshotDatabase(filepath.Join(cfg.StateDir, name))
	if err != nil {
		return errSnapshotVerify
	}
	defer db.Close()
	if _, _, err := verifyOutbox(ctx, db, keys, cfg.NodeID); err != nil {
		return errSnapshotVerify
	}
	var healthy int
	err = db.QueryRowContext(ctx, `SELECT
  NOT EXISTS(SELECT 1 FROM outbox WHERE json_extract(payload,'$.sensor_id') IS NOT ?)
  AND (SELECT COUNT(*) FROM outbox_depth WHERE lane IN ('ordinary','lifecycle') AND depth=(SELECT COUNT(*) FROM outbox WHERE outbox.lane=outbox_depth.lane))=2
  AND EXISTS(SELECT 1 FROM outbox_recovery WHERE id=1 AND capacity_refusals>=0 AND live_response_unavailable>=0 AND tracked_since>0)`, cfg.SensorID).Scan(&healthy)
	if err != nil || healthy != 1 {
		return errSnapshotVerify
	}
	return nil
}

func verifySnapshotOperators(ctx context.Context, cfg config.Config) error {
	db, err := snapshotDatabase(filepath.Join(cfg.StateDir, "operators.db"))
	if err != nil {
		return errSnapshotVerify
	}
	defer db.Close()
	var integrity string
	var orphans int
	if db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity) != nil || integrity != "ok" ||
		db.QueryRowContext(ctx, "SELECT COUNT(*) FROM operator_changes WHERE id NOT IN (SELECT id FROM operators)").Scan(&orphans) != nil || orphans != 0 {
		return errSnapshotVerify
	}
	registry := operator.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	accounts, err := registry.List(ctx, time.Now())
	if err != nil {
		return errSnapshotVerify
	}
	for _, a := range accounts {
		if _, err := registry.History(ctx, a.ID); err != nil {
			return errSnapshotVerify
		}
	}
	return nil
}
