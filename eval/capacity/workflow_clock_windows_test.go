package main

import (
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows Go clock can round a sub-millisecond loopback request to zero.
// QPC measures each request separately without changing the system timer.
func workflowBenchClock(t testing.TB) func() time.Duration {
	t.Helper()
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	counter := kernel.NewProc("QueryPerformanceCounter")
	read := func(proc *windows.LazyProc) int64 {
		var ticks int64
		if ok, _, err := proc.Call(uintptr(unsafe.Pointer(&ticks))); ok == 0 {
			t.Fatalf("cannot read performance counter: %v", err)
		}
		return ticks
	}
	freq := read(kernel.NewProc("QueryPerformanceFrequency"))
	if freq <= 0 {
		t.Fatal("invalid performance counter frequency")
	}
	start := read(counter)
	t.Logf("clock=QueryPerformanceCounter frequency_hz=%d", freq)
	return func() time.Duration {
		elapsed := read(counter) - start
		return time.Duration(elapsed/freq)*time.Second + time.Duration(float64(elapsed%freq)*1e9/float64(freq))
	}
}
