package app

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

func TestOfflineUpdateInstall(t *testing.T) {
	if testing.Short() {
		t.Skip("build synthetic stable candidates and decrypt test archives offline")
	}
	f := newUpdateFixture(t)
	f.build(t)
	first := f.prepare(t, 10, "7.0.0")
	f.run(t, "stage", nil)
	site, info := testLocalSite(t)
	hub, err := info.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(siteSnapshotFolder(t), "site.key")
	archive := filepath.Join(siteSnapshotFolder(t), "site.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", site, "--key", key, "--output", archive)
	initial, err := inventorySite(t.Context(), site)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(siteSnapshotFolder(t), "私有 programs")
	head := "new"
	program := f.hashes[f.programs[runtime.GOOS+"/"+runtime.GOARCH]]
	manager := loginManager{kind: loginWindows, read: func(string) (loginEntry, error) { return loginEntry{}, nil }, change: func(string, loginEntry, loginEntry) error {
		t.Fatal("update must never touch the login manager")
		return nil
	}}
	run := func(op string, seq int, commit bool, want error, extra ...string) installReport {
		t.Helper()
		args := []string{op, "--site", site, "--root", root, "--cache", f.cache, "--trust", f.trust, "--trust-sha256", f.pin, "--head", head}
		if op != "installed" {
			args = append(args, "--sequence", fmt.Sprint(seq), "--program-sha256", program, "--snapshot", archive, "--key", key)
		}
		if commit {
			args = append(args, "--confirm")
		}
		args = append(args, extra...)
		var out, diag bytes.Buffer
		err := runUpdateInstall(t.Context(), args, &out, &diag, manager)
		if !errors.Is(err, want) || err != nil && out.Len() != 0 {
			t.Fatalf("%s %d commit=%t: got %v, want %v", op, seq, commit, err, want)
		}
		for _, secret := range []string{root, site, f.cache, f.trust, key, archive, "私密备份", "本机 #1", hub.AuditKey, hub.AdminToken, hub.ApproverToken, strings.TrimSpace(string(updateRead(t, key)))} {
			if secret != "" && strings.Contains(out.String()+diag.String()+fmt.Sprint(err), secret) {
				t.Fatalf("%s leaked private site details", op)
			}
		}
		var report installReport
		if err == nil {
			if json.Unmarshal(out.Bytes(), &report) != nil || report.Changed != commit || report.Action != op || !commit && report.Head != head {
				t.Fatalf("%s invalid report: %s", op, out.String())
			}
			if commit {
				if !proofDigest(report.Head) || report.Head == head || !report.Installed || !proofDigest(report.Snapshot) || report.Program == nil || report.Program.SHA256 != program {
					t.Fatalf("missing commit receipt: %s", out.String())
				}
				head = report.Head
			}
		}
		return report
	}
	// A receipt may have committed even when stdout returned a real I/O error.
	// The independently retained previous head and approved material digests
	// recover only that exact final successor, without changing files.
	reconcile := func(prior, action string, sequence int, snapshot string, want error, extra ...string) installReport {
		t.Helper()
		args := []string{"update", "reconcile", "--site", site, "--root", root, "--cache", f.cache, "--trust", f.trust, "--trust-sha256", f.pin, "--head", prior, "--action", action, "--sequence", fmt.Sprint(sequence), "--program-sha256", program, "--snapshot-sha256", snapshot}
		args = append(args, extra...)
		var out, diag bytes.Buffer
		err := Run(t.Context(), args, &out, &diag)
		if !errors.Is(err, want) || err != nil && out.Len() != 0 {
			t.Fatalf("reconcile %s %d: got %v, want %v", action, sequence, err, want)
		}
		var report installReport
		if err == nil && (json.Unmarshal(out.Bytes(), &report) != nil || report.Changed || report.Action != "reconcile" || report.ReconciledAction != action || report.Target != uint64(sequence) || report.Snapshot != snapshot || !proofDigest(report.Head) || report.Head == prior || report.Program == nil || report.Program.SHA256 != program) {
			t.Fatal("reconciliation did not return the exact verified receipt")
		}
		return report
	}
	snapshotDigest, err := retentionDigest(t.Context(), archive)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("preflight paths approvals locks and backup", func(t *testing.T) {
		oldProgram := filepath.Join(siteSnapshotFolder(t), "user-program")
		updateWrite(t, oldProgram, []byte("original"))
		run("install", 10, true, errInstallRoot, "--root", oldProgram)
		if string(updateRead(t, oldProgram)) != "original" {
			t.Fatal("existing program changed")
		}
		for _, target := range []string{siteSnapshotFolder(t), filepath.Join(site, "nested"), filepath.Join(f.cache, "nested"), filepath.Join(site, "control", "nested")} {
			run("install", 10, true, errInstallRoot, "--root", target)
		}
		run("install", 0, true, errInstallUsage)
		run("install", 10, true, errInstallUsage, "--head", "")
		run("activate", 10, true, errInstallUsage)
		run("install", 10, true, updates.ErrTrust, "--trust-sha256", strings.Repeat("1", 64))
		run("install", 10, true, errInstallChoice, "--program-sha256", strings.Repeat("2", 64))
		run("install", 9, true, updates.ErrReplay)
		release, err := lockSupervisor(site, true)
		if err != nil {
			t.Fatal(err)
		}
		run("install", 10, true, errSiteBusy)
		release()
		release, err = lockSiteManifest(site, false)
		if err != nil {
			t.Fatal(err)
		}
		run("install", 10, true, errSiteBusy)
		release()
		release, err = reserveSite(info)
		if err != nil {
			t.Fatal(err)
		}
		run("install", 10, true, errSiteBusy)
		release()
		absent := manager.read
		manager.read = func(string) (loginEntry, error) { return loginEntry{body: "other", linked: true}, nil }
		run("install", 10, true, errInstallLogin)
		manager.read = func(string) (loginEntry, error) { return loginEntry{}, errLoginScope }
		run("install", 10, true, errInstallLogin)
		manager.read = absent
		wrong := filepath.Join(siteSnapshotFolder(t), "wrong.key")
		runSnapshotTest(t, true, "keygen", "--key", wrong)
		run("install", 10, true, errInstallSnapshot, "--key", wrong)
		other, _ := testLocalSite(t)
		run("install", 10, true, errInstallSnapshot, "--site", other)
		preview := run("install", 10, false, nil)
		if preview.Installed || preview.Selected != 0 || preview.Target != 10 || preview.Version != first.Version {
			t.Fatal("preview claimed a version had been installed")
		}
		if _, err := os.Lstat(root); !os.IsNotExist(err) {
			t.Fatal("preview or rejected update created a directory")
		}
	})
	if t.Failed() {
		return
	}
	prepared := run("install", 10, true, nil)
	if prepared.Selected != 0 || prepared.Pending != 10 || prepared.SelectedProgram != "" || prepared.Changes != 1 {
		t.Fatalf("unexpected prepared state: %+v", prepared)
	}
	if recovered := reconcile("new", "install", 10, snapshotDigest, nil); recovered.Head != prepared.Head || recovered.Pending != 10 || recovered.Changes != 1 {
		t.Fatal("first receipt did not reconcile to its actual durable state")
	}
	reconcile("new", "install", 10, strings.Repeat("3", 64), errInstallReconcile)
	reconcile("new", "install", 10, snapshotDigest, errInstallReconcile, "--program-sha256", strings.Repeat("2", 64))
	reconcile("new", "install", 11, snapshotDigest, errInstallReconcile)
	run("install", 10, true, errInstallRoot, "--head", "new")
	run("install", 10, true, updates.ErrReplay)
	run("rollback", 10, true, errInstallChoice)
	cached := filepath.Join(candidateDir(f.cache, 10), stagedName)
	goodCache := updateRead(t, cached)
	updateWrite(t, cached, []byte("unexpected cache content"))
	run("activate", 10, true, updates.ErrRelease)
	updateWrite(t, cached, goodCache)
	preview := run("activate", 10, false, nil)
	if preview.Selected != 0 || preview.SelectedProgram != "" {
		t.Fatal("preview changed selection")
	}
	active := run("activate", 10, true, nil)
	if active.Selected != 10 || active.Pending != 0 || active.Previous != 0 || !active.CurrentPolicy || active.SelectedDigest != program || active.SelectedProgram != filepath.ToSlash(installProgram(10)) {
		t.Fatalf("bad selection: %+v", active)
	}
	if recovered := reconcile(prepared.Head, "activate", 10, snapshotDigest, nil); recovered.Head != active.Head || recovered.Selected != 10 || recovered.Changes != 2 {
		t.Fatal("activation reconciliation did not match selected release")
	}
	reconcile(prepared.Head, "rollback", 10, snapshotDigest, errInstallReconcile)
	reconcile("new", "install", 10, snapshotDigest, errInstallReconcile)
	reconcile(active.Head, "activate", 10, snapshotDigest, errInstallReconcile)
	run("installed", 0, false, errInstallJournal, "--head", prepared.Head)
	run("activate", 10, true, errInstallChoice)
	run("rollback", 10, true, errInstallChoice)
	t.Run("receipt and binary validation", func(t *testing.T) {
		name := filepath.Join(root, installReceiptName(2))
		raw := updateRead(t, name)
		changed := bytes.Replace(raw, []byte("activate"), []byte("rollback"), 1)
		updateWrite(t, name, changed)
		run("installed", 0, false, errInstallJournal)
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		run("installed", 0, false, errInstallJournal)
		updateWrite(t, name, raw)
		extra := filepath.Join(root, "extra")
		updateWrite(t, extra, []byte("ignored?"))
		run("installed", 0, false, errInstallJournal)
		if err := os.Remove(extra); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(root, installProgram(10))
		original := updateRead(t, file)
		rewrite := func(data []byte) {
			updateWrite(t, file, data)
			if runtime.GOOS != "windows" && os.Chmod(file, 0700) != nil {
				t.Fatal("chmod")
			}
		}
		bad := bytes.Clone(original)
		bad[len(bad)-1] ^= 1
		rewrite(bad)
		run("installed", 0, false, updates.ErrRelease)
		rewrite(original)
		if runtime.GOOS != "windows" {
			if os.Chmod(file, 0600) != nil {
				t.Fatal("chmod")
			}
			run("installed", 0, false, errInstallJournal)
			rewrite(original)
		}
		link := filepath.Join(siteSnapshotFolder(t), "extra.bin")
		if os.Link(file, link) == nil {
			run("installed", 0, false, updates.ErrRelease)
			if os.Remove(link) != nil {
				t.Fatal("remove synthetic link")
			}
		}
		other, _ := testLocalSite(t)
		run("installed", 0, false, errInstallJournal, "--site", other)
		run("installed", 0, false, nil)
	})
	if t.Failed() {
		return
	}
	f.prepare(t, 20, "7.1.0")
	f.run(t, "stage", nil)
	stage := run("install", 20, true, nil)
	if stage.Selected != 10 || stage.Pending != 20 || stage.Highest != 20 {
		t.Fatalf("staging affected live selection: %+v", stage)
	}
	run("rollback", 10, true, errInstallChoice)
	next := run("activate", 20, true, nil)
	if next.Previous != 10 || next.Selected != 20 || next.Changes != 4 {
		t.Fatalf("bad predecessor: %+v", next)
	}
	previous := run("rollback", 10, false, nil)
	if previous.Selected != 20 || previous.Previous != 10 {
		t.Fatal("rollback preview changed selection")
	}
	run("rollback", 20, true, errInstallChoice)
	run("rollback", 10, true, errInstallChoice, "--program-sha256", strings.Repeat("a", 64))
	rolled := run("rollback", 10, true, nil)
	if rolled.Selected != 10 || rolled.Previous != 0 || rolled.Highest != 20 || rolled.Changes != 5 {
		t.Fatalf("bad rollback: %+v", rolled)
	}
	if recovered := reconcile(next.Head, "rollback", 10, snapshotDigest, nil); recovered.Head != rolled.Head || recovered.Selected != 10 || recovered.Previous != 0 {
		t.Fatal("rollback reconciliation did not match selected version")
	}
	run("rollback", 20, true, errInstallChoice)
	run("activate", 20, true, errInstallChoice)
	run("install", 20, true, updates.ErrReplay)
	for _, n := range []uint64{10, 20} {
		if actual := updates.Digest(updateRead(t, filepath.Join(root, installProgram(n)))); actual != program {
			t.Fatal("released binary overwritten")
		}
	}
	f.rotate(t, 30)
	expired := run("installed", 0, false, nil)
	if expired.CurrentPolicy || expired.SelectedProgram != "" || expired.Selected != 10 {
		t.Fatal("rotated signer still offered a program")
	}
	f.prepare(t, 30, "7.2.0")
	f.run(t, "stage", nil)
	run("install", 30, true, nil)
	f.prepare(t, 40, "7.3.0")
	f.run(t, "stage", nil)
	run("activate", 30, true, errInstallChoice)
	run("install", 40, true, nil)
	current := run("activate", 40, true, nil)
	if !current.CurrentPolicy || current.Previous != 10 || current.Selected != 40 || current.Highest != 40 {
		t.Fatalf("bad rotated selection: %+v", current)
	}
	run("rollback", 30, true, errInstallChoice)
	run("rollback", 10, true, updates.ErrPolicy)
	// Exercise the real production commit point with stdout disconnected.
	f.prepare(t, 50, "7.4.0")
	f.run(t, "stage", nil)
	beforeLoss := head
	lost := []string{"install", "--site", site, "--root", root, "--cache", f.cache, "--trust", f.trust, "--trust-sha256", f.pin, "--head", beforeLoss, "--sequence", "50", "--program-sha256", program, "--snapshot", archive, "--key", key, "--confirm"}
	if err := runUpdateInstall(t.Context(), lost, lostResult{}, io.Discard, manager); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected disconnected output after a real durable install: %v", err)
	}
	run("installed", 0, false, errInstallJournal)
	recovered := reconcile(beforeLoss, "install", 50, snapshotDigest, nil)
	if recovered.Selected != 40 || recovered.Pending != 50 || recovered.Changes != current.Changes+1 {
		t.Fatalf("lost response did not recover the actual single receipt: %+v", recovered)
	}
	head = recovered.Head
	run("installed", 0, false, nil)
	repeated := reconcile(beforeLoss, "install", 50, snapshotDigest, nil)
	if repeated.Head != recovered.Head || repeated.Changes != recovered.Changes {
		t.Fatal("read-only reconciliation changed history")
	}
	after, err := inventorySite(t.Context(), site)
	if err != nil || !initial.unchanged(after) {
		t.Fatal("update changed site files")
	}
	if err := privatefile.CheckDirectory(root); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	err = Run(t.Context(), []string{"update", "installed", "--root", root, "--site", site, "--trust", f.trust, "--trust-sha256", f.pin, "--cache", f.cache, "--head", head}, &out, &diag)
	if err != nil || !strings.Contains(out.String(), "selected_program") {
		t.Fatalf("public installed CLI: %v", err)
	}
}

func TestOfflineUpdateInstalledPolicy(t *testing.T) {
	f := newUpdateFixture(t)
	trust, err := updates.ReadTrust(updateRead(t, f.trust), f.pin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	raw, err := x509.MarshalPKIXPublicKey(f.keys[0].Public())
	if err != nil {
		t.Fatal(err)
	}
	m := updates.Manifest{Sequence: 1, Key: updates.Digest(raw), Version: "7.0.0", Schema: store.SchemaVersion, Issued: now.Add(-time.Hour), Expires: now.Add(time.Hour)}
	if err := m.CheckInstalled(trust, store.SchemaVersion, now); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(m.Current(trust, m.Version, store.SchemaVersion, now), updates.ErrPolicy) ||
		!errors.Is(m.CheckInstalled(trust, store.SchemaVersion, m.Expires), updates.ErrPolicy) ||
		!errors.Is(m.CheckInstalled(trust, store.SchemaVersion, m.Issued.Add(-time.Second)), updates.ErrPolicy) ||
		!errors.Is(m.CheckInstalled(trust, store.SchemaVersion+1, now), updates.ErrPolicy) {
		t.Fatal("selection check weakened current-version, lifetime or schema gates")
	}
	var stdout, stderr bytes.Buffer
	for _, op := range []string{"install", "activate", "rollback", "installed"} {
		if err := Run(t.Context(), []string{"update", op}, &stdout, &stderr); !errors.Is(err, errInstallUsage) || stdout.Len() != 0 {
			t.Fatalf("%s missing arguments: %v", op, err)
		}
	}
}
