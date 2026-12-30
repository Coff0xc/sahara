package sensor

import "golang.org/x/sys/unix"

func simFlowLocalVolume(path string) bool {
	var st unix.Statfs_t
	return unix.Statfs(path, &st) == nil && st.Flags&unix.MNT_LOCAL != 0
}
