package game

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

// M6-3C §J: combat performance scenarios with the tick split into three
// explicit scopes:
//   - single-tick samples (monotonicNanos around each World.Step);
//   - 100-tick batch averages (cancels the per-tick clock quantization);
//   - the real online metrics come from the live actor/load tests
//     (e2e TestZoneLoad / zone /metrics game_tick_*), not from this file.
//
// Each scenario also records over-budget ticks (60 Hz budget 16666 µs), the
// navigation counters, combat event counts (hits, blocked, parried, guard
// breaks, attacks started, deaths/respawns), reinforcements, CPU seconds
// (GetProcessTimes), GC/memory and goroutines.

const tickBudgetUs = 16666.0

type perfStats struct {
	name      string
	ticks     int
	singleN   int
	zeros     int
	sP50      float64
	sP95      float64
	sP99      float64
	sMax      float64
	batchN    int
	bP50      float64
	bP95      float64
	bP99      float64
	bMax      float64
	avgUs     float64
	overTick  int
	overBatch int

	navSearches, navReplans, navStalls uint64
	attacks, hits, rejected            uint64
	deaths, respawns                   uint64
	hitEvents, blocked, parried        int
	guardBreaks, reinforcements        int
	npcs                               int
	goroutines                         int
	heapKiB                            uint64
	allocMiB                           float64
	numGC                              uint32
	cpuUser, cpuSys, cpuUtil           float64
	wallSec                            float64
}

func perfPercentile(v []float64, p int) float64 {
	if len(v) == 0 {
		return 0
	}
	i := len(v) * p / 100
	if i >= len(v) {
		i = len(v) - 1
	}
	return v[i]
}

// circleRunner drives a player around a circle of radius r centred at
// (cx, cz): forward movement along the tangent at run speed.
func circleRunner(id uint16, cx, cz, r, theta0, omega float64, tick uint32) Input {
	theta := theta0 + float64(tick)*omega
	pos := Vec3{X: cx + r*math.Cos(theta), Z: cz + r*math.Sin(theta)}
	_ = pos
	yaw := math.Pi - theta
	return Input{Tick: tick, MoveY: 127, Yaw: quantizeYaw(yaw)}
}

// archerScript drives bow players: each aims at the boss/nearest NPC and
// fires quick arrows plus periodic volleys and slowing shots (statuses).
func archerScript(players []*Entity, others []*Entity) func(w *World, tick uint32) map[uint16]Input {
	return func(w *World, tick uint32) map[uint16]Input {
		in := map[uint16]Input{}
		for _, p := range players {
			if p.Dead || p.Combat == nil {
				continue
			}
			var target *Entity
			best := math.Inf(1)
			for _, id := range w.order {
				e := w.entities[id]
				if e.Type != EntityNpc || e.Dead {
					continue
				}
				if e.Name == "Ford Captain" || e.Name == "Garrison Captain" {
					target = e
					break
				}
				if d := horizontalDist(e.Char.Pos, p.Char.Pos); d < best {
					best = d
					target = e
				}
			}
			if target == nil {
				continue
			}
			yaw, pitch := AimLookFor(p.Char.Pos, target.Char.Pos.Add(Vec3{0, 0.9, 0}), false)
			var btn uint16
			if tick%36 == uint32(p.NetID)%36 {
				btn |= btnPrimary
			}
			if tick%180 == uint32(20+p.NetID)%180 {
				btn |= btnAbility1 // bow_volley
			}
			if tick%180 == uint32(90+p.NetID)%180 {
				btn |= btnAbility2 // bow_slowing_shot
			}
			var mv int8
			if d := horizontalDist(p.Char.Pos, target.Char.Pos); d > 9 {
				mv = 60
			}
			in[p.NetID] = Input{Tick: tick, MoveY: mv, Yaw: quantizeYaw(yaw), Pitch: pitchQ(pitch), Buttons: btn}
		}
		for _, p := range others {
			_ = p
		}
		return in
	}
}

func perfScenarioDefs() []struct {
	name  string
	ticks int
	arena func() Arena
	setup func(w *World) func(w *World, tick uint32) map[uint16]Input
} {
	courtyard := VadoCourtyard
	realArena := func() Arena {
		a, err := VadoArena()
		if err != nil {
			panic(err)
		}
		return a
	}
	runnerScript := func(ids []uint16, cx, cz, r, omega float64) func(w *World, tick uint32) map[uint16]Input {
		return func(w *World, tick uint32) map[uint16]Input {
			in := map[uint16]Input{}
			for i, id := range ids {
				in[id] = circleRunner(id, cx, cz, r, float64(i)*math.Pi, omega, tick)
			}
			return in
		}
	}
	return []struct {
		name  string
		ticks int
		arena func() Arena
		setup func(w *World) func(w *World, tick uint32) map[uint16]Input
	}{
		{
			name: "base_no_npc", ticks: 3000, arena: courtyard,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				a := w.SpawnPlayer("A", SideVardheim, Vec3{X: 6, Z: 0}, 0, 0)
				b := w.SpawnPlayer("B", SideVardheim, Vec3{X: 0, Z: 6}, 0, 0)
				run := runnerScript([]uint16{a.NetID, b.NetID}, 0, 0, 6, 6.6/6/60)
				return func(w *World, tick uint32) map[uint16]Input {
					return run(w, tick)
				}
			},
		},
		{
			name: "patrol_fortress_5npc_2p", ticks: 4000, arena: realArena,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				w.AddFortress(VadoFortDefinition(), VadoFortressLayout(), 0)
				for i := 0; i < 2; i++ {
					sp := VadoSpawns()[i]
					w.SpawnPlayer(fmt.Sprintf("P%d", i), SideVardheim, sp.Pos, sp.Yaw, 0)
				}
				return func(w *World, tick uint32) map[uint16]Input { return map[uint16]Input{} }
			},
		},
		{
			name: "multi_chase_4npc_1runner", ticks: 4000, arena: courtyard,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				p := w.SpawnPlayer("Runner", SideVardheim, Vec3{X: 8, Z: 0}, 0, 0)
				p.MaxHealth, p.Health = 1_000_000, 1_000_000
				def := HollowGuard()
				def.PerceptionRadius, def.PerceptionConeDeg, def.AwarenessRadius = 60, 360, 60
				def.LeashRadius = 60
				for i := 0; i < 4; i++ {
					th := -0.5 - 0.45*float64(i)
					pos := Vec3{X: 8 * math.Cos(th), Z: 8 * math.Sin(th)}
					w.SpawnNpc("Hollow Guard", def, pos, 0, 0)
				}
				return runnerScript([]uint16{p.NetID}, 0, 0, 8, 6.6/8/60)
			},
		},
		{
			name: "multi_combat_4npc_2p", ticks: 4000, arena: courtyard,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				def := HollowGuard()
				def.MaxHealth = 100000 // sustained-fight fixture
				for i := 0; i < 4; i++ {
					ang := float64(i) * math.Pi / 2
					pos := Vec3{X: 2.2 * math.Cos(ang), Z: 2.2 * math.Sin(ang)}
					w.SpawnNpc("Hollow Guard", def, pos, yawToward(pos, Vec3{}), 0)
				}
				a := highHealth(w.SpawnPlayer("A", SideVardheim, Vec3{X: -0.8, Z: -2.5}, math.Pi, 0))
				b := highHealth(w.SpawnPlayer("B", SideVardheim, Vec3{X: 0.8, Z: -2.5}, math.Pi, 0))
				players := []*Entity{a, b}
				return func(w *World, tick uint32) map[uint16]Input {
					return scriptedPartyInputs(w, players, tick)
				}
			},
		},
		{
			name: "boss_multi_player_3p", ticks: 4000, arena: courtyard,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				def := FordCaptain()
				def.MaxHealth = 100000 // sustained boss fixture
				w.SpawnNpc("Ford Captain", def, Vec3{}, 0, 0)
				var players []*Entity
				for i := 0; i < 3; i++ {
					pos := Vec3{X: -1.5 + float64(i)*1.5, Z: -3.2}
					players = append(players, highHealth(w.SpawnPlayer(fmt.Sprintf("P%d", i), SideVardheim, pos, math.Pi, 0)))
				}
				return func(w *World, tick uint32) map[uint16]Input {
					return scriptedPartyInputs(w, players, tick)
				}
			},
		},
		{
			name: "boss_reinforcements_2p", ticks: 4000, arena: courtyard,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				def := FordCaptain()
				def.MaxHealth = 2000
				def.RespawnTicks = 400
				w.SpawnNpc("Ford Captain", def, Vec3{}, 0, 0)
				comp := forcedNpcDef(HollowGuard(), "light", 2000)
				comp.MaxHealth = 100000
				w.SpawnNpc("Hollow Guard", comp, Vec3{X: 6, Z: 6}, 0, 0)
				players := []*Entity{
					highHealth(w.SpawnPlayer("A", SideVardheim, Vec3{X: -0.8, Z: -3.5}, math.Pi, 0)),
					highHealth(w.SpawnPlayer("B", SideVardheim, Vec3{X: 0.8, Z: -3.5}, math.Pi, 0)),
				}
				return func(w *World, tick uint32) map[uint16]Input {
					return scriptedPartyInputs(w, players, tick)
				}
			},
		},
		{
			name: "bow_volley_status_2p_2npc", ticks: 3000, arena: courtyard,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				def := HollowGuard()
				def.MaxHealth = 100000
				w.SpawnNpc("Hollow Guard", def, Vec3{X: 0, Z: -8}, 0, 0)
				w.SpawnNpc("Hollow Guard", def, Vec3{X: 3, Z: -7}, 0, 0)
				a := highHealth(w.SpawnPlayer("B1", SideVardheim, Vec3{X: -1, Z: -1}, 0, 0))
				b := highHealth(w.SpawnPlayer("B2", SideVardheim, Vec3{X: 1, Z: -1}, 0, 0))
				a.Combat.SetWeapon(BowWeapon())
				b.Combat.SetWeapon(BowWeapon())
				script := archerScript([]*Entity{a, b}, nil)
				return func(w *World, tick uint32) map[uint16]Input { return script(w, tick) }
			},
		},
		{
			name: "party_boss_sword_bow_2p", ticks: 3000, arena: courtyard,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				def := FordCaptain()
				def.MaxHealth = 100000
				w.SpawnNpc("Ford Captain", def, Vec3{}, 0, 0)
				sword := highHealth(w.SpawnPlayer("S", SideVardheim, Vec3{X: -0.8, Z: -2.5}, math.Pi, 0))
				bow := highHealth(w.SpawnPlayer("B", SideVardheim, Vec3{X: 0.8, Z: -3.5}, math.Pi, 0))
				bow.Combat.SetWeapon(BowWeapon())
				archer := archerScript([]*Entity{bow}, nil)
				return func(w *World, tick uint32) map[uint16]Input {
					in := scriptedPartyInputs(w, []*Entity{sword}, tick)
					for id, v := range archer(w, tick) {
						in[id] = v
					}
					return in
				}
			},
		},
		{
			name: "mixed_arena_fortress_4p", ticks: 3000, arena: realArena,
			setup: func(w *World) func(w *World, tick uint32) map[uint16]Input {
				w.AddFortress(VadoFortDefinition(), VadoFortressLayout(), 0)
				f1 := highHealth(w.SpawnPlayer("F1", SideVardheim, Vec3{X: -14.5, Y: 10.2, Z: -0.8}, math.Pi/2, 0))
				f2 := highHealth(w.SpawnPlayer("F2", SideVardheim, Vec3{X: -14.5, Y: 10.2, Z: 0.8}, math.Pi/2, 0))
				r1 := w.SpawnPlayer("R1", SideVardheim, Vec3{X: 6, Y: 10.2, Z: 0}, 0, 0)
				r2 := w.SpawnPlayer("R2", SideVardheim, Vec3{X: 0, Y: 10.2, Z: 6}, 0, 0)
				r1.MaxHealth, r1.Health = 1_000_000, 1_000_000
				r2.MaxHealth, r2.Health = 1_000_000, 1_000_000
				fighters := []*Entity{f1, f2}
				runners := runnerScript([]uint16{r1.NetID, r2.NetID}, 0, 0, 6, 6.6/6/60)
				return func(w *World, tick uint32) map[uint16]Input {
					in := scriptedPartyInputs(w, fighters, tick)
					for id, v := range runners(w, tick) {
						in[id] = v
					}
					return in
				}
			},
		},
	}
}

func runPerfScenario(t *testing.T, name string, ticks int, arena Arena,
	setup func(w *World) func(w *World, tick uint32) map[uint16]Input) perfStats {
	t.Helper()
	w := NewWorld(arena)
	script := setup(w)
	// Warm-up: a few ticks so lazy indexes (navigation, grids) are built
	// before the measured window starts.
	for tick := uint32(1); tick <= 30; tick++ {
		in := script(w, tick)
		w.Step(tick, in)
		w.DrainEvents()
	}
	npcs := 0
	for _, e := range w.Entities() {
		if e.Type == EntityNpc {
			npcs++
		}
	}
	nav0, replans0, stalls0 := w.NavSearches(), w.NavReplans(), w.NavStalls()
	attacks0, hits0, rejected0, deaths0, respawns0 := w.AttacksStarted(), w.HitsResolved(), w.HitsRejected(), w.Deaths(), w.Respawns()
	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	gor0 := runtime.NumGoroutine()
	user0, sys0, cpuOK := processCPUSeconds()
	wall0 := time.Now()

	const batch = 100
	var single, batches []float64
	zeros, overTick, overBatch := 0, 0, 0
	hitEvents, blocked, parried, guardBreaks, reinf := 0, 0, 0, 0, 0
	var batchNs int64
	var totalNs int64
	extraBefore := w.aliveExtras("") + w.aliveExtras(VadoFortID)
	tick := uint32(30)
	for done := 0; done < ticks; {
		b0 := monotonicNanos()
		n := batch
		if ticks-done < n {
			n = ticks - done
		}
		for i := 0; i < n; i++ {
			tick++
			in := script(w, tick)
			t0 := monotonicNanos()
			w.Step(tick, in)
			d := monotonicNanos() - t0
			if d <= 0 {
				zeros++
			} else {
				us := float64(d) / 1000.0
				single = append(single, us)
				if us > tickBudgetUs {
					overTick++
				}
			}
			// Event consumption is outside the timed World.Step (the zone
			// actor drains right after Step; the extra cost is a few µs).
			for _, ev := range w.DrainEvents() {
				switch ev.Kind {
				case protocol.EventHit:
					hitEvents++
					if ev.HitFlags&HitFlagBlocked != 0 {
						blocked++
					}
					if ev.HitFlags&HitFlagParried != 0 {
						parried++
					}
					if ev.HitFlags&HitFlagGuardBreak != 0 {
						guardBreaks++
					}
				case protocol.EventSpawn:
					if ev.Name == "Hollow Guard" && tick > 30 && len(w.extras[VadoFortID])+len(w.extras[""]) > 0 {
						// counted against the add registry below instead
					}
				}
			}
			done++
		}
		bd := monotonicNanos() - b0
		batchNs += bd
		totalNs += bd
		avg := float64(bd) / 1000.0 / float64(n)
		batches = append(batches, avg)
		if avg > tickBudgetUs {
			overBatch++
		}
	}
	wallSec := time.Since(wall0).Seconds()
	extraAfter := w.aliveExtras("") + w.aliveExtras(VadoFortID)
	if extraAfter > extraBefore {
		reinf = extraAfter - extraBefore
	}
	user1, sys1, _ := processCPUSeconds()
	runtime.ReadMemStats(&ms1)
	gor1 := runtime.NumGoroutine()

	sort.Float64s(single)
	sort.Float64s(batches)
	st := perfStats{
		name: name, ticks: ticks, singleN: len(single), zeros: zeros,
		sP50: perfPercentile(single, 50), sP95: perfPercentile(single, 95),
		sP99: perfPercentile(single, 99), sMax: perfPercentile(single, 100),
		batchN: len(batches), bP50: perfPercentile(batches, 50), bP95: perfPercentile(batches, 95),
		bP99: perfPercentile(batches, 99), bMax: perfPercentile(batches, 100),
		avgUs:    float64(totalNs) / float64(ticks) / 1000.0,
		overTick: overTick, overBatch: overBatch,
		navSearches: w.NavSearches() - nav0, navReplans: w.NavReplans() - replans0, navStalls: w.NavStalls() - stalls0,
		attacks: w.AttacksStarted() - attacks0, hits: w.HitsResolved() - hits0, rejected: w.HitsRejected() - rejected0,
		deaths: w.Deaths() - deaths0, respawns: w.Respawns() - respawns0,
		hitEvents: hitEvents, blocked: blocked, parried: parried, guardBreaks: guardBreaks, reinforcements: reinf,
		npcs: npcs, goroutines: gor1, heapKiB: ms1.HeapAlloc / 1024,
		allocMiB: float64(ms1.TotalAlloc-ms0.TotalAlloc) / (1 << 20), numGC: ms1.NumGC - ms0.NumGC,
		wallSec: wallSec,
	}
	if cpuOK {
		st.cpuUser = user1 - user0
		st.cpuSys = sys1 - sys0
		if wallSec > 0 {
			st.cpuUtil = (st.cpuUser + st.cpuSys) / wallSec
		}
	}
	_ = gor0
	_ = batchNs
	return st
}

func TestCombatPerfScenarios(t *testing.T) {
	if raceEnabled {
		t.Skip("performance scenarios are release-build measures: -race instruments every memory access")
	}
	for _, sc := range perfScenarioDefs() {
		sc := sc
		t.Run(sc.name, func(t *testing.T) {
			st := runPerfScenario(t, sc.name, sc.ticks, sc.arena(), sc.setup)
			t.Logf("%s: ticks=%d npcs=%d", st.name, st.ticks, st.npcs)
			t.Logf("  single-tick: samples=%d zeros=%d p50=%.2f p95=%.2f p99=%.2f max=%.2f µs over_budget=%d",
				st.singleN, st.zeros, st.sP50, st.sP95, st.sP99, st.sMax, st.overTick)
			t.Logf("  batch-100:   n=%d p50=%.2f p95=%.2f p99=%.2f max=%.2f µs/tick; avg=%.2f µs/tick over_budget=%d",
				st.batchN, st.bP50, st.bP95, st.bP99, st.bMax, st.avgUs, st.overBatch)
			t.Logf("  combat: attacks_started=%d hits_resolved=%d hit_events=%d blocked=%d parried=%d guard_breaks=%d deaths=%d respawns=%d rejected=%d reinforcements=%d",
				st.attacks, st.hits, st.hitEvents, st.blocked, st.parried, st.guardBreaks, st.deaths, st.respawns, st.rejected, st.reinforcements)
			t.Logf("  nav: searches=%d replans=%d stalls=%d", st.navSearches, st.navReplans, st.navStalls)
			t.Logf("  resources: wall=%.2fs cpu_user=%.2fs cpu_sys=%.2fs util=%.2f heap=%d KiB total_alloc=%.1f MiB gc=%d goroutines=%d",
				st.wallSec, st.cpuUser, st.cpuSys, st.cpuUtil, st.heapKiB, st.allocMiB, st.numGC, st.goroutines)
			// Release build must stay far below the 60 Hz budget on average.
			if st.avgUs > 5000 {
				t.Errorf("average tick %.1f µs exceeds 5 ms", st.avgUs)
			}
			if st.bP95 > 8000 {
				t.Errorf("batch p95 %.1f µs exceeds 8 ms", st.bP95)
			}
		})
	}
}
