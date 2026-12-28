package app

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func siteSnapshotFolder(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "私密备份 #1")
	if err := privatefile.Mkdir(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func runSnapshotTest(t *testing.T, ok bool, args ...string) snapshotSummary {
	t.Helper()
	var out, diagnostic bytes.Buffer
	err := Run(t.Context(), append([]string{"site-snapshot"}, args...), &out, &diagnostic)
	if (err == nil) != ok || (!ok && out.Len() != 0) {
		t.Fatalf("unexpected %s result: %v (%s)", args[0], err, out.String())
	}
	messages := out.String() + diagnostic.String()
	if err != nil {
		messages += err.Error()
	}
	for _, secret := range []string{"offline-1", "private-operator", "private-service", "synthetic-hidden", "私密备份", t.Name()} {
		if strings.Contains(messages, secret) {
			t.Fatalf("snapshot leaked sensitive data")
		}
	}
	var r snapshotSummary
	if ok && args[0] != "keygen" {
		if json.Unmarshal(out.Bytes(), &r) != nil || r.Action != args[0] || r.Format != snapshotFormat || r.Files < 5 || r.Bytes <= 0 || r.Created.IsZero() {
			t.Fatal("invalid safe summary", out.String())
		}
	}
	return r
}

func TestSiteSnapshotEncryptedRecoveryAndIdentityRollback(t *testing.T) {
	root, site := testLocalSite(t)
	dst := siteSnapshotFolder(t)
	key := filepath.Join(siteSnapshotFolder(t), "site.key")
	archive := filepath.Join(dst, "site.tar.age")
	restore := filepath.Join(dst, "restored")
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	reg := serviceaccount.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	if _, err := reg.Issue("private-service", serviceaccount.Monitor, filepath.Join(dst, "integration.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Revoke("private-service", time.Now()); err != nil {
		t.Fatal(err)
	}
	ops := operator.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	if _, err := ops.Apply(t.Context(), operator.Mutation{Action: "create", ID: "private-operator", Role: operator.Analyst, Password: []byte("synthetic-hidden-password"), Lifetime: time.Hour, Output: filepath.Join(dst, "operator.token")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := backup.RecordRehearsal(cfg.StateDir, cfg.AuditKey, time.Now()); err != nil {
		t.Fatal(err)
	}
	for role, name := range map[string]string{"sensor": "outbox.db", "terminal": "terminal-outbox.db"} {
		cfg, err := site.roleConfig(root, role)
		if err != nil {
			t.Fatal(err)
		}
		q, err := delivery.OpenOutbox(t.Context(), filepath.Join(cfg.StateDir, name), cfg.SpoolLimit)
		if err != nil {
			t.Fatal(err)
		}
		if role == "sensor" {
			o := model.Observation{EventID: uuid.New(), SensorID: cfg.SensorID, SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Transport: "http", Target: "config", Method: "GET", Signals: []model.Signal{}}
			o.Evidence, err = evidence.Capture(cfg.EvidenceKey, "192.0.2.10", "http", "synthetic-hidden", "GET /", o.EventID, o.SensorID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := q.Put(t.Context(), o); err != nil {
				t.Fatal(err)
			}
		}
		if err := q.Close(); err != nil {
			t.Fatal(err)
		}
	}
	before := storageFiles(t, root)
	runSnapshotTest(t, false, "keygen", "--key", filepath.Join(dst, "wrong-extension"))
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, false, "create", "--site", root, "--key", key, "--output", filepath.Join(dst, "wrong-extension.tar"))
	runSnapshotTest(t, false, "keygen", "--key", key)
	create := []string{"create", "--site", root, "--key", key, "--output", archive}
	made := runSnapshotTest(t, true, create...)
	runSnapshotTest(t, false, create...)
	raw, err := os.ReadFile(archive)
	if err != nil || !bytes.HasPrefix(raw, []byte("age-encryption.org/v1\n")) || bytes.Contains(raw, []byte(cfg.AuditKey)) || bytes.Contains(raw, []byte("private-service")) || bytes.Contains(raw, []byte("control/control.db")) {
		t.Fatal("backup is not an encrypted age stream")
	}
	verified := runSnapshotTest(t, true, "verify", "--input", archive, "--key", key)
	restoreArgs := []string{"restore", "--input", archive, "--key", key, "--restore-to", restore}
	runSnapshotTest(t, false, restoreArgs...)
	restoreArgs = append(restoreArgs, "--accept-identity-rollback")
	installed := runSnapshotTest(t, true, restoreArgs...)
	if installed.Files != len(before) || installed.Bytes != made.Bytes || installed.Bytes != verified.Bytes || !installed.IdentityRollback || !installed.StreamRenewed || installed.Schema != store.SchemaVersion {
		t.Fatal("lost snapshot data")
	}
	runSnapshotTest(t, false, restoreArgs...)
	after := storageFiles(t, root)
	restored := storageFiles(t, restore)
	if len(after) != len(before) || len(restored) != len(before) {
		t.Fatal("source was modified or restored content incomplete")
	}
	for path, old := range before {
		rel, _ := filepath.Rel(root, path)
		if old != after[path] || (rel != filepath.Join("control", "control.db") && old.Hash != restored[filepath.Join(restore, rel)].Hash) {
			t.Fatalf("changed site data for %s", rel)
		}
	}
	testDoctor(t, restore, true)
	reg.StateDir = filepath.Join(restore, "control")
	accounts, err := reg.List(time.Now())
	if err != nil || len(accounts) != 1 || accounts[0].Status != "revoked" {
		t.Fatal("revocation marker was not preserved")
	}
	wrong := filepath.Join(dst, "different.key")
	runSnapshotTest(t, true, "keygen", "--key", wrong)
	runSnapshotTest(t, false, "verify", "--input", archive, "--key", wrong)
	for name, body := range map[string][]byte{"truncated": raw[:len(raw)-1], "trailing": append(bytes.Clone(raw), 1)} {
		damaged := filepath.Join(dst, name+".tar.age")
		if err := privatefile.WriteExclusive(damaged, body); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dst, name)
		runSnapshotTest(t, false, "restore", "--input", damaged, "--key", key, "--restore-to", target, "--accept-identity-rollback")
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatal("published unverified restore")
		}
	}
}

func TestSiteSnapshotExcludesActiveSites(t *testing.T) {
	root, site := testLocalSite(t)
	release, err := holdSiteAccess(root, "")
	if err != nil {
		t.Fatal(err)
	}
	another, err := holdSiteAccess("", filepath.Join(root, "control"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockSiteManifest(root, true); !errors.Is(err, errSiteBusy) {
		t.Fatal("snapshot did not exclude a running site")
	}
	release()
	if _, err := lockSiteManifest(root, true); !errors.Is(err, errSiteBusy) {
		t.Fatal("maintenance lock ignored")
	}
	another()
	release, err = lockSiteManifest(root, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holdSiteAccess(root, ""); !errors.Is(err, errSiteBusy) {
		t.Fatal("shared lock during snapshot")
	}
	if err := serveLocalRole(t.Context(), root, "sensor"); !errors.Is(err, errSiteBusy) {
		t.Fatal("service started under snapshot lock")
	}
	release()
	l, err := net.Listen("tcp4", site.address("terminal"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := createSiteSnapshot(t.Context(), root, filepath.Join(siteSnapshotFolder(t), "site.age"), "unused"); !errors.Is(err, errSiteBusy) {
		t.Fatal("busy terminal skipped", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runSiteSnapshot(ctx, []string{"keygen", "--key", "unused"}, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
}

func TestSiteSnapshotRejectsUnexpectedOrUnsafeData(t *testing.T) {
	for _, name := range []string{"credentials.token", "control/trials.db", "control/external-observations/unexpected.token", "control/external-observations/external-observations.db", "control/control.db-wal", "sensor/outbox.db-journal", "control/control.db-shm", "control/service-accounts/account-alone.json.revoked"} {
		t.Run(name, func(t *testing.T) {
			root, _ := testLocalSite(t)
			target := filepath.Join(root, name)
			if err := privatefile.MkdirAll(filepath.Dir(target)); err != nil {
				t.Fatal(err)
			}
			if err := privatefile.WriteExclusive(target, []byte("synthetic-hidden")); err != nil {
				t.Fatal(err)
			}
			if _, err := createSiteSnapshot(t.Context(), root, filepath.Join(siteSnapshotFolder(t), "backup.age"), "unused"); !errors.Is(err, errSnapshotScope) {
				t.Fatal("unsupported state accepted", err)
			}
		})
	}
	root, _ := testLocalSite(t)
	if err := os.Link(filepath.Join(root, "control", "control.db"), filepath.Join(root, "random")); err == nil {
		if _, err := inventorySite(t.Context(), root); !errors.Is(err, errSnapshotPath) {
			t.Fatal("hard link accepted")
		}
	}
}

func TestSiteSnapshotManifestValidation(t *testing.T) {
	for _, bad := range []string{"a/../../outside", "/abs", "control\\file", "C:/path", "COM1.pem", "path.", "a:b", "x//y", "a/./b", "foo/.."} {
		if safeSnapshotName(bad) {
			t.Fatal("unsafe path accepted", bad)
		}
	}
	cases := [][]siteEntry{
		{{Name: "../bad", Hash: strings.Repeat("0", 64)}},
		{{Name: "a", Size: 999999, Hash: strings.Repeat("0", 64)}},
		{{Name: "A", Hash: strings.Repeat("0", 64)}, {Name: "a", Hash: strings.Repeat("0", 64)}},
	}
	for _, files := range cases {
		var raw bytes.Buffer
		tw := tar.NewWriter(&raw)
		m, _ := json.Marshal(siteManifest{Format: snapshotFormat, Schema: store.SchemaVersion, Created: time.Now().UTC(), Files: files})
		if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Size: int64(len(m)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := readSnapshotManifest(tar.NewReader(&raw), 4096); !errors.Is(err, errSnapshotVerify) {
			t.Fatal("invalid manifest accepted")
		}
	}
}
