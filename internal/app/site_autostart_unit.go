package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

// The user unit and the relative default.target link are the only owned
// artifacts. No systemctl command or user shell runs during registration.
type userLoginUnit struct {
	dir     string
	trusted func(path string, info os.FileInfo) bool
}

func (u userLoginUnit) directories(create bool) error {
	if !safeLoginPath(u.dir) {
		return errLoginScope
	}
	p := filepath.Join(u.dir, "default.target.wants")
	var dirs []string
	for p != filepath.Dir(p) {
		dirs = append(dirs, p)
		p = filepath.Dir(p)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		path := dirs[i]
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			if !create {
				return nil
			}
			if err := privatefile.Mkdir(path); err != nil && !errors.Is(err, os.ErrExist) {
				return errLoginIO
			}
			info, err = os.Lstat(path)
		}
		if err != nil || !info.IsDir() || !u.trusted(path, info) {
			return errLoginScope
		}
	}
	return nil
}

func (u userLoginUnit) paths(name string) (string, string) {
	return filepath.Join(u.dir, name), filepath.Join(u.dir, "default.target.wants", name)
}

func (u userLoginUnit) read(name string) (loginEntry, error) {
	if filepath.Base(name) != name || !strings.HasPrefix(name, "Sahara-") || !strings.HasSuffix(name, ".service") {
		return loginEntry{}, errLoginConflict
	}
	if err := u.directories(false); err != nil {
		return loginEntry{}, err
	}
	path, link := u.paths(name)
	entry := loginEntry{}
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || !u.trusted(path, info) {
			return loginEntry{}, errLoginConflict
		}
		data, err := readUpdateFile(path, 16<<10)
		if err != nil {
			return loginEntry{}, errLoginConflict
		}
		entry.body = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return loginEntry{}, errLoginIO
	}
	info, err = os.Lstat(link)
	if err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return loginEntry{}, errLoginConflict
		}
		target, err := os.Readlink(link)
		if err != nil || target != filepath.Join("..", name) || entry.body == "" {
			return loginEntry{}, errLoginConflict
		}
		entry.linked = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return loginEntry{}, errLoginIO
	}
	return entry, nil
}

func (u userLoginUnit) change(name string, old, next loginEntry) error {
	if actual, err := u.read(name); err != nil || actual != old {
		return errLoginConflict
	}
	path, link := u.paths(name)
	switch {
	case old == (loginEntry{}) && next.linked:
		if err := u.directories(true); err != nil {
			return err
		}
		if err := privatefile.WriteExclusive(path, []byte(next.body)); err != nil {
			return errLoginIO
		}
		// Publish the link last. An interrupted installation leaves an
		// inactive unit which the exact-body removal flow can inspect.
		if syncUpdateDir(u.dir) != nil || os.Symlink(filepath.Join("..", name), link) != nil || syncUpdateDir(filepath.Dir(link)) != nil {
			return errLoginIO
		}
	case old.body != "" && next == (loginEntry{}):
		if old.linked {
			if os.Remove(link) != nil || syncUpdateDir(filepath.Dir(link)) != nil {
				return errLoginIO
			}
		}
		old.linked = false
		if actual, err := u.read(name); err != nil || actual != old {
			return errLoginConflict
		}
		if os.Remove(path) != nil || syncUpdateDir(u.dir) != nil {
			return errLoginIO
		}
	default:
		return errLoginConflict
	}
	if actual, err := u.read(name); err != nil || actual != next {
		return errLoginIO
	}
	return nil
}
