package app

import (
	"path/filepath"
	"testing"
)

func backupTestSite(t *testing.T) (string, localSite) {
	t.Helper()
	root, site := testLocalSite(t)
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return dir, site
}

type backupTestOutput func(p []byte)

func (f backupTestOutput) Write(p []byte) (int, error) { f(p); return len(p), nil }
