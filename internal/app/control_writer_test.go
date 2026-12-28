package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
)

func writerTestEnvironment(t *testing.T, key string) {
	t.Helper()
	t.Chdir(siteSnapshotFolder(t))
	t.Setenv("TRAP_ADMIN_TOKEN", strings.Repeat("a", 48))
	t.Setenv("TRAP_SENSOR_TOKEN", strings.Repeat("s", 48))
	t.Setenv("TRAP_PRIVACY_KEY", strings.Repeat("p", 48))
	t.Setenv("TRAP_AUDIT_KEY", key)
}

func writerSourceFiles(t *testing.T, root string, liveCurrent bool) map[string]sampleFile {
	t.Helper()
	files := storageFiles(t, root)
	if liveCurrent {
		// SQLite can update transient reader marks in an established
		// schema 23 WAL index. Compare the main file and WAL in full.
		delete(files, filepath.Join(root, "control.db-shm"))
	}
	return files
}

func rejectedControlWriters(t *testing.T, root string, want error, hint string) {
	t.Helper()
	// Occupy a test-only port. Even a regression must not start a service.
	listener := wizardPort(t)
	defer listener.Close()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	base, _ := controlBaseVersion(t.Context(), filepath.Join(root, "control.db"))
	liveCurrent := want == errWriterWAL && base == store.SchemaVersion
	before := writerSourceFiles(t, root, liveCurrent)
	for _, role := range []string{"control", "gateway"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		err := Run(ctx, []string{"serve", role, "--state-dir", root, "--host", "127.0.0.1", "--port", port}, io.Discard, io.Discard)
		cancel()
		if err == nil || want != nil && !errors.Is(err, want) || !strings.Contains(err.Error(), hint) {
			t.Fatalf("wrong %s startup refusal (%T)", role, err)
		}
		if !maps.Equal(before, writerSourceFiles(t, root, liveCurrent)) {
			t.Fatalf("%s startup changed source or created sidecars", role)
		}
	}
}

func TestControlWriterPathsAndLeases(t *testing.T) {
	o := oldControlFixture(t)
	writerTestEnvironment(t, o.cfg.AuditKey)
	rejectedControlWriters(t, o.root, errWriterUpgrade, "control-upgrade")
	// An upgrade/archival maintenance lease must win before any schema access.
	release, err := controlProfileLease(o.root, true)
	if err != nil {
		t.Fatal(err)
	}
	func() { defer release(); rejectedControlWriters(t, o.root, errRetentionBusy, "") }()
	rejectedControlWriters(t, o.root, errWriterUpgrade, "control-upgrade")
	managed := previousTestSite(t)
	rejectedControlWriters(t, filepath.Join(managed, "control"), nil, "site-upgrade")
	rejectedControlWriters(t, managed, nil, "site-upgrade")
	beforeSite := storageFiles(t, managed)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	err = Run(ctx, []string{"serve", "control", "--site", managed}, io.Discard, io.Discard)
	cancel()
	if err == nil || !strings.Contains(err.Error(), "site-upgrade") || !maps.Equal(beforeSite, storageFiles(t, managed)) {
		t.Fatal("managed startup did not preserve previous site", err)
	}
	current := standaloneRetentionFixture(t)
	before := storageFiles(t, current.root)
	unlock, err := HoldGatewayControl(t.Context(), current.root)
	if err != nil {
		t.Fatal(err)
	}
	if closeLease, err := controlProfileLease(current.root, true); !errors.Is(err, errRetentionBusy) {
		if err == nil {
			closeLease()
		}
		unlock()
		t.Fatal("gateway did not hold the maintenance lease")
	}
	unlock()
	release, err = controlProfileLease(current.root, true)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if !maps.Equal(before, storageFiles(t, current.root)) {
		t.Fatal("preflight wrote to current state")
	}
}

func TestControlWriterManagedGatewayPreservesRoleLease(t *testing.T) {
	root, _ := testLocalSite(t)
	state := filepath.Join(root, "control")
	before := storageFiles(t, root)
	role, err := controlProfileLease(state, true)
	if err != nil {
		t.Fatal(err)
	}
	defer role()
	// A manually running managed control holds this same exclusive role lock.
	gateway, err := HoldGatewayControl(t.Context(), state)
	if err != nil {
		t.Fatal("gateway conflicted with managed control identity", err)
	}
	if unlock, err := lockSiteManifest(root, true); !errors.Is(err, errSiteBusy) {
		if err == nil {
			unlock()
		}
		gateway()
		t.Fatal("managed maintenance not fenced", err)
	}
	gateway()
	exclusive, err := lockSiteManifest(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer exclusive()
	if release, err := HoldGatewayControl(t.Context(), state); !errors.Is(err, errSiteBusy) {
		if err == nil {
			release()
		}
		t.Fatal("active maintenance ignored", err)
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("managed gateway preflight changed the site")
	}
}

func TestControlWriterPostCheckpoint(t *testing.T) {
	root := siteSnapshotFolder(t)
	path := filepath.Join(root, "control.db")
	db, err := store.Open(t.Context(), path, strings.Repeat("k", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.DB.Exec("PRAGMA wal_checkpoint(FULL)"); err != nil {
		t.Fatal(err)
	}
	if base, err := controlBaseVersion(t.Context(), path); err != nil || base != store.SchemaVersion {
		t.Fatal("checkpoint fixture", err)
	}
	before := writerSourceFiles(t, root, true)
	if err := checkWriterSchema(t.Context(), root); err != nil {
		t.Fatal("valid post-checkpoint WAL refused", err)
	}
	if !maps.Equal(before, writerSourceFiles(t, root, true)) {
		t.Fatal("preflight touched checkpointed source")
	}
}

func TestControlWriterReadOnlyAndBackup(t *testing.T) {
	o := oldControlFixture(t)
	backup := exerciseLegacyReadOnly(t, o)
	assertLegacyRestore(t, backup)
	result, _ := testUpgradeCommand(t, o, nil, "--output", filepath.Join(siteSnapshotFolder(t), "new"), "--apply")
	if !result.Verified || result.Source.AuditEntries != 3 {
		t.Fatal("read operations prevented offline upgrade")
	}
}

func exerciseLegacyReadOnly(t *testing.T, o controlRetention) string {
	t.Helper()
	writerTestEnvironment(t, o.cfg.AuditKey)
	rejectedControlWriters(t, o.root, errWriterUpgrade, "control-upgrade")
	before := storageFiles(t, o.root)
	backup := filepath.Join(siteSnapshotFolder(t), "native.db")
	for _, args := range [][]string{{"verify-audit", "--state-dir", o.root}, {"backup", "--state-dir", o.root, backup}} {
		if err := Run(t.Context(), args, io.Discard, io.Discard); err != nil {
			t.Fatalf("%s failed: %v", args[0], err)
		}
		if !maps.Equal(before, storageFiles(t, o.root)) {
			t.Errorf("%s changed source or left SQLite companions", args[0])
		}
	}
	if version, err := controlBaseVersion(t.Context(), backup); err != nil || version != 22 {
		t.Fatal("backup did not preserve schema 22")
	}
	rejectedControlWriters(t, o.root, errWriterUpgrade, "control-upgrade")
	return backup
}

func TestControlWriterLiveLegacyBackup(t *testing.T) {
	o := oldControlFixture(t)
	writerTestEnvironment(t, o.cfg.AuditKey)
	path := filepath.Join(o.root, "control.db")
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"journal_mode(WAL)", "wal_autocheckpoint(0)"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	source := store.Store{DB: db, AuditKey: []byte(o.cfg.AuditKey)}
	if err := source.Audit(t.Context(), tx, "committed_to_wal", map[string]any{"test": true}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	count := func(file string) int {
		t.Helper()
		reader, err := snapshotDatabase(file)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		var n int
		if err := reader.QueryRow("SELECT count(*) FROM audit").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(path) != 3 {
		t.Fatal("fixture checkpointed the WAL")
	}
	rejectedControlWriters(t, o.root, errWriterUpgrade, "control-upgrade")
	backup := filepath.Join(siteSnapshotFolder(t), "online.db")
	if err := Run(t.Context(), []string{"backup", "--state-dir", o.root, backup}, io.Discard, io.Discard); err != nil || count(backup) != 4 {
		t.Fatal("online backup missed a committed WAL entry", err)
	}
	if _, err := db.Exec("UPDATE audit SET detail='changed' WHERE id=4"); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), []string{"verify-audit", "--state-dir", o.root}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "audit verification failed") {
		t.Fatal("online verification ignored WAL contents", err)
	}
	if count(path) != 3 {
		t.Fatal("verification checkpointed the source")
	}
}

func TestControlWriterBackupSourceChanged(t *testing.T) {
	o := oldControlFixture(t)
	path := filepath.Join(o.root, "control.db")
	guard, err := guardQuietPrevious(t.Context(), path)
	if err != nil || guard == nil {
		t.Fatal("missing quiet reader", err)
	}
	defer guard.release()
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"ro"}, "immutable": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	updateWrite(t, path+"-wal", nil)
	target := filepath.Join(siteSnapshotFolder(t), "unpublished.db")
	if err := guard.backup(t.Context(), &store.Store{DB: db}, target); !errors.Is(err, errSnapshotChanged) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unstable backup published")
	}
}

func assertLegacyRestore(t *testing.T, backup string) string {
	t.Helper()
	dir := siteSnapshotFolder(t)
	if err := Run(t.Context(), []string{"restore", "--state-dir", dir, backup}, io.Discard, io.Discard); err != nil {
		t.Fatal("offline restore failed")
	}
	if err := checkWriterSchema(t.Context(), dir); err != nil {
		t.Fatal("freshly restored center refused")
	}
	var result controlRecovery
	var out bytes.Buffer
	err := Run(t.Context(), []string{"control-recovery-verify", "--database", filepath.Join(dir, "control.db")}, &out, io.Discard)
	if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Schema != store.SchemaVersion {
		t.Fatal("restored control failed independent verification")
	}
	return dir
}

func TestControlWriterOldFutureAndUninitialized(t *testing.T) {
	o := oldControlFixture(t)
	writerTestEnvironment(t, o.cfg.AuditKey)
	for _, v := range []int{7, 11, 15, 19, 21, 24, 0} {
		mutateLegacyControl(t, o, fmt.Sprintf("PRAGMA user_version=%d", v))
		if v > 0 && v < 22 {
			rejectedControlWriters(t, o.root, errWriterLegacy, "restore")
		} else {
			rejectedControlWriters(t, o.root, errWriterUnknown, "")
		}
	}
	// No .env is required for a first launch with environment-only secrets.
	dir := siteSnapshotFolder(t)
	path := filepath.Join(dir, "control.db")
	if err := checkWriterSchema(t.Context(), dir); err != nil || len(storageFiles(t, dir)) != 0 {
		t.Fatal("fresh state changed or refused", err)
	}
	updateWrite(t, path, nil)
	if err := checkWriterSchema(t.Context(), dir); err != nil {
		t.Fatal("empty bootstrap file refused", err)
	}
	for _, suffix := range []string{"-wal", "-journal", "-shm"} {
		root := siteSnapshotFolder(t)
		updateWrite(t, filepath.Join(root, "control.db"+suffix), []byte("orphan"))
		rejectedControlWriters(t, root, errWriterWAL, "")
	}
}

func TestControlWriterWAL(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("first=%t", fresh), func(t *testing.T) {
			root := siteSnapshotFolder(t)
			path := filepath.Join(root, "control.db")
			key := strings.Repeat("x", 48)
			writerTestEnvironment(t, key)
			open := func() *store.Store {
				db, err := store.Open(t.Context(), path, key)
				if err != nil {
					t.Fatal(err)
				}
				return db
			}
			if !fresh {
				if err := open().Close(); err != nil {
					t.Fatal(err)
				}
			}
			db := open()
			defer db.Close()
			if _, err := db.DB.Exec("PRAGMA user_version=23"); err != nil {
				t.Fatal(err)
			}
			base, err := controlBaseVersion(t.Context(), path)
			if err != nil || fresh && base != 0 || !fresh && base != 23 {
				t.Fatalf("unexpected baseline %d %v", base, err)
			}
			if !fresh {
				// A 23 main file must never need to copy a live database.
				for _, v := range []string{"TEMP", "TMP", "TMPDIR"} {
					t.Setenv(v, path)
				}
			}
			before := writerSourceFiles(t, root, !fresh)
			unlock, err := HoldGatewayControl(t.Context(), root)
			if err != nil {
				t.Fatal("current WAL refused", err)
			}
			unlock()
			if !maps.Equal(before, writerSourceFiles(t, root, !fresh)) {
				t.Fatal("live preflight touched source")
			}
			if _, err := db.DB.Exec("PRAGMA user_version=22"); err != nil {
				t.Fatal(err)
			}
			want := errWriterWAL
			if fresh {
				want = errWriterUpgrade
			}
			rejectedControlWriters(t, root, want, "")
		})
	}
}

func TestControlWriterInitialWALRefusals(t *testing.T) {
	dir := siteSnapshotFolder(t)
	path := filepath.Join(dir, "control.db")
	key := strings.Repeat("k", 48)
	writerTestEnvironment(t, key)
	db, err := store.Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	main, wal := updateRead(t, path), updateRead(t, path+"-wal")
	if err := db.Close(); err != nil || len(wal) < 32 {
		t.Fatal("missing initial WAL", err)
	}
	for _, mode := range []string{"truncated", "invalid_frame", "no_temp"} {
		t.Run(mode, func(t *testing.T) {
			root := siteSnapshotFolder(t)
			sample := bytes.Clone(wal)
			switch mode {
			case "truncated":
				sample = sample[:len(sample)-1]
			case "invalid_frame":
				sample[len(sample)-1] ^= 1
			case "no_temp":
				for _, v := range []string{"TEMP", "TMP", "TMPDIR"} {
					t.Setenv(v, root)
				}
			}
			p := filepath.Join(root, "control.db")
			updateWrite(t, p, main)
			updateWrite(t, p+"-wal", sample)
			if base, err := controlBaseVersion(t.Context(), p); err != nil || base != 0 {
				t.Fatal("not a first WAL fixture", err)
			}
			rejectedControlWriters(t, root, errWriterWAL, "")
		})
	}
}

// Check the actual on-disk schema on closed, synthetic inputs, without
// opening any writer or creating SQLite companions. Starting with schema
// 17 the backup must also retain its stream until restore changes it.
func legacyWriterFixture(t *testing.T, path string, expected int, alternate bool) string {
	t.Helper()
	for _, suffix := range []string{"-wal", "-journal"} {
		if info, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) && (err != nil || !info.Mode().IsRegular() || info.Size() != 0) {
			t.Fatal("cannot check a historical fixture with outstanding journal")
		}
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		t.Fatal("cannot inspect historical database")
	}
	defer db.Close()
	var version int
	var integrity string
	var empty bool
	if db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version) != nil || version != expected ||
		db.QueryRowContext(t.Context(), "PRAGMA integrity_check").Scan(&integrity) != nil || integrity != "ok" ||
		db.QueryRowContext(t.Context(), "SELECT NOT EXISTS(SELECT 1 FROM events) AND NOT EXISTS(SELECT 1 FROM audit)").Scan(&empty) != nil || !empty {
		t.Fatalf("invalid empty historical control, expected schema %d", expected)
	}
	if version == 19 {
		// e84fa18 has revocations and 9bf8c0f has pairing. Both claim 19.
		var revocations, pairs bool
		if db.QueryRowContext(t.Context(), `SELECT
			EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='workflow_handoff_revocations'),
			EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='recovery_pair')`).Scan(&revocations, &pairs) != nil ||
			revocations == alternate || pairs != alternate {
			t.Fatal("wrong historical schema 19 branch")
		}
	}
	var stream string
	if version >= 17 && (db.QueryRowContext(t.Context(), "SELECT uuid FROM siem_stream WHERE id=1").Scan(&stream) != nil || stream == "") {
		t.Fatal("missing historical stream identity")
	}
	return stream
}

func verifyLegacyWriterReopen(t *testing.T, dir, key string) {
	t.Helper()
	path := filepath.Join(dir, "control.db")
	// Only the restored schema-23 copy receives a new synthetic audit row.
	s, err := store.Open(t.Context(), path, key)
	if err != nil {
		t.Fatal("cannot reopen restored control")
	}
	err = s.Write(t.Context(), func(tx *sql.Tx) error {
		return s.Audit(t.Context(), tx, "historical_restore_check", map[string]any{"synthetic": true})
	})
	if errors.Join(err, s.Close()) != nil {
		t.Fatal("restored control does not accept a transaction")
	}
	var result controlRecovery
	var out bytes.Buffer
	if Run(t.Context(), []string{"control-recovery-verify", "--database", path}, &out, io.Discard) != nil ||
		json.Unmarshal(out.Bytes(), &result) != nil || result.Schema != store.SchemaVersion || result.AuditEntries != 1 ||
		!result.AuditKeyExercised || result.RetainedEvents != 0 {
		t.Fatal("restored audit row did not survive reopen")
	}
}

func TestControlWriterLegacyPrograms(t *testing.T) {
	if os.Getenv("SAHARA_TEST_SCHEMA_MATRIX") != "1" {
		t.Skip("optional pinned historical programs")
	}
	labels := []string{"11", "15"}
	if os.Getenv("SAHARA_TEST_SCHEMA_HISTORY") == "1" {
		labels = []string{"11", "12", "13", "14", "15", "16", "17", "18", "19", "19_alt", "20", "21"}
	}
	for _, label := range labels {
		t.Run("schema"+label, func(t *testing.T) {
			version, _ := strconv.Atoi(strings.TrimSuffix(label, "_alt"))
			alternate := label == "19_alt"
			prefix := "SAHARA_V" + strings.ToUpper(label) + "_"
			path, pin := os.Getenv(prefix+"BINARY"), os.Getenv(prefix+"SHA256")
			if !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") || len(pin) != 64 {
				t.Fatal("requires an independently pinned local program")
			}
			fi, err := os.Lstat(path)
			if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > 128<<20 {
				t.Fatal("legacy binary invalid")
			}
			exe := filepath.Join(siteSnapshotFolder(t), "previous")
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal("cannot read historical program")
			}
			stage, err := privatefile.CreateExclusive(exe)
			if err != nil {
				f.Close()
				t.Fatal("cannot stage historical program")
			}
			digest := sha256.New()
			n, err := io.Copy(io.MultiWriter(stage, digest), io.LimitReader(f, fi.Size()+1))
			if errors.Join(err, f.Close(), stage.Close()) != nil || n != fi.Size() || hex.EncodeToString(digest.Sum(nil)) != pin {
				t.Fatal("legacy hash mismatch")
			}
			if runtime.GOOS != "windows" && os.Chmod(exe, 0700) != nil {
				t.Fatal("isolated program unavailable")
			}
			key := strings.Repeat("u", 48)
			writerTestEnvironment(t, key)
			root, work := siteSnapshotFolder(t), siteSnapshotFolder(t)
			run := func(args ...string) {
				t.Helper()
				if staged, err := retentionDigest(t.Context(), exe); err != nil || staged != pin {
					t.Fatal("isolated program digest mismatch")
				}
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, exe, args...)
				configureSiteCommand(cmd)
				cmd.Dir = work
				cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
					"TEMP=" + work, "TMP=" + work, "TMPDIR=" + work, "HOME=" + work, "USERPROFILE=" + work, "LOCALAPPDATA=" + work,
					"TRAP_ADMIN_TOKEN=" + strings.Repeat("a", 48), "TRAP_SENSOR_TOKEN=" + strings.Repeat("s", 48),
					"TRAP_PRIVACY_KEY=" + strings.Repeat("p", 48), "TRAP_AUDIT_KEY=" + key}
				if err := cmd.Run(); err != nil {
					t.Fatalf("historical %s failed", args[0])
				}
			}
			// Only these pinned predecessors initialized an empty database on verify.
			run("verify-audit", "--state-dir", root)
			source := filepath.Join(root, "control.db")
			stream := legacyWriterFixture(t, source, version, alternate)
			t.Logf("confirmed original schema %d binary_sha256=%s", version, pin)
			before := storageFiles(t, root)
			rejectedControlWriters(t, root, errWriterLegacy, "restore")
			// Historical backup opens a writer even for an empty database.
			// Give it a byte-identical, private copy of this clean test DB.
			// No SQLite sidecar or user directory participates in this copy.
			native := siteSnapshotFolder(t)
			if !standaloneQuiet(source) || len(before) != 1 {
				t.Fatal("unexpected files in closed historical fixture")
			}
			raw, err := os.ReadFile(source)
			if err != nil || sha256.Sum256(raw) != before[source].Hash || privatefile.WriteExclusive(filepath.Join(native, "control.db"), raw) != nil {
				t.Fatal("cannot preserve isolated historical fixture")
			}
			backup := filepath.Join(siteSnapshotFolder(t), "archive.db")
			run("backup", "--state-dir", native, backup)
			if legacyWriterFixture(t, backup, version, alternate) != stream {
				t.Fatal("native backup changed stream identity")
			}
			archiveFiles := storageFiles(t, filepath.Dir(backup))
			restored := assertLegacyRestore(t, backup)
			if legacyWriterFixture(t, filepath.Join(restored, "control.db"), store.SchemaVersion, false) == stream {
				t.Fatal("restore did not renew stream identity")
			}
			verifyLegacyWriterReopen(t, restored, key)
			if !maps.Equal(before, storageFiles(t, root)) || !maps.Equal(archiveFiles, storageFiles(t, filepath.Dir(backup))) {
				t.Fatal("changed original historical state or native backup")
			}
		})
	}
}
