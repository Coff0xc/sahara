//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package worldruntime

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func localVolume(path string) bool { return !strings.HasPrefix(path, "//") }

func probeControllerLock(file *os.File) (bool, error) {
	err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return true, nil
	}
	return false, err
}
