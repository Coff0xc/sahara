package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

var errControlOutput = errors.New("keep exported files outside the managed site and control state")

// Output may not exist yet. Resolve its nearest existing ancestor before
// creating anything. Using directory identity also catches volume aliases and
// case-insensitive paths that might otherwise spoil the next site snapshot.
func outsideControl(state, output string) error {
	if strings.TrimSpace(output) == "" {
		return errControlOutput
	}
	root, err := filepath.Abs(state)
	if err != nil {
		return errControlOutput
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return errControlOutput
	}
	if strings.EqualFold(filepath.Base(root), "control") {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(root), "site.json")); err == nil {
			root = filepath.Dir(root)
		} else if !errors.Is(err, os.ErrNotExist) {
			return errControlOutput
		}
	}
	protected, err := os.Stat(root)
	if err != nil || !protected.IsDir() {
		return errControlOutput
	}
	path, err := filepath.Abs(output)
	if err != nil || snapshotUnder(root, path) {
		return errControlOutput
	}
	for {
		if _, err = os.Lstat(path); err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || path == filepath.Dir(path) {
			return errControlOutput
		}
		path = filepath.Dir(path)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return errControlOutput
	}
	for {
		info, err := os.Stat(path)
		if err != nil || os.SameFile(protected, info) {
			return errControlOutput
		}
		if path == filepath.Dir(path) {
			return nil
		}
		path = filepath.Dir(path)
	}
}

func prepareAccountOutput(state, output string, privateParent bool) (string, error) {
	if err := outsideControl(state, output); err != nil {
		return "", err
	}
	parent := filepath.Dir(output)
	if err := privatefile.MkdirAll(parent); err != nil {
		return "", err
	}
	if privateParent {
		if err := privatefile.CheckDirectory(parent); err != nil {
			return "", errors.New("operator output needs a private directory; use a new directory outside the site")
		}
	}
	// Reject aliases, alternate streams and preexisting output before the
	// operator is prompted to choose a password.
	base := filepath.Base(output)
	if !filepath.IsLocal(base) || strings.ContainsAny(base, "\\/:") || strings.TrimRight(base, " .") != base {
		return "", errControlOutput
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		return "", errControlOutput
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", errControlOutput
	}
	out := filepath.Join(resolved, base)
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("choose a new account output file")
	}
	if err := outsideControl(state, out); err != nil {
		return "", err
	}
	return out, nil
}
