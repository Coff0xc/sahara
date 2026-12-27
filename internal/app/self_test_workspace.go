package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// A shared system temporary parent is expected on Linux. Only the
// newly-created random child must be private. Never adjust the parent.
func selfTestParent(base string) (string, error) {
	if !filepath.IsAbs(base) || strings.HasPrefix(filepath.ToSlash(base), "//") || !localSelfTestVolume(base) {
		return "", errSelfCheck
	}
	resolved, err := filepath.EvalSymlinks(base)
	if err != nil || !filepath.IsAbs(resolved) || !localSelfTestVolume(resolved) || filepath.Dir(resolved) == resolved {
		return "", errSelfCheck
	}
	for parent := resolved; parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		for _, marker := range []string{"site.json", fleetNodeManifest, "control.db", "outbox.db", "terminal-outbox.db"} {
			if _, err := os.Lstat(filepath.Join(parent, marker)); !errors.Is(err, os.ErrNotExist) {
				return "", errSelfCheck
			}
		}
	}
	return resolved, nil
}
