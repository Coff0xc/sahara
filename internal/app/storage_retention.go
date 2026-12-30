package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

var (
	errRetentionApply     = errors.New("retention transaction or verification failed; preserve the archive and inspect the site before retrying")
	errRetentionPolicy    = errors.New("storage retain requires TRAP_RETENTION_ARCHIVE_REQUIRED=true in the stopped control profile")
	errRetentionCommitted = errors.New("retention committed but post-commit verification failed; keep the verified archive and inspect before restarting")
)

type retentionReport struct {
	Scope      string           `json:"scope,omitempty"`
	Action     string           `json:"action"`
	Selected   time.Time        `json:"selected_at"`
	Days       int              `json:"retention_days"`
	Planned    map[string]int64 `json:"planned"`
	Removed    map[string]int64 `json:"removed"`
	Verified   bool             `json:"archive_verified"`
	Digest     string           `json:"archive_sha256,omitempty"`
	Recovery   *controlRecovery `json:"recovery,omitempty"`
	Checkpoint string           `json:"checkpoint,omitempty"`
}

func runStorageRetention(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("storage retain", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("site", "", "private stopped setup site with archive-first retention enabled")
	state := fs.String("state-dir", "", "standalone control directory with private .env")
	verify := fs.Bool("verify", false, "verify the standalone encrypted archive and rehearse recovery without retention")
	pin := fs.String("archive-sha256", "", "independently saved archive digest for --verify")
	checkpoint := fs.String("checkpoint-dir", "", "export verified control checkpoint to a new private directory with --verify")
	key := fs.String("key", "", "existing private site-snapshot key (.key)")
	dst := fs.String("archive", "", "encrypted archive (.tar.age) outside the site, existing with --verify and new otherwise")
	apply := fs.Bool("apply", false, "create and verify a complete archive, then prune expired control rows in one transaction")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*root == "") == (*state == "") || !strings.HasSuffix(*key, ".key") || !strings.HasSuffix(*dst, ".tar.age") ||
		*verify && (*state == "" || *apply || !proofDigest(*pin)) || !*verify && (*pin != "" || *checkpoint != "") {
		return errors.New("usage: " + storageRetainUsage)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if *state != "" {
		o := controlRetention{root: *state, archive: *dst, keyFile: *key, apply: *apply, verify: *verify, pin: *pin, export: *checkpoint}
		return o.run(ctx, stdout)
	}
	site, err := storage.CanonicalDirectory(*root)
	if err != nil {
		return errSnapshotPath
	}
	output, err := snapshotPath(*dst, true)
	if err != nil || snapshotUnder(site, output) {
		return errSnapshotPath
	}
	private, err := snapshotPath(*key, false)
	if err != nil || snapshotUnder(site, private) {
		return errSnapshotPath
	}
	pass, err := snapshotPassphrase(private)
	if err != nil {
		return err
	}
	release, err := stopGuard(site)
	if err != nil {
		return err
	}
	defer release()

	source, err := inventorySite(ctx, site)
	if err != nil {
		return err
	}
	if source.Schema != store.SchemaVersion {
		return errSiteVersion
	}
	cfgs, err := snapshotScope(site, source)
	if err != nil {
		return err
	}
	cfg := cfgs["control"]
	if !cfg.RetentionArchiveRequired {
		return errRetentionPolicy
	}
	if err := validateSnapshotSite(ctx, site, source); err != nil {
		return err
	}
	report := retentionReport{Action: "preview", Selected: time.Now().UTC(), Days: cfg.RetentionDays}
	path := filepath.Join(cfg.StateDir, "control.db")
	db, err := snapshotDatabase(path)
	if err != nil {
		return errRetentionApply
	}
	report.Planned, err = store.VerifiedRetentionPlan(ctx, db, cfg.AuditKey, report.Selected, report.Days)
	if errors.Join(err, db.Close()) != nil {
		return errRetentionApply
	}
	if *apply {
		archived, err := writeStoppedSnapshot(ctx, site, output, pass, store.SchemaVersion)
		if err != nil {
			return err
		}
		if !source.unchanged(archived) {
			return errSnapshotChanged
		}
		if err := applyArchivedRetention(ctx, site, cfg, output, pass, archived, &report); err != nil {
			return err
		}
	}
	return json.NewEncoder(stdout).Encode(report)
}

func retentionDigest(ctx context.Context, path string) (string, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return "", errSnapshotPath
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return "", errSnapshotPath
	}
	digest, err := copySiteBytes(ctx, io.Discard, f, before.Size())
	if err != nil {
		return "", err
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", errSnapshotChanged
	}
	return digest, nil
}

// Rehearse the exact published archive, not just the temporary ciphertext.
// Keep the site lease throughout the rehearsal and the SQLite transaction.
func applyArchivedRetention(ctx context.Context, site string, cfg config.Config, archive, pass string, source siteManifest, result *retentionReport) error {
	digest, err := retentionDigest(ctx, archive)
	if err != nil {
		return err
	}
	restored, err := checkSiteSnapshot(ctx, archive, "", pass)
	if err != nil {
		return err
	}
	if !source.equal(restored) || !source.Created.Equal(restored.Created) {
		return errSnapshotVerify
	}
	current, err := inventorySite(ctx, site)
	if err != nil || !source.unchanged(current) {
		return errSnapshotChanged
	}
	var expected string
	for _, entry := range source.Files {
		if entry.Name == "control/control.db" {
			expected = entry.Hash
		}
	}
	if expected == "" {
		return errSnapshotScope
	}
	if err := commitRetention(ctx, cfg, archive, digest, expected, result, nil); err != nil {
		return err
	}
	after, err := inventorySite(ctx, site)
	if err != nil || validateSnapshotSite(ctx, site, after) != nil {
		return errRetentionCommitted
	}
	return nil
}

func commitRetention(ctx context.Context, cfg config.Config, archive, digest, expected string, result *retentionReport, unchanged func() bool) error {
	path := filepath.Join(cfg.StateDir, "control.db")
	// Open the existing database directly without initializing or migrating
	// it. An immediate transaction excludes other SQLite writers while its
	// main-file digest and empty WAL are compared with the verified archive.
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_txlock": {"immediate"}, "_pragma": {"foreign_keys(ON)", "trusted_schema(OFF)", "synchronous(FULL)", "busy_timeout(5000)"}})
	if err != nil {
		return errRetentionApply
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return errRetentionApply
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	hub := store.Store{DB: db, AuditKey: []byte(cfg.AuditKey)}
	var removed map[string]int64
	err = hub.Write(ctx, func(tx *sql.Tx) error {
		main, err := retentionDigest(ctx, path)
		if err != nil || main != expected || !cleanLocalDatabase(path) || unchanged != nil && !unchanged() {
			return errSnapshotChanged
		}
		var paired int
		if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery_pair)").Scan(&paired) != nil || paired != 0 {
			return errSnapshotScope
		}
		removed, err = hub.PruneArchived(ctx, tx, result.Selected, result.Days, result.Planned, digest)
		if err != nil {
			return err
		}
		var invalid int
		if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&invalid) != nil || invalid != 0 {
			return errRetentionApply
		}
		if actual, err := retentionDigest(ctx, archive); err != nil || actual != digest || unchanged != nil && !unchanged() {
			return errSnapshotChanged
		}
		return ctx.Err()
	})
	if err != nil {
		return errRetentionApply
	}
	if db.Close() != nil {
		return errRetentionCommitted
	}
	result.Action, result.Digest, result.Verified, result.Removed = "applied", digest, true, removed
	return nil
}
