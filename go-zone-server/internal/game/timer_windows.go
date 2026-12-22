//go:build windows

package game

import (
	"sync"
	"syscall"
	"unsafe"
)

var (
	qpcOnce  sync.Once
	qpcFreq  int64 = 1
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	procQPC        = kernel32.NewProc("QueryPerformanceCounter")
	procQPF        = kernel32.NewProc("QueryPerformanceFrequency")
)

func initQPC() {
	var f int64
	if r, _, _ := procQPF.Call(uintptr(unsafe.Pointer(&f))); r != 0 && f > 0 {
		qpcFreq = f
	}
}

// monotonicNanos reads QueryPerformanceCounter directly. Go's time.Now on
// Windows is serviced by a coarse (~0.5 ms on the M6-3B.1 build host)
// source, so sub-millisecond ticks and path searches measured 0 with
// time.Since; QPC advances at ~100 ns. Used by the tick and navigation
// timing only (no behaviour change).
func monotonicNanos() int64 {
	qpcOnce.Do(initQPC)
	var c int64
	procQPC.Call(uintptr(unsafe.Pointer(&c)))
	// Split the scaling so c*1e9 cannot overflow for long-running zones.
	return (c/qpcFreq)*1_000_000_000 + (c%qpcFreq)*1_000_000_000/qpcFreq
}
