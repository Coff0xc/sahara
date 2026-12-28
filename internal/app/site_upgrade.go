package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const previousSiteSchema = 22

var errSiteVersion = errors.New("site version mismatch; site-upgrade only migrates a stopped schema 22 setup site to a fresh schema 23 directory")

func supportedSiteSchema(v int) bool {
	return v == store.SchemaVersion || (v == previousSiteSchema && store.SchemaVersion == 23)
}

type siteUpgradeResult struct {
	Previous         int  `json:"source_schema"`
	Current          int  `json:"target_schema"`
	RecoveryVerified bool `json:"encrypted_backup_verified"`
	StreamRenewed    bool `json:"siem_stream_renewed"`
	Started          bool `json:"services_started"`
}

func runSiteUpgrade(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("site-upgrade", flag.ContinueOnError)
	flags.SetOutput(stderr)
	src := flags.String("site", "", "stopped local setup site using control schema 22")
	dst := flags.String("output", "", "new private site directory for schema 23")
	key := flags.String("key", "", "independent private key file created by site-snapshot keygen")
	backup := flags.String("backup", "", "new encrypted backup of the original stopped site")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *src == "" || *dst == "" || *key == "" || *backup == "" {
		return errors.New("site-upgrade requires --site OLD --output NEW --key FILE --backup NEW.tar.age")
	}
	if store.SchemaVersion != 23 {
		return errSiteVersion
	}
	if !strings.HasSuffix(*key, ".key") || !strings.HasSuffix(*backup, ".tar.age") {
		return errors.New("use a .key file for the private key and .tar.age for the encrypted archive")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := storage.CanonicalDirectory(*src)
	if err != nil {
		return errSnapshotPath
	}
	output, err := snapshotPath(*dst, true)
	if err != nil {
		return err
	}
	archive, err := snapshotPath(*backup, true)
	if err != nil {
		return err
	}
	keypath, err := snapshotPath(*key, false)
	if err != nil || snapshotUnder(root, keypath) || snapshotUnder(root, output) || snapshotUnder(root, archive) || strings.EqualFold(archive, output) {
		return errSnapshotPath
	}
	pass, err := snapshotPassphrase(keypath)
	if err != nil {
		return err
	}
	release, err := stopGuard(root)
	if err != nil {
		return err
	}
	defer release()
	before, err := upgradeStoppedSite(ctx, root, output, archive, pass, nil)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(siteUpgradeResult{Previous: before.Schema, Current: store.SchemaVersion, RecoveryVerified: true, StreamRenewed: true})
}

// Both the noninteractive command and the local wizard use this same migration.
// The caller holds the exclusive source lease and all three loopback ports.
func upgradeStoppedSite(ctx context.Context, root, output, archive, pass string, reviewed *siteManifest) (siteManifest, error) {
	before, err := writeStoppedSnapshot(ctx, root, archive, pass, previousSiteSchema)
	if err != nil {
		return siteManifest{}, err
	}
	if reviewed != nil && !reviewed.unchanged(before) {
		return before, errSnapshotChanged
	}
	if _, err = installSiteSnapshot(ctx, archive, output, pass, root, before); err != nil {
		return before, errors.Join(errors.New("upgrade incomplete; the stopped source and verified encrypted backup are retained"), err)
	}
	return before, nil
}

type retainedControl struct {
	Stream string
	Tables map[string][32]byte
}

var safeControlTable = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func retainedSiteTables(before, after retainedControl, upgrade bool) bool {
	if before.Stream == after.Stream {
		return false
	}
	for table, digest := range before.Tables {
		if current, ok := after.Tables[table]; !ok || digest != current {
			return false
		}
	}
	for table := range after.Tables {
		if _, existed := before.Tables[table]; !existed && (!upgrade || !slices.Contains([]string{"investigation_case_assignments", "investigation_case_assignment_history", "evidence_access_requests"}, table)) {
			return false
		}
	}
	return true
}

// Compare existing rows in stable table traversal order on the same staged
// file before and after DDL. Keep only digests in memory. No SQL result or
// identity is returned to the operator.
func measureControl(ctx context.Context, path string) (retainedControl, error) {
	var result retainedControl
	db, err := snapshotDatabase(path)
	if err != nil {
		return result, errSnapshotVerify
	}
	defer db.Close()
	if err = db.QueryRowContext(ctx, "SELECT uuid FROM siem_stream WHERE id=1").Scan(&result.Stream); err != nil {
		return result, errSnapshotVerify
	}
	if _, err := uuid.Parse(result.Stream); err != nil {
		return result, errSnapshotVerify
	}
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND name!='siem_stream'
 AND (name NOT GLOB 'sqlite_*' OR name='sqlite_sequence') ORDER BY name`)
	if err != nil {
		return result, errSnapshotVerify
	}
	var names []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) != nil || !safeControlTable.MatchString(name) {
			rows.Close()
			return result, errSnapshotVerify
		}
		names = append(names, name)
	}
	if errors.Join(rows.Err(), rows.Close()) != nil {
		return result, errSnapshotVerify
	}
	result.Tables = make(map[string][32]byte, len(names))
	for _, table := range names {
		hash, err := controlTableDigest(ctx, db, table)
		if err != nil {
			return result, errSnapshotVerify
		}
		result.Tables[table] = hash
	}
	return result, nil
}

func controlTableDigest(ctx context.Context, db *sql.DB, table string) ([32]byte, error) {
	var digest [32]byte
	rows, err := db.QueryContext(ctx, `SELECT * FROM "`+table+`" NOT INDEXED`)
	if err != nil {
		return digest, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return digest, err
	}
	values := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	if err := encoder.Encode(cols); err != nil {
		return digest, err
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return digest, err
		}
		if err := encoder.Encode(values); err != nil {
			return digest, err
		}
	}
	if err := rows.Err(); err != nil {
		return digest, err
	}
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}

func prepareRestoredSite(ctx context.Context, stage string, m siteManifest, upgrade bool) (siteManifest, error) {
	path := filepath.Join(stage, "control", "control.db")
	before, err := measureControl(ctx, path)
	if err != nil {
		return siteManifest{}, err
	}
	target := m.Schema
	if upgrade {
		if m.Schema != previousSiteSchema || store.SchemaVersion != 23 {
			return siteManifest{}, errSiteVersion
		}
		target = store.SchemaVersion
	}
	// Only a fresh, authenticated staging copy may ever be opened for writing.
	if err := renewSnapshotControl(ctx, stage, path, upgrade); err != nil || !cleanLocalDatabase(path) {
		return siteManifest{}, errSnapshotVerify
	}
	after, err := measureControl(ctx, path)
	if err != nil || !retainedSiteTables(before, after, upgrade) {
		return siteManifest{}, errSnapshotVerify
	}
	installed, err := inventorySite(ctx, stage)
	if err != nil || installed.Schema != target {
		return siteManifest{}, errSnapshotVerify
	}
	unaffected := func(list []siteEntry) []siteEntry {
		var result []siteEntry
		for _, f := range list {
			if f.Name != "control/control.db" && f.Name != "control/control.db-wal" && f.Name != "control/control.db-shm" {
				result = append(result, f)
			}
		}
		return result
	}
	if !slices.Equal(unaffected(m.Files), unaffected(installed.Files)) {
		return siteManifest{}, errSnapshotVerify
	}
	if err := validateSnapshotSite(ctx, stage, installed); err != nil {
		return siteManifest{}, err
	}
	return installed, nil
}

func renewSnapshotControl(ctx context.Context, root, path string, upgrade bool) error {
	var db *store.Store
	if upgrade {
		site, err := readLocalSite(root)
		if err != nil {
			return err
		}
		cfg, err := site.roleConfig(root, "control")
		if err != nil {
			return err
		}
		db, err = store.OpenStagedBackup(ctx, path, cfg.AuditKey)
		if err != nil {
			return err
		}
	} else {
		dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"trusted_schema(OFF)", "foreign_keys(ON)", "synchronous(FULL)"}})
		if err != nil {
			return err
		}
		conn, err := sql.Open("sqlite", dsn)
		if err != nil {
			return err
		}
		conn.SetMaxOpenConns(1)
		db = &store.Store{DB: conn, Path: path}
	}
	err := db.ResetRestoredIdentity(ctx)
	if upgrade {
		return errors.Join(err, db.Close())
	}
	return errors.Join(err, db.DB.Close())
}
