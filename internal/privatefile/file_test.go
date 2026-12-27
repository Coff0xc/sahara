package privatefile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrivateStorage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "nested", "站点 #1")
	path := filepath.Join(dir, "private.db")
	if err := PrepareDatabase(path); err != nil {
		t.Fatal(err)
	}
	if err := WriteExclusive(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := WriteExclusive(path, []byte("replacement")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("failed to protect existing file: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "first" {
		t.Fatalf("original changed: %v", err)
	}
	if _, err := StatRegular(dir); !errors.Is(err, errNotPrivate) {
		t.Fatalf("accepted directory as private file: %v", err)
	}
	if err := MkdirAll(filepath.Join(path, "child")); err == nil {
		t.Fatal("created directory inside a file")
	}
	stage, err := MkdirTemp(root, ".test-")
	if err != nil || filepath.Dir(stage) != root {
		t.Fatal(stage, err)
	}
	if _, err := MkdirTemp(root, "../"); !errors.Is(err, os.ErrInvalid) {
		t.Fatal("accepted unsafe temporary prefix")
	}
	info, err := StatRegular(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0600 {
			t.Fatal(info.Mode())
		}
		for _, name := range []string{dir, stage} {
			if fi, err := os.Stat(name); err != nil || fi.Mode().Perm() != 0700 {
				t.Fatalf("directory permissions: %v %v", fi, err)
			}
		}
		link := filepath.Join(dir, "alias")
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		if _, err := StatRegular(link); !errors.Is(err, errNotPrivate) {
			t.Fatal("followed symlink", err)
		}
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := StatRegular(path); !errors.Is(err, errNotPrivate) {
			t.Fatal("accepted readable file", err)
		}
	}
}
