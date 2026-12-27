//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package decoyjournal

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Keep this descriptor separate from the database file. Closing an unrelated
// descriptor on a POSIX SQLite database can release process-wide record locks.
func journalLease(path string, exclusive bool) (*os.File, error) {
	f, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, ErrStorage
	}
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	if unix.Flock(int(f.Fd()), mode|unix.LOCK_NB) != nil {
		f.Close()
		return nil, ErrBusy
	}
	return f, nil
}
