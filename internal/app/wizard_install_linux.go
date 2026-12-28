package app

import "golang.org/x/sys/unix"

func wizardCopyAllowed(_, target string) bool {
	var st unix.Statfs_t
	return unix.Statfs(target, &st) == nil && st.Flags&unix.ST_NOEXEC == 0
}
