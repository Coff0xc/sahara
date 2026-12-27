package app

import (
	"github.com/Coff0xc/sahara/internal/privatefile"
	"path/filepath"
	"testing"
)

func siteSnapshotFolder(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "私密备份 #1")
	if err := privatefile.Mkdir(path); err != nil {
		t.Fatal(err)
	}
	return path
}
