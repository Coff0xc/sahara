//go:build !windows && !linux

package app

func platformLoginManager() loginManager { return loginManager{} }
