//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdatePreflightPermissions(t *testing.T) {
	root, _ := backupTestSite(t)
	dir := filepath.Join(testPrivateParent(t), "public-fixture")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	f := newUpdateFixture(t)
	trust, err := filepath.EvalSymlinks(f.trust)
	if err != nil {
		t.Fatal(err)
	}
	preflightTest(t, preflightLogin(t), "material_paths", "--site", root, "--trust", trust, "--trust-sha256", f.pin, "--cache", filepath.Join(dir, "cache"))
	if items, err := os.ReadDir(dir); err != nil || len(items) > 0 {
		t.Fatal("inspection modified broad directory")
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0755 {
		t.Fatal("inspection changed directory permissions")
	}
}
