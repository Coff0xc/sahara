package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

type sampleFile struct {
	Hash     [32]byte
	Size     int64
	Modified time.Time
}

func storageFiles(t *testing.T, root string) map[string]sampleFile {
	t.Helper()
	all := map[string]sampleFile{}
	if err := filepath.WalkDir(root, func(name string, item fs.DirEntry, err error) error {
		if err != nil || item.IsDir() {
			return err
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		all[name] = sampleFile{sha256.Sum256(raw), info.Size(), info.ModTime()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return all
}

func storageDomain(t *testing.T, report storage.Report, kind string) *storage.Domain {
	t.Helper()
	for _, d := range report.Domains {
		if d.Kind == kind {
			return d
		}
	}
	t.Fatal("missing domain", kind)
	return nil
}

func storageJSON(t *testing.T, complete bool, args ...string) storage.Report {
	t.Helper()
	var out bytes.Buffer
	err := Run(t.Context(), append([]string{"storage", "report"}, args...), &out, io.Discard)
	var report storage.Report
	if json.Unmarshal(out.Bytes(), &report) != nil || report.Complete != complete || (err == nil) != complete {
		t.Fatalf("unexpected storage report (err=%v): %s", err, out.String())
	}
	for _, s := range []string{"offline-1", "sensitive-marker", "SYNTHETIC-PRIVATE-DATA", "private-account", "agent-private", t.Name()} {
		if strings.Contains(out.String(), s) {
			t.Fatal("private value in report")
		}
	}
	return report
}

func TestStorageHelpAndScope(t *testing.T) {
	var usage bytes.Buffer
	if err := Run(t.Context(), []string{"--help"}, &usage, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"report", "check"} {
		if err := Run(t.Context(), []string{"storage", op}, io.Discard, io.Discard); err == nil {
			t.Fatal("missing storage scope accepted", op)
		}
		_, rest, ok := strings.Cut(usage.String(), "sahara storage "+op+" ")
		line, _, _ := strings.Cut(rest, "\n")
		if !ok || !strings.HasPrefix(line, "(--site DIR | --state-dir DIR [--config-dir DIR])") ||
			!strings.Contains(line, "--baseline FILE") || !strings.Contains(line, "--max-snapshot-mib N") ||
			op == "check" && !strings.Contains(line, "backup age check off by default") {
			t.Fatal("incomplete storage help", op)
		}
	}
	err := Run(t.Context(), []string{"storage", "retain", "--site", "unused", "--key", "sample.key", "--archive", "sample.tar.age", "--verify", "--archive-sha256", strings.Repeat("b", 64)}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "sahara storage retain --state-dir DIR") || !strings.Contains(usage.String(), storageRetainUsage) {
		t.Fatal("standalone-only verification missing from retention help", err)
	}
}

func TestStorageSiteReadOnlyWAL(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	reg := serviceaccount.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	if _, err := reg.Issue("private-account", serviceaccount.Monitor, filepath.Join(t.TempDir(), "client"), time.Hour, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	hub, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	older := model.Epoch(time.Now().Add(-time.Duration(cfg.RetentionDays+2) * 24 * time.Hour))
	if _, err := hub.DB.Exec("INSERT INTO sessions VALUES('s','n','k','peer','ssh',?1,?1,0,'state',0,'class','[]','dir','canary','[]','','')", older); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.DB.Exec("INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES('e','s',1,?,'sensitive-marker','GET','[]','state',0,'{}')", older); err != nil {
		t.Fatal(err)
	}
	if err := hub.Close(); err != nil {
		t.Fatal(err)
	}
	node, err := site.roleConfig(root, "terminal")
	if err != nil {
		t.Fatal(err)
	}
	q, err := delivery.OpenOutbox(t.Context(), filepath.Join(node.StateDir, "terminal-outbox.db"), node.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	now := model.Epoch(time.Now())
	if _, err := q.DB.Exec("INSERT INTO outbox(id,payload,created,lane,attempts,available_at) VALUES('a','sensitive-marker',?1-1800,'ordinary',2,?1+3600),('b','SYNTHETIC-PRIVATE-DATA',?1-60,'lifecycle',0,0)", now); err != nil {
		t.Fatal(err)
	}
	if _, err := q.DB.Exec("UPDATE outbox_recovery SET capacity_refusals=4,live_response_unavailable=5 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup")
	if err := privatefile.Mkdir(backup); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(backup, "sensitive-marker.db"), []byte("abc")); err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, root)
	report := storageJSON(t, true, "--site", root, "--backup-dir", backup)
	var bytes int64
	for _, f := range before {
		bytes += f.Size
	}
	if report.Total.Files != len(before)+1 || report.Total.Bytes != bytes+3 || report.Copies.Bytes != 3 || report.Total.Allocated <= 0 || report.Total.Allocated != report.Live.Allocated+report.Other.Allocated+report.Copies.Allocated || report.Free["state"] == nil || report.Free["backup"] == nil {
		t.Fatalf("invalid size accounting: %+v", report)
	}
	control := storageDomain(t, report, "control")
	b := control.Statistics.Buckets["events"]
	if b.Count != 1 || b.Expired == nil || *b.Expired != 1 || b.Capacity == nil || *b.Capacity != int64(cfg.MaxEvents) || control.Statistics.Buckets["nodes"].Count != 1 {
		t.Fatalf("control: %+v", control.Statistics)
	}
	queue := storageDomain(t, report, "ssh_outbox")
	ordinary, life := queue.Statistics.Buckets["ordinary"], queue.Statistics.Buckets["lifecycle"]
	counters := queue.Statistics.Counters
	if queue.Role != "terminal" || queue.WAL == 0 || queue.SHM == 0 || ordinary.Count != 1 || life.Count != 1 || ordinary.Remaining == nil || *ordinary.Remaining != int64(node.SpoolLimit-1) || ordinary.OldestAge == nil || *ordinary.OldestAge < 1800 || life.OldestAge == nil || *life.OldestAge < 60 || counters["capacity_refusals"] != 4 || counters["live_response_unavailable"] != 5 || counters["ordinary_deferred"] != 1 || counters["ordinary_retry_attempts"] != 2 {
		t.Fatalf("queue: %+v", queue.Statistics)
	}
	if storageDomain(t, report, "service_accounts").Statistics.Counters["expired"] != 1 {
		t.Fatal("account expiry missing")
	}
	partial := storageJSON(t, false, "--site", root, "--max-snapshot-mib", "0")
	skipped := storageDomain(t, partial, "ssh_outbox")
	if skipped.Status != "snapshot_limit" || skipped.Statistics != nil || skipped.Bytes != queue.Bytes {
		t.Fatal("unmeasured queue misreported")
	}
	after := storageFiles(t, root)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("storage report changed a database, sidecar, secret or registry file")
	}
}

func TestStorageStatePrivatePathsAndUnknownLimits(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	if err := privatefile.Mkdir(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "outbox.db")
	q, err := delivery.OpenOutbox(t.Context(), path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_SPOOL_LIMIT", "555")
	report := storageJSON(t, true, "--state-dir", root)
	bucket := storageDomain(t, report, "http_outbox").Statistics.Buckets["ordinary"]
	if report.Settings != "unknown" || bucket.Capacity != nil || bucket.Remaining != nil || bucket.OldestAge != nil || len(report.Warnings) == 0 {
		t.Fatal("invented deployment settings")
	}
	profile := filepath.Join(t.TempDir(), "config")
	if err := privatefile.Mkdir(profile); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(profile, ".env"), []byte("TRAP_SPOOL_LIMIT=345\n")); err != nil {
		t.Fatal(err)
	}
	report = storageJSON(t, true, "--state-dir", root, "--config-dir", profile)
	bucket = storageDomain(t, report, "http_outbox").Statistics.Buckets["ordinary"]
	if bucket.Capacity == nil || *bucket.Capacity != 345 {
		t.Fatal("explicit deployment profile ignored")
	}
	if err := privatefile.WriteExclusive(path+"-journal", []byte("sensitive-marker")); err != nil {
		t.Fatal(err)
	}
	incomplete := storageJSON(t, false, "--state-dir", root)
	if d := storageDomain(t, incomplete, "http_outbox"); d.Statistics != nil || d.Status != "unclean_sidecars" || d.Journal == 0 {
		t.Fatal("rollback journal should suppress statistics")
	}
	var out bytes.Buffer
	for _, args := range [][]string{{"report"}, {"report", "--site", root, "--state-dir", root}, {"report", "--state-dir", root, "--backup-dir", root}, {"report", "--state-dir", root, "--max-snapshot-mib", "8193"}, {"report", "--state-dir", root, "--replica", path}} {
		if err := runStorage(t.Context(), args, &out, io.Discard); err == nil || out.Len() != 0 || strings.Contains(err.Error(), root) {
			t.Fatal("invalid options accepted or leaked path")
		}
	}
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(runStorage(cancelCtx, []string{"report", "--state-dir", root}, &out, io.Discard), context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	if err := os.Link(path, filepath.Join(root, "sensitive-marker")); err != nil {
		t.Skip("filesystem does not support hard links")
	}
	if err := runStorage(t.Context(), []string{"report", "--state-dir", root}, &out, io.Discard); !errors.Is(err, storage.ErrUnsafe) || out.Len() != 0 {
		t.Fatal("hard link alias accepted")
	}
}
