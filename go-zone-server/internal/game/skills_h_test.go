package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

func TestBowVolleyFanSpreadSingleSettleAndCooldown(t *testing.T) {
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	target := w.SpawnPlayer("Target", SideSolmarch, Vec3{0, 0, -2.5}, math.Pi, 0)
	target.MaxHealth, target.Health = 1000, 1000
	w.DrainEvents()
	aimYaw, aimPitch := aimAt(shooter.Char.Pos, Vec3{0, 0.9, -2.5})
	var spawns, despawns, hits []EventBody
	casts := []uint32{}
	for tick := uint32(1); tick <= 650; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 || tick == 100 || tick == 619 {
			btn = btnAbility1 // slot 0 = bow_volley
		}
		in[shooter.NetID] = Input{Tick: tick, Buttons: btn, Yaw: aimYaw, Pitch: aimPitch}
		w.Step(tick, in)
		if shooter.Combat.Action == ActionAbility && shooter.Combat.ActionTick == tick && btn == btnAbility1 {
			casts = append(casts, tick)
		}
		for _, ev := range w.DrainEvents() {
			switch {
			case ev.Kind == protocol.EventSpawn && ev.Name == ProjectileEventName:
				spawns = append(spawns, ev)
			case ev.Kind == protocol.EventDespawn && (ev.Reason == 4 || ev.Reason == 5):
				despawns = append(despawns, ev)
			case ev.Kind == protocol.EventHit && ev.Attacker == shooter.NetID:
				hits = append(hits, ev)
			}
		}
	}
	// First volley at commit tick 19: 3 arrows spread 7 degrees, each one
	// base 55 pierce (attack 16387); at 2.5 m all three hit the target once.
	firstSpawns := 0
	for _, sp := range spawns {
		if sp.Tick == 19 {
			firstSpawns++
		}
	}
	if firstSpawns != 3 {
		t.Fatalf("first volley spawns at tick 19 = %d, want 3", firstSpawns)
	}
	firstHits := 0
	for _, h := range hits {
		if h.Tick <= 40 {
			firstHits++
			if h.AttackID != 16387 || h.Amount != 55 || h.DamageType != 1 || h.HitFlags != 0 {
				t.Fatalf("volley hit = %+v, want 55 pierce attack 16387", h)
			}
		}
	}
	if firstHits != 3 {
		t.Fatalf("first volley hits = %d, want 3 (each arrow settles once)", firstHits)
	}
	// Every projectile spawn has exactly one despawn with impact reason.
	despByID := map[uint16]int{}
	for _, de := range despawns {
		despByID[de.Target]++
		if de.Reason != DespawnImpact {
			t.Fatalf("volley arrow despawn = %+v", de)
		}
	}
	seenSpawnIDs := map[uint16]bool{}
	for _, sp := range spawns {
		if seenSpawnIDs[sp.Target] {
			t.Fatalf("duplicate projectile id %d", sp.Target)
		}
		seenSpawnIDs[sp.Target] = true
		if despByID[sp.Target] != 1 {
			t.Fatalf("projectile %d despawns = %d, want 1", sp.Target, despByID[sp.Target])
		}
	}
	if target.Health != 1000-165*2 {
		t.Fatalf("target health after two volleys = %d, want %d", target.Health, 1000-330)
	}
	// Cooldown 600 from commit tick 19 -> ready 619; tick 100 refused.
	if len(casts) != 2 || casts[0] != 1 || casts[1] != 619 {
		t.Fatalf("volley casts = %v, want [1 619]", casts)
	}
	if !w2CastAt(spawns, 619+18, 3) {
		t.Fatalf("second volley did not spawn 3 arrows at tick %d", 619+18)
	}
	t.Logf("bow_volley: spawns=%d hits=%d casts=%v targetHP=%d", len(spawns), len(hits), casts, target.Health)
}

func w2CastAt(spawns []EventBody, tick uint32, n int) bool {
	count := 0
	for _, sp := range spawns {
		if sp.Tick == tick {
			count++
		}
	}
	return count == n
}

func TestBowEvasiveShotBackwardDashProjectileAndWallStop(t *testing.T) {
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	target := w.SpawnPlayer("Target", SideSolmarch, Vec3{0, 0, -5}, math.Pi, 0)
	target.MaxHealth, target.Health = 1000, 1000
	w.DrainEvents()
	aimYaw, aimPitch := aimAt(shooter.Char.Pos, Vec3{0, 0.9, -5})
	var spawns, hits []EventBody
	casts := []uint32{}
	maxZ := 0.0
	zAtCommit := 0.0
	for tick := uint32(1); tick <= 120; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 || tick == 100 {
			btn = btnAbility3 // slot 2 = bow_evasive_shot
		}
		in[shooter.NetID] = Input{Tick: tick, Buttons: btn, Yaw: aimYaw, Pitch: aimPitch}
		w.Step(tick, in)
		if shooter.Combat.Action == ActionAbility && shooter.Combat.ActionTick == tick && btn == btnAbility3 {
			casts = append(casts, tick)
		}
		if shooter.Char.Pos.Z > maxZ {
			maxZ = shooter.Char.Pos.Z
		}
		if tick == 19 {
			zAtCommit = shooter.Char.Pos.Z
		}
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventSpawn && ev.Name == ProjectileEventName {
				spawns = append(spawns, ev)
			}
			if ev.Kind == protocol.EventHit && ev.Attacker == shooter.NetID {
				hits = append(hits, ev)
			}
		}
	}
	// Backward dash: 4m over the 18 ticks before the shot (from z=0 to z=4
	// at the commit tick; a little momentum carries afterwards).
	if math.Abs(zAtCommit-4.0) > 0.15 {
		t.Fatalf("evasive backward dash z at commit = %.3f (max %.3f), want ~4.0", zAtCommit, maxZ)
	}
	// The shot fires at the commit tick (1+18=19) from the new position and
	// still aims forward at the target: 60 pierce, attack 16385.
	if len(spawns) != 1 || spawns[0].Tick != 19 {
		t.Fatalf("evasive shot spawns = %+v, want one at tick 19", spawns)
	}
	if math.Abs(spawns[0].Z-4.0) > 0.3 {
		t.Fatalf("evasive shot origin z = %.2f, want from the dashed position (~4)", spawns[0].Z)
	}
	if len(hits) != 1 || hits[0].AttackID != 16385 || hits[0].Amount != 60 || hits[0].DamageType != 1 {
		t.Fatalf("evasive shot hit = %+v, want 60 pierce attack 16385", hits)
	}
	if target.Health != 940 {
		t.Fatalf("target health = %d, want 940", target.Health)
	}
	// Cooldown 840 from commit tick 19: tick 100 refused.
	if len(casts) != 1 || casts[0] != 1 {
		t.Fatalf("evasive casts = %v, want [1]", casts)
	}
	if shooter.Combat.AbilityReady[2] != 19+840 {
		t.Fatalf("evasive cooldown ready = %d, want %d", shooter.Combat.AbilityReady[2], 19+840)
	}

	// Wall behind the shooter stops the backward dash before it passes.
	arena := Arena{FloorY: 0, Geometry: wallGeometry(Vec3{0, 2, 2}, Vec3{2, 2, 0.2})}
	w2 := NewWorld(arena)
	s2 := w2.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	s2.Combat.SetWeapon(BowWeapon())
	d2 := w2.SpawnDummy(Vec3{0, 0, -5}, math.Pi, 0)
	w2.DrainEvents()
	y2, p2 := aimAt(s2.Char.Pos, Vec3{0, 0.9, -5})
	maxZ2 := 0.0
	var hits2 []EventBody
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 {
			btn = btnAbility3
		}
		in[s2.NetID] = Input{Tick: tick, Buttons: btn, Yaw: y2, Pitch: p2}
		w2.Step(tick, in)
		if s2.Char.Pos.Z > maxZ2 {
			maxZ2 = s2.Char.Pos.Z
		}
		for _, ev := range w2.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == s2.NetID {
				hits2 = append(hits2, ev)
			}
		}
	}
	// Wall near face z=1.8; capsule radius 0.4 stops the feet around 1.4.
	if maxZ2 > 1.55 {
		t.Fatalf("evasive dash went into/through the wall: max z=%.3f", maxZ2)
	}
	if maxZ2 < 1.0 {
		t.Fatalf("evasive dash did not approach the wall: max z=%.3f", maxZ2)
	}
	if len(hits2) != 1 || d2.Health != 300-60 {
		t.Fatalf("evasive shot after wall stop: hits=%+v dummy=%d", hits2, d2.Health)
	}
	t.Logf("bow_evasive_shot: maxZ=%.2f wallMaxZ=%.2f", maxZ, maxZ2)
}

func TestShieldRushDashStaggerKnockbackHyperArmorWallAndCooldown(t *testing.T) {
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("Rusher", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	target := w.SpawnPlayer("Target", SideSolmarch, Vec3{0, 0, -5}, math.Pi, 0)
	target.MaxHealth, target.Health = 1000, 1000
	w.DrainEvents()
	var hits []EventBody
	hitTick := uint32(0)
	minPZ := 0.0
	zAtDashEnd := 0.0
	for tick := uint32(1); tick <= 120; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 || tick == 100 {
			btn = btnAbility2 // slot 1 = shield_rush
		}
		in[p.NetID] = Input{Tick: tick, Buttons: btn, Yaw: 0}
		w.Step(tick, in)
		if p.Char.Pos.Z < minPZ {
			minPZ = p.Char.Pos.Z
		}
		if tick == 33 {
			zAtDashEnd = p.Char.Pos.Z
		}
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == p.NetID {
				hits = append(hits, ev)
				if hitTick == 0 {
					hitTick = tick
				}
			}
		}
	}
	if len(hits) != 1 {
		t.Fatalf("shield_rush hits = %d, want 1: %+v", len(hits), hits)
	}
	h := hits[0]
	if h.AttackID != 16391 || h.Amount != 50 || h.DamageType != 2 || h.HitFlags != 0 {
		t.Fatalf("shield_rush hit = %+v, want 50 blunt attack 16391", h)
	}
	if target.Health != 950 {
		t.Fatalf("target health = %d, want 950", target.Health)
	}
	// 24 dash ticks at 15 m/s = 6 m forward (through the target position);
	// measured on the last dash tick before momentum decays afterwards.
	if zAtDashEnd > -5.85 || zAtDashEnd < -6.2 {
		t.Fatalf("shield_rush dash end z = %.3f (min %.3f), want ~-6.0", zAtDashEnd, minPZ)
	}
	// The target was staggered 24 ticks and pushed away from the attacker.
	if target.Combat.Action != ActionStagger && target.Combat.CCUntilTick > hitTick+24 {
		t.Fatalf("rush stagger state: action=%v until=%d hit=%d", target.Combat.Action, target.Combat.CCUntilTick, hitTick)
	}
	if target.Combat.CCUntilTick != hitTick+24 {
		t.Fatalf("stagger until = %d, want %d", target.Combat.CCUntilTick, hitTick+24)
	}
	if target.Char.Pos.Z > -5.3 {
		t.Fatalf("rush knockback did not push target away: z=%.3f (start -5)", target.Char.Pos.Z)
	}
	// Cooldown 960 from commit tick 10 (1+9): ready 970; tick 100 refused.
	if p.Combat.AbilityReady[1] != 10+960 {
		t.Fatalf("rush cooldown ready = %d, want %d", p.Combat.AbilityReady[1], 10+960)
	}

	// Hyper armor during the rush: an enemy hit with stagger does not stop it.
	w2 := NewWorld(DefaultArena())
	p2 := w2.SpawnPlayer("Rusher", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	enemy := w2.SpawnPlayer("Enemy", SideSolmarch, Vec3{1.5, 0, -1}, math.Pi, 0)
	w2.DrainEvents()
	staggerAtk := *LightCombo[0]
	staggerAtk.StaggerTicks = 24
	for tick := uint32(1); tick <= 12; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 {
			btn = btnAbility2
		}
		in[p2.NetID] = Input{Tick: tick, Buttons: btn, Yaw: 0}
		w2.Step(tick, in)
		if tick == 8 { // rel 7: inside the rush active window (cast 9 starts at rel 9? use tick 11 rel10)
			// applied at tick 11 below instead
		}
		if tick == 11 {
			if p2.Combat.Action != ActionAbility || !p2.Combat.HyperArmorAt(tick) {
				t.Fatalf("rush not in hyper armor at tick %d: action=%v", tick, p2.Combat.Action)
			}
			w2.DrainEvents()
			w2.applyHitAt(enemy, p2, &staggerAtk, tick, enemy.Char.Pos, p2.Char.Pos, p2.Char.Yaw)
			if p2.Combat.Action == ActionStagger {
				t.Fatalf("hyper armor rush was staggered")
			}
		}
	}

	// Wall in front stops the dash before it, and the target behind it is
	// out of the 1.8 m rush shape.
	arena := Arena{FloorY: 0, Geometry: wallGeometry(Vec3{0, 2, -4}, Vec3{3, 2, 0.2})}
	w3 := NewWorld(arena)
	p3 := w3.SpawnPlayer("Rusher", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	behind := w3.SpawnPlayer("Behind", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0)
	behind.MaxHealth, behind.Health = 1000, 1000
	w3.DrainEvents()
	minZ3 := 0.0
	hitBehind := false
	for tick := uint32(1); tick <= 80; tick++ {
		in := map[uint16]Input{}
		btn := uint16(0)
		if tick == 1 {
			btn = btnAbility2
		}
		in[p3.NetID] = Input{Tick: tick, Buttons: btn, Yaw: 0}
		w3.Step(tick, in)
		if p3.Char.Pos.Z < minZ3 {
			minZ3 = p3.Char.Pos.Z
		}
		for _, ev := range w3.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Target == behind.NetID && ev.Attacker == p3.NetID {
				hitBehind = true
			}
		}
	}
	// Wall near face z=-3.8, capsule radius 0.4 -> feet stop around -3.4.
	if minZ3 < -3.55 {
		t.Fatalf("shield_rush crossed the wall: min z=%.3f", minZ3)
	}
	if minZ3 > -2.5 {
		t.Fatalf("shield_rush did not move toward the wall: min z=%.3f", minZ3)
	}
	if hitBehind || behind.Health != 1000 {
		t.Fatalf("rush hit through/behind wall: hit=%v health=%d", hitBehind, behind.Health)
	}
	t.Logf("shield_rush: hitTick=%d endZ=%.2f minZ=%.2f wallStopZ=%.2f", hitTick, zAtDashEnd, minPZ, minZ3)
}

func TestShieldWallBlocksArrowsHeadOnFrontalOnlyAndReleaseCooldown(t *testing.T) {
	runWall := func(enemyAt Vec3, releaseAt uint32, secondPressTick uint32, pStamina int, ticks uint32) (
		p *Entity, e *Entity, evs []EventBody, c ProjectileCounters, w *World,
	) {
		w = NewWorld(DefaultArena())
		p = w.SpawnPlayer("Wall", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		e = w.SpawnPlayer("Archer", SideSolmarch, enemyAt, math.Pi, 0)
		e.Combat.SetWeapon(BowWeapon())
		p.MaxHealth, p.Health = 1000, 1000
		p.Combat.Stamina = pStamina
		p.Combat.StaminaRegenTick = 100000 // isolate the block cost from regen
		e.MaxHealth, e.Health = 1000, 1000
		w.DrainEvents()
		aimYaw, aimPitch := aimAt(e.Char.Pos, p.Char.Pos.Add(Vec3{0, 0.9, 0}))
		for tick := uint32(1); tick <= ticks; tick++ {
			in := map[uint16]Input{}
			pbtn := uint16(0)
			if tick >= 1 && tick < releaseAt {
				pbtn = btnAbility3 // slot 2 = shield_wall, held channel
			}
			in[p.NetID] = Input{Tick: tick, Buttons: pbtn, Yaw: 0}
			ebtn := uint16(0)
			if tick == 1 || tick == secondPressTick {
				ebtn = btnPrimary
			}
			in[e.NetID] = Input{Tick: tick, Buttons: ebtn, Yaw: aimYaw, Pitch: aimPitch}
			w.Step(tick, in)
			evs = append(evs, w.DrainEvents()...)
		}
		c = w.ProjectileCounters()
		return
	}
	// Enemy in front (z=-5) shooting towards +Z into the wall face at z=-0.7:
	// arrow is blocked by the wall box: no damage, 36 stamina (60 * 0.6),
	// BLOCKED hit event, wall block counter 1.
	p, e, evs, c, w := runWall(Vec3{0, 0, -5}, 10000, 1000, 1000, 30)
	_ = e
	var hits []EventBody
	for _, ev := range evs {
		if ev.Kind == protocol.EventHit {
			hits = append(hits, ev)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("front wall hits = %d, want 1 blocked: %+v", len(hits), hits)
	}
	h := hits[0]
	if h.Target != p.NetID || h.Amount != 0 || h.HitFlags != HitFlagBlocked || h.AttackID != 2 {
		t.Fatalf("wall block event = %+v, want 0 BLOCKED arrow attack 2", h)
	}
	if p.Health != 1000 || p.Combat.Stamina != 1000-36 {
		t.Fatalf("wall block state: health=%d stamina=%d, want 1000 / 964", p.Health, p.Combat.Stamina)
	}
	if c.WallBlocks != 1 || c.WallBlocks+c.CharacterHits != 1 {
		t.Fatalf("wall counters = %+v", c)
	}
	if p.Combat.Action != ActionAbility || !p.Combat.IsBlockingChannel(30) {
		t.Fatalf("shield wall not channeling after block: action=%v", p.Combat.Action)
	}
	_ = w

	// Release the channel at tick 50: cooldown set at release (50 + 1080),
	// then the second arrow (fired after the release) hits the open target.
	p2, _, evs2, c2, _ := runWall(Vec3{0, 0, -5}, 50, 55, 1000, 130)
	var blockHit, openHit *EventBody
	for i := range evs2 {
		if evs2[i].Kind == protocol.EventHit && evs2[i].Target == p2.NetID {
			if evs2[i].HitFlags&HitFlagBlocked != 0 {
				blockHit = &evs2[i]
			} else {
				openHit = &evs2[i]
			}
		}
	}
	if blockHit == nil || openHit == nil {
		t.Fatalf("release test hits: block=%v open=%v full=%+v", blockHit, openHit, evs2)
	}
	if openHit.Amount != 60 || p2.Health != 1000-60 {
		t.Fatalf("open hit after release: event=%+v health=%d", openHit, p2.Health)
	}
	if p2.Combat.AbilityReady[2] != 50+1080 {
		t.Fatalf("shield_wall cooldown ready = %d, want %d", p2.Combat.AbilityReady[2], 50+1080)
	}
	if c2.WallBlocks != 1 || c2.CharacterHits != 1 {
		t.Fatalf("release counters = %+v", c2)
	}

	// Guard break by the wall: stamina 10 < 36 needed; partial absorb and
	// stun, which breaks the channel.
	p3, _, evs3, c3, _ := runWall(Vec3{0, 0, -5}, 10000, 1000, 10, 30)
	var gb *EventBody
	for i := range evs3 {
		if evs3[i].Kind == protocol.EventHit && evs3[i].Target == p3.NetID {
			gb = &evs3[i]
		}
	}
	if gb == nil || gb.HitFlags != HitFlagBlocked|HitFlagGuardBreak {
		t.Fatalf("wall guard break event = %+v full=%+v", gb, evs3)
	}
	if p3.Combat.Stamina != 0 || p3.Health >= 1000 || p3.Combat.Action != ActionStun {
		t.Fatalf("wall guard break state: stamina=%d health=%d action=%v", p3.Combat.Stamina, p3.Health, p3.Combat.Action)
	}
	if c3.WallBlocks != 1 {
		t.Fatalf("guard break wall counter = %+v", c3)
	}

	// An arrow from behind is not stopped by the wall (the wall covers the
	// front) and does not get the 180-degree channel block either.
	p4, _, evs4, c4, _ := runWall(Vec3{0, 0, 5}, 10000, 1000, 1000, 30)
	var backHit *EventBody
	for i := range evs4 {
		if evs4[i].Kind == protocol.EventHit && evs4[i].Target == p4.NetID {
			backHit = &evs4[i]
		}
	}
	if backHit == nil || backHit.HitFlags != 0 || backHit.Amount != 60 || p4.Health != 940 {
		t.Fatalf("back arrow vs wall: hit=%+v health=%d", backHit, p4.Health)
	}
	if c4.WallBlocks != 0 || c4.CharacterHits != 1 {
		t.Fatalf("back arrow counters = %+v", c4)
	}
	t.Logf("shield_wall: front block stamina=964, open=940, guardBreak stun, back=%d", p4.Health)
}
