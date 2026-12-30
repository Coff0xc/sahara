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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
)

func testUpgradeCommand(t *testing.T, o controlRetention, want error, args ...string) (controlUpgradeReport, string) {
	t.Helper()
	cmd := []string{"control-upgrade", "--state-dir", o.root, "--backup", o.archive, "--key", o.keyFile}
	var out, diag bytes.Buffer
	err := Run(t.Context(), append(cmd, args...), &out, &diag)
	if !errors.Is(err, want) || err != nil && out.Len() != 0 {
		t.Fatalf("control-upgrade returned %v, expected %v", err, want)
	}
	for _, field := range []string{"私密备份", "retention-marker", "first-office", o.cfg.AuditKey, o.cfg.AdminToken, strings.TrimSpace(string(updateRead(t, o.keyFile)))} {
		if field != "" && strings.Contains(out.String()+diag.String()+fmt.Sprint(err), field) {
			t.Fatal("upgrade leaked private state")
		}
	}
	var report controlUpgradeReport
	if err == nil && (json.Unmarshal(out.Bytes(), &report) != nil || report.Started || !report.ExternalReview ||
		!report.DatabaseOnly || report.InPlaceRisk || !report.StagedOnly || report.Source.Schema != 22 || !report.Source.AuditKeyExercised) {
		t.Fatal("incomplete control upgrade report")
	}
	return report, diag.String()
}

func oldControlFixture(t *testing.T) controlRetention {
	t.Helper()
	o := standaloneRetentionFixture(t)
	db, err := store.Open(t.Context(), filepath.Join(o.root, "control.db"), o.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := nodes.New(db, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first-office", "second-office"} {
		if _, err := registry.Create(t.Context(), nodes.CreateInput{ID: name, Label: name, ControlURL: "http://127.0.0.1:9000"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.DB.Exec(`DROP TABLE investigation_case_assignment_history;
 DROP TABLE investigation_case_assignments;
 DROP TABLE evidence_access_requests;
 DROP INDEX events_workflow_object_latest;
 DROP INDEX events_workflow_list_latest;
 DROP INDEX audit_investigation_origin_commitment;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
  VALUES ('gone','held',2,1,'retention-marker','GET','[]','state',1,'{}');
 DELETE FROM events WHERE id='gone';
 PRAGMA user_version=22;`)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	return o
}

func testUpgradeAuth(t *testing.T, o controlRetention) controlRetention {
	t.Helper()
	o.root = siteSnapshotFolder(t)
	updateWrite(t, filepath.Join(o.root, ".env"), []byte("TRAP_AUDIT_KEY="+o.cfg.AuditKey+"\n"))
	return o
}

func checkUpgradeTarget(t *testing.T, o controlRetention, target string, version int) string {
	t.Helper()
	if privatefile.CheckDirectory(target) != nil || len(storageFiles(t, target)) != 1 {
		t.Fatal("standalone output must contain only the verified database")
	}
	path := filepath.Join(target, "control.db")
	if _, err := privatefile.StatRegular(path); err != nil {
		t.Fatal(err)
	}
	v, err := inspectUpgradeControl(t.Context(), path, o.cfg.AuditKey, version)
	if err != nil {
		t.Fatal(err)
	}
	before, err := inspectUpgradeControl(t.Context(), filepath.Join(o.root, "control.db"), o.cfg.AuditKey, 22)
	if err != nil || !before.matches(v, true) {
		t.Fatal("control data or stream did not reconcile")
	}
	return v.rows.Stream
}

func TestControlUpgradeStandalone(t *testing.T) {
	o := oldControlFixture(t)
	if err := privatefile.Mkdir(filepath.Join(o.root, "service-accounts")); err != nil {
		t.Fatal(err)
	}
	updateWrite(t, filepath.Join(o.root, "service-accounts", "unrelated.json"), []byte("not part of control.db"))
	before := storageFiles(t, o.root)
	newDir := filepath.Join(siteSnapshotFolder(t), "next")
	preview, _ := testUpgradeCommand(t, o, nil, "--output", newDir)
	if preview.Action != "preview" || preview.TargetSchema != 23 || preview.Verified || preview.BackupSHA256 != "" ||
		preview.Nodes != 2 || preview.Source.RetainedEvents != 2 || preview.Source.AuditEntries != 3 ||
		preview.Offsets != 2 || preview.HighWater != 3 || preview.StreamRenewed || preview.MatchedTables != 0 {
		t.Fatalf("bad preview %+v", preview)
	}
	for _, name := range []string{o.archive, newDir} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatal("preflight wrote a file")
		}
	}
	if !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatal("preflight touched source")
	}
	t.Setenv("TRAP_AUDIT_KEY", "must-not-be-loaded")
	applied, _ := testUpgradeCommand(t, o, nil, "--output", newDir, "--apply")
	if applied.Action != "upgraded" || !applied.Verified || applied.Source != preview.Source || !applied.StreamRenewed ||
		applied.TargetSchema != 23 || !proofDigest(applied.BackupSHA256) || applied.BackupAt == nil ||
		applied.MatchedTables < 25 || applied.MatchedTables+1 != applied.SourceTables || applied.NewEmptyTables != 3 {
		t.Fatalf("bad upgrade report %+v", applied)
	}
	if !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatal("upgrade touched source")
	}
	stream := checkUpgradeTarget(t, o, newDir, 23)
	for _, s := range []string{"SQLite format 3", "retention-marker", "first-office", o.cfg.AuditKey} {
		if bytes.Contains(updateRead(t, o.archive), []byte(s)) {
			t.Fatal("unencrypted backup")
		}
	}
	testUpgradeCommand(t, o, errSnapshotPath, "--output", newDir, "--apply")
	auth := testUpgradeAuth(t, o)
	args := []string{"--verify", "--backup-sha256", applied.BackupSHA256}
	verified, _ := testUpgradeCommand(t, auth, nil, args...)
	if verified.Action != "verified" || !verified.Verified || verified.Rollback || verified.StreamRenewed ||
		verified.TargetSchema != 22 || verified.Source != applied.Source || !verified.BackupAt.Equal(*applied.BackupAt) {
		t.Fatal("independent verification mismatch")
	}
	oldDir := filepath.Join(siteSnapshotFolder(t), "old")
	testUpgradeCommand(t, auth, errControlUpgradeArgs, append(args, "--restore-to", oldDir)...)
	testUpgradeCommand(t, auth, errControlUpgradeArgs, append(args, "--accept-identity-rollback")...)
	testUpgradeCommand(t, auth, errSnapshotVerify, "--verify", "--backup-sha256", strings.Repeat("f", 64))
	args = append(args, "--restore-to", oldDir, "--accept-identity-rollback")
	recovery, _ := testUpgradeCommand(t, auth, nil, args...)
	if !recovery.Rollback || recovery.Action != "restored" || recovery.NewEmptyTables != 0 || !recovery.StreamRenewed ||
		recovery.MatchedTables != applied.MatchedTables || recovery.TargetSchema != 22 || checkUpgradeTarget(t, o, oldDir, 22) == stream {
		t.Fatal("standalone rollback mismatch")
	}
	testUpgradeCommand(t, auth, errSnapshotPath, args...)
	if !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatal("recovery touched source")
	}
}

func mutateLegacyControl(t *testing.T, o controlRetention, query string) {
	t.Helper()
	dsn, err := sqliteutil.DSN(filepath.Join(o.root, "control.db"), url.Values{"mode": {"rw"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(query)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

// The pinned predecessor is optional. Never download or search for a binary,
// start a listener or run an executable supplied to the product command.
func TestControlUpgradePreviewBinary(t *testing.T) {
	binary := os.Getenv("SAHARA_V22_BINARY")
	if binary == "" {
		t.Skip("optional pinned schema 22 preview")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	work := siteSnapshotFolder(t)
	run := func(key string, wantErr bool, args ...string) []byte {
		t.Helper()
		f, err := os.Open(binary)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		if errors.Join(err, f.Close()) != nil || hex.EncodeToString(h.Sum(nil)) != "f83258866ff6e46b11601a2c608add57062fc311b2fea1ca88ecc810e33a59a4" {
			t.Fatal("untrusted preview executable")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = work
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"), "TEMP=" + work, "TMP=" + work, "HOME=" + work, "USERPROFILE=" + work, "LOCALAPPDATA=" + work}
		if key != "" {
			cmd.Env = append(cmd.Env, "TRAP_AUDIT_KEY="+key)
		}
		var out, diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diag
		err = cmd.Run()
		if (err != nil) != wantErr || ctx.Err() != nil || wantErr && !strings.Contains(diag.String(), "schema") {
			t.Fatalf("old binary unexpectedly returned %v for %s", err, args[0])
		}
		return out.Bytes()
	}
	// Use setup only to generate the previous release's own DDL and a
	// wrapped synthetic node. The actual source is an isolated control.
	original := filepath.Join(work, "original")
	args := []string{"setup", "--site", original, "--json"}
	for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
		listener := wizardPort(t)
		defer listener.Close()
		args = append(args, flag, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
	}
	run("", false, args...)
	o := controlRetention{root: siteSnapshotFolder(t), archive: filepath.Join(work, "old.tar.age"), keyFile: filepath.Join(work, "old.key")}
	for _, name := range []string{".env", "control.db"} {
		updateWrite(t, filepath.Join(o.root, name), updateRead(t, filepath.Join(original, "control", name)))
	}
	o.cfg, err = config.LoadDirectory(o.root)
	if err != nil {
		t.Fatal(err)
	}
	runSnapshotTest(t, true, "keygen", "--key", o.keyFile)
	before := storageFiles(t, o.root)
	native := exerciseLegacyReadOnly(t, o)
	run(o.cfg.AuditKey, false, "control-recovery-verify", "--database", native)
	newDir, oldDir := filepath.Join(work, "upgraded"), filepath.Join(work, "restored")
	applied, _ := testUpgradeCommand(t, o, nil, "--output", newDir, "--apply")
	testUpgradeCommand(t, testUpgradeAuth(t, o), nil, "--verify", "--backup-sha256", applied.BackupSHA256, "--restore-to", oldDir, "--accept-identity-rollback")
	checkUpgradeTarget(t, o, newDir, 23)
	checkUpgradeTarget(t, o, oldDir, 22)
	if err := checkWriterSchema(t.Context(), newDir); err != nil {
		t.Fatal("upgraded center refused", err)
	}
	rejectedControlWriters(t, oldDir, errWriterUpgrade, "control-upgrade")
	if !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatal("source changed")
	}
	for _, path := range []string{o.root, oldDir, newDir} {
		raw := run(o.cfg.AuditKey, path == newDir, "control-recovery-verify", "--database", filepath.Join(path, "control.db"))
		if path != newDir {
			var result controlRecovery
			if json.Unmarshal(raw, &result) != nil || result.Schema != 22 || result.AuditEntries < 1 || !result.AuditKeyExercised {
				t.Fatal("old binary did not reopen the authenticated source and rollback copy")
			}
		}
	}
}
