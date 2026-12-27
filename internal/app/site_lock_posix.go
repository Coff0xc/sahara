//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package app

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func lockSiteFile(file *os.File, exclusive bool) error {
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	return unix.Flock(int(file.Fd()), mode|unix.LOCK_NB)
}

func unlockSiteFile(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
}

func lockConflict(err error) bool {
	return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN)
}

func removeRetirementDirectory(path string) error { return unix.Rmdir(path) }

// Independent of the site.json maintenance lease. It stays held across
// the shutdown, offline verification and relaunch of a managed group.
func lockSupervisor(root string, exclusive bool) (func(), error) {
	f, err := os.Open(root)
	if err != nil {
		return nil, errSiteBusy
	}
	if err := lockSiteFile(f, exclusive); err != nil {
		f.Close()
		return nil, errSiteBusy
	}
	return func() { unlockSiteFile(f); _ = f.Close() }, nil
}
