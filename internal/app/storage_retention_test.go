package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

func retentionSite(t *testing.T) (string, config.Config) {
	t.Helper()
	root, site := testLocalSite(t)
	env := filepath.Join(root, "control", ".env")
	f, err := os.OpenFile(env, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\nTRAP_RETENTION_ARCHIVE_REQUIRED=true\n")
	if errors.Join(err, f.Close()) != nil {
		t.Fatal("retention profile")
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil || !cfg.RetentionArchiveRequired {
		t.Fatal("configure archive-first", err)
	}
	edge, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	q, err := delivery.OpenOutbox(t.Context(), filepath.Join(edge.StateDir, "outbox.db"), edge.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Put(t.Context(), drillObservation(t, &sensor.Runtime{Config: edge})); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, id := range []string{"fresh", "expired"} {
		o := drillObservation(t, &sensor.Runtime{Config: edge})
		stamp := model.Epoch(time.Now())
		if id == "expired" {
			stamp -= float64((cfg.RetentionDays + 1) * 86400)
		}
		if _, err := db.DB.Exec("INSERT INTO sessions VALUES(?1,?2,?3,'peer','http',?4,?4,0,'state',0,'class','[]','dir','canary','[]','','')", id, o.SensorID, o.SessionKey, stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := db.DB.Exec("INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES(?,?,1,?,'retention-marker','GET','[]','state',0,'{}')", o.EventID.String(), id, stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := db.DB.Exec("INSERT INTO event_evidence VALUES(?,?,?,'opaque')", o.EventID.String(), edge.NodeID, o.Evidence); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.DB.Exec(`
        INSERT INTO budget VALUES('2000-01-01','obsolete',1);
        INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES('local','test','https://example.test/','synthetic','active',1,1,1);
        INSERT INTO notification_events VALUES ('done','test','{}',1),('blocked','test','{}',1);
        INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated)
        VALUES('done','local','done','delivered',1,1,1),('blocked','local','blocked','dead_letter',1,1,1);`); err != nil {
		t.Fatal(err)
	}
	return root, cfg
}

func retainCLI(t *testing.T, ok bool, args ...string) retentionReport {
	t.Helper()
	var b bytes.Buffer
	err := Run(t.Context(), append([]string{"storage", "retain"}, args...), &b, io.Discard)
	var result retentionReport
	if (err == nil) != ok || !ok && b.Len() > 0 || ok && json.Unmarshal(b.Bytes(), &result) != nil {
		t.Fatalf("retain result: %v %s", err, b.String())
	}
	if strings.Contains(b.String(), "retention-marker") || strings.Contains(b.String(), "私密备份") {
		t.Fatal("private output")
	}
	return result
}

func TestStorageRetainVerifiedArchive(t *testing.T) {
	root, cfg := retentionSite(t)
	key := filepath.Join(siteSnapshotFolder(t), "archive.key")
	dest := filepath.Join(siteSnapshotFolder(t), "verified.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	args := []string{"--site", root, "--key", key, "--archive", dest}
	before := storageFiles(t, root)
	preview := retainCLI(t, true, args...)
	if preview.Action != "preview" || preview.Verified || preview.Removed != nil || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("preview changed a file or claimed verification")
	}
	for _, name := range []string{"events", "sessions", "event_evidence", "budget", "notification_deliveries", "notification_events"} {
		if preview.Planned[name] != 1 {
			t.Fatalf("wrong plan %+v", preview.Planned)
		}
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview created an archive")
	}
	release, err := lockSiteManifest(root, false)
	if err != nil {
		t.Fatal(err)
	}
	retainCLI(t, false, append(args, "--apply")...)
	release()
	applied := retainCLI(t, true, append(args, "--apply")...)
	if applied.Action != "applied" || !applied.Verified || !maps.Equal(preview.Planned, applied.Removed) {
		t.Fatalf("wrong applied counts %+v", applied)
	}
	actual, err := retentionDigest(t.Context(), dest)
	if err != nil || actual != applied.Digest {
		t.Fatal("archive digest")
	}
	retainCLI(t, false, append(args, "--apply")...)
	live := storageJSON(t, true, "--site", root)
	stats := storageDomain(t, live, "control").Statistics
	if stats.Buckets["events"].Count != 1 || stats.Counters["encrypted_evidence"] != 1 || stats.Counters["dead_letters"] != 1 || stats.Buckets["notification_events"].Count != 1 || stats.Counters["expired_budget_rows"] != 0 {
		t.Fatalf("unexpected retention %+v", stats)
	}
	liveQueue := filepath.Join(root, "sensor", "outbox.db")
	if storageFiles(t, root)[liveQueue] != before[liveQueue] {
		t.Fatal("queue was changed")
	}
	db, err := snapshotDatabase(filepath.Join(cfg.StateDir, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	var audit string
	if db.QueryRow("SELECT detail FROM audit WHERE action='retention_pruned'").Scan(&audit) != nil || !strings.Contains(audit, actual) {
		t.Fatal("missing archive audit")
	}
	db.Close()
	destSite := filepath.Join(siteSnapshotFolder(t), "restore")
	runSnapshotTest(t, true, "restore", "--input", dest, "--key", key, "--restore-to", destSite, "--accept-identity-rollback")
	recovered := storageJSON(t, true, "--site", destSite)
	old := storageDomain(t, recovered, "control").Statistics
	if old.Buckets["events"].Count != 2 || old.Counters["encrypted_evidence"] != 2 || old.Buckets["notification_events"].Count != 2 || storageDomain(t, recovered, "http_outbox").Statistics.Buckets["ordinary"].Count != 1 {
		t.Fatal("restored coverage")
	}
}

func TestStorageRetainFailureClosesGate(t *testing.T) {
	key := filepath.Join(siteSnapshotFolder(t), "archive.key")
	dest := filepath.Join(siteSnapshotFolder(t), "archive.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	defaultSite, _ := testLocalSite(t)
	retainCLI(t, false, "--site", defaultSite, "--key", key, "--archive", dest, "--apply")
	root, cfg := retentionSite(t)
	unlock, err := stopGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	pass, err := snapshotPassphrase(key)
	if err != nil {
		t.Fatal(err)
	}
	source, err := writeStoppedSnapshot(t.Context(), root, dest, pass, store.SchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	original := storageFiles(t, root)
	report := retentionReport{Selected: time.Now().UTC(), Days: cfg.RetentionDays}
	if err := applyArchivedRetention(t.Context(), root, cfg, dest, pass, source, &report); err == nil {
		t.Fatal("mismatched plan committed")
	}
	if !maps.Equal(storageFiles(t, root), original) {
		t.Fatal("aborted transaction changed the source")
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(dest, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	if err := applyArchivedRetention(t.Context(), root, cfg, dest, pass, source, &report); err == nil || !maps.Equal(storageFiles(t, root), original) {
		t.Fatal("damaged archive opened a retention gate")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := applyArchivedRetention(cancelled, root, cfg, dest, pass, source, &report); err == nil {
		t.Fatal("cancelled retention")
	}
}

func TestStorageCheckAcrossDomains(t *testing.T) {
	root, cfg := retentionSite(t)
	before := storageFiles(t, root)
	args := []string{"storage", "check", "--site", root}
	var out bytes.Buffer
	if err := Run(t.Context(), args, &out, io.Discard); err == nil || !strings.Contains(out.String(), "archive_due") || strings.Contains(out.String(), "backup_unverified") {
		t.Fatal("backup age checks must be opt-in without suppressing archive alerts", err)
	}
	out.Reset()
	args = append(args, "--backup-age", "24h")
	err := Run(t.Context(), args, &out, io.Discard)
	var result storage.Assessment
	if err == nil || json.Unmarshal(out.Bytes(), &result) != nil || result.State != "unknown" {
		t.Fatalf("missing monitoring failure: %v %s", err, out.String())
	}
	for _, code := range []string{"backup_unverified", "dead_letters", "archive_due", "old_backlog"} {
		if !strings.Contains(out.String(), code) {
			t.Fatalf("missing %s", code)
		}
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("check changed site")
	}
	if err := backup.RecordRehearsal(cfg.StateDir, cfg.AuditKey, time.Now().Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = Run(t.Context(), append(args, "--format", "prometheus", "--min-free-mib", "1000000000"), &out, io.Discard)
	if err == nil || !strings.Contains(out.String(), "sahara_storage_check_status 3") || !strings.Contains(out.String(), "backup_stale") || !strings.Contains(out.String(), "sensor/http_outbox/ordinary") || strings.Contains(out.String(), root) {
		t.Fatalf("bad monitoring output %v %s", err, out.String())
	}
}
