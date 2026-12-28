package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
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

func selfTestOutput(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !strings.HasSuffix(filepath.Base(path), ".self-test.json") {
		return "", errSelfCheck
	}
	if _, err := selfTestParent(filepath.Dir(path)); err != nil {
		return "", errSelfCheck
	}
	return snapshotPath(path, true)
}

type selfTestRoom struct {
	path string
	info os.FileInfo
	dir  *os.Root
}

func newSelfTestRoom(ctx context.Context, base string) (selfTestRoom, error) {
	var room selfTestRoom
	if err := ctx.Err(); err != nil {
		return room, err
	}
	parent, err := selfTestParent(base)
	if err != nil {
		return room, err
	}
	path, err := privatefile.MkdirTemp(parent, selfTestPrefix)
	if err != nil {
		return room, err
	}
	room.path = path
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || privatefile.CheckDirectory(path) != nil {
		return room, errSelfCheck
	}
	// Pin the directory for the full exercise. File identity alone may
	// be recycled when an untrusted parent replaces a directory.
	dir, err := os.OpenRoot(path)
	if err != nil {
		return room, errSelfCheck
	}
	current, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		_ = dir.Close()
		return room, errSelfCheck
	}
	return selfTestRoom{path: path, info: info, dir: dir}, nil
}

func (room selfTestRoom) remove() error {
	dir := room.dir
	if dir == nil {
		return errSelfCheck
	}
	defer func() {
		if dir != nil {
			_ = dir.Close()
		}
	}()
	name := filepath.Base(room.path)
	if room.info == nil || !strings.HasPrefix(name, selfTestPrefix) || !filepath.IsAbs(room.path) || privatefile.CheckDirectory(room.path) != nil {
		return errSelfCheck
	}
	base, err := os.OpenRoot(filepath.Dir(room.path))
	if err != nil {
		return errSelfCheck
	}
	defer base.Close()
	info, err := base.Lstat(name)
	pinned, pinErr := dir.Stat(".")
	if err != nil || pinErr != nil || !os.SameFile(pinned, room.info) || !os.SameFile(info, room.info) {
		return errSelfCheck
	}
	f, err := dir.Open(".")
	if err != nil {
		return errSelfCheck
	}
	entries, err := f.ReadDir(4)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return errSelfCheck
	}
	if len(entries) > 3 {
		return errSelfCheck
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "site", "restored":
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				return errSelfCheck
			}
		case "exercise.tar.age":
			if !entry.Type().IsRegular() {
				return errSelfCheck
			}
		default:
			return errSelfCheck
		}
	}
	// Even on failure, only known exercise children may be removed.
	// No enumeration or recursive deletion of the temporary parent.
	for _, entry := range entries {
		if dir.RemoveAll(entry.Name()) != nil {
			return errSelfCheck
		}
	}
	if dir.Close() != nil {
		return errSelfCheck
	}
	dir = nil
	current, err := base.Lstat(name)
	if err != nil || !os.SameFile(current, room.info) || base.Remove(name) != nil {
		return errSelfCheck
	}
	return nil
}
