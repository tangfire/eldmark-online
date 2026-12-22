//go:build windows

package game

import (
	"syscall"
	"unsafe"
)

type perfFileTime struct{ low, high uint32 }

func (f perfFileTime) seconds() float64 {
	return float64(uint64(f.high)<<32|uint64(f.low)) / 1e7
}

var perfGetProcessTimes = syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessTimes")

// processCPUSeconds returns this process's user and kernel CPU seconds
// (GetProcessTimes) for the performance scenarios' CPU accounting.
func processCPUSeconds() (user, system float64, ok bool) {
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, 0, false
	}
	var creation, exit, kernel, usr perfFileTime
	r1, _, _ := perfGetProcessTimes.Call(uintptr(h),
		uintptr(unsafe.Pointer(&creation)), uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&usr)))
	if r1 == 0 {
		return 0, 0, false
	}
	return usr.seconds(), kernel.seconds(), true
}
