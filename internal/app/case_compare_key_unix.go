//go:build unix

package app

import (
	"os"
	"syscall"
)

// case-key intentionally creates a 0644 public key on Unix. Its parent
// must still be private, and only the recipient or root may control it.
func caseVerificationKeyInfo(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return nil, errCaseCompareKey
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || stat.Uid != 0 && int(stat.Uid) != os.Geteuid() {
		return nil, errCaseCompareKey
	}
	return info, nil
}
