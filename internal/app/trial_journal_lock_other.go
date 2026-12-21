//go:build !windows && !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package app

import "os"

func lockTrialAdapterFile(*os.File) error { return nil }

func unlockTrialAdapterFile(*os.File) {}
