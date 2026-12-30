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

const regionalActivityUsage = "regional-activity init|verify --config ABS_JSON [--expect-head SHA256 for verify]; preview --state-dir DIR; migrate --config ABS_JSON --state-dir DIR --expect-source-head SHA256 [--expect-pair-commit UUID for paired source]"

type regionalActivityReport struct {
	Scope       enterprise.EventScope           `json:"scope"`
	Migration   enterprise.ActivityMigration    `json:"migration"`
	Grants      int                             `json:"grants"`
	Accepted    int                             `json:"accepted"`
	Conflicts   int                             `json:"conflicts"`
	Activated   bool                            `json:"activated"`
	Checkpoint  *enterprise.ActivityCheckpoint  `json:"checkpoint,omitempty"`
	SourcePair  store.RegionalActivityPairProof `json:"source_pair,omitzero"`
	CurrentPair store.RegionalActivityPairProof `json:"current_pair,omitzero"`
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
	pairCommit := flags.String("expect-pair-commit", "", "verified preview paired commit ID")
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
		if *state != "" || *sourceHead != "" || *pairCommit != "" || *expected != "" && (op != "verify" || !activityCLIHash(*expected)) {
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
		if *state == "" || *expected != "" || op == "preview" && (*sourceHead != "" || *pairCommit != "") || op == "migrate" && (!activityCLIHash(*sourceHead) || *pairCommit != "" && !enterprise.ActivityOperationID(*pairCommit)) {
			return errors.New(regionalActivityUsage)
		}
		report, err := migrateRegionalActivity(ctx, *state, *path, c, *sourceHead, *pairCommit, op == "migrate")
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

func migrateRegionalActivity(ctx context.Context, state, configPath string, target regional.ActivityConfig, expected, expectedPair string, apply bool) (regionalActivityReport, error) {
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
	if err != nil || cfg.RequireSecrets("control") != nil || len(cfg.AuditKey) < 32 || cfg.EnterprisePolicyFile == "" || apply && filepath.Clean(cfg.RegionalActivityConfig) != filepath.Clean(configPath) {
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
	var replicaFile retentionInput
	if cfg.RecoveryReplica != "" {
		if !filepath.IsAbs(cfg.RecoveryReplica) || privatefile.CheckDatabase(cfg.RecoveryReplica) != nil || !standaloneQuiet(cfg.RecoveryReplica) {
			return report, store.ErrReplica
		}
		replicaFile, err = readRetentionInput(ctx, cfg.RecoveryReplica, maxRetentionDatabase)
		if err != nil || os.SameFile(sourceFile.info, replicaFile.info) {
			return report, store.ErrReplica
		}
	}
	sourceStable := func() bool {
		return sourceFile.unchanged(ctx) && standaloneQuiet(path) && profile.unchanged(ctx) &&
			(replicaFile.path == "" || replicaFile.unchanged(ctx) && standaloneQuiet(replicaFile.path))
	}
	// Refuse aliases of the source database before opening the destination.
	if target.SQLitePath != "" {
		if same, err := os.Stat(target.SQLitePath); err == nil && (os.SameFile(sourceFile.info, same) || replicaFile.info != nil && os.SameFile(replicaFile.info, same)) {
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
	var source store.RegionalActivitySource
	var fence *store.RegionalActivityFence
	var currentPair store.RegionalActivityPairProof
	if replicaFile.path != "" {
		source, fence, currentPair, err = store.PreviewRegionalActivityPair(ctx, path, replicaFile.path, cfg.AuditKey, b)
	} else {
		fence, err = center.RegionalActivityFence(ctx)
		if err == nil && fence == nil {
			source, err = center.RegionalActivitySource(ctx, b)
		}
	}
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
		if fence.Pending != nil || fence.Confirmed.ActivityAuthorityIdentity != target.ActivityIdentity || apply && (expected != fence.Activation.Migration.SourceHead || expectedPair != fence.Activation.Pair.CommitID) {
			return report, store.ErrRegionalActivity
		}
		status, err := regional.VerifyConfiguredActivityAuthority(ctx, target, []byte(cfg.AuditKey), fence.Activation.Checkpoint, fence.Confirmed)
		if err != nil || status.Checkpoint != fence.Confirmed || status.Migration == nil || *status.Migration != fence.Activation.Migration || !targetFile.unchanged(ctx) || !sourceStable() {
			return report, regional.ErrActivityAuthority
		}
		return regionalActivityReport{Scope: target.Scope, Migration: *status.Migration, Grants: status.Grants, Accepted: status.Accepted, Conflicts: status.Conflicts, Activated: true, Checkpoint: &status.Checkpoint,
			SourcePair: fence.Activation.Pair, CurrentPair: currentPair}, nil
	}
	if configPath != "" && (source.Scope != target.Scope || !targetFile.unchanged(ctx)) || apply && (source.Migration.SourceHead != expected || source.Pair.CommitID != expectedPair) || !sourceStable() {
		return report, store.ErrRegionalActivity
	}
	report.Scope, report.Migration, report.SourcePair = source.Scope, source.Migration, source.Pair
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
	if !sourceStable() || !targetFile.unchanged(ctx) {
		return report, store.ErrRegionalActivity
	}
	var writer *store.Store
	if replicaFile.path != "" {
		writer, err = store.OpenRegionalActivityMigrationWriter(ctx, path, replicaFile.path, cfg.AuditKey, source.Pair)
	} else {
		writer, err = store.OpenWriter(ctx, path, cfg.AuditKey, "")
	}
	if err != nil {
		return report, err
	}
	defer writer.Close()
	if !profile.unchanged(ctx) || !targetFile.unchanged(ctx) {
		return report, regional.ErrActivityAuthority
	}
	activation := store.RegionalActivityActivation{Checkpoint: verified.Checkpoint, Migration: source.Migration, Pair: source.Pair}
	if err := writer.ActivateRegionalActivity(ctx, b, activation); err != nil {
		return report, err
	}
	confirmed, err := writer.RegionalActivityFence(ctx)
	if err != nil || confirmed == nil || confirmed.Activation != activation || confirmed.Confirmed != verified.Checkpoint || confirmed.Pending != nil || !targetFile.unchanged(ctx) || !profile.unchanged(ctx) {
		return report, store.ErrRegionalActivity
	}
	if replicaFile.path != "" {
		if err := writer.Close(); err != nil {
			return report, err
		}
		_, recovered, proof, err := store.PreviewRegionalActivityPair(ctx, path, replicaFile.path, cfg.AuditKey, b)
		if err != nil || recovered == nil || recovered.Activation != activation || recovered.Confirmed != confirmed.Confirmed || recovered.Pending != nil || proof.CommitID == source.Pair.CommitID ||
			proof.HighWater != source.Pair.HighWater || proof.Events != source.Pair.Events || proof.Tables != source.Pair.Tables+1 || proof.AuditHead == source.Pair.AuditHead {
			return report, store.ErrReplica
		}
		report.CurrentPair = proof
	}
	report.Activated, report.Checkpoint = true, &confirmed.Confirmed
	return report, nil
}
