//go:build windows

package main

import (
	"syscall"
	"time"
)

// processCPUTime returns the CPU time (kernel + user) this process has
// consumed so far (M7-02 standalone /metrics process accounting).
func processCPUTime() time.Duration {
	handle, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0
	}
	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return 0
	}
	return filetimeDuration(kernel) + filetimeDuration(user)
}

func filetimeDuration(ft syscall.Filetime) time.Duration {
	ticks := int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
	return time.Duration(ticks) * 100
}
