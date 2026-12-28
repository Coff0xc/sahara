package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/updates"
)

func TestControlUpgradeRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, sql, marker string
		want              error
	}{
		{"older", "PRAGMA user_version=21", "", errControlUpgradeLayout},
		{"current", "PRAGMA user_version=23", "", errControlUpgradeLayout},
		{"future", "PRAGMA user_version=24", "", errControlUpgradeLayout},
		{"paired", "INSERT INTO recovery_pair VALUES(1,'synthetic-pair',0)", "", errControlUpgradeScope},
		{"mixed tables", "CREATE TABLE investigation_case_assignments(id TEXT)", "", errControlUpgradeLayout},
		{"missing index", "DROP INDEX events_created", "", errControlUpgradeLayout},
		{"missing SIEM maintenance", "DROP TRIGGER siem_add_event", "", errControlUpgradeLayout},
		{"missing offset", "DELETE FROM siem_offsets WHERE sequence=1", "", errControlUpgradeReconcile},
		{"nil SIEM stream", "UPDATE siem_stream SET uuid='00000000-0000-0000-0000-000000000000'", "", errControlUpgradeReconcile},
		{"noncanonical SIEM stream", "UPDATE siem_stream SET uuid='AAAAAAAA-0000-4000-8000-000000000001'", "", errControlUpgradeReconcile},
		{"orphan", "PRAGMA foreign_keys=OFF; UPDATE events SET session_id='missing' WHERE id='e-held'", "", errRetentionEvidence},
		{"audit", "UPDATE audit SET detail='different' WHERE id=1", "", errRetentionEvidence},
		{"no clean shutdown", "", "control.db-wal", errControlUpgradeBusy},
		{"unknown role", "", "outbox.db", errControlUpgradeScope},
		{"unknown configuration", "", "misc.json", errControlUpgradeScope},
		{"identity database in use", "", "operators.db-journal", errControlUpgradeBusy},
		{"managed", "", "site.json", errRetentionScope},
		{"fleet", "", fleetNodeManifest, errRetentionScope},
		{"replica config", "", "", errControlUpgradeScope},
		{"space", "", "", errControlUpgradeSpace},
		{"wrong key", "", "", errRetentionEvidence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := oldControlFixture(t)
			if tc.sql != "" {
				mutateLegacyControl(t, o, tc.sql)
			}
			if tc.marker != "" {
				updateWrite(t, filepath.Join(o.root, tc.marker), nil)
			}
			path := filepath.Join(o.root, ".env")
			switch tc.name {
			case "replica config":
				updateWrite(t, path, append(updateRead(t, path), []byte("\nTRAP_RECOVERY_REPLICA=other.db\n")...))
			case "space":
				updateWrite(t, path, bytes.ReplaceAll(updateRead(t, path), []byte("TRAP_MINIMUM_DISK_MB=64"), []byte("TRAP_MINIMUM_DISK_MB=2000000000")))
			case "wrong key":
				updateWrite(t, path, bytes.ReplaceAll(updateRead(t, path), []byte(o.cfg.AuditKey), []byte(strings.Repeat("q", 48))))
			}
			before := storageFiles(t, o.root)
			next := filepath.Join(siteSnapshotFolder(t), "output")
			testUpgradeCommand(t, o, tc.want, "--output", next, "--apply")
			if !maps.Equal(before, storageFiles(t, o.root)) {
				t.Fatal("failure changed original")
			}
			for _, file := range []string{o.archive, next} {
				if _, err := os.Lstat(file); !os.IsNotExist(err) {
					t.Fatal("failure unexpectedly published")
				}
			}
		})
	}
}

func TestControlUpgradePathsAndLease(t *testing.T) {
	o := oldControlFixture(t)
	next := filepath.Join(siteSnapshotFolder(t), "next")
	before := storageFiles(t, o.root)
	release, err := controlProfileLease(o.root, false)
	if err != nil {
		t.Fatal(err)
	}
	testUpgradeCommand(t, o, errControlUpgradeBusy, "--output", next, "--apply")
	release()
	testUpgradeCommand(t, o, errControlUpgradeArgs, "--apply")
	testUpgradeCommand(t, o, errControlUpgradeArgs, "--output", next, "--verify", "--backup-sha256", strings.Repeat("a", 64))
	testUpgradeCommand(t, o, errControlUpgradeArgs, "--output", next, "--accept-identity-rollback")
	testUpgradeCommand(t, o, errControlUpgradeArgs, "--verify")
	testUpgradeCommand(t, o, errControlUpgradeArgs, "--verify", "--apply", "--backup-sha256", strings.Repeat("a", 64))
	for _, path := range []string{filepath.Join(o.root, "new"), o.root, o.archive, o.keyFile} {
		testUpgradeCommand(t, o, errSnapshotPath, "--apply", "--output", path)
	}
	for _, extra := range [][]string{
		{"--output", next, "--output", filepath.Join(siteSnapshotFolder(t), "other")},
		{"--output", next, "--state-dir", o.root},
		{"--output", next, "--apply", "--apply"},
		{"--output", next, "--apply=false"},
		{"--output", next, "--unknown-synthetic-value"},
	} {
		if _, diag := testUpgradeCommand(t, o, errControlUpgradeArgs, extra...); diag != "" {
			t.Fatal("invalid options emitted raw diagnostics")
		}
	}
	for _, marker := range []string{fleetNodeManifest, fleetAdminManifest, "role.lock"} {
		parent := siteSnapshotFolder(t)
		child := filepath.Join(parent, "nested")
		if err := os.Mkdir(child, 0700); err != nil {
			t.Fatal(err)
		}
		if !outsideFleetLayout(child) {
			t.Fatal("ordinary nested directory refused")
		}
		updateWrite(t, filepath.Join(parent, marker), []byte("synthetic"))
		if outsideFleetLayout(child) {
			t.Fatal("nested role or batch accepted", marker)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runControlUpgrade(ctx, []string{"--state-dir", o.root, "--output", next, "--key", o.keyFile, "--backup", o.archive, "--apply"}, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatal("cancellation or rejected output changed source")
	}
}

func TestControlUpgradePreservesBackupOnReconciliationFailure(t *testing.T) {
	o := oldControlFixture(t)
	// Ordinary initialization backfills a default policy. This out-of-band
	// difference must prevent publishing an ostensibly lossless upgrade.
	mutateLegacyControl(t, o, "DELETE FROM policy")
	before := storageFiles(t, o.root)
	next := filepath.Join(siteSnapshotFolder(t), "next")
	_, diag := testUpgradeCommand(t, o, errControlUpgradeReconcile, "--output", next, "--apply")
	if _, err := os.Lstat(next); !os.IsNotExist(err) || !maps.Equal(before, storageFiles(t, o.root)) {
		t.Fatal("failed rehearsal changed source or published a database")
	}
	raw := updateRead(t, o.archive)
	pin := updates.Digest(raw)
	if !strings.Contains(diag, pin) {
		t.Fatal("failed upgrade lost backup pin")
	}
	auth := testUpgradeAuth(t, o)
	args := []string{"--verify", "--backup-sha256", pin}
	rehearsal, _ := testUpgradeCommand(t, auth, nil, args...)
	if !rehearsal.Verified || rehearsal.TargetSchema != 22 {
		t.Fatal("pre-upgrade backup no longer usable")
	}
	bad := auth
	bad.root = siteSnapshotFolder(t)
	updateWrite(t, filepath.Join(bad.root, ".env"), []byte("TRAP_AUDIT_KEY="+strings.Repeat("x", 48)+"\n"))
	testUpgradeCommand(t, bad, errSnapshotVerify, args...)
	bad = auth
	bad.keyFile = filepath.Join(siteSnapshotFolder(t), "other.key")
	runSnapshotTest(t, true, "keygen", "--key", bad.keyFile)
	testUpgradeCommand(t, bad, errSnapshotVerify, args...)
	bad = auth
	bad.archive = filepath.Join(siteSnapshotFolder(t), "damaged.tar.age")
	raw[len(raw)-1] ^= 1
	updateWrite(t, bad.archive, raw)
	testUpgradeCommand(t, bad, errSnapshotVerify, "--verify", "--backup-sha256", updates.Digest(raw), "--restore-to", next, "--accept-identity-rollback")
	if _, err := os.Lstat(next); !os.IsNotExist(err) || updates.Digest(updateRead(t, o.archive)) != pin {
		t.Fatal("failed recovery published a database or altered the original backup")
	}
}
