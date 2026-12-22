package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

func pitchQ(pitch float64) int16 {
	return int16(math.Round(pitch / (math.Pi / 2) * 32767))
}

func aimAt(feet, target Vec3) (uint16, int16) {
	yaw, pitch := AimLookFor(feet, target, false)
	return quantizeYaw(yaw), pitchQ(pitch)
}

type projEventLog struct {
	spawns   []EventBody
	despawns []EventBody
	hits     []EventBody
	byTick   map[uint32][]EventBody
}

func (l *projEventLog) add(ev EventBody) {
	if l.byTick == nil {
		l.byTick = map[uint32][]EventBody{}
	}
	l.byTick[ev.Tick] = append(l.byTick[ev.Tick], ev)
	switch {
	case ev.Kind == protocol.EventSpawn && ev.Name == ProjectileEventName:
		l.spawns = append(l.spawns, ev)
	case ev.Kind == protocol.EventDespawn:
		l.despawns = append(l.despawns, ev)
	case ev.Kind == protocol.EventHit:
		l.hits = append(l.hits, ev)
	}
}

func drainProjEvents(w *World, log *projEventLog) {
	for _, ev := range w.DrainEvents() {
		log.add(ev)
	}
}

func TestProjectileBallisticsQuantizationAndAimRay(t *testing.T) {
	// Ballistics.position: p0 + v0*t + (0, -1/2 g t^2, 0), t = ticks/60.
	p := &Projectile{Origin: Vec3{0, 1.4, 0}, Velocity: Vec3{0, 0, -45},
		Def: &ProjectileDef{ID: 1, Gravity: 6, RadiusM: 0.05, LifetimeTicks: 120}}
	at60 := p.PositionAt(60)
	if math.Abs(at60.Z-(-45)) > 1e-9 || math.Abs(at60.Y-(1.4-3.0)) > 1e-9 {
		t.Fatalf("position after 1s = %+v, want z=-45 y=-1.6", at60)
	}
	v := p.VelocityAt(30)
	if math.Abs(v.Y-(-3.0)) > 1e-9 || v.Z != -45 {
		t.Fatalf("velocity after 30 ticks = %+v, want y=-3 z=-45", v)
	}
	// Quantization: 1 cm position, 1 cm/s velocity, saturated.
	qp := projectileQuantizePos(Vec3{1.234, -0.005, 10.0})
	if qp.X != 1.23 || qp.Z != 10.0 || math.Abs(qp.Y-(-0.01)) > 1e-9 {
		t.Fatalf("quantized position = %+v", qp)
	}
	qv := projectileQuantizeVel(Vec3{45.004, -1.236, 500})
	if qv.X != 45.0 || qv.Y != -1.24 || qv.Z != 327.67 {
		t.Fatalf("quantized velocity = %+v", qv)
	}
	// AimRay.canonical: right shoulder offset, yaw 0 forward -Z.
	cam, fwd := aimCanonical(Vec3{0, 0, 0}, 0, 0, false)
	if math.Abs(cam.X-0.6) > 1e-9 || math.Abs(cam.Y-1.7) > 1e-9 || math.Abs(cam.Z) > 1e-9 {
		t.Fatalf("canonical camera = %+v, want (0.6,1.7,0)", cam)
	}
	if math.Abs(fwd.X) > 1e-9 || math.Abs(fwd.Y) > 1e-9 || math.Abs(fwd.Z-(-1)) > 1e-9 {
		t.Fatalf("canonical forward = %+v, want (0,0,-1)", fwd)
	}
	// AimLookFor round trip: the canonical ray passes through the target point.
	feet := Vec3{0, 10.2, -4}
	point := Vec3{0, 11.1, -6}
	yaw, pitch := AimLookFor(feet, point, false)
	cam2, fwd2 := aimCanonical(feet, yaw, pitch, false)
	to := point.Sub(cam2)
	dist := to.Dot(fwd2)
	closest := cam2.Add(fwd2.Scale(dist))
	if closest.Sub(point).Length() > 0.01 {
		t.Fatalf("AimLookFor missed: yaw=%.4f pitch=%.4f closest=%+v point=%+v", yaw, pitch, closest, point)
	}
}

func TestBowQuickProjectileFlightHitDamageDespawn(t *testing.T) {
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	dummy := w.SpawnDummy(Vec3{0, 0, -6}, math.Pi, 0)
	w.DrainEvents()
	yaw, pitch := aimAt(shooter.Char.Pos, dummy.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log projEventLog
	var flightTicks []uint32
	var flightZ []float64
	fired := false
	hitTick := uint32(0)
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
		} else if tick == 16 {
			// The commit tick uses the input applied at that tick: keep the
			// aim steady while the button is not held.
			in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
		}
		w.Step(tick, in)
		if len(w.Projectiles()) > 0 {
			fired = true
			flightTicks = append(flightTicks, tick)
			flightZ = append(flightZ, w.Projectiles()[0].Reached.Z)
		}
		for _, ev := range w.DrainEvents() {
			log.add(ev)
			if ev.Kind == protocol.EventHit && ev.Attacker == shooter.NetID {
				hitTick = tick
			}
		}
	}
	if !fired || len(log.spawns) != 1 || len(log.despawns) != 1 || len(log.hits) != 1 {
		t.Fatalf("fired=%v spawns=%d despawns=%d hits=%d", fired, len(log.spawns), len(log.despawns), len(log.hits))
	}
	sp, de, hit := log.spawns[0], log.despawns[0], log.hits[0]
	if sp.Target < FirstProjectileID || sp.Name != ProjectileEventName {
		t.Fatalf("projectile spawn event = %+v", sp)
	}
	if de.Target != sp.Target || de.Reason != DespawnImpact || de.Tick != hitTick {
		t.Fatalf("despawn = %+v, hitTick=%d", de, hitTick)
	}
	if hit.Target != dummy.NetID || hit.AttackID != 2 || hit.DamageType != 1 || hit.Amount != 60 ||
		hit.HitFlags != 0 {
		t.Fatalf("bow_quick hit = %+v, want 60 pierce attack 2", hit)
	}
	if dummy.Health != 300-60 {
		t.Fatalf("dummy health = %d, want 240", dummy.Health)
	}
	if hitTick <= sp.Tick || hitTick-sp.Tick > 15 {
		t.Fatalf("hit tick %d vs spawn tick %d (flight should be ~8 ticks at 45 m/s over 6 m)", hitTick, sp.Tick)
	}
	if len(flightTicks) < 3 || len(flightTicks) != len(log.byTick) && len(flightTicks) < 3 {
		t.Fatalf("flight ticks = %v", flightTicks)
	}
	for i := 1; i < len(flightZ); i++ {
		if flightZ[i] >= flightZ[i-1] {
			t.Fatalf("arrow did not advance along -Z: %v", flightZ)
		}
	}
	if len(w.Projectiles()) != 0 {
		t.Fatalf("projectile still live after impact: %d", len(w.Projectiles()))
	}
	c := w.ProjectileCounters()
	if c.Fired != 1 || c.Impact != 1 || c.CharacterHits != 1 || c.WorldHits != 0 || c.Peak != 1 {
		t.Fatalf("counters = %+v", c)
	}
	t.Logf("bow_quick: spawn=%d firstFlight=%d hit=%d despawn=%d amount=%d dummyHP=%d",
		sp.Tick, flightTicks[0], hitTick, de.Tick, hit.Amount, dummy.Health)
}

func TestBowDrawnChargedArrowDamageAndSpeed(t *testing.T) {
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	dummy := w.SpawnDummy(Vec3{0, 0, -8}, math.Pi, 0)
	w.DrainEvents()
	yaw, pitch := aimAt(shooter.Char.Pos, dummy.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log projEventLog
	var firedVel Vec3
	for tick := uint32(1); tick <= 110; tick++ {
		in := map[uint16]Input{}
		if tick <= 80 {
			in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
		} else {
			in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
		}
		w.Step(tick, in)
		if len(w.Projectiles()) > 0 && firedVel.Length() == 0 {
			firedVel = w.Projectiles()[0].Velocity
		}
		drainProjEvents(w, &log)
	}
	if len(log.spawns) != 1 || len(log.hits) != 1 {
		t.Fatalf("spawns=%d hits=%d, want 1/1", len(log.spawns), len(log.hits))
	}
	hit := log.hits[0]
	if hit.AttackID != 1 || hit.Amount != 180 {
		t.Fatalf("bow_drawn full charge hit = %+v, want attack 1 amount 180 (90 * 2.0)", hit)
	}
	if dummy.Health != 300-180 {
		t.Fatalf("dummy health = %d, want 120", dummy.Health)
	}
	// Full charge speed = 40 * charge_speed_scale 1.75 = 70 m/s (quantized
	// per axis: |v| within 0.05 of 70).
	speed := firedVel.Length()
	if math.Abs(speed-70.0) > 0.1 {
		t.Fatalf("charged arrow speed = %.3f, want 70", speed)
	}
	if len(log.despawns) != 1 || log.despawns[0].Reason != DespawnImpact {
		t.Fatalf("despawns = %+v", log.despawns)
	}
	t.Logf("bow_drawn: spawn=%d hit=%d amount=%d speed=%.2f", log.spawns[0].Tick, hit.Tick, hit.Amount, speed)
}

func TestProjectileThinWallAndHighSpeedOcclusion(t *testing.T) {
	// A 4 cm thin wall between shooter and target: even the 70 m/s charged
	// arrow (1.17 m per tick) is stopped by the continuous segment test.
	for _, charged := range []bool{false, true} {
		name := "quick"
		if charged {
			name = "charged"
		}
		t.Run(name, func(t *testing.T) {
			arena := Arena{FloorY: 0, Geometry: wallGeometry(Vec3{0, 2, -2.5}, Vec3{2, 2, 0.02})}
			w := NewWorld(arena)
			shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
			shooter.Combat.SetWeapon(BowWeapon())
			dummy := w.SpawnDummy(Vec3{0, 0, -6}, math.Pi, 0)
			w.DrainEvents()
			yaw, pitch := aimAt(shooter.Char.Pos, dummy.Char.Pos.Add(Vec3{0, 0.9, 0}))
			var log projEventLog
			lastReached := 0.0
			for tick := uint32(1); tick <= 120; tick++ {
				in := map[uint16]Input{}
				if charged {
					if tick <= 80 {
						in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
					} else {
						in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
					}
				} else if tick == 1 {
					in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
				} else if tick == 16 {
					in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
				}
				w.Step(tick, in)
				if live := w.Projectiles(); len(live) > 0 {
					lastReached = live[0].Reached.Z
				}
				drainProjEvents(w, &log)
			}
			if len(log.spawns) != 1 || len(log.hits) != 0 {
				t.Fatalf("wall did not stop arrow: spawns=%d hits=%d", len(log.spawns), len(log.hits))
			}
			if dummy.Health != 300 {
				t.Fatalf("dummy behind the thin wall took damage: health=%d", dummy.Health)
			}
			if len(log.despawns) != 1 || log.despawns[0].Reason != DespawnImpact {
				t.Fatalf("despawns = %+v", log.despawns)
			}
			c := w.ProjectileCounters()
			if c.WorldHits != 1 || c.CharacterHits != 0 {
				t.Fatalf("counters = %+v", c)
			}
			// The last started segment ended before the wall's near face
			// (z=-2.48) and the next segment crossed it and impacted.
			if lastReached <= -2.48 || lastReached < -3.0 {
				t.Fatalf("last reached z = %.3f, want just before the wall face -2.48", lastReached)
			}
			t.Logf("%s: spawn=%d despawn=%d worldHits=%d lastReachedZ=%.3f",
				name, log.spawns[0].Tick, log.despawns[0].Tick, c.WorldHits, lastReached)
		})
	}
}

func TestProjectileGateClosedOpenAndOwner(t *testing.T) {
	gateGeom := func() *Geometry {
		return &Geometry{
			boxes: []orientedBox{{
				center: Vec3{0, 2, -2}, axes: [3]Vec3{{X: 1}, {Y: 1}, {Z: 1}},
				half: Vec3{2, 2, 0.2}, vertical: true, realmGate: true,
				aabbMin: Vec3{-2, 0, -2.2}, aabbMax: Vec3{2, 4, -1.8},
			}},
			heightfield: &heightfieldDoc{Origin: [2]float64{-100, -100}, Step: 200, Width: 2, Depth: 2,
				Heights: []float64{0, 0, 0, 0}},
		}
	}
	shoot := func(gate *GateBlocker) (hits int, dummyHealth int, counters ProjectileCounters) {
		w := NewWorld(Arena{FloorY: 0, Geometry: gateGeom(), GateState: gate})
		shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		shooter.Combat.SetWeapon(BowWeapon())
		dummy := w.SpawnDummy(Vec3{0, 0, -5}, math.Pi, 0)
		w.DrainEvents()
		yaw, pitch := aimAt(shooter.Char.Pos, dummy.Char.Pos.Add(Vec3{0, 0.9, 0}))
		for tick := uint32(1); tick <= 60; tick++ {
			in := map[uint16]Input{}
			if tick == 1 {
				in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
			} else if tick == 16 {
				in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
			}
			w.Step(tick, in)
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit {
					hits++
				}
			}
		}
		return hits, dummy.Health, w.ProjectileCounters()
	}
	// Closed gate owned by the other realm blocks the Vardheim arrow.
	hits, hp, c := shoot(&GateBlocker{Owner: SideSolmarch, Broken: false})
	if hits != 0 || hp != 300 || c.WorldHits != 1 {
		t.Fatalf("closed enemy gate: hits=%d hp=%d counters=%+v", hits, hp, c)
	}
	// Broken (open) gate lets the arrow through.
	hits, hp, c = shoot(&GateBlocker{Owner: SideSolmarch, Broken: true})
	if hits != 1 || hp != 240 || c.CharacterHits != 1 {
		t.Fatalf("open gate: hits=%d hp=%d counters=%+v", hits, hp, c)
	}
	// The owner realm passes through its own closed gate.
	hits, hp, _ = shoot(&GateBlocker{Owner: SideVardheim, Broken: false})
	if hits != 1 || hp != 240 {
		t.Fatalf("owner realm gate: hits=%d hp=%d", hits, hp)
	}
	// Neutral-closed blocks every realm.
	hits, hp, _ = shoot(nil)
	if hits != 0 || hp != 300 {
		t.Fatalf("neutral-closed gate: hits=%d hp=%d", hits, hp)
	}
}

func TestProjectileFloorsCrossLevelAndLifetime(t *testing.T) {
	// Fired horizontally into the air over a flat floor: gravity 6 m/s^2
	// drops the arrow from y=1.4 to the floor (y=0) in ~0.68 s (41 ticks),
	// well before the 120-tick lifetime; it impacts the world (reason 4).
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	w.DrainEvents()
	var log projEventLog
	for tick := uint32(1); tick <= 100; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: quantizeYaw(math.Pi / 2)} // aim -X? yaw +90 -> forward (-1,0,0)
		} else if tick == 16 {
			in[shooter.NetID] = Input{Tick: tick, Yaw: quantizeYaw(math.Pi / 2)}
		}
		w.Step(tick, in)
		drainProjEvents(w, &log)
	}
	if len(log.spawns) != 1 || len(log.despawns) != 1 {
		t.Fatalf("spawns=%d despawns=%d", len(log.spawns), len(log.despawns))
	}
	if log.despawns[0].Reason != DespawnImpact {
		t.Fatalf("floor impact reason = %d, want 4 (impact)", log.despawns[0].Reason)
	}
	c := w.ProjectileCounters()
	if c.WorldHits != 1 || c.Expired != 0 {
		t.Fatalf("floor counters = %+v", c)
	}
	flight := log.despawns[0].Tick - log.spawns[0].Tick
	if flight < 35 || flight > 50 {
		t.Fatalf("floor flight ticks = %d, want ~41", flight)
	}

	// Lifetime expiration: shot aimed upward at max pitch over no floor reach
	// (no geometry and high floor removed) stays alive 120 ticks then
	// despawns with reason 5.
	w2 := NewWorld(Arena{HalfX: 1000, HalfZ: 1000, FloorY: 0})
	s2 := w2.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	s2.Combat.SetWeapon(BowWeapon())
	w2.DrainEvents()
	var log2 projEventLog
	for tick := uint32(1); tick <= 200; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[s2.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: 0, Pitch: 32767}
		} else if tick == 16 {
			in[s2.NetID] = Input{Tick: tick, Yaw: 0, Pitch: 32767}
		}
		w2.Step(tick, in)
		drainProjEvents(w2, &log2)
	}
	if len(log2.spawns) != 1 || len(log2.despawns) != 1 || log2.despawns[0].Reason != DespawnExpired {
		t.Fatalf("lifetime: spawns=%+v despawns=%+v", log2.spawns, log2.despawns)
	}
	// 120 flight segments (n = 0..119): the arrow expires on the segment
	// where n+1 == lifetime_ticks, 119 ticks after the spawn tick.
	if got := log2.despawns[0].Tick - log2.spawns[0].Tick; got != 119 {
		t.Fatalf("lifetime = %d ticks after spawn, want 119 (120 segments)", got)
	}
	if c2 := w2.ProjectileCounters(); c2.Expired != 1 || c2.WorldHits != 0 {
		t.Fatalf("lifetime counters = %+v", c2)
	}

	// Cross-level: a target below the floor is not hit; the arrow impacts
	// the floor first.
	w3 := NewWorld(Arena{FloorY: 0, Geometry: wallGeometry(Vec3{50, 50, 50}, Vec3{0.1, 0.1, 0.1})})
	s3 := w3.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	s3.Combat.SetWeapon(BowWeapon())
	below := w3.SpawnDummy(Vec3{0, -3, -5}, math.Pi, 0)
	w3.DrainEvents()
	yaw3, pitch3 := aimAt(s3.Char.Pos, below.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log3 projEventLog
	for tick := uint32(1); tick <= 80; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[s3.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw3, Pitch: pitch3}
		} else if tick == 16 {
			in[s3.NetID] = Input{Tick: tick, Yaw: yaw3, Pitch: pitch3}
		}
		w3.Step(tick, in)
		drainProjEvents(w3, &log3)
	}
	if len(log3.hits) != 0 || below.Health != 300 {
		t.Fatalf("arrow hit target below the floor: hits=%+v health=%d", log3.hits, below.Health)
	}
	if len(log3.despawns) != 1 || log3.despawns[0].Reason != DespawnImpact || w3.ProjectileCounters().WorldHits != 1 {
		t.Fatalf("cross-level despawns=%+v counters=%+v", log3.despawns, w3.ProjectileCounters())
	}
}

func TestProjectileFriendlyPassBlockDodgeAndSingleSettle(t *testing.T) {
	// Friendly body between shooter and enemy: the arrow passes through the
	// friend and hits the enemy once (no duplicate settlement).
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	friend := w.SpawnPlayer("Friend", SideVardheim, Vec3{0, 0, -2}, math.Pi, 0)
	enemy := w.SpawnPlayer("Enemy", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0)
	w.DrainEvents()
	yaw, pitch := aimAt(shooter.Char.Pos, enemy.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log projEventLog
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
		} else if tick == 16 {
			in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
		}
		w.Step(tick, in)
		drainProjEvents(w, &log)
	}
	if friend.Health != 100 {
		t.Fatalf("friendly body blocked/absorbed the arrow: friend health=%d", friend.Health)
	}
	if enemy.Health != 40 {
		t.Fatalf("enemy health = %d, want 40 (one 60 hit)", enemy.Health)
	}
	if len(log.hits) != 1 || log.hits[0].Target != enemy.NetID || log.hits[0].Amount != 60 ||
		log.hits[0].HitFlags != 0 {
		t.Fatalf("enemy hits = %+v, want one 60 unblocked (arrows do not backstab-crit)", log.hits)
	}
	if len(w.Projectiles()) != 0 {
		t.Fatal("projectile settled more than once / stayed live")
	}

	// Blocking target facing the arrow: full sword_shield block, stamina cost
	// 60, health untouched, BLOCKED flag.
	w2 := NewWorld(DefaultArena())
	sh2 := w2.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	sh2.Combat.SetWeapon(BowWeapon())
	blk := w2.SpawnPlayer("Blocker", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0)
	w2.DrainEvents()
	yaw2, pitch2 := aimAt(sh2.Char.Pos, blk.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log2 projEventLog
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[sh2.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw2, Pitch: pitch2}
			in[blk.NetID] = Input{Tick: tick, Buttons: btnBlock, Yaw: quantizeYaw(math.Pi)}
		} else {
			in[blk.NetID] = Input{Tick: tick, Buttons: btnBlock, Yaw: quantizeYaw(math.Pi)}
			if tick == 16 {
				in[sh2.NetID] = Input{Tick: tick, Yaw: yaw2, Pitch: pitch2}
			}
		}
		w2.Step(tick, in)
		drainProjEvents(w2, &log2)
	}
	if len(log2.hits) != 1 {
		t.Fatalf("block hits = %d, want 1", len(log2.hits))
	}
	h := log2.hits[0]
	if h.Amount != 0 || h.HitFlags != HitFlagBlocked || blk.Health != 100 || blk.Combat.Stamina != 1000-60 {
		t.Fatalf("arrow block: event=%+v health=%d stamina=%d", h, blk.Health, blk.Combat.Stamina)
	}

	// Dodge i-frames: a target backed against a wall dodges while the arrow
	// reaches it; the arrow ignores the invulnerable body and flies on.
	arena := Arena{FloorY: 0, Geometry: wallGeometry(Vec3{0, 2, -6.8}, Vec3{3, 2, 0.2})}
	w3 := NewWorld(arena)
	sh3 := w3.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	sh3.Combat.SetWeapon(BowWeapon())
	dodger := w3.SpawnPlayer("Dodger", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0) // faces +Z (shooter), backward dodge -Z into wall
	dodger.MaxHealth, dodger.Health = 1000, 1000
	w3.DrainEvents()
	yaw3, pitch3 := aimAt(sh3.Char.Pos, dodger.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log3 projEventLog
	// Fire at tick 16, arrival ~tick 24: start the dodge at tick 21 so its
	// i-frames [press+3, press+18) cover the arrival.
	for tick := uint32(1); tick <= 70; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[sh3.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw3, Pitch: pitch3}
		} else if tick == 16 {
			in[sh3.NetID] = Input{Tick: tick, Yaw: yaw3, Pitch: pitch3}
		}
		if tick == 19 {
			in[dodger.NetID] = Input{Tick: tick, Buttons: btnDodge, Yaw: quantizeYaw(math.Pi)}
		}
		w3.Step(tick, in)
		drainProjEvents(w3, &log3)
	}
	if len(log3.hits) != 0 || dodger.Health != 1000 {
		t.Fatalf("dodge i-frames did not avoid the arrow: hits=%+v health=%d", log3.hits, dodger.Health)
	}
	if c := w3.ProjectileCounters(); c.Invulnerable != 1 || c.CharacterHits != 0 {
		t.Fatalf("dodge counters = %+v, want Invulnerable=1", c)
	}
	// Same setup without dodging: the arrow lands.
	w4 := NewWorld(arena)
	sh4 := w4.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	sh4.Combat.SetWeapon(BowWeapon())
	d4 := w4.SpawnPlayer("Target", SideSolmarch, Vec3{0, 0, -6}, math.Pi, 0)
	w4.DrainEvents()
	yaw4, pitch4 := aimAt(sh4.Char.Pos, d4.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log4 projEventLog
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[sh4.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw4, Pitch: pitch4}
		} else if tick == 16 {
			in[sh4.NetID] = Input{Tick: tick, Yaw: yaw4, Pitch: pitch4}
		}
		w4.Step(tick, in)
		drainProjEvents(w4, &log4)
	}
	if len(log4.hits) != 1 || d4.Health != 40 {
		t.Fatalf("control shot: hits=%d health=%d", len(log4.hits), d4.Health)
	}
}

func TestProjectileShooterDeathLeaveAndCaps(t *testing.T) {
	// Shooter dies after firing: the arrow keeps the author copy and lands.
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	dummy := w.SpawnDummy(Vec3{0, 0, -6}, math.Pi, 0)
	w.DrainEvents()
	yaw, pitch := aimAt(shooter.Char.Pos, dummy.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log projEventLog
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
		} else if tick == 16 {
			in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
		}
		w.Step(tick, in)
		if tick == 17 {
			shooter.Dead = true
			shooter.Combat.ImposeDeath(tick)
		}
		drainProjEvents(w, &log)
	}
	if len(log.hits) != 1 || log.hits[0].Attacker != shooter.NetID || dummy.Health != 240 {
		t.Fatalf("arrow after shooter death: hits=%+v dummy=%d", log.hits, dummy.Health)
	}

	// Shooter leaves while the arrow is in flight: withdrawn with DESPAWN 5.
	w2 := NewWorld(DefaultArena())
	s2 := w2.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	s2.Combat.SetWeapon(BowWeapon())
	d2 := w2.SpawnDummy(Vec3{0, 0, -6}, math.Pi, 0)
	w2.DrainEvents()
	yaw2, pitch2 := aimAt(s2.Char.Pos, d2.Char.Pos.Add(Vec3{0, 0.9, 0}))
	var log2 projEventLog
	for tick := uint32(1); tick <= 40; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[s2.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw2, Pitch: pitch2}
		} else if tick == 16 {
			in[s2.NetID] = Input{Tick: tick, Yaw: yaw2, Pitch: pitch2}
		}
		w2.Step(tick, in)
		if tick == 17 {
			w2.RemoveEntity(s2.NetID, protocol.DespawnLeave)
		}
		drainProjEvents(w2, &log2)
	}
	if len(log2.hits) != 0 || d2.Health != 300 {
		t.Fatalf("arrow of leaver still hit: hits=%+v dummy=%d", log2.hits, d2.Health)
	}
	projDespawns := 0
	for _, de := range log2.despawns {
		if de.Target == log2.spawns[0].Target && de.Reason == DespawnExpired {
			projDespawns++
		}
	}
	if projDespawns != 1 || len(w2.Projectiles()) != 0 {
		t.Fatalf("leaver despawns=%+v live=%d", log2.despawns, len(w2.Projectiles()))
	}

	// Per-shooter cap 8: volley (3 arrows) fired repeatedly evicts the
	// oldest of that shooter with DESPAWN 5; zone never exceeds 8 here.
	w3 := NewWorld(DefaultArena())
	s3 := w3.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	s3.Combat.SetWeapon(BowWeapon())
	w3.DrainEvents()
	volley := abilityBowVolley
	for round := 0; round < 4; round++ {
		tick := uint32(1 + round*20)
		s3.Combat.Action = ActionAbility
		s3.Combat.Ability = volley
		s3.Combat.ActionTick = tick - uint32(volley.CastTicks)
		w3.fireProjectiles(tick, map[uint16]Input{s3.NetID: {Tick: tick}})
	}
	live := len(w3.Projectiles())
	if live != CombatMaxProjectilesPerShooter {
		t.Fatalf("per-shooter cap: live=%d, want %d", live, CombatMaxProjectilesPerShooter)
	}
	if w3.ProjectileCounters().Fired != 12 || w3.ProjectileCounters().Evicted != 4 {
		t.Fatalf("volley counters = %+v", w3.ProjectileCounters())
	}
	evicted := 0
	for _, ev := range w3.DrainEvents() {
		if ev.Kind == protocol.EventDespawn && ev.Reason == DespawnExpired {
			evicted++
		}
	}
	if evicted != 4 {
		t.Fatalf("eviction despawn events = %d, want 4", evicted)
	}
	// Zone cap 64: 30 shooters x 3 arrows -> 64 live, older ones evicted.
	w4 := NewWorld(Arena{HalfX: 100, HalfZ: 100, FloorY: -1000})
	var shooters []*Entity
	for i := 0; i < 30; i++ {
		s := w4.SpawnPlayer("A", SideVardheim, Vec3{X: float64(i), Y: 10, Z: 0}, 0, 0)
		s.Combat.SetWeapon(BowWeapon())
		shooters = append(shooters, s)
	}
	w4.DrainEvents()
	tick4 := uint32(1)
	inputs := map[uint16]Input{}
	for _, s := range shooters {
		s.Combat.Action = ActionAbility
		s.Combat.Ability = volley
		s.Combat.ActionTick = tick4 - uint32(volley.CastTicks)
		inputs[s.NetID] = Input{Tick: tick4}
	}
	w4.fireProjectiles(tick4, inputs)
	if got := len(w4.Projectiles()); got != CombatMaxProjectilesPerZone {
		t.Fatalf("zone cap: live=%d, want %d", got, CombatMaxProjectilesPerZone)
	}
	if w4.ProjectileCounters().Fired != 90 || w4.ProjectileCounters().Evicted != 90-CombatMaxProjectilesPerZone {
		t.Fatalf("zone cap counters = %+v", w4.ProjectileCounters())
	}
}

func TestProjectileAbilityVolleyFanSpread(t *testing.T) {
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	w.DrainEvents()
	volley := abilityBowVolley
	tick := uint32(1)
	shooter.Combat.Action = ActionAbility
	shooter.Combat.Ability = volley
	shooter.Combat.ActionTick = tick - uint32(volley.CastTicks)
	w.fireProjectiles(tick, map[uint16]Input{shooter.NetID: {Tick: tick}})
	live := w.Projectiles()
	if len(live) != 3 {
		t.Fatalf("volley arrows = %d, want 3", len(live))
	}
	// Yaw angles of the three arrows differ by the 7 degree spread.
	var yaws []float64
	for _, p := range live {
		if p.Attack.ID != 16387 || p.Attack.BaseDamage != 55 || p.Def.ID != 1 {
			t.Fatalf("volley projectile = %+v attack=%+v", p, p.Attack)
		}
		yaws = append(yaws, math.Atan2(-p.Velocity.X, -p.Velocity.Z))
	}
	// The fan rotates around the aim direction: each arrow's horizontal
	// direction differs from the next by ~7 degrees.
	sortFloat := func(v []float64) {
		for i := 0; i < len(v); i++ {
			for j := i + 1; j < len(v); j++ {
				if v[j] < v[i] {
					v[i], v[j] = v[j], v[i]
				}
			}
		}
	}
	sortFloat(yaws)
	d1 := (yaws[1] - yaws[0]) * 180 / math.Pi
	d2 := (yaws[2] - yaws[1]) * 180 / math.Pi
	if math.Abs(d1-7) > 0.5 || math.Abs(d2-7) > 0.5 {
		t.Fatalf("volley spread angles = %.2f, %.2f, want ~7", d1, d2)
	}
	events := w.DrainEvents()
	spawns := 0
	for _, ev := range events {
		if ev.Kind == protocol.EventSpawn && ev.Name == ProjectileEventName {
			spawns++
		}
	}
	if spawns != 3 {
		t.Fatalf("volley spawn events = %d, want 3", spawns)
	}
}

func TestProjectileMovingTargetIntercept(t *testing.T) {
	w := NewWorld(DefaultArena())
	shooter := w.SpawnPlayer("Archer", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	shooter.Combat.SetWeapon(BowWeapon())
	// Target starts slightly right of the crosshair point (0,0.9,-6) and
	// runs left across the arrow path from the fire tick on.
	target := w.SpawnPlayer("Runner", SideSolmarch, Vec3{0.7, 0, -6}, math.Pi, 0)
	target.MaxHealth, target.Health = 1000, 1000
	w.DrainEvents()
	yaw, pitch := aimAt(shooter.Char.Pos, Vec3{0, 0.9, -6})
	var log projEventLog
	for tick := uint32(1); tick <= 60; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[shooter.NetID] = Input{Tick: tick, Buttons: btnPrimary, Yaw: yaw, Pitch: pitch}
		} else if tick == 16 {
			in[shooter.NetID] = Input{Tick: tick, Yaw: yaw, Pitch: pitch}
		}
		if tick >= 16 && tick <= 26 {
			in[target.NetID] = Input{Tick: tick, MoveX: -127, Yaw: 0}
		}
		w.Step(tick, in)
		drainProjEvents(w, &log)
	}
	if len(log.hits) != 1 || log.hits[0].Target != target.NetID || log.hits[0].Amount != 60 {
		t.Fatalf("moving target hit = %+v", log.hits)
	}
	if target.Health != 940 {
		t.Fatalf("moving target health = %d, want 940", target.Health)
	}
	if target.Char.Pos.X >= 0.7 {
		t.Fatalf("target did not move across the path: x=%.3f", target.Char.Pos.X)
	}
	t.Logf("moving target hit at tick %d, target x=%.3f", log.hits[0].Tick, target.Char.Pos.X)
}
