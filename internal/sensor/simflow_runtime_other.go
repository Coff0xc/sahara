//go:build !windows && !linux && !darwin

package sensor

func simFlowLocalVolume(string) bool { return false }
