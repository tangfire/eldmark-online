//go:build windows

package e2e

import (
	"syscall"
	"time"
)

// processCPUTime returns the CPU time (kernel + user) this process has
// consumed so far, for load-test CPU accounting.
func processCPUTime() time.Duration {
	handle, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0
	}
	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(handle,
		&creation, &exit, &kernel, &user); err != nil {
		return 0
	}
	return filetimeDuration(kernel) + filetimeDuration(user)
}

// filetimeDuration converts a FILETIME (100 ns ticks since 1601) span.
func filetimeDuration(ft syscall.Filetime) time.Duration {
	ticks := int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
	return time.Duration(ticks) * 100
}
