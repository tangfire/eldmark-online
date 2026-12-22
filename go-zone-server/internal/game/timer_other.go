//go:build !windows

package game

import (
	"sync"
	"time"
)

var (
	timerOnce  sync.Once
	timerEpoch time.Time
)

// monotonicNanos is the non-Windows clock: time.Now is already monotonic
// through time.Since and has nanosecond resolution on Linux/macOS.
func monotonicNanos() int64 {
	timerOnce.Do(func() { timerEpoch = time.Now() })
	return int64(time.Since(timerEpoch))
}
