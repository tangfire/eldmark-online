package game

import (
	"sort"
	"testing"
	"time"
)

// TestPatrolTickCost (M6-3A §C): tick cost of the fixed scene on the real
// arena: fortress with the patrol garrison (4 guards + captain) and a
// fixed number of players, measured as wall time per World.Step. Windows
// time.Now has a coarse clock, so the numbers come from batches of 100
// ticks (average per tick) plus the total average over 6000 ticks.
func TestPatrolTickCost(t *testing.T) {
	if raceEnabled {
		t.Skip("tick cost is a release-build measure: go test -race instruments every memory access")
	}
	measure := func(t *testing.T, players int, fortress bool, ticks int) (avgUs float64, p50Us, p95Us, maxUs float64) {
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
		var batchUs []float64
		var total time.Duration
		tick := uint32(0)
		for tick < uint32(ticks) {
			start := time.Now()
			for i := 0; i < batch; i++ {
				tick++
				w.Step(tick, map[uint16]Input{})
			}
			d := time.Since(start)
			total += d
			batchUs = append(batchUs, float64(d.Microseconds())/batch)
		}
		sort.Float64s(batchUs)
		avgUs = float64(total.Microseconds()) / float64(ticks)
		p50Us = batchUs[len(batchUs)/2]
		p95Us = batchUs[len(batchUs)*95/100]
		maxUs = batchUs[len(batchUs)-1]
		t.Logf("tick cost: players=%d fortress=%v npcs=%d ticks=%d avg=%.2f µs/tick p50(batch)=%.2f p95=%.2f max(batch)=%.2f (batch=%d ticks)",
			players, fortress, npcs, ticks, avgUs, p50Us, p95Us, maxUs, batch)
		return
	}
	t.Run("base_0npc_2players", func(t *testing.T) {
		measure(t, 2, false, 3000)
	})
	t.Run("patrol_5npc_2players", func(t *testing.T) {
		avg, p50, p95, mx := measure(t, 2, true, 6000)
		if avg > 500 {
			t.Errorf("avg tick %.1f µs/tick exceeds 500 µs (60 Hz budget 16666 µs)", avg)
		}
		if mx > 5000 {
			t.Errorf("worst 100-tick batch avg %.1f µs/tick exceeds 5 ms", mx)
		}
		_ = p50
		_ = p95
	})
	t.Run("patrol_5npc_16players", func(t *testing.T) {
		measure(t, 16, true, 6000)
	})
}
