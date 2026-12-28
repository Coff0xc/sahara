package app

import (
	"errors"

	"golang.org/x/sys/unix"
)

func wizardCopyAllowed(source, target string) bool {
	// Never convert a quarantined program into an unmarked byte copy.
	_, err := unix.Getxattr(source, "com.apple.quarantine", nil)
	var st unix.Statfs_t
	return errors.Is(err, unix.ENOATTR) && unix.Statfs(target, &st) == nil && st.Flags&unix.MNT_NOEXEC == 0
}
