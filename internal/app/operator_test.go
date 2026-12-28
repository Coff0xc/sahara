package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestOperatorCLI(t *testing.T) {
	root, _ := testLocalSite(t)
	parent := filepath.Join(t.TempDir(), "operator")
	key := filepath.Join(parent, "alice.token")
	const fixture = "synthetic test value only"
	var out, errors bytes.Buffer
	args := []string{"create", "--id", "alice", "--site", root, "--role", "analyst", "--output", key, "--password-stdin"}
	if err := runOperator(t.Context(), args, strings.NewReader(fixture+"\r\n"), &out, &errors); err != nil {
		t.Fatal(err)
	}
	var account operator.Account
	if json.Unmarshal(out.Bytes(), &account) != nil || account.Revision != 1 || account.ID != "alice" {
		t.Fatal("create response")
	}
	if _, err := privatefile.StatRegular(key); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"operator", "list", "--site", root},
		{"operator", "role", "--site", root, "--id", "alice", "--revision", "1", "--role", "auditor"},
		{"operator", "revoke", "--site", root, "--id", "alice", "--revision", "2"},
		{"operator", "history", "--site", root, "--id", "alice"},
	} {
		if err := Run(t.Context(), args, &out, &errors); err != nil {
			t.Fatal(err)
		}
	}
	if out.Len() == 0 || !strings.Contains(out.String(), "revoked") || errors.Len() > 0 {
		t.Fatal("missing CLI results")
	}
	for _, text := range []string{fixture, "op1.", "digest", "password_hash", "private-key"} {
		if strings.Contains(out.String()+errors.String(), text) {
			t.Fatal("secret in operator result")
		}
	}
	args[len(args)-2] = filepath.Join(parent, "invalid.token")
	if err := runOperator(t.Context(), args, strings.NewReader(fixture+"\nmore\n"), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "password") {
		t.Fatal("multiline password accepted")
	}
}

func TestKeepExportsOutsideSite(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(root, "sensor", "external")
	for _, args := range [][]string{
		{"operator", "create", "--site", root, "--id", "alice", "--role", "analyst", "--output", filepath.Join(inner, "alice.token")},
		{"service-account", "issue", "--site", root, "--id", "agent", "--role", "monitor", "--output", filepath.Join(inner, "agent.token")},
		{"checkpoint", "--site", root, "--directory", inner},
	} {
		if err := Run(t.Context(), args, io.Discard, io.Discard); err != errControlOutput {
			t.Fatalf("%s accepted site output or had unexpected error: %v", args[0], err)
		}
	}
	if _, err := os.Lstat(inner); !os.IsNotExist(err) {
		t.Fatal("created folder inside site")
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if os.Symlink(root, alias) == nil {
		if err := outsideControl(cfg.StateDir, filepath.Join(alias, "new-dir", "test.token")); err != errControlOutput {
			t.Fatal("accepted alias into site")
		}
	}
}

func TestManagedSiteRefusesSilentUpgrade(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkLocalControlSchema(t.Context(), cfg.StateDir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.StateDir, "control.db")
	db, err := store.Open(t.Context(), path, cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec("PRAGMA user_version=22"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, args := range [][]string{
		{"serve", "control", "--site", root},
		{"serve", "control", "--state-dir", cfg.StateDir},
		{"operator", "list", "--site", root},
		{"service-account", "list", "--site", root},
	} {
		err := Run(ctx, args, io.Discard, io.Discard)
		if err == nil {
			t.Fatal("accepted managed site upgrade")
		}
	}
	if err := checkLocalControlSchema(t.Context(), cfg.StateDir); err == nil || !strings.Contains(err.Error(), "site-upgrade") {
		t.Fatal(err)
	}
	if err := Run(ctx, []string{"verify-audit", "--site", root}, io.Discard, io.Discard); err != nil {
		t.Fatal("read-only check of old audit", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("baseline modified", err)
	}
}
