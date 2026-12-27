//go:build !windows

package storage

import (
	"fmt"
	"os"
	"syscall"
)

func identity(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Ino == 0 {
		return "", ErrUnsafe
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}

func allocation(_ string, info os.FileInfo) (int64, error) {
	raw, ok := info.Sys().(*syscall.Stat_t)
	if !ok || raw.Nlink != 1 || raw.Blocks < 0 {
		return 0, ErrUnsafe
	}
	return int64(raw.Blocks) * 512, nil
}

func freeBytes(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
