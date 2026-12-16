//go:build perfbaseline

package server

import (
	"errors"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PROCESS_MEMORY_COUNTERS uses SIZE_T for the eight working set, quota and pagefile counts.
type perfMemoryCounters struct {
	Size, PageFaultCount       uint32
	PeakWorkingSet, WorkingSet uintptr
	QuotaAndPagefile           [6]uintptr
}

var (
	perfKernel  = windows.NewLazySystemDLL("kernel32.dll")
	perfMemory  = perfKernel.NewProc("K32GetProcessMemoryInfo")
	perfHandles = perfKernel.NewProc("GetProcessHandleCount")
)

func perfOS(t *testing.T) (rss, handles, children int64) {
	var mem perfMemoryCounters
	mem.Size = uint32(unsafe.Sizeof(mem))
	self := uintptr(windows.CurrentProcess())
	if ok, _, err := perfMemory.Call(self, uintptr(unsafe.Pointer(&mem)), uintptr(mem.Size)); ok == 0 {
		t.Fatal(err)
	}
	var n uint32
	if ok, _, err := perfHandles.Call(self, uintptr(unsafe.Pointer(&n))); ok == 0 {
		t.Fatal(err)
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snapshot)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(snapshot, &p); err == nil; err = windows.Process32Next(snapshot, &p) {
		if p.ParentProcessID == uint32(os.Getpid()) {
			children++
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		t.Fatal(err)
	}
	return int64(mem.WorkingSet), int64(n), children
}
