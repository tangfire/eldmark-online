package game

import (
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §N: seeded weak-network replay with first-divergence reporting. The
// base script drives a sword player and a bow archer (quick arrows, volleys,
// slowing shots, dodges, charge cancellation) against the Ford Captain; a
// deterministic seeded network layer then drops, delays/reorders and
// duplicates inputs before they reach World.Step. Replaying the recorded
// effective inputs must be identical tick by tick; dropping one recorded
// press reports that exact tick as the first divergence.

func setupWeakNetWorld(w *World) {
	w.InstanceID = "weak#1"
	def := FordCaptain()
	def.MaxHealth = 1600
	def.RespawnTicks = 400
	w.SpawnNpc("Ford Captain", def, Vec3{0, 0, 0}, 0, 0)
	comp := forcedNpcDef(HollowGuard(), "light", 2000)
	comp.MaxHealth = 100_000
	w.SpawnNpc("Hollow Guard", comp, Vec3{6, 0, 6}, 0, 0)
	sword := highHealth(identify(w.SpawnPlayer("Sword", SideVardheim, Vec3{-0.8, 0, -3.5}, math.Pi, 0), "cr_ws", "u_ws", "c_ws"))
	bow := highHealth(identify(w.SpawnPlayer("Bow", SideVardheim, Vec3{0.8, 0, -3.5}, math.Pi, 0), "cr_wb", "u_wb", "c_wb"))
	bow.Combat.SetWeapon(BowWeapon())
	_ = sword
}

func weakNetScript(seed int64) (func(w *World, tick uint32) map[uint16]Input, *map[string]int) {
	rng := rand.New(rand.NewSource(seed))
	scheduled := map[uint32]map[uint16]Input{}
	counts := map[string]int{}
	return func(w *World, tick uint32) map[uint16]Input {
		var sword, bow, boss *Entity
		for _, id := range w.order {
			e := w.entities[id]
			if e.Type == EntityPlayer {
				if e.Name == "Bow" {
					bow = e
				} else {
					sword = e
				}
			}
			if e.Name == "Ford Captain" {
				boss = e
			}
		}
		base := map[uint16]Input{}
		if boss != nil && !boss.Dead {
			if sword != nil && !sword.Dead {
				pos, tpos := sword.Char.Pos, boss.Char.Pos
				dist := horizontalDist(pos, tpos)
				yaw := yawToward(pos, tpos)
				var mv int8
				if dist > 3.0 {
					mv = 127
				} else if dist < 2.5 {
					mv = -127
				}
				var btn uint16
				if dist <= 2.95 && tick%18 == uint32(sword.NetID)%18 {
					btn |= btnPrimary
				}
				if tick%240 == 100 { // dodge (i-frames) amid the fight
					btn |= btnDodge
				}
				if tick%240 == 40 { // charge then cancel early via release
					btn |= btnPrimary
				}
				base[sword.NetID] = Input{Tick: tick, MoveY: mv, Yaw: quantizeYaw(yaw), Buttons: btn}
			}
			if bow != nil && !bow.Dead {
				yaw, pitch := AimLookFor(bow.Char.Pos, boss.Char.Pos.Add(Vec3{0, 0.9, 0}), false)
				var btn uint16
				if tick%36 == uint32(bow.NetID)%36 {
					btn |= btnPrimary
				}
				if tick%150 == 20 {
					btn |= btnAbility1 // bow_volley
				}
				if tick%150 == 80 {
					btn |= btnAbility2 // bow_slowing_shot (status)
				}
				base[bow.NetID] = Input{Tick: tick, MoveY: 0, Yaw: quantizeYaw(yaw), Pitch: pitchQ(pitch), Buttons: btn}
			}
		}
		// Deterministic weak network: drop 8%, delay/reorder 12% (0..2
		// ticks), duplicate 5% (same input re-scheduled one tick later).
		// Iterate ids in sorted order so the RNG sequence is deterministic.
		ids := make([]int, 0, len(base))
		for id := range base {
			ids = append(ids, int(id))
		}
		sort.Ints(ids)
		for _, idInt := range ids {
			id := uint16(idInt)
			in := base[id]
			r := rng.Float64()
			if r < 0.08 {
				counts["dropped"]++
				continue
			}
			delay := uint32(0)
			if r < 0.20 {
				delay = uint32(rng.Intn(3))
				if delay > 0 {
					counts["delayed"]++
				}
			}
			schedule := func(due uint32, v Input) {
				if scheduled[due] == nil {
					scheduled[due] = map[uint16]Input{}
				}
				// A later arrival overwrites an older duplicate at the same
				// tick (the server applies one input per tick per entity).
				scheduled[due][id] = v
			}
			schedule(tick+delay, in)
			if rng.Float64() < 0.05 {
				counts["duplicated"]++
				schedule(tick+delay+1, in)
			}
		}
		out := map[uint16]Input{}
		if m := scheduled[tick]; m != nil {
			for id, v := range m {
				out[id] = v
			}
			delete(scheduled, tick)
		}
		return out
	}, &counts
}

func TestWeakNetSeededReplayFirstDivergence(t *testing.T) {
	const seed = int64(20261223)
	const ticks = 1700
	script, counts := weakNetScript(seed)
	timeline := recordCombatTimeline(setupWeakNetWorld, ticks, script)
	if len(timeline) != ticks {
		t.Fatalf("timeline ticks = %d, want %d", len(timeline), ticks)
	}
	// The recorded run must actually contain combat, arrows, status and
	// network impairment events.
	evCounts := map[string]int{}
	for _, rt := range timeline {
		for _, ev := range rt.Events {
			switch {
			case strings.Contains(ev, "kind=32") && strings.Contains(ev, "name=\"arrow\""):
				evCounts["arrows"]++
			case strings.HasPrefix(ev, "kind=1 "):
				evCounts["hits"]++
			case strings.HasPrefix(ev, "kind=2 "):
				evCounts["deaths"]++
			case strings.HasPrefix(ev, "kind=32"):
				evCounts["spawns"]++
			}
		}
	}
	if evCounts["hits"] == 0 || evCounts["arrows"] == 0 {
		t.Fatalf("weak-net timeline lacks combat/arrows: %v", evCounts)
	}
	if (*counts)["dropped"] == 0 || (*counts)["delayed"] == 0 || (*counts)["duplicated"] == 0 {
		t.Fatalf("weak-net impairment counters = %v, want dropped/delayed/duplicated > 0", *counts)
	}
	// Replay of the recorded effective inputs is identical.
	if diff := replayCombatTimeline(timeline, setupWeakNetWorld, nil); diff != nil {
		t.Fatalf("weak-net replay diverged:\n%s", diff.Error())
	}
	// A second independent recording with the same seed is identical.
	script2, counts2 := weakNetScript(seed)
	timeline2 := recordCombatTimeline(setupWeakNetWorld, ticks, script2)
	if fmt.Sprint(*counts2) != fmt.Sprint(*counts) {
		t.Fatalf("same-seed impairment counters differ: %v vs %v", *counts, *counts2)
	}
	for i := range timeline {
		if d := compareReplayTick(timeline[i], timeline2[i]); d != nil {
			t.Fatalf("two same-seed recordings diverged:\n%s", d.Error())
		}
	}
	// Perturbation: drop one real button from the first recorded input that
	// carries buttons; the comparator must report that exact tick and entity.
	var pertTick uint32
	var pertID uint16
	var pertBtn uint16
	for _, rt := range timeline {
		for id, in := range rt.Inputs {
			if in.Buttons != 0 {
				pertTick, pertID, pertBtn = rt.Tick, id, in.Buttons
				break
			}
		}
		if pertTick != 0 {
			break
		}
	}
	if pertTick == 0 {
		t.Fatal("no button input recorded to perturb")
	}
	diff := replayCombatTimeline(timeline, setupWeakNetWorld, func(tick uint32, in map[uint16]Input) map[uint16]Input {
		if tick == pertTick {
			v := in[pertID]
			v.Buttons &^= pertBtn
			in[pertID] = v
		}
		return in
	})
	if diff == nil {
		t.Fatal("dropped input was not detected as a divergence")
	}
	if diff.Tick != pertTick {
		t.Fatalf("first divergence tick = %d, want %d\n%s", diff.Tick, pertTick, diff.Error())
	}
	if !strings.Contains(diff.Field, fmt.Sprintf("entity:%d", pertID)) &&
		!strings.Contains(diff.Field, "events") {
		t.Fatalf("unexpected divergence field %q\n%s", diff.Field, diff.Error())
	}
	t.Logf("weak-net seeded replay: %d ticks identical, impairments=%v events=%v firstDivergence tick=%d field=%s",
		ticks, *counts, evCounts, diff.Tick, diff.Field)
}

// TestLongLifecycleBowStatusProjectileBounds runs multiple enter/leave,
// equipment snapshot, combat (sword + bow volley/slowing), potion status,
// dodge, death/respawn and fortress reset rounds and verifies every
// transient table stays bounded and returns to baseline.
func TestLongLifecycleBowStatusProjectileBounds(t *testing.T) {
	arena := VadoCourtyard()
	w := NewWorld(arena)
	w.InstanceID = "bounds#1"
	def := VadoFortDefinition()
	site := w.AddFortress(def, VadoFortressLayout(), 0)
	w.DrainEvents()
	gor0 := runtime.NumGoroutine()
	spawn := VadoSpawns()[0]
	rounds := 4
	const roundTicks = 500
	tick := uint32(0)
	maxEntities, maxProj, maxEffects, maxTokens, maxPending := 0, 0, 0, 0, 0
	for round := 0; round < rounds; round++ {
		// Fresh neutral garrison each round (full reset semantics).
		w.retireDefenders(site, tick+1)
		site.State.ResetToNeutral(def, int64(tick+1))
		w.spawnGarrison(site, tick+1, true)
		w.DrainEvents()
		sword := highHealth(identify(w.SpawnPlayer(fmt.Sprintf("S%d", round), SideVardheim, spawn.Pos, spawn.Yaw, tick+1),
			fmt.Sprintf("cr_s%d", round), fmt.Sprintf("u_s%d", round), fmt.Sprintf("c_s%d", round)))
		bow := highHealth(identify(w.SpawnPlayer(fmt.Sprintf("B%d", round), SideVardheim, spawn.Pos.Add(Vec3{X: 1.5}), spawn.Yaw, tick+1),
			fmt.Sprintf("cr_b%d", round), fmt.Sprintf("u_b%d", round), fmt.Sprintf("c_b%d", round)))
		bow.Combat.SetWeapon(BowWeapon())
		sword.Char.Grounded, bow.Char.Grounded = true, true
		sword.Combat.setCharges(0, 5)
		bow.Combat.setCharges(1, 5)
		// Apply an authoritative snapshot (increasing version) and statuses.
		w.ApplyCombatSnapshot(sword.NetID, CombatSnapshot{
			UserID: "u_s", CharacterID: "c_s", CharRef: fmt.Sprintf("cr_s%d", round), Version: int64(round + 1),
			Consumables: [2]int{5, 5},
			Stats:       CombatStats{PhysicalArmor: 484, ElementalArmor: 493, DamageScale: 1.0, Level: 2},
		})
		for i := 0; i < 12; i++ {
			w.ApplyStatus(bow, uint8(i%10+1), sword.NetID, tick+1, 300, 1, 0)
		}
		// Find a living hostile NPC target (captain or guard).
		roundEnd := tick + roundTicks
		for ; tick < roundEnd; tick++ {
			in := map[uint16]Input{}
			var target *Entity
			for _, id := range w.order {
				e := w.entities[id]
				if e.Type == EntityNpc && !e.Dead {
					target = e
					break
				}
			}
			if target != nil && !target.Dead {
				yaw, pitch := AimLookFor(bow.Char.Pos, target.Char.Pos.Add(Vec3{0, 0.9, 0}), false)
				var bbtn uint16
				if tick%36 == 0 {
					bbtn |= btnPrimary
				}
				if tick%120 == 20 {
					bbtn |= btnAbility1 // volley
				}
				if tick%120 == 70 {
					bbtn |= btnAbility2 // slowing shot
				}
				in[bow.NetID] = Input{Tick: tick, Yaw: quantizeYaw(yaw), Pitch: pitchQ(pitch), Buttons: bbtn}
				syaw := yawToward(sword.Char.Pos, target.Char.Pos)
				var sbtn uint16
				if tick%30 == 0 {
					sbtn |= btnPrimary
				}
				if tick%200 == 50 {
					sbtn |= btnDodge
				}
				if tick%200 == 120 {
					sbtn |= btnConsum1 // potion_regen status
				}
				in[sword.NetID] = Input{Tick: tick, MoveY: 0, Yaw: quantizeYaw(syaw), Buttons: sbtn}
			}
			w.Step(tick, in)
			for _, ev := range w.DrainEvents() {
				_ = ev
			}
			if len(w.entities) > maxEntities {
				maxEntities = len(w.entities)
			}
			if n := len(w.Projectiles()); n > maxProj {
				maxProj = n
			}
			if n := len(w.npcTokens); n > maxTokens {
				maxTokens = n
			}
			if n := len(w.pendingSpawns); n > maxPending {
				maxPending = n
			}
			for _, e := range w.entities {
				if len(e.Effects) > maxEffects {
					maxEffects = len(e.Effects)
				}
				if len(e.Effects) > CombatMaxEffectsPerEntity {
					t.Fatalf("entity %d effects=%d exceeds cap %d", e.NetID, len(e.Effects), CombatMaxEffectsPerEntity)
				}
			}
			if len(w.Projectiles()) > CombatMaxProjectilesPerZone {
				t.Fatalf("live projectiles=%d exceeds zone cap", len(w.Projectiles()))
			}
		}
		// Players leave at the round boundary; projectiles/statuses/tokens
		// of the leavers must be withdrawn.
		w.RemoveEntity(sword.NetID, protocol.DespawnLeave)
		w.RemoveEntity(bow.NetID, protocol.DespawnLeave)
		w.DrainEvents()
		if len(w.Projectiles()) != 0 {
			t.Fatalf("round %d: projectiles survived player leave: %d", round, len(w.Projectiles()))
		}
		if len(w.npcTokens) != 0 {
			t.Fatalf("round %d: tokens survived player leave: %d", round, len(w.npcTokens))
		}
		if len(w.pendingConsumes) != 0 {
			t.Fatalf("round %d: pending consumptions = %d", round, len(w.pendingConsumes))
		}
	}
	// Final reset returns the garrison to 4 guards + captain.
	w.retireDefenders(site, tick+1)
	site.State.ResetToNeutral(def, int64(tick+1))
	w.spawnGarrison(site, tick+1, true)
	w.DrainEvents()
	if len(site.guards) != 4 || len(site.defenders) != 5 || len(w.extras) != 0 || len(w.pendingSpawns) != 0 {
		t.Fatalf("final fortress state guards=%d defenders=%d extras=%d pending=%d",
			len(site.guards), len(site.defenders), len(w.extras), len(w.pendingSpawns))
	}
	if maxEntities > 40 || maxProj > CombatMaxProjectilesPerZone || maxEffects > CombatMaxEffectsPerEntity ||
		maxTokens > 16 || maxPending > 8 {
		t.Fatalf("bounds exceeded: entities=%d proj=%d effects=%d tokens=%d pending=%d",
			maxEntities, maxProj, maxEffects, maxTokens, maxPending)
	}
	if n := len(w.projectileQuarantine); n > ProjectileIDRange {
		t.Fatalf("projectile quarantine grew beyond id range: %d", n)
	}
	runtime.GC()
	gor1 := runtime.NumGoroutine()
	if gor1 > gor0+4 {
		t.Fatalf("goroutines leaked: %d -> %d", gor0, gor1)
	}
	c := w.ProjectileCounters()
	if c.Fired == 0 || c.Impact+c.Expired+c.Evicted == 0 {
		t.Fatalf("no projectile activity: %+v", c)
	}
	if sc := w.StatusCounters(); sc.Applied == 0 || sc.Removed == 0 {
		t.Fatalf("no status activity: %+v", sc)
	}
	t.Logf("long lifecycle: rounds=%d ticks=%d entitiesMax=%d projMax=%d effectsMax=%d tokensMax=%d pendingMax=%d projectiles=%+v statuses=%+v goroutines=%d->%d",
		rounds, tick, maxEntities, maxProj, maxEffects, maxTokens, maxPending, c, w.StatusCounters(), gor0, gor1)
}
