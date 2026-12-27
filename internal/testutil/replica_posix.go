//go:build !windows

// Package testutil provides platform-specific fixtures for integration tests.
package testutil

import "os"

// InterruptReplica makes a test replica unavailable and returns a recovery action.
func InterruptReplica(path string) (func() error, error) {
	if err := os.Rename(path, path+".offline"); err != nil {
		return nil, err
	}
	return func() error { return os.Rename(path+".offline", path) }, nil
}
