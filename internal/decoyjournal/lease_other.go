//go:build !windows && !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package decoyjournal

import "os"

func journalLease(path string, exclusive bool) (*os.File, error) {
	if exclusive {
		return nil, ErrBusy
	}
	return nil, nil
}
