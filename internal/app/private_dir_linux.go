package app

import "golang.org/x/sys/unix"

func privateDirVolume(path string) bool {
	var st unix.Statfs_t
	if unix.Statfs(path, &st) != nil || st.Flags&unix.ST_RDONLY != 0 {
		return false
	}
	// Fail closed for unrecognized mounts including network and FUSE volumes.
	// A local filesystem type cannot establish physical device provenance.
	const zfsMagic = 0x2fc12fc1
	switch uint32(st.Type) {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.F2FS_SUPER_MAGIC,
		unix.OVERLAYFS_SUPER_MAGIC, unix.TMPFS_MAGIC, zfsMagic:
		return true
	}
	return false
}
