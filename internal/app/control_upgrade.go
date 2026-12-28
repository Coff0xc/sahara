package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

var (
	errControlUpgradeArgs      = errors.New("control-upgrade requires --state-dir OLD --output NEW --key FILE.key --backup NEW.tar.age [--apply], or --state-dir AUTH --key FILE.key --backup FILE.tar.age --verify --backup-sha256 HEX [--restore-to NEW --accept-identity-rollback]")
	errControlUpgradeScope     = errors.New("require a stopped, unpaired standalone schema 22 control directory with a private local .env, or only a private .env for --verify")
	errControlUpgradeLayout    = errors.New("unsupported standalone database layout or version; do not start a new binary on the original database")
	errControlUpgradeBusy      = errors.New("stop all control writers, roles and database clients, then check for a clean shutdown before control-upgrade")
	errControlUpgradeSpace     = errors.New("insufficient or unverifiable space for the encrypted backup and isolated upgrade rehearsal")
	errControlUpgradeReconcile = errors.New("control data, SIEM offsets or target schema did not reconcile; do not use the output")
)

type controlUpgradeReport struct {
	Action         string          `json:"action"`
	Source         controlRecovery `json:"source"`
	TargetSchema   int             `json:"target_schema"`
	SourceTables   int             `json:"source_tables"`
	MatchedTables  int             `json:"matched_tables"`
	NewEmptyTables int             `json:"new_empty_tables"`
	Nodes          int             `json:"registered_nodes"`
	Offsets        int64           `json:"siem_retained_offsets"`
	HighWater      int64           `json:"siem_high_water"`
	StreamRenewed  bool            `json:"siem_stream_renewed"`
	Verified       bool            `json:"encrypted_backup_verified"`
	BackupSHA256   string          `json:"backup_sha256,omitempty"`
	BackupAt       *time.Time      `json:"backup_at,omitempty"`
	DatabaseOnly   bool            `json:"control_database_only"`
	InPlaceRisk    bool            `json:"direct_start_can_upgrade_original"`
	StagedOnly     bool            `json:"staged_upgrade_required"`
	ExternalReview bool            `json:"external_identity_and_config_review_required"`
	Rollback       bool            `json:"identity_rollback_accepted"`
	Started        bool            `json:"services_started"`
}

type controlUpgrade struct {
	controlRetention
	report controlUpgradeReport
}

func runControlUpgrade(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	o := &controlUpgrade{}
	fs := flag.NewFlagSet("control-upgrade", flag.ContinueOnError)
	// Do not allow a second option to silently replace the reviewed paths or
	// confirmation, and do not copy accidental private inputs into diagnostics.
	fs.SetOutput(io.Discard)
	set := func(name, description string, dst *string) {
		fs.Func(name, description, func(value string) error {
			if *dst != "" || strings.TrimSpace(value) == "" {
				return errControlUpgradeArgs
			}
			*dst = value
			return nil
		})
	}
	on := func(name, description string, dst *bool) {
		fs.BoolFunc(name, description, func(value string) error {
			if *dst || value != "true" {
				return errControlUpgradeArgs
			}
			*dst = true
			return nil
		})
	}
	var output, restore string
	var accept bool
	set("state-dir", "stopped standalone source, or isolated directory with only .env for --verify", &o.root)
	set("backup", "encrypted schema 22 database backup (.tar.age)", &o.archive)
	set("key", "independent private site-snapshot key (.key)", &o.keyFile)
	on("apply", "publish an encrypted backup and upgrade a fresh copy only", &o.apply)
	on("verify", "rehearse a schema 22 backup independently of the source database", &o.verify)
	set("backup-sha256", "independently retained lowercase SHA-256 of the encrypted backup", &o.pin)
	set("output", "nonexistent directory for the schema 23 database", &output)
	set("restore-to", "nonexistent directory for an isolated schema 22 recovery copy", &restore)
	on("accept-identity-rollback", "accept rollback of the node and notification state in the recovery copy", &accept)
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fs.SetOutput(stdout)
		fs.PrintDefaults()
		return nil
	}
	if fs.Parse(args) != nil || fs.NArg() != 0 || o.root == "" || !strings.HasSuffix(o.keyFile, ".key") || !strings.HasSuffix(o.archive, ".tar.age") ||
		o.verify && (o.apply || output != "" || !proofDigest(o.pin) || accept != (restore != "")) ||
		!o.verify && (output == "" || restore != "" || accept || o.pin != "") {
		return errControlUpgradeArgs
	}
	if store.SchemaVersion != 23 {
		return errControlUpgradeLayout
	}
	o.export = output
	o.report = controlUpgradeReport{DatabaseOnly: true, ExternalReview: true, StagedOnly: true, TargetSchema: store.SchemaVersion}
	if o.verify {
		o.export = restore
		o.report.TargetSchema, o.report.Rollback = previousSiteSchema, accept
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err := o.run(ctx)
	if err == nil {
		err = json.NewEncoder(stdout).Encode(o.report)
	}
	if err != nil && o.apply && o.pin != "" {
		fmt.Fprintf(stderr, "停止切换，保留原库和备份。请独立复核备份 SHA-256  %s\n", o.pin)
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// An enclosing fleet batch or role is not an independent control center.
// Checking only the selected directory would miss a nested or relocated copy.
func outsideFleetLayout(root string) bool {
	for dir := root; ; dir = filepath.Dir(dir) {
		for _, marker := range []string{fleetNodeManifest, fleetAdminManifest, "role.lock"} {
			if _, err := os.Lstat(filepath.Join(dir, marker)); !errors.Is(err, os.ErrNotExist) {
				return false
			}
		}
		if filepath.Dir(dir) == dir {
			return true
		}
	}
}

// Only control.db is copied. Reject role mixtures and unidentified state
// rather than allowing an incomplete backup to look like a full deployment.
func (o *controlUpgrade) scope() error {
	if !standaloneQuiet(filepath.Join(o.root, "control.db")) || !standaloneQuiet(filepath.Join(o.root, "operators.db")) {
		return errControlUpgradeBusy
	}
	dir, err := os.Open(o.root)
	if err != nil {
		return errControlUpgradeScope
	}
	defer dir.Close()
	entries, err := dir.ReadDir(6)
	if err != nil || len(entries) == 0 || len(entries) > 5 || o.verify && len(entries) != 1 {
		return errControlUpgradeScope
	}
	for _, entry := range entries {
		path := filepath.Join(o.root, entry.Name())
		switch entry.Name() {
		case ".env", "control.db", "operators.db", "control-backup-rehearsal.json":
			if _, err := privatefile.StatRegular(path); err != nil {
				return errControlUpgradeScope
			}
		case "service-accounts":
			if privatefile.CheckDirectory(path) != nil {
				return errControlUpgradeScope
			}
		default:
			return errControlUpgradeScope
		}
	}
	return nil
}

func (o *controlUpgrade) run(ctx context.Context) error {
	if err := o.paths(); err != nil {
		return err
	}
	if !outsideFleetLayout(o.root) {
		return errControlUpgradeScope
	}
	if !separateUpdateRoot(o.root) || !separateUpdateRoot(o.archive) || !separateUpdateRoot(o.keyFile) ||
		strings.EqualFold(o.archive, o.export) {
		return errSnapshotPath
	}
	release, err := controlProfileLease(o.root, true)
	if errors.Is(err, errRetentionBusy) {
		return errControlUpgradeBusy
	}
	if err != nil {
		return errControlUpgradeScope
	}
	defer release()
	if err := o.scope(); err != nil {
		return err
	}
	o.profile, err = readRetentionInput(ctx, filepath.Join(o.root, ".env"), 64<<10)
	if err != nil {
		return errControlUpgradeScope
	}
	o.cfg, err = config.LoadDirectory(o.root)
	if err != nil || len(o.cfg.AuditKey) < 32 || o.cfg.RecoveryReplica != "" || o.cfg.NodeID != "" ||
		!o.verify && o.cfg.RequireSecrets("control") != nil || !o.profile.unchanged(ctx) {
		return errControlUpgradeScope
	}
	if o.verify {
		return o.recoverCopy(ctx, nil)
	}
	o.source, err = readRetentionInput(ctx, filepath.Join(o.root, "control.db"), maxRetentionDatabase)
	if err != nil {
		return errControlUpgradeScope
	}
	source, err := inspectUpgradeControl(ctx, o.source.path, o.cfg.AuditKey, previousSiteSchema)
	if err != nil {
		return err
	}
	size := o.source.info.Size()
	// Budget for shared volumes as well as independent volumes. Check
	// exact free space again after publishing and before making the copy.
	overhead := (size >> 10) + (1 << 20)
	if !retentionSpace(filepath.Dir(o.archive), size+overhead, 64<<20) ||
		!retentionSpace(os.TempDir(), 2*size+overhead, 64<<20) ||
		!retentionSpace(filepath.Dir(o.export), 3*size+overhead, o.reserve()) {
		return errControlUpgradeSpace
	}
	if !o.unchanged(ctx) {
		return errSnapshotChanged
	}
	o.report.Action = "preview"
	o.describe(source)
	if !o.apply {
		return nil
	}
	now := time.Now().UTC()
	if err := o.publishVersion(ctx, now, previousSiteSchema); err != nil {
		return err
	}
	o.report.BackupAt = &now
	return o.recoverCopy(ctx, &source)
}

func (o *controlUpgrade) unchanged(ctx context.Context) bool {
	return ctx.Err() == nil && o.scope() == nil && o.sameCredentials(ctx) &&
		(o.verify || o.source.unchanged(ctx) && standaloneQuiet(o.source.path))
}

func (o *controlUpgrade) describe(v upgradeControlState) {
	o.report.Source, o.report.SourceTables = v.coverage, len(v.rows.Tables)+1
	o.report.Nodes, o.report.Offsets, o.report.HighWater = v.nodes, v.offsets, v.highWater
}
