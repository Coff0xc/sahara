package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

func controlSnapshotCLI(t *testing.T, s controlRetention, want error, args ...string) controlSnapshotReport {
	t.Helper()
	var out, diag bytes.Buffer
	before := storageFiles(t, s.root)
	err := Run(t.Context(), append([]string{"control-snapshot"}, args...), &out, &diag)
	if !errors.Is(err, want) || err != nil && out.Len() != 0 {
		t.Fatalf("control snapshot %s expected %v got %v", args[0], want, err)
	}
	if !maps.Equal(before, storageFiles(t, s.root)) {
		t.Fatal("source changed")
	}
	text := out.String() + diag.String() + fmt.Sprint(err)
	for _, sensitive := range []string{"private-person", "private-service", "offline-1", "offline-2", "私密备份", "retention-marker", "site.example.invalid", s.cfg.AdminToken, s.cfg.AuditKey, strings.TrimSpace(string(updateRead(t, s.keyFile)))} {
		if sensitive != "" && strings.Contains(text, sensitive) {
			t.Fatal("private backup data disclosed")
		}
	}
	var r controlSnapshotReport
	if err == nil && (json.Unmarshal(out.Bytes(), &r) != nil || r.Approved || r.Started || !r.ExternalReview || r.Schema != store.SchemaVersion) {
		t.Fatal("unexpected success report")
	}
	if errors.Is(err, errBaselineChanged) && (json.Unmarshal(diag.Bytes(), &r) != nil || r.Status != "changed" || r.Approved || r.Started || len(r.Differences) == 0) {
		t.Fatal("authorization difference not diagnosed")
	}
	return r
}

func controlSnapCreate(o controlRetention, args ...string) []string {
	return append([]string{"create", "--state-dir", o.root, "--key", o.keyFile, "--output", o.archive}, args...)
}

func controlSnapCheck(o controlRetention, pin string, args ...string) []string {
	return append([]string{"verify", "--input", o.archive, "--key", o.keyFile, "--archive-sha256", pin}, args...)
}

func controlSnapRestore(o controlRetention, pin string, f *baselineFixture, target string) []string {
	return []string{"restore", "--input", o.archive, "--key", o.keyFile, "--archive-sha256", pin, "--restore-to", target,
		"--baseline", f.file, "--trust", f.trust, "--trust-sha256", f.pin, "--latest-sequence", "7", "--baseline-sha256", f.receipt, "--accept-identity-rollback"}
}

func TestControlSnapshotLifecycle(t *testing.T) {
	s := standaloneRetentionFixture(t)
	ctx := t.Context()
	hub, err := store.Open(ctx, filepath.Join(s.root, "control.db"), s.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := nodes.New(hub, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"offline-1", "offline-2"} {
		if _, err := reg.Create(ctx, nodes.CreateInput{ID: name, Label: name, ControlURL: "https://site.example.invalid"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.RotateEvidenceKey(ctx, "offline-2", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Credential(ctx, "offline-2", 2, false); err != nil {
		t.Fatal(err)
	}
	if err := hub.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectUpgradeControl(ctx, filepath.Join(s.root, "control.db"), s.cfg.AuditKey, store.SchemaVersion); !errors.Is(err, errControlUpgradeReconcile) {
		t.Fatal("upgraded copy must still reject preexisting approvals")
	}
	ops := operator.Registry{StateDir: s.root, AuditKey: s.cfg.AuditKey}
	_, err = ops.Apply(ctx, operator.Mutation{Action: "create", ID: "private-person", Password: []byte("private-person-test-only"), Role: operator.Analyst, Lifetime: time.Hour, Output: filepath.Join(siteSnapshotFolder(t), "user.token")}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	svc := serviceaccount.Registry{StateDir: s.root, AuditKey: s.cfg.AuditKey}
	for _, name := range []string{"private-service", "private-service-2"} {
		if _, err := svc.Issue(name, serviceaccount.Monitor, filepath.Join(siteSnapshotFolder(t), "monitor.token"), time.Hour, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Revoke("private-service-2", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(s.root, "control-backup-rehearsal.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_AUDIT_KEY", "synthetic-ambient-must-be-ignored")
	f := newBaseline(t)
	f.check(nil, "capture", "--state-dir", s.root)
	preview := controlSnapshotCLI(t, s, nil, controlSnapCreate(s)...)
	if preview.Status != "preview" || preview.Created != nil || preview.ArchiveVerified || preview.ArchiveDigest != "" || preview.Counts == nil || preview.Counts.Nodes != 2 || preview.Counts.RevokedNodes != 1 || preview.Counts.Operators != 1 || preview.Counts.RevokedServices != 1 || preview.Files != 6 {
		t.Fatalf("bad preview %+v", preview)
	}
	if _, err := os.Lstat(s.archive); !os.IsNotExist(err) {
		t.Fatal("preview wrote archive")
	}
	created := controlSnapshotCLI(t, s, nil, controlSnapCreate(s, "--apply")...)
	raw := updateRead(t, s.archive)
	if created.Status != "created" || !created.ArchiveVerified || created.ArchiveDigest != updates.Digest(raw) || bytes.Contains(raw, []byte(s.cfg.AuditKey)) || !bytes.HasPrefix(raw, []byte("age-encryption.org/v1")) {
		t.Fatal("bad encrypted archive")
	}
	pin := created.ArchiveDigest
	controlSnapshotCLI(t, s, errSnapshotPath, controlSnapCreate(s, "--apply")...)
	check := controlSnapshotCLI(t, s, nil, controlSnapCheck(s, pin)...)
	if check.Status != "archive_only" || !check.ArchiveVerified || check.ArchiveDigest != pin || check.Coverage != nil || check.Counts != nil || !check.OperatorDB || !check.Services || check.Files != created.Files || check.Bytes != created.Bytes {
		t.Fatal("bad archive-only check")
	}
	work := filepath.Join(siteSnapshotFolder(t), "deep")
	deep := controlSnapshotCLI(t, s, nil, controlSnapCheck(s, pin, "--inspect-at", work)...)
	if deep.Status != "inspected_without_authorization" || deep.Coverage == nil || deep.Coverage.RetainedEvents != 2 || deep.Counts == nil || *deep.Counts != *created.Counts || len(storageFiles(t, work)) > 0 {
		t.Fatal("invalid deep inspection")
	}
	target := filepath.Join(siteSnapshotFolder(t), "restored")
	restore := controlSnapRestore(s, pin, f, target)
	controlSnapshotCLI(t, s, errControlSnapshotArgs, restore[:len(restore)-1]...)
	stale := slices.Clone(restore)
	stale[slices.Index(stale, "--latest-sequence")+1] = "8"
	controlSnapshotCLI(t, s, errBaselineReceipt, stale...)
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("invalid witness created a directory")
	}
	r := controlSnapshotCLI(t, s, nil, restore...)
	if r.Status != "restored_isolated" || r.ArchiveDigest != pin || !r.StreamRenewed || r.Matched < 1 || r.At == nil || r.Sequence != 7 || r.Counts == nil || *r.Counts != *created.Counts || r.Coverage == nil || *r.Coverage != *deep.Coverage {
		t.Fatal("bad restored result")
	}
	f.check(nil, "verify", "--state-dir", target, "--expect-renewed-stream")
	if _, err := os.Lstat(filepath.Join(target, "control-backup-rehearsal.json")); !os.IsNotExist(err) {
		t.Fatal("restored stale health marker")
	}
	saved := storageFiles(t, target)
	if len(saved) != r.Files {
		t.Fatal("missing restored files")
	}
	controlSnapshotCLI(t, s, errSnapshotPath, restore...)
	if !maps.Equal(saved, storageFiles(t, target)) {
		t.Fatal("replaced existing output")
	}
	if _, err := svc.Revoke("private-service", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.file = filepath.Join(siteSnapshotFolder(t), "later.baseline.json")
	f.check(nil, "capture", "--state-dir", s.root)
	blocked := filepath.Join(siteSnapshotFolder(t), "blocked")
	changed := controlSnapshotCLI(t, s, errBaselineChanged, controlSnapRestore(s, pin, f, blocked)...)
	if !slices.Contains(changed.Differences, "service_revocations_decreased") || len(storageFiles(t, blocked)) != 0 {
		t.Fatal("restored superseded authorization")
	}
	if !bytes.Equal(raw, updateRead(t, s.archive)) {
		t.Fatal("archive changed")
	}
}
