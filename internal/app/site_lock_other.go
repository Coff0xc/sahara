//go:build !windows && !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package app

import "os"

func lockSiteFile(*os.File, bool) error           { return errSiteBusy }
func unlockSiteFile(*os.File)                     {}
func lockSupervisor(string, bool) (func(), error) { return nil, errSiteBusy }

func lockConflict(error) bool { return false }

func removeRetirementDirectory(string) error { return errSiteBusy }
