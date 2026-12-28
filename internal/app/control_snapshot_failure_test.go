package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/updates"
)

func TestControlSnapshotArchiveBoundary(t *testing.T) {
	s := standaloneRetentionFixture(t)
	f := newBaseline(t)
	f.check(nil, "capture", "--state-dir", s.root, "--no-operators", "--no-services")
	c := controlSnapshotCLI(t, s, nil, controlSnapCreate(s, "--no-operators", "--no-services", "--apply")...)
	if c.OperatorDB || c.Services || c.Files != 2 || !c.ArchiveVerified {
		t.Fatal("undeclared registry")
	}
	raw := updateRead(t, s.archive)
	pin := c.ArchiveDigest
	wrong := s
	wrong.keyFile = filepath.Join(siteSnapshotFolder(t), "different.key")
	runSnapshotTest(t, true, "keygen", "--key", wrong.keyFile)
	controlSnapshotCLI(t, wrong, errControlSnapshotArchive, controlSnapCheck(wrong, pin)...)
	broken := s
	broken.archive = filepath.Join(siteSnapshotFolder(t), "truncated.tar.age")
	if err := privatefile.WriteExclusive(broken.archive, raw[:len(raw)-1]); err != nil {
		t.Fatal(err)
	}
	controlSnapshotCLI(t, broken, errControlSnapshotArchive, controlSnapCheck(broken, pin)...)
	controlSnapshotCLI(t, broken, errControlSnapshotArchive, controlSnapCheck(broken, updates.Digest(raw[:len(raw)-1]))...)
	target := filepath.Join(siteSnapshotFolder(t), "isolated")
	controlSnapshotCLI(t, s, nil, controlSnapRestore(s, pin, f, target)...)
	f.check(nil, "verify", "--state-dir", target, "--expect-renewed-stream")
	if len(storageFiles(t, target)) != 2 {
		t.Fatal("never-used registries materialized")
	}
	// Only a generated synthetic key signs this expired test document.
	var a baselineSigned
	if json.Unmarshal(updateRead(t, f.file), &a) != nil {
		t.Fatal("fixture")
	}
	private, err := x509.ParsePKCS8PrivateKey(updateRead(t, f.signing))
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Captured = a.Body.Captured.Add(-2 * time.Hour)
	a.Body.Expires = a.Body.Expires.Add(-2 * time.Hour)
	msg, _ := json.Marshal(a.Body)
	a.Signature = ed25519.Sign(private.(ed25519.PrivateKey), append([]byte(baselineScope), msg...))
	expired, _ := json.Marshal(a)
	expired = append(expired, '\n')
	f.file = filepath.Join(siteSnapshotFolder(t), "expired.baseline.json")
	f.receipt = updates.Digest(expired)
	if err := privatefile.WriteExclusive(f.file, expired); err != nil {
		t.Fatal(err)
	}
	denied := filepath.Join(siteSnapshotFolder(t), "denied")
	controlSnapshotCLI(t, s, errBaselineTime, controlSnapRestore(s, pin, f, denied)...)
	if _, err := os.Stat(denied); !os.IsNotExist(err) {
		t.Fatal("expired witness materialized data")
	}
	if !bytes.Equal(raw, updateRead(t, s.archive)) {
		t.Fatal("modified original archive")
	}
}

func TestControlSnapshotScopeAndLease(t *testing.T) {
	for _, tc := range []struct {
		name, stmt, extra string
		want              error
	}{
		{"previous", "PRAGMA user_version=22", "", errControlSnapshotScope},
		{"future", "PRAGMA user_version=24", "", errControlSnapshotScope},
		{"modified layout", "DROP INDEX events_created", "", errControlSnapshotScope},
		{"paired", "INSERT INTO recovery_pair VALUES(1,'private',0)", "", errControlSnapshotScope},
		{"incomplete offset", "DELETE FROM siem_offsets WHERE sequence=1", "", errControlUpgradeReconcile},
		{"nil SIEM stream", "UPDATE siem_stream SET uuid='00000000-0000-0000-0000-000000000000'", "", errControlUpgradeReconcile},
		{"audit", "UPDATE audit SET detail='changed' WHERE id=1", "", errRetentionEvidence},
		{"managed", "", "site.json", errControlSnapshotScope},
		{"device", "", "outbox.db", errControlSnapshotScope},
		{"unlisted credential", "", "unlisted.token", errControlSnapshotScope},
		{"unclean center", "", "control.db-wal", errControlSnapshotBusy},
		{"unclean operators", "", "operators.db-shm", errControlSnapshotBusy},
		{"replica option", "", "", errControlSnapshotScope},
		{"reserve", "", "", errControlSnapshotSpace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := standaloneRetentionFixture(t)
			if tc.stmt != "" {
				mutateLegacyControl(t, s, tc.stmt)
			}
			if tc.extra != "" {
				updateWrite(t, filepath.Join(s.root, tc.extra), []byte("not part of supported archive"))
			}
			path := filepath.Join(s.root, ".env")
			switch tc.name {
			case "replica option":
				updateWrite(t, path, append([]byte("TRAP_RECOVERY_REPLICA=other.db\n"), updateRead(t, path)...))
			case "reserve":
				updateWrite(t, path, append([]byte("TRAP_MINIMUM_DISK_MB=2000000000\n"), updateRead(t, path)...))
			}
			controlSnapshotCLI(t, s, tc.want, controlSnapCreate(s, "--no-operators", "--no-services", "--apply")...)
			if _, err := os.Lstat(s.archive); !os.IsNotExist(err) {
				t.Fatal("unexpected archive")
			}
		})
	}
	s := standaloneRetentionFixture(t)
	args := controlSnapCreate(s, "--no-operators", "--no-services")
	release, err := controlProfileLease(s.root, false)
	if err != nil {
		t.Fatal(err)
	}
	controlSnapshotCLI(t, s, errControlSnapshotBusy, args...)
	release()
	controlSnapshotCLI(t, s, errBaselineUser, controlSnapCreate(s)...)
	controlSnapshotCLI(t, s, errBaselineService, controlSnapCreate(s, "--no-operators")...)
	controlSnapshotCLI(t, s, errControlSnapshotArgs, controlSnapCreate(s, "--no-operators", "--no-operators")...)
	controlSnapshotCLI(t, s, errControlSnapshotArgs, controlSnapCreate(s, "--apply=false")...)
	controlSnapshotCLI(t, s, errControlSnapshotArgs, "restore", "--input", s.archive, "--key", s.keyFile, "--archive-sha256", strings.Repeat("a", 64), "--restore-to", filepath.Join(siteSnapshotFolder(t), "denied"), "--accept-identity-rollback")
	for _, dir := range []string{s.root, filepath.Dir(s.keyFile)} {
		o := s
		o.archive = filepath.Join(dir, "unsafe.tar.age")
		controlSnapshotCLI(t, o, errSnapshotPath, controlSnapCreate(o, "--no-operators", "--no-services")...)
	}
	parent := siteSnapshotFolder(t)
	nested := s
	nested.root = filepath.Join(parent, "nested")
	if err := privatefile.Mkdir(nested.root); err != nil {
		t.Fatal(err)
	}
	updateWrite(t, filepath.Join(parent, fleetAdminManifest), []byte("synthetic"))
	controlSnapshotCLI(t, nested, errSnapshotPath, controlSnapCreate(nested, "--no-operators", "--no-services")...)
}

func TestControlSnapshotExplicitExternalSettings(t *testing.T) {
	s := standaloneRetentionFixture(t)
	path := filepath.Join(siteSnapshotFolder(t), "test.oidc.json")
	profile := `{"issuer":"https://site.example.invalid/realm","origin":"https://console.example.invalid","authorization_endpoint":"https://site.example.invalid/authorize","token_endpoint":"https://site.example.invalid/token","jwks_uri":"https://site.example.invalid/jwks","client_id":"synthetic-client","client_secret":"synthetic-secret-value","require_amr_mfa":true}`
	updateWrite(t, path, []byte(profile))
	env := filepath.Join(s.root, ".env")
	settings := "TRAP_CONTROL_TLS_CERT=test.pem\nTRAP_CONTROL_TLS_KEY=test.key\nTRAP_OPERATOR_OIDC_FILE=" + path + "\n"
	updateWrite(t, env, append([]byte(settings), updateRead(t, env)...))
	args := controlSnapCreate(s, "--no-operators", "--no-services")
	controlSnapshotCLI(t, s, errControlSnapshotScope, args...)
	controlSnapshotCLI(t, s, nil, append(args, "--oidc-file", path)...)
	controlSnapshotCLI(t, s, errControlSnapshotScope, append(args, "--oidc-file", path, "--issuer-ca", filepath.Join(siteSnapshotFolder(t), "issuer.pem"))...)
}

func TestControlSnapshotRejectOtherInventory(t *testing.T) {
	entry := func(name string) siteEntry { return siteEntry{Name: name, Size: 1, Hash: strings.Repeat("a", 64)} }
	m := siteManifest{Format: snapshotFormat, Schema: 23, Created: time.Now().UTC(), Files: []siteEntry{entry(".env"), entry("control.db")}}
	if err := controlArchiveScope(m); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"control.db", "site.json", "agent-outbox.db", "checkpoint.name", "service-accounts/account-offline-1.json.revoked", "service-accounts/unknown.key", "control-backup-rehearsal.json"} {
		next := m
		next.Files = append(next.Files, entry(name))
		if !errors.Is(controlArchiveScope(next), errControlSnapshotScope) {
			t.Fatal("unsupported inventory", name)
		}
	}
}
