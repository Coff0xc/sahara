//go:build !windows

package main

import (
	"testing"
	"time"
)

func workflowBenchClock(t testing.TB) func() time.Duration {
	t.Helper()
	start := time.Now()
	return func() time.Duration { return time.Since(start) }
}
