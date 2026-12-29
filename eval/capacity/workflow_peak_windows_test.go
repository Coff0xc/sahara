package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() {
	workflowPeakWorkingSet = func() (uint64, error) {
		// PROCESS_MEMORY_COUNTERS uses SIZE_T for all eight trailing fields.
		var counters struct {
			Size, PageFaults uint32
			PeakWorkingSet   uintptr
			Remaining        [7]uintptr
		}
		counters.Size = uint32(unsafe.Sizeof(counters))
		proc := windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")
		ok, _, err := proc.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size))
		if ok == 0 {
			return 0, err
		}
		return uint64(counters.PeakWorkingSet), nil
	}
}
