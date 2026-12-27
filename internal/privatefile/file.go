// Package privatefile creates and checks sensitive local files without relying
// on POSIX permission bits on platforms that use a different security model.
package privatefile

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var errNotPrivate = errors.New("file access is not private")

// MkdirAll gives each new directory private permissions at creation. It
// never silently replaces the access policy of an existing directory.
func MkdirAll(path string) error {
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if parent := filepath.Dir(path); parent != path && err != nil {
		if err := MkdirAll(parent); err != nil {
			return err
		}
	}
	if err := Mkdir(path); err != nil {
		if errors.Is(err, os.ErrExist) {
			if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
				return nil
			}
		}
		return err
	}
	return nil
}

// MkdirTemp creates a private staging directory on the requested volume.
func MkdirTemp(dir, prefix string) (string, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	if strings.ContainsAny(prefix, "/\\:") {
		return "", os.ErrInvalid
	}
	for range 16 {
		path := filepath.Join(dir, prefix+rand.Text())
		if err := Mkdir(path); !errors.Is(err, os.ErrExist) {
			if err != nil {
				return "", err
			}
			return path, nil
		}
	}
	return "", os.ErrExist
}

// PrepareDatabase keeps SQLite and its companion files in a private directory.
func PrepareDatabase(path string) error {
	if err := MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	return CheckDatabase(path)
}

// PrepareStateDatabase is for dedicated control and collector directories
// that historically enforce mode 0700 even when the directory already exists.
func PrepareStateDatabase(path string) error {
	if err := PrepareDatabase(path); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return os.Chmod(filepath.Dir(path), 0o700)
	}
	return nil
}

// EnsureStateDatabase is for writers that accept an empty database on first
// open. SQLite derives Unix companion permissions from the main file at the
// time it opens WAL, before a post-initialization chmod can take effect.
// Never silently repair an unexpected file or reattach orphaned companions.
// The caller must use mode=rw so that SQLite cannot recreate a missing file.
func EnsureStateDatabase(path string) error {
	if err := PrepareStateDatabase(path); err != nil {
		return err
	}
	_, err := StatRegular(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := StatRegular(path + suffix); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			if missing {
				return errNotPrivate
			}
		}
	}
	if !missing {
		return nil
	}
	f, err := CreateExclusive(path)
	if err != nil {
		return err
	}
	return f.Close()
}

// Publish flushes a completed private staging file and creates a new name
// for it on the same volume. The caller owns cleanup of the staging path.
func Publish(source, target string) error {
	if _, err := StatRegular(source); err != nil {
		return err
	}
	file, err := os.OpenFile(source, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Link(source, target); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// WriteExclusive creates a private file and never overwrites an existing path.
func WriteExclusive(path string, body []byte) error {
	file, err := CreateExclusive(path)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()
	written, err := file.Write(body)
	if err != nil {
		return err
	}
	if written != len(body) {
		return io.ErrShortWrite
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	complete = true
	return nil
}
