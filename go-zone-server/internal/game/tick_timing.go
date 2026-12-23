package game

import (
	"sort"
	"sync"
)

// TickTimingWindow is how many per-tick durations are kept for percentiles
// (about 68 s at 60 Hz; counters are cumulative).
const TickTimingWindow = 4096

// TickTiming is a point-in-time snapshot of the adapter Step wall time
// (world simulation + input conversion + snapshot publication), measured
// with monotonicNanos (QPC on Windows: see timer_windows.go).
type TickTiming struct {
	Samples     uint64  `json:"samples"`      // non-zero per-tick samples (ring population)
	ZeroSamples uint64  `json:"zero_samples"` // ticks measured as 0 (clock-resolution artifact)
	MeanUs      float64 `json:"mean_us"`      // cumulative mean over every tick
	P50Us       float64 `json:"p50_us"`
	P95Us       float64 `json:"p95_us"`
	P99Us       float64 `json:"p99_us"`
	MaxUs       float64 `json:"max_us"`
}

// tickTiming keeps the per-tick durations in a bounded ring plus cumulative
// counters. The tick loop writes it once per tick; the HTTP metrics handler
// reads a copied snapshot.
type tickTiming struct {
	mu    sync.Mutex
	ring  []int64
	idx   int
	count uint64
	zeros uint64
	total int64
	max   int64
}

func (t *tickTiming) observe(ns int64) {
	t.mu.Lock()
	t.count++
	if ns <= 0 {
		t.zeros++
	} else {
		if t.ring == nil {
			t.ring = make([]int64, TickTimingWindow)
		}
		t.ring[t.idx%len(t.ring)] = ns
		t.idx++
		t.total += ns
		if ns > t.max {
			t.max = ns
		}
	}
	t.mu.Unlock()
}

// resetWindow resizes and clears the ring/counters so a measurement window
// starts clean (used by the acceptance-only /debug/window/reset endpoint).
func (t *tickTiming) resetWindow(n int) {
	if n <= 0 {
		n = TickTimingWindow
	}
	t.mu.Lock()
	t.ring = make([]int64, n)
	t.idx = 0
	t.count = 0
	t.zeros = 0
	t.total = 0
	t.max = 0
	t.mu.Unlock()
}

func (t *tickTiming) snapshot() TickTiming {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := TickTiming{Samples: t.count - t.zeros, ZeroSamples: t.zeros}
	if t.count > 0 {
		out.MeanUs = float64(t.total) / float64(t.count) / 1000.0
	}
	out.MaxUs = float64(t.max) / 1000.0
	n := t.idx
	if n > len(t.ring) {
		n = len(t.ring)
	}
	if n > 0 {
		buf := make([]int64, n)
		copy(buf, t.ring[:n])
		sort.Slice(buf, func(i, j int) bool { return buf[i] < buf[j] })
		at := func(p int) float64 {
			i := n * p / 100
			if i >= n {
				i = n - 1
			}
			return float64(buf[i]) / 1000.0
		}
		out.P50Us = at(50)
		out.P95Us = at(95)
		out.P99Us = at(99)
	}
	return out
}
