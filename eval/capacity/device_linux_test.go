package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeparateBlockDevicesRejectPartitionsAndSharedBacking(t *testing.T) {
	root := t.TempDir()
	disk := func(name string) string {
		d := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(d, "slaves"), 0700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	partition := func(d, name string) string {
		part := filepath.Join(d, name)
		if err := os.Mkdir(part, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(part, "partition"), []byte("1"), 0600); err != nil {
			t.Fatal(err)
		}
		return part
	}
	a, b := disk("a"), disk("b")
	a1, a2 := partition(a, "a1"), partition(a, "a2")
	mapper := disk("virtual/block/dm-0")
	if err := os.Symlink(a2, filepath.Join(mapper, "slaves", "a2")); err != nil {
		t.Fatal(err)
	}
	for _, shared := range []string{a2, a, mapper, filepath.Join(root, "missing"), disk("virtual/block/loop0")} {
		if err := checkDeviceTrees(a1, shared); err == nil {
			t.Fatal("accepted shared or unresolved volume", shared)
		}
	}
	if err := checkDeviceTrees(mapper, b); err != nil {
		t.Fatal(err)
	}
}
