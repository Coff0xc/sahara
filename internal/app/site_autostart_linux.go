package app

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func trustedLoginOwner(_ string, info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || int(st.Uid) == os.Geteuid()) && info.Mode().Perm()&0022 == 0
}

func platformLoginManager() loginManager {
	base, err := os.UserConfigDir()
	dir := ""
	if err == nil && os.Geteuid() != 0 && safeLoginPath(base) {
		dir = filepath.Join(base, "systemd", "user")
	}
	u := userLoginUnit{dir: dir, trusted: trustedLoginOwner}
	check := func(program, root string) error {
		if dir == "" || snapshotUnder(root, dir) || snapshotUnder(dir, root) ||
			snapshotUnder(os.TempDir(), program) || snapshotUnder(os.TempDir(), root) || os.Getenv("SYSTEMD_UNIT_PATH") != "" {
			return errLoginScope
		}
		if unix.Access(program, unix.X_OK) != nil {
			return errLoginPath
		}
		for _, target := range []string{program, root} {
			for path := target; path != filepath.Dir(path); path = filepath.Dir(path) {
				info, err := os.Lstat(path)
				if err != nil || !trustedLoginOwner(path, info) {
					return errLoginScope
				}
				if path == program {
					if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
						return errLoginPath
					}
				} else if !info.IsDir() {
					return errLoginPath
				}
			}
		}
		for parent := filepath.Join(dir, "default.target.wants"); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
			if _, err := os.Lstat(parent); os.IsNotExist(err) {
				continue
			}
			if unix.Access(parent, unix.W_OK|unix.X_OK) != nil {
				return errLoginScope
			}
			break
		}
		return nil
	}
	return loginManager{kind: loginUnit, read: u.read, change: u.change, checkProgram: check}
}
