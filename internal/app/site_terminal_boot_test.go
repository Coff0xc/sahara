package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/terminal"
)

func TestSiteTerminalBootSnapshotAndRestart(t *testing.T) {
	root, _ := testLocalSite(t)
	scan := func() siteManifest {
		t.Helper()
		m, err := inventorySite(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	before := scan()
	fixed, _, _ := restartInputs(before)
	if _, err := snapshotScope(root, before); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(root, "terminal", terminal.NodeBootFile)
	if err := privatefile.WriteExclusive(name, []byte("2026-01-01T00:00:00Z\n")); err != nil {
		t.Fatal(err)
	}
	after := scan()
	if items, _, _ := restartInputs(after); !slices.Equal(fixed, items) {
		t.Fatal("creating the node clock changed fixed restart inputs")
	}
	if err := validateSnapshotSite(t.Context(), root, after); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("unexpected value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshotScope(root, scan()); !errors.Is(err, errSnapshotVerify) {
		t.Fatalf("invalid startup record accepted: %v", err)
	}
}
