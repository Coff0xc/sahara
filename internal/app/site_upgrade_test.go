package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
)

func previousTestSite(t *testing.T) string {
	t.Helper()
	root, site := testLocalSite(t)
	path := filepath.Join(root, "control", "control.db")
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TABLE investigation_case_assignment_history;
 DROP TABLE investigation_case_assignments;
 DROP TABLE evidence_access_requests;
 DROP INDEX events_workflow_object_latest;
 DROP INDEX events_workflow_list_latest;
 DROP INDEX audit_investigation_origin_commitment;
 INSERT INTO sessions VALUES('session','offline-1-http','session-key','peer','http',123,123,1,'state',0,'class','[]','dir','canary','[]','','');
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES('event','session',1,123,'synthetic-hidden','GET','[]','state',0,'{}');
 PRAGMA user_version=22;`)
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	cfg, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	q, err := delivery.OpenOutbox(t.Context(), filepath.Join(cfg.StateDir, "outbox.db"), cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	return root
}

func exerciseSiteUpgrade(t *testing.T, root string) (string, string) {
	t.Helper()
	dir := siteSnapshotFolder(t)
	key := filepath.Join(siteSnapshotFolder(t), "upgrade.key")
	archive := filepath.Join(dir, "pre-upgrade.tar.age")
	next := filepath.Join(dir, "next")
	rollback := filepath.Join(dir, "rollback")
	runSnapshotTest(t, true, "keygen", "--key", key)
	before := storageFiles(t, root)
	if err := checkLocalControlSchema(t.Context(), filepath.Join(root, "control")); err == nil {
		t.Fatal("direct upgrade was not refused")
	}
	if report := testDoctor(t, root, false); report.DatabaseSchema != previousSiteSchema {
		t.Fatal("unsupported source version", report.DatabaseSchema)
	}
	var out bytes.Buffer
	args := []string{"--site", root, "--output", next, "--backup", archive, "--key", key}
	if err := Run(t.Context(), append([]string{"site-upgrade"}, args...), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var result siteUpgradeResult
	if json.Unmarshal(out.Bytes(), &result) != nil || result.Previous != previousSiteSchema || result.Current != store.SchemaVersion || !result.RecoveryVerified || !result.StreamRenewed || result.Started || strings.Contains(out.String(), root) {
		t.Fatal("invalid upgrade summary", out.String())
	}
	if err := runSiteUpgrade(t.Context(), args, io.Discard, io.Discard); !errors.Is(err, errSnapshotPath) {
		t.Fatal("second publication not blocked", err)
	}
	testDoctor(t, next, true)
	protected, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if verified := runSnapshotTest(t, true, "verify", "--input", archive, "--key", key); verified.Schema != previousSiteSchema {
		t.Fatal("backup was silently upgraded")
	}
	r := runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", rollback, "--accept-identity-rollback")
	if r.Schema != previousSiteSchema || !r.IdentityRollback || !r.StreamRenewed {
		t.Fatal("invalid rollback result")
	}
	raw, err := os.ReadFile(archive)
	if err != nil || !bytes.Equal(protected, raw) || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("upgrade modified original source or archive")
	}
	one := func(dir string) retainedControl {
		r, err := measureControl(t.Context(), filepath.Join(dir, "control", "control.db"))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b, c := one(root), one(next), one(rollback)
	if a.Stream == b.Stream || a.Stream == c.Stream || b.Stream == c.Stream || !maps.Equal(a.Tables, c.Tables) || len(b.Tables) != len(a.Tables)+3 {
		t.Fatal("unexpected stream or retained data changes")
	}
	for name, digest := range a.Tables {
		if b.Tables[name] != digest {
			t.Fatal("changed source table", name)
		}
	}
	for _, dest := range []string{next, rollback} {
		got := storageFiles(t, dest)
		for path, original := range before {
			rel, _ := filepath.Rel(root, path)
			if !strings.HasPrefix(rel, filepath.Join("control", "control.db")) && original.Hash != got[filepath.Join(dest, rel)].Hash {
				t.Fatal("non-control file changed")
			}
		}
	}
	return next, rollback
}

func TestSiteUpgradePreviousSchema(t *testing.T) {
	root := previousTestSite(t)
	exerciseSiteUpgrade(t, root)
}

func TestSiteUpgradeRejectsConflicts(t *testing.T) {
	root, _ := testLocalSite(t)
	dest := siteSnapshotFolder(t)
	key := filepath.Join(dest, "private.key")
	archive := filepath.Join(dest, "site.tar.age")
	next := filepath.Join(dest, "new")
	runSnapshotTest(t, true, "keygen", "--key", key)
	before := storageFiles(t, root)
	args := []string{"--site", root, "--output", next, "--backup", archive, "--key", key}
	if err := runSiteUpgrade(t.Context(), args, io.Discard, io.Discard); !errors.Is(err, errSiteVersion) {
		t.Fatal("current source should not be upgraded", err)
	}
	if err := runSiteUpgrade(t.Context(), append(args, "--output", filepath.Join(root, "inside")), io.Discard, io.Discard); !errors.Is(err, errSnapshotPath) {
		t.Fatal("overlapping paths accepted")
	}
	release, err := holdSiteAccess(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := runSiteUpgrade(t.Context(), args, io.Discard, io.Discard); !errors.Is(err, errSiteBusy) {
		t.Fatal("active site accepted", err)
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("failed upgrade modified site")
	}
	for _, path := range []string{archive, next} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected upgrade output")
		}
	}
}

// An operator can opt into the pinned Windows predecessor. No executable is
// downloaded, and no tests ever run against a preexisting site.
func TestSiteUpgradePreviewBinary(t *testing.T) {
	src := filepath.Join(siteSnapshotFolder(t), "original")
	run := setupLegacyPreview(t, src)
	next, rollback := exerciseSiteUpgrade(t, src)
	var report doctorReport
	if json.Unmarshal(run(true, "doctor", "--site", next, "--json"), &report) != nil || report.DatabaseSchema != store.SchemaVersion || report.Passed {
		t.Fatal("preview did not identify upgraded schema")
	}
	run(true, "serve", "control", "--site", next)
	testDoctor(t, next, true)
	run(false, "doctor", "--site", src, "--json")
	run(false, "doctor", "--site", rollback, "--json")
}

func setupLegacyPreview(t *testing.T, src string) func(bool, ...string) []byte {
	t.Helper()
	binary := os.Getenv("SAHARA_V22_BINARY")
	if binary == "" {
		t.Skip("optional pinned schema 22 preview")
	}
	binary, err := filepath.Abs(binary)
	if err != nil || !localSelfTestVolume(binary) || strings.HasPrefix(filepath.ToSlash(binary), "//") {
		t.Fatal("requires the local schema 22 preview")
	}
	work := siteSnapshotFolder(t)
	run := func(wantErr bool, args ...string) []byte {
		t.Helper()
		info, err := os.Lstat(binary)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 128<<20 {
			t.Fatal("invalid preview executable")
		}
		f, err := os.Open(binary)
		if err != nil {
			t.Fatal("cannot read preview executable")
		}
		sum := sha256.New()
		n, err := io.Copy(sum, io.LimitReader(f, info.Size()+1))
		if errors.Join(err, f.Close()) != nil || n != info.Size() || hex.EncodeToString(sum.Sum(nil)) != "f83258866ff6e46b11601a2c608add57062fc311b2fea1ca88ecc810e33a59a4" {
			t.Fatal("untrusted preview executable")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, args...)
		configureSiteCommand(cmd)
		cmd.Dir = work
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"), "TEMP=" + work, "TMP=" + work, "HOME=" + work, "USERPROFILE=" + work, "LOCALAPPDATA=" + work}
		var out, diag bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &diag
		err = cmd.Run()
		if (err != nil) != wantErr || ctx.Err() != nil {
			t.Fatalf("unexpected preview command result for %s", args[0])
		}
		if args[0] == "serve" && !strings.Contains(diag.String(), "unsupported database schema") {
			t.Fatal("old control failed for an unrelated reason")
		}
		return out.Bytes()
	}
	args := []string{"setup", "--site", src, "--json"}
	var reservations []net.Listener
	for _, name := range []string{"--control-port", "--http-port", "--ssh-port"} {
		l := wizardPort(t)
		t.Cleanup(func() { _ = l.Close() })
		reservations = append(reservations, l)
		args = append(args, name, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
	}
	run(false, args...)
	for _, l := range reservations {
		l.Close()
	}
	run(false, "doctor", "--site", src, "--json")
	if schema, err := controlBaseVersion(t.Context(), filepath.Join(src, "control", "control.db")); err != nil || schema != previousSiteSchema {
		t.Fatal("preview did not initialize the expected schema")
	}
	return run
}
