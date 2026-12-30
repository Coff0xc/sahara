package worldruntime

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func localVolume(path string) bool {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' {
		return false
	}
	ptr, err := windows.UTF16PtrFromString(volume + `\`)
	return err == nil && windows.GetDriveType(ptr) == windows.DRIVE_FIXED
}

func probeControllerLock(file *os.File) (bool, error) {
	// Match the local runtime CLI's one-byte controller lock.
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{Offset: 128 << 10})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return true, nil
	}
	return false, err
}
