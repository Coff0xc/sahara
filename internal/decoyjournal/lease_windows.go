package decoyjournal

import (
	"os"

	"golang.org/x/sys/windows"
)

// Windows byte locks also block reads. Reserve a byte beyond any supported
// SQLite file and the SQLite lock region. Closing the handle releases it.
func journalLease(path string, exclusive bool) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrStorage
	}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{OffsetHigh: 1 << 28}) != nil {
		f.Close()
		return nil, ErrBusy
	}
	return f, nil
}
