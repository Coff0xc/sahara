//go:build !windows && !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package worldruntime

import "os"

func localVolume(string) bool                    { return false }
func probeControllerLock(*os.File) (bool, error) { return false, ErrRuntime }
