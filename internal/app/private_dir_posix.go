//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func privateDirSystemPath(path string) bool {
	for _, dir := range []string{"/boot", "/dev", "/etc", "/proc", "/sys", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/run", "/var/lib", "/private/etc", "/private/var/db", "/System", "/Library", "/Applications"} {
		if snapshotUnder(dir, path) {
			return true
		}
	}
	return false
}

func privateDirRedirected(_ string) bool { return false }

func privateDirAccess(path string, info os.FileInfo, _ bool) bool {
	// Common home directories may allow traversal or reading. They must
	// be owned by the effective user and not be writable by anyone else.
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && info.Mode().Perm()&0722 == 0700 &&
		unix.Access(path, unix.R_OK|unix.W_OK|unix.X_OK) == nil
}

func makePrivateDir(parent *os.Root, path string) error {
	return parent.Mkdir(filepath.Base(path), 0700)
}
