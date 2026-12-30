//go:build !windows

package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLedgerRejectsSharedDirectoryAndSidecar(t *testing.T) {
	ledger, dir, tokens := createLedgerFixture(t)
	ctx := t.Context()
	var raw []byte
	var spec LedgerSpec
	if err := ledger.db.QueryRowContext(ctx, "SELECT spec FROM ledger_world").Scan(&raw); err != nil || json.Unmarshal(raw, &spec) != nil {
		t.Fatal("cannot read valid genesis", err)
	}
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o770); err != nil {
		t.Fatal(err)
	}
	if unauthorized, err := CreateLedger(ctx, shared, spec, tokens); err == nil {
		unauthorized.Close()
		t.Fatal("shared directory accepted for creation")
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	if unauthorized, err := OpenLedger(ctx, dir); err == nil {
		unauthorized.Close()
		t.Fatal("shared directory accepted for reopen")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(dir, ledgerDatabase+"-shm")
	if err := os.WriteFile(sidecar, []byte("private synthetic test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sidecar, 0o644); err != nil {
		t.Fatal(err)
	}
	if unauthorized, err := OpenLedger(ctx, dir); err == nil {
		unauthorized.Close()
		t.Fatal("nonprivate SQLite sidecar accepted")
	}
}
