package app

import "golang.org/x/sys/unix"

func privateDirVolume(path string) bool {
	var st unix.Statfs_t
	return unix.Statfs(path, &st) == nil && st.Flags&unix.MNT_LOCAL != 0 && st.Flags&unix.MNT_RDONLY == 0
}
