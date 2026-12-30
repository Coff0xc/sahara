package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

const regionalActivityUsage = "regional-activity init|verify --config ABS_JSON [--expect-head SHA256 for verify]; preview --state-dir DIR; migrate --config ABS_JSON --state-dir DIR --expect-source-head SHA256"

type regionalActivityReport struct {
	Scope      enterprise.EventScope          `json:"scope"`
	Migration  enterprise.ActivityMigration   `json:"migration"`
	Grants     int                            `json:"grants"`
	Accepted   int                            `json:"accepted"`
	Conflicts  int                            `json:"conflicts"`
	Activated  bool                           `json:"activated"`
	Checkpoint *enterprise.ActivityCheckpoint `json:"checkpoint,omitempty"`
}

func runRegionalActivity(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(regionalActivityUsage)
	}
	op := args[0]
	flags := flag.NewFlagSet("regional-activity", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "private regional activity authority configuration")
	state := flags.String("state-dir", "", "stopped standalone control profile")
	expected := flags.String("expect-head", "", "independent regional confirmation head")
	sourceHead := flags.String("expect-source-head", "", "verified preview source audit head")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || *path != "" && !filepath.IsAbs(*path) || op != "preview" && *path == "" {
		return errors.New(regionalActivityUsage)
	}
	var c regional.ActivityConfig
	var err error
	if *path != "" {
		c, err = regional.LoadActivityConfig(*path)
		if err != nil {
			return err
		}
	}
	switch op {
	case "init", "verify":
		if *state != "" || *sourceHead != "" || *expected != "" && (op != "verify" || !activityCLIHash(*expected)) {
			return errors.New(regionalActivityUsage)
		}
		key := []byte(os.Getenv("TRAP_AUDIT_KEY"))
		var status regional.ActivityAuthorityStatus
		if op == "init" {
			authority, err := regional.OpenConfiguredActivityAuthority(ctx, c, key, true)
			if err != nil {
				return err
			}
			defer authority.Close()
			status, err = authority.Status(ctx)
			if err != nil {
				return err
			}
		} else {
			status, err = regional.VerifyConfiguredActivityAuthority(ctx, c, key)
			if err != nil || *expected != "" && status.Checkpoint.Head != *expected {
				return regional.ErrActivityAuthority
			}
		}
		return json.NewEncoder(stdout).Encode(status)
	case "preview", "migrate":
		if *state == "" || *expected != "" || op == "preview" && *sourceHead != "" || op == "migrate" && !activityCLIHash(*sourceHead) {
			return errors.New(regionalActivityUsage)
		}
		report, err := migrateRegionalActivity(ctx, *state, *path, c, *sourceHead, op == "migrate")
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(report)
	default:
		return errors.New(regionalActivityUsage)
	}
}

func activityCLIHash(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32 && value == hex.EncodeToString(decoded)
}

func migrateRegionalActivity(ctx context.Context, state, configPath string, target regional.ActivityConfig, expected string, apply bool) (regionalActivityReport, error) {
	var report regionalActivityReport
	root, err := storage.CanonicalDirectory(state)
	if err != nil {
		return report, store.ErrRegionalActivity
	}
	for dir := root; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		for _, name := range []string{"site.json", fleetNodeManifest} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				return report, store.ErrRegionalActivity
			}
		}
	}
	release, err := controlProfileLease(root, true)
	if err != nil {
		return report, err
	}
	defer release()
	profile, err := readRetentionInput(ctx, filepath.Join(root, ".env"), 64<<10)
	if err != nil {
		return report, store.ErrRegionalActivity
	}
	cfg, err := config.LoadDirectory(root)
	if err != nil || cfg.RequireSecrets("control") != nil || len(cfg.AuditKey) < 32 || cfg.RecoveryReplica != "" || cfg.EnterprisePolicyFile == "" || apply && filepath.Clean(cfg.RegionalActivityConfig) != filepath.Clean(configPath) {
		return report, store.ErrRegionalActivity
	}
	var targetFile retentionInput
	if configPath != "" {
		targetFile, err = readRetentionInput(ctx, configPath, 1<<20)
		current, configErr := regional.LoadActivityConfig(configPath)
		if err != nil || configErr != nil || !reflect.DeepEqual(target, current) || !targetFile.unchanged(ctx) {
			return report, regional.ErrActivityAuthority
		}
	}
	b, err := enterprise.ParseBinding(cfg.EnterpriseSite)
	if err != nil || configPath != "" && b != target.Scope.Binding {
		return report, store.ErrRegionalActivity
	}
	path := filepath.Join(root, "control.db")
	if !standaloneQuiet(path) || privatefile.CheckDatabase(path) != nil {
		return report, store.ErrRegionalActivity
	}
	sourceFile, err := readRetentionInput(ctx, path, maxRetentionDatabase)
	if err != nil {
		return report, store.ErrRegionalActivity
	}
	// Refuse aliases of the source database before opening the destination.
	if target.SQLitePath != "" {
		if same, err := os.Stat(target.SQLitePath); err == nil && os.SameFile(sourceFile.info, same) {
			return report, store.ErrRegionalActivity
		}
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		return report, store.ErrRegionalActivity
	}
	defer db.Close()
	if _, err := verifyRestoredControl(ctx, db, cfg.AuditKey); err != nil {
		return report, store.ErrRegionalActivity
	}
	center := &store.Store{DB: db, AuditKey: []byte(cfg.AuditKey)}
	fence, err := center.RegionalActivityFence(ctx)
	if err != nil {
		return report, err
	}
	if fence != nil {
		if configPath == "" {
			targetFile, err = readRetentionInput(ctx, cfg.RegionalActivityConfig, 1<<20)
			if err != nil {
				return report, regional.ErrActivityAuthority
			}
			target, err = regional.LoadActivityConfig(cfg.RegionalActivityConfig)
			if err != nil || !targetFile.unchanged(ctx) {
				return report, regional.ErrActivityAuthority
			}
		}
		if fence.Pending != nil || fence.Confirmed.ActivityAuthorityIdentity != target.ActivityIdentity || apply && expected != fence.Activation.Migration.SourceHead {
			return report, store.ErrRegionalActivity
		}
		status, err := regional.VerifyConfiguredActivityAuthority(ctx, target, []byte(cfg.AuditKey), fence.Activation.Checkpoint, fence.Confirmed)
		if err != nil || status.Checkpoint != fence.Confirmed || status.Migration == nil || *status.Migration != fence.Activation.Migration || !targetFile.unchanged(ctx) {
			return report, regional.ErrActivityAuthority
		}
		return regionalActivityReport{Scope: target.Scope, Migration: *status.Migration, Grants: status.Grants, Accepted: status.Accepted, Conflicts: status.Conflicts, Activated: true, Checkpoint: &status.Checkpoint}, nil
	}
	source, err := center.RegionalActivitySource(ctx, b)
	if err != nil || configPath != "" && (source.Scope != target.Scope || !targetFile.unchanged(ctx)) || apply && source.Migration.SourceHead != expected || !sourceFile.unchanged(ctx) || !profile.unchanged(ctx) || !standaloneQuiet(path) {
		return report, store.ErrRegionalActivity
	}
	report.Scope, report.Migration = source.Scope, source.Migration
	for _, change := range source.Changes {
		switch {
		case change.Grant != nil:
			report.Grants++
		case change.Accepted != nil:
			report.Accepted++
		case change.Conflict != nil:
			report.Conflicts++
		}
	}
	if !apply {
		return report, nil
	}
	if err := db.Close(); err != nil {
		return report, err
	}
	authority, err := regional.OpenConfiguredActivityAuthority(ctx, target, []byte(cfg.AuditKey), false)
	if err != nil {
		return report, err
	}
	defer authority.Close()
	imported, err := authority.Import(ctx, source.Migration, source.Changes)
	if err != nil {
		return report, err
	}
	verified, err := regional.VerifyConfiguredActivityAuthority(ctx, target, []byte(cfg.AuditKey), imported.Checkpoint)
	if err != nil || verified.Checkpoint != imported.Checkpoint || verified.Migration == nil || *verified.Migration != source.Migration || verified.Grants != report.Grants || verified.Accepted != report.Accepted || verified.Conflicts != report.Conflicts {
		return report, regional.ErrActivityAuthority
	}
	if !sourceFile.unchanged(ctx) || !profile.unchanged(ctx) || !targetFile.unchanged(ctx) || !standaloneQuiet(path) {
		return report, store.ErrRegionalActivity
	}
	writer, err := store.OpenWriter(ctx, path, cfg.AuditKey, "")
	if err != nil {
		return report, err
	}
	defer writer.Close()
	if !profile.unchanged(ctx) || !targetFile.unchanged(ctx) {
		return report, regional.ErrActivityAuthority
	}
	activation := store.RegionalActivityActivation{Checkpoint: verified.Checkpoint, Migration: source.Migration}
	if err := writer.ActivateRegionalActivity(ctx, b, activation); err != nil {
		return report, err
	}
	confirmed, err := writer.RegionalActivityFence(ctx)
	if err != nil || confirmed == nil || confirmed.Activation != activation || confirmed.Confirmed != verified.Checkpoint || confirmed.Pending != nil || !targetFile.unchanged(ctx) || !profile.unchanged(ctx) {
		return report, store.ErrRegionalActivity
	}
	report.Activated, report.Checkpoint = true, &confirmed.Confirmed
	return report, nil
}
