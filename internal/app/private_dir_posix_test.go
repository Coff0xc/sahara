//go:build linux || darwin

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateDirPosixPermissions(t *testing.T) {
	parent := testPrivateParent(t)
	if err := os.Chmod(parent, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", parent)
	testPrivateDir(t, "check", parent, "reserved")
	target := filepath.Join(parent, "Sahara-Backups")
	testPrivateDir(t, "create", target, "created")
	info, err := os.Lstat(target)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("child is not private")
	}
	info, err = os.Lstat(parent)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatal("home changed")
	}
	if err := os.Chmod(target, 0750); err != nil {
		t.Fatal(err)
	}
	testPrivateDir(t, "check", target, "permissions")
	testPrivateDir(t, "create", target, "exists")
	info, err = os.Lstat(target)
	if err != nil || info.Mode().Perm() != 0750 {
		t.Fatal("existing shared directory changed")
	}
	if err := os.Chmod(target, 0500); err != nil {
		t.Fatal(err)
	}
	testPrivateDir(t, "check", target, "access")
	if err := os.Chmod(target, 0770); err != nil {
		t.Fatal(err)
	}
	testPrivateDir(t, "create", filepath.Join(target, "not-created"), "parent")
	if list, err := os.ReadDir(target); err != nil || len(list) > 0 {
		t.Fatal("wrote to a shared directory")
	}
}
