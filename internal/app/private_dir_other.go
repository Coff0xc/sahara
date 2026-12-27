//go:build !windows && !linux && !darwin

package app

func privateDirVolume(_ string) bool { return false }
