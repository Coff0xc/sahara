//go:build !windows && !darwin && !linux

package app

func wizardCopyAllowed(_, _ string) bool { return false }
