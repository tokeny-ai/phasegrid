//go:build windows

package governance

import (
	"runtime/metrics"
	"syscall"
	"unsafe"
)

var (
	modPsapi                 = syscall.NewLazyDLL("psapi.dll")
	procGetProcessMemoryInfo = modPsapi.NewProc("GetProcessMemoryInfo")
)

type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

// SampleProcessRSSBytes returns the exact OS WorkingSetSize (resident physical memory) on Windows with zero CGO.
func SampleProcessRSSBytes() uint64 {
	h, err := syscall.GetCurrentProcess()
	if err == nil {
		var pmc processMemoryCounters
		pmc.cb = uint32(unsafe.Sizeof(pmc))
		r1, _, _ := procGetProcessMemoryInfo.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&pmc)),
			uintptr(pmc.cb),
		)
		if r1 != 0 && pmc.workingSetSize > 0 {
			return uint64(pmc.workingSetSize)
		}
	}
	samples := []metrics.Sample{{Name: "/memory/classes/total:bytes"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindUint64 {
		return samples[0].Value.Uint64()
	}
	return 0
}
