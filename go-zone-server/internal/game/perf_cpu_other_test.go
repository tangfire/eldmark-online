//go:build !windows

package game

// processCPUSeconds is only wired on Windows (kernel32 GetProcessTimes); the
// other platforms report no CPU figures instead of guessing.
func processCPUSeconds() (user, system float64, ok bool) { return 0, 0, false }
