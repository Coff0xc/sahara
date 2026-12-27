package app

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/storage"
	"golang.org/x/sys/windows"
)

// Windows byte locks also block reads. Reserve a byte beyond the maximum
// length of both site.json and role .env files.
func lockSiteFile(file *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	return windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &windows.Overlapped{Offset: 128 << 10})
}

func unlockSiteFile(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{Offset: 128 << 10})
}

func lockSupervisor(root string, exclusive bool) (func(), error) {
	f, err := storage.OpenPrivate(filepath.Join(root, "site.json"))
	if err != nil {
		return nil, errSiteBusy
	}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	// Distinct from site.json's ordinary maintenance lease.
	offset := &windows.Overlapped{Offset: (128 << 10) + 1}
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, offset); err != nil {
		f.Close()
		return nil, errSiteBusy
	}
	return func() { _ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, offset); _ = f.Close() }, nil
}

func lockConflict(err error) bool { return errors.Is(err, windows.ERROR_LOCK_VIOLATION) }

func removeRetirementDirectory(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.RemoveDirectory(name)
}
