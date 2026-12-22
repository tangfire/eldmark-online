package game

import (
	"sort"
	"testing"
)

// TestPatrolTickCost (M6-3A §C, M6-3B.1 §C): tick cost of the fixed scene on
// the real arena: fortress with the patrol garrison (4 guards + captain) and
// a fixed number of players, measured as wall time per World.Step.
//
// Two views are reported separately:
//   - single-tick samples: every tick timed with monotonicNanos (QPC on
//     Windows, nanosecond time.Since elsewhere) — valid sample count, zero
//     samples (below the clock resolution), p50/p95/p99/max;
//   - batch averages: 100-tick batches timed as a block (average µs/tick),
//     which cancels per-tick clock quantization; p50/p95/p99/max of the
//     batch averages and the overall average.
//
// The per-tick timer calls add ~0.3-0.5 µs per tick to both views.
func TestPatrolTickCost(t *testing.T) {
	if raceEnabled {
		t.Skip("tick cost is a release-build measure: go test -race instruments every memory access")
	}
	measure := func(t *testing.T, players int, fortress bool, ticks int) (avgUs, singleP95, singleMax float64) {
		arena, err := VadoArena()
		if err != nil {
			t.Fatal(err)
		}
		w := NewWorld(arena)
		npcs := 0
		if fortress {
			w.AddFortress(VadoFortDefinition(), VadoFortressLayout(), 0)
			npcs = 5
		}
		for i := 0; i < players; i++ {
			sp := VadoSpawns()[i%len(VadoSpawns())]
			w.SpawnPlayer("P", 1, sp.Pos, sp.Yaw, 0)
		}
		const batch = 100
		var batchAvgUs []float64
		var singleUs []float64
		zeros := 0
		var totalNs int64
		tick := 0
		for tick < ticks {
			b0 := monotonicNanos()
			for i := 0; i < batch; i++ {
				tick++
				t0 := monotonicNanos()
				w.Step(uint32(tick), map[uint16]Input{})
				d := monotonicNanos() - t0
				if d <= 0 {
					zeros++
				} else {
					singleUs = append(singleUs, float64(d)/1000.0)
				}
			}
			bd := monotonicNanos() - b0
			totalNs += bd
			batchAvgUs = append(batchAvgUs, float64(bd)/1000.0/float64(batch))
		}
		sort.Float64s(batchAvgUs)
		sort.Float64s(singleUs)
		pct := func(v []float64, p int) float64 {
			if len(v) == 0 {
				return 0
			}
			i := len(v) * p / 100
			if i >= len(v) {
				i = len(v) - 1
			}
			return v[i]
		}
		avgUs = float64(totalNs) / float64(ticks) / 1000.0
		singleP95 = pct(singleUs, 95)
		singleMax = 0
		if len(singleUs) > 0 {
			singleMax = singleUs[len(singleUs)-1]
		}
		t.Logf("tick cost: players=%d fortress=%v npcs=%d ticks=%d", players, fortress, npcs, ticks)
		t.Logf("  single-tick (monotonicNanos): samples=%d zeros=%d p50=%.2f p95=%.2f p99=%.2f max=%.2f µs",
			len(singleUs), zeros, pct(singleUs, 50), pct(singleUs, 95), pct(singleUs, 99), singleMax)
		t.Logf("  batch-avg (100-tick blocks): n=%d p50=%.2f p95=%.2f p99=%.2f max=%.2f µs/tick; overall avg=%.2f µs/tick",
			len(batchAvgUs), pct(batchAvgUs, 50), pct(batchAvgUs, 95), pct(batchAvgUs, 99),
			batchAvgUs[len(batchAvgUs)-1], avgUs)
		return
	}
	t.Run("base_0npc_2players", func(t *testing.T) {
		measure(t, 2, false, 3000)
	})
	t.Run("patrol_5npc_2players", func(t *testing.T) {
		avg, p95, mx := measure(t, 2, true, 6000)
		if avg > 500 {
			t.Errorf("avg tick %.1f µs/tick exceeds 500 µs (60 Hz budget 16666 µs)", avg)
		}
		if mx > 5000 || p95 > 5000 {
			t.Errorf("single-tick p95 %.1f / max %.1f µs exceed 5 ms", p95, mx)
		}
	})
	t.Run("patrol_5npc_16players", func(t *testing.T) {
		measure(t, 16, true, 6000)
	})
}
