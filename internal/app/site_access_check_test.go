package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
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
)

func TestSiteAccessCheckRecoveredSite(t *testing.T) {
	ctx := t.Context()
	root, site := testLocalSite(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	folder := siteSnapshotFolder(t)
	archive := filepath.Join(folder, "recovery.tar.age")
	key := filepath.Join(siteSnapshotFolder(t), "restore.key")
	dest := filepath.Join(folder, "isolated")
	reg := serviceaccount.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	ops := operator.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	for _, id := range []string{"private-operator", "private-reviewer"} {
		if _, err := ops.Apply(ctx, operator.Mutation{Action: "create", ID: id, Role: operator.Evidence, Lifetime: time.Hour, Output: filepath.Join(folder, id+".token"), Password: []byte("opaque-synthetic-passphrase")}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.Issue("private-service", serviceaccount.Monitor, filepath.Join(folder, "monitor.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	runSnapshotTest(t, true, "keygen", "--key", key)
	made := runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", dest, "--accept-identity-rollback")
	base := []string{"site-access-check", "--current", root, "--restored", dest, "--archive", archive, "--key", key, "--json"}
	check := func(args []string, want error, status, reason string) accessReport {
		t.Helper()
		before, other := storageFiles(t, root), storageFiles(t, folder)
		var out, diag bytes.Buffer
		err := Run(ctx, args, &out, &diag)
		var report accessReport
		if json.Unmarshal(out.Bytes(), &report) != nil || !errors.Is(err, want) || report.Status != status || report.Reason != reason || len(report.Groups) != 5 {
			t.Fatal("unexpected gate", err, report.Status, report.Reason, reason)
		}
		if !maps.Equal(before, storageFiles(t, root)) || !maps.Equal(other, storageFiles(t, folder)) {
			t.Fatal("read-only check changed files")
		}
		var labels bytes.Buffer
		if err := report.write(&labels); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{root, folder, site.NodeID, hub.AdminToken, hub.ApproverToken, hub.AuditKey, "private-operator", "private-reviewer", "private-service", "opaque-synthetic", "op1.", "sa1.", "私密备份", "isolated"} {
			if strings.Contains(out.String()+labels.String()+diag.String(), secret) {
				t.Fatal("sensitive output")
			}
		}
		if status == "unknown" && reason != "registry_invalid" {
			for _, g := range report.Groups {
				if g.Status != "unknown" || g.Differences != nil || g.Current != nil || g.Restored != nil {
					t.Fatal("unverified input presented as data")
				}
			}
		}
		return report
	}
	strict := append(slices.Clone(base), "--strict")
	first := check(strict, nil, "matched", "")
	if first.BackupAt == nil || !first.BackupAt.Equal(made.Created) || first.Groups["operators"].Current == nil || *first.Groups["operators"].Current != 2 || *first.Groups["nodes"].Current != 1 {
		t.Fatal("incorrect baseline")
	}
	for _, g := range first.Groups {
		if g.Status != "matched" || len(g.Differences) != 0 {
			t.Fatal("incorrect match")
		}
	}

	with := func(i int, name string) []string { args := slices.Clone(base); args[i] = name; return args }
	check(with(2, dest), errAccessUnknown, "unknown", "restored_path")
	swapped := with(2, dest)
	swapped[4] = root
	check(swapped, errAccessUnknown, "unknown", "restore_mismatch")
	check(with(2, filepath.Join(folder, "missing")), errAccessUnknown, "unknown", "current_path")
	otherRoot, _ := testLocalSite(t)
	check(with(2, otherRoot), errAccessUnknown, "unknown", "site_mismatch")
	release, err := lockSiteManifest(dest, false)
	if err != nil {
		t.Fatal(err)
	}
	check(base, errAccessUnknown, "unknown", "offline_required")
	release()
	listener, err := net.Listen("tcp4", site.address("control"))
	if err != nil {
		t.Fatal(err)
	}
	check(base, errAccessUnknown, "unknown", "offline_required")
	listener.Close()
	wrong := filepath.Join(folder, "wrong.key")
	runSnapshotTest(t, true, "keygen", "--key", wrong)
	check(with(8, wrong), errAccessUnknown, "unknown", "archive_invalid")

	// These changes happen only on the original synthetic site, after backup.
	if _, err := ops.Apply(ctx, operator.Mutation{Action: "role", ID: "private-operator", Revision: 1, Role: operator.Analyst}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Apply(ctx, operator.Mutation{Action: "revoke", ID: "private-operator", Revision: 2}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Apply(ctx, operator.Mutation{Action: "suspend", ID: "private-reviewer", Revision: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Revoke("private-service", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Issue("private-replacement", serviceaccount.SIEM, filepath.Join(folder, "replacement.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, filepath.Join(hub.StateDir, "control.db"), hub.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := nodes.New(db, hub.MaxNodes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.RotateEvidenceKey(ctx, site.NodeID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Credential(ctx, site.NodeID, 2, false); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(hub.StateDir, ".env")
	cfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg = bytes.Replace(cfg, []byte(hub.AdminToken), []byte(rand.Text()+rand.Text()), 1)
	cfg = append(cfg, []byte("TRAP_REQUIRE_EVIDENCE_APPROVAL=true\n")...)
	if err := os.WriteFile(cfgPath, cfg, 0600); err != nil {
		t.Fatal(err)
	}
	r := check(strict, errAccessChanged, "changed", "")
	for name, counts := range map[string]map[string]int{
		"operators": {"inactive_to_active": 2, "suspension_undone": 1, "revocation_undone": 1, "role_changed": 1, "revision_changed": 2},
		"services":  {"revocation_undone": 1, "inactive_to_active": 1, "current_only": 1},
		"nodes":     {"revocation_undone": 1, "credential_changed": 1, "evidence_key_changed": 1, "current_node_mismatch": 1},
		"control":   {"approval_weakened": 1, "admin_changed": 1},
		"policies":  {"node_evidence_key_history_changed": 1},
	} {
		group := r.Groups[name]
		for code, n := range counts {
			if group.Status != "changed" || group.Differences[code] != n {
				t.Fatal("missing difference", name, code, group.Differences)
			}
		}
	}
	check(base, nil, "changed", "")
	marker := filepath.Join(hub.StateDir, "service-accounts", "account-private-service.json.revoked")
	if err := os.WriteFile(marker, []byte("synthetic damaged marker"), 0600); err != nil {
		t.Fatal(err)
	}
	incomplete := check(base, errAccessUnknown, "unknown", "registry_invalid")
	if incomplete.Groups["services"].Status != "unknown" || incomplete.Groups["services"].Current != nil || incomplete.Groups["operators"].Status != "changed" {
		t.Fatal("invalid category counted as safe or masked a known difference")
	}

	// A changed, individually valid restored registration no longer matches
	// the independently re-opened archive and cannot be used as that point.
	changed := serviceaccount.Registry{StateDir: filepath.Join(dest, "control"), AuditKey: hub.AuditKey}
	if _, err := changed.Revoke("private-service", time.Now()); err != nil {
		t.Fatal(err)
	}
	check(strict, errAccessUnknown, "unknown", "restore_mismatch")
	if err := privatefile.WriteExclusive(filepath.Join(dest, "control", "control.db-wal"), []byte("synthetic")); err != nil {
		t.Fatal(err)
	}
	check(base, errAccessUnknown, "unknown", "restored_invalid")
}

func TestSiteAccessCheckInputAndDifferences(t *testing.T) {
	args := []string{"site-access-check", "--current", "never", "--restored", "absent", "--archive", "never.tar.age", "--key", "sample.key"}
	for _, bad := range [][]string{args[:len(args)-2], append(slices.Clone(args), "--current", "extra"), append(slices.Clone(args), "--strict=false"), append(slices.Clone(args), "--raw", "secret")} {
		var out bytes.Buffer
		if err := Run(t.Context(), bad, &out, &out); !errors.Is(err, errAccessArgs) || out.Len() != 0 {
			t.Fatal("unexpected argument handling")
		}
	}
	g := compareAccessIDs(accessIdentities{"one": {status: "active"}}, accessIdentities{"two": {status: "active"}})
	if g.Status != "changed" || g.Differences["active_without_reference"] != 1 || g.Differences["current_only"] != 1 {
		t.Fatal("dropped replacement")
	}
	diff := compareAccessIDs(accessIdentities{"one": {status: "active", login: "oidc", expires: 10}}, accessIdentities{"one": {status: "active", expires: 5}})
	if diff.Differences["login_changed"] != 1 || diff.Differences["validity_changed"] != 1 {
		t.Fatal("lost login difference")
	}
	if err := Run(t.Context(), []string{"site-access-check", "--help"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestSiteAccessCheckRefusesUnexpectedOperatorWAL(t *testing.T) {
	ctx := t.Context()
	root, site := testLocalSite(t)
	dir := siteSnapshotFolder(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	ops := operator.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	if _, err := ops.Apply(ctx, operator.Mutation{Action: "create", ID: "synthetic", Role: operator.Analyst, Lifetime: time.Hour, Output: filepath.Join(dir, "user.token"), Password: []byte("opaque-synthetic-passphrase")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(hub.StateDir, "operators.db")
	db, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	db[18], db[19] = 2, 2
	if err := os.WriteFile(path, db, 0600); err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, root)
	for _, current := range []bool{true, false} {
		if _, err := loadAccessSite(ctx, root, current); err == nil {
			t.Fatal("unexpected WAL-mode registry accepted")
		}
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("operator sidecars created")
	}
}
