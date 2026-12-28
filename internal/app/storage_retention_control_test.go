package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func standaloneRetentionFixture(t *testing.T) controlRetention {
	t.Helper()
	root := siteSnapshotFolder(t)
	profile := filepath.Join(root, ".env")
	if err := Run(t.Context(), []string{"init", "--output", profile}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	updateWrite(t, profile, append(updateRead(t, profile), []byte("\nTRAP_RETENTION_ARCHIVE_REQUIRED=true\n")...))
	cfg, err := config.LoadDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), filepath.Join(root, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `
INSERT INTO sessions VALUES ('expired','n','old','p','http',1,1,0,'',0,'','','','','','',''),
 ('held','n','protected','p','http',1,1,0,'',0,'','','','','','','');
INSERT INTO events (id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT 'e-'||id,id,1,1,'retention-marker','GET','[]','state',1,'{}' FROM sessions;
INSERT INTO evidence_access_requests (id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
 VALUES ('1','operator','p','session','held','triage','pending',1,?1,1);
INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES('local','synthetic','https://example.test','synthetic','active',1,1,1);
INSERT INTO notification_events VALUES('done','n','{}',1),('queued','n','{}',1),('dead','n','{}',1);
INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated)
 VALUES ('d','local','done','delivered',1,1,1),('q','local','queued','pending',1,1,1),('f','local','dead','dead_letter',1,1,1);`, time.Now().Add(time.Hour).Unix()); err != nil {
			return err
		}
		return db.Audit(t.Context(), tx, "retention_fixture", map[string]any{"test": true})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(siteSnapshotFolder(t), "control.key")
	runSnapshotTest(t, true, "keygen", "--key", key)
	archive := filepath.Join(siteSnapshotFolder(t), "archive.tar.age")
	return controlRetention{root: root, keyFile: key, archive: archive, cfg: cfg}
}

func (o controlRetention) cli(t *testing.T, want error, args ...string) retentionReport {
	t.Helper()
	base := []string{"storage", "retain", "--state-dir", o.root, "--key", o.keyFile, "--archive", o.archive}
	var out, diagnostic bytes.Buffer
	err := Run(t.Context(), append(base, args...), &out, &diagnostic)
	if !errors.Is(err, want) || err != nil && out.Len() != 0 {
		t.Fatalf("storage retain %v, expected %v", err, want)
	}
	for _, field := range []string{"私密备份", "retention-marker", o.cfg.AuditKey, o.cfg.AdminToken, strings.TrimSpace(string(updateRead(t, o.keyFile)))} {
		if field != "" && strings.Contains(out.String()+diagnostic.String()+fmt.Sprint(err), field) {
			t.Fatal("private retention output")
		}
	}
	var report retentionReport
	if err == nil && (json.Unmarshal(out.Bytes(), &report) != nil || report.Scope != "standalone_control") {
		t.Fatalf("invalid report %s", out.String())
	}
	return report
}

func TestStorageRetainStandalone(t *testing.T) {
	o := standaloneRetentionFixture(t)
	before := storageFiles(t, o.root)
	preview := o.cli(t, nil)
	if preview.Action != "preview" || preview.Removed != nil || preview.Verified || preview.Planned["events"] != 1 ||
		preview.Planned["notification_deliveries"] != 1 || !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatalf("bad preview %+v", preview)
	}
	if _, err := os.Lstat(o.archive); !os.IsNotExist(err) {
		t.Fatal("preview created archive")
	}
	applied := o.cli(t, nil, "--apply")
	if !applied.Verified || applied.Action != "applied" || !proofDigest(applied.Digest) || !maps.Equal(preview.Planned, applied.Removed) ||
		applied.Recovery == nil || applied.Recovery.RetainedEvents != 2 || applied.Recovery.AuditEntries != 1 {
		t.Fatalf("apply result %+v", applied)
	}
	o.cli(t, errSnapshotPath, "--apply")
	cipher := updateRead(t, o.archive)
	for _, v := range []string{"retention-marker", "SQLite format 3", o.cfg.AuditKey} {
		if bytes.Contains(cipher, []byte(v)) {
			t.Fatal("plaintext found in archive")
		}
	}
	db, err := snapshotDatabase(filepath.Join(o.root, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	var count, protected int
	var detail string
	err = db.QueryRow(`SELECT (SELECT count(*) FROM events WHERE session_id='held'),
  (SELECT count(*) FROM notification_deliveries WHERE status IN ('pending','dead_letter')),
  (SELECT detail FROM audit WHERE action='retention_pruned')`).Scan(&count, &protected, &detail)
	if err != nil || count != 1 || protected != 2 || !strings.Contains(detail, applied.Digest) || !strings.Contains(detail, "selection_at") {
		t.Fatal("missing protected records or audit", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate loss of the original host: verification requires only an
	// isolated public profile location with a private original audit key.
	v := o
	v.root = siteSnapshotFolder(t)
	updateWrite(t, filepath.Join(v.root, ".env"), []byte("TRAP_AUDIT_KEY="+o.cfg.AuditKey+"\n"))
	destination := filepath.Join(siteSnapshotFolder(t), "verified")
	v.cli(t, errSnapshotVerify, "--verify", "--archive-sha256", strings.Repeat("2", 64), "--checkpoint-dir", destination)
	args := []string{"--verify", "--archive-sha256", applied.Digest}
	verified := v.cli(t, nil, args...)
	if verified.Action != "verified" || !verified.Verified || verified.Checkpoint != "" || verified.Recovery == nil || *verified.Recovery != *applied.Recovery {
		t.Fatal("read-only verification failed")
	}
	export := v.cli(t, nil, append(args, "--checkpoint-dir", destination)...)
	v.cli(t, errSnapshotPath, append(args, "--checkpoint-dir", destination)...)
	checkpoint := filepath.Join(destination, export.Checkpoint)
	if !validCheckpoint(t.Context(), checkpoint, o.cfg.AuditKey) {
		t.Fatal("export is not a native checkpoint")
	}
	restore := filepath.Join(siteSnapshotFolder(t), "restore")
	t.Setenv("TRAP_AUDIT_KEY", o.cfg.AuditKey)
	t.Chdir(v.root)
	if err := Run(t.Context(), []string{"checkpoint", "--state-dir", v.root, "--verify", checkpoint, "--restore-to", restore}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	old, err := snapshotDatabase(filepath.Join(restore, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if old.QueryRow("SELECT count(*) FROM events").Scan(&count) != nil || count != 2 {
		t.Fatal("restored coverage")
	}
	if _, err := os.Lstat(filepath.Join(v.root, "control.db")); !os.IsNotExist(err) {
		t.Fatal("verification initialized a missing original database")
	}
}

func TestStorageRetainStandaloneFailure(t *testing.T) {
	o := standaloneRetentionFixture(t)
	apply := "--apply"
	path := filepath.Join(o.root, "control.db")
	env := filepath.Join(o.root, ".env")
	original := updateRead(t, env)
	originalDB := updateRead(t, path)
	unlock, err := controlProfileLease(o.root, false)
	if err != nil {
		t.Fatal(err)
	}
	o.cli(t, errRetentionBusy, apply)
	unlock()
	unlock, err = controlProfileLease(o.root, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = controlProfileLease(o.root, false); !errors.Is(err, errRetentionBusy) {
		t.Fatal("service not blocked")
	}
	// Use a canceled context so a missing lease cannot accidentally launch
	// a listener. The CLI must hit the lease before opening the database.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Run(cancelled, []string{"serve", "control", "--state-dir", o.root, "--host", "127.0.0.1"}, io.Discard, io.Discard); !errors.Is(err, errRetentionBusy) {
		t.Fatalf("standalone service bypassed its maintenance lease: %v", err)
	}
	unlock()
	// Older deployments run without a state-local .env file.
	empty := siteSnapshotFolder(t)
	unlock, err = controlProfileLease(empty, false)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	o.cli(t, errSnapshotPath, apply, "--archive", filepath.Join(o.root, "internal.tar.age"))
	o.cli(t, errRetentionScope, apply, "--state-dir", empty)
	managed, _ := testLocalSite(t)
	o.cli(t, errRetentionScope, apply, "--state-dir", filepath.Join(managed, "control"))
	for _, input := range []string{path, env, o.keyFile} {
		link := filepath.Join(siteSnapshotFolder(t), "alias")
		if os.Link(input, link) == nil {
			want := errSnapshotPath
			if input == env {
				want = errRetentionScope
			}
			o.cli(t, want, apply)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := privatefile.WriteExclusive(path+suffix, []byte{}); err != nil {
			t.Fatal(err)
		}
		o.cli(t, errRetentionBusy, apply)
		if err := os.Remove(path + suffix); err != nil {
			t.Fatal(err)
		}
	}
	updateWrite(t, env, append([]byte("TRAP_RETENTION_ARCHIVE_REQUIRED=false\n"), original...))
	o.cli(t, errRetentionPolicy, apply)
	updateWrite(t, env, append([]byte("TRAP_RECOVERY_REPLICA=unused.db\n"), original...))
	o.cli(t, errRetentionScope, apply)
	updateWrite(t, env, append([]byte("TRAP_MINIMUM_DISK_MB=2147483647\n"), original...))
	o.cli(t, errRetentionSpace, apply)
	updateWrite(t, env, bytes.ReplaceAll(original, []byte(o.cfg.AuditKey), []byte(strings.Repeat("f", 48))))
	o.cli(t, errRetentionEvidence, apply)
	updateWrite(t, env, original)
	if !bytes.Equal(originalDB, updateRead(t, path)) {
		t.Fatal("failed retention changed the source")
	}
	if _, err := os.Lstat(o.archive); !os.IsNotExist(err) {
		t.Fatal("rejected preflight published an archive")
	}
	db, err := store.Open(t.Context(), path, o.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec("INSERT INTO recovery_pair(id,commit_id) VALUES(1,'test')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	o.cli(t, errRetentionScope, apply)
}

func TestStorageRetainStandaloneRehearsalFailure(t *testing.T) {
	o := standaloneRetentionFixture(t)
	ctx := t.Context()
	if err := o.paths(); err != nil {
		t.Fatal(err)
	}
	var err error
	o.profile, err = readRetentionInput(ctx, filepath.Join(o.root, ".env"), 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	o.source, err = readRetentionInput(ctx, filepath.Join(o.root, "control.db"), maxRetentionDatabase)
	if err != nil {
		t.Fatal(err)
	}
	report := retentionReport{Selected: time.Now().UTC(), Days: o.cfg.RetentionDays}
	before, err := o.inspect(ctx, &report)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.publish(ctx, report.Selected); err != nil {
		t.Fatal(err)
	}
	original := storageFiles(t, o.root)
	report.Planned["events"]++
	if err := o.applyPublished(ctx, before, &report); !errors.Is(err, errRetentionApply) {
		t.Fatalf("plan mismatch %v", err)
	}
	report.Planned["events"]--
	if !maps.Equal(original, storageFiles(t, o.root)) {
		t.Fatal("plan mismatch changed source")
	}
	profile := updateRead(t, o.profile.path)
	updateWrite(t, o.profile.path, append(profile, []byte("\n# changed\n")...))
	if err := o.applyPublished(ctx, before, &report); !errors.Is(err, errSnapshotChanged) {
		t.Fatalf("profile mismatch %v", err)
	}
	updateWrite(t, o.profile.path, profile)
	o.profile, err = readRetentionInput(ctx, o.profile.path, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, o.source.path, o.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec("INSERT INTO budget VALUES('2000-01-01','new',1)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	changed := storageFiles(t, o.root)
	if err := o.applyPublished(ctx, before, &report); !errors.Is(err, errSnapshotChanged) {
		t.Fatalf("source mismatch %v", err)
	}
	info, err := os.Stat(o.archive)
	if err != nil || os.Truncate(o.archive, info.Size()-1) != nil {
		t.Fatal("truncate synthetic archive")
	}
	o.pin, err = retentionDigest(ctx, o.archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.applyPublished(ctx, before, &report); !errors.Is(err, errSnapshotVerify) {
		t.Fatalf("corruption did not block retention %v", err)
	}
	if !maps.Equal(changed, storageFiles(t, o.root)) {
		t.Fatal("failed rehearsal changed source")
	}
}
