package e2e

import (
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/transport"
	"github.com/tangfire/tickfire/zone"
)

// The server-side wire acceptance for the M5 fortress slice (gate attacked,
// capture progress, faction switch, event broadcast, NPC respawn, snapshot
// records) over the real UDP protocol. The state machine itself is pinned by
// internal/game/fortress_test.go; here the players are protocol bots.

// startFortressZone builds the world WITH the fortress slice (and its
// garrison disarmed for the test) before the actor starts — the world is the
// actor's once the zone runs, so everything is configured up front. Timers
// are the test-scaled definition (the original tables stay in unit tests).
func startFortressZone(t *testing.T) *zoneFixture {
	t.Helper()
	tx, err := transport.ListenUDP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metrics := zone.NewMetrics()
	world := game.NewWorld(game.VadoCourtyard())
	world.SpawnDummy(game.VadoDummyPos(), 0, 0)
	def := game.VadoFortDefinition()
	def.GateHealth = 100   // ~3 sword hits through the structure multiplier
	def.CaptureSeconds = 3 // P = 2160: one attacker finishes in 3 s
	def.ConsolidationSeconds = 2
	def.GuardRespawnSec = 2
	def.CaptainRespawnSec = 4
	world.AddFortress(def, game.VadoFortressLayout(), 0)
	world.SetRespawnTable(game.VadoRespawnTable())
	// Disarm the initial garrison so the bots can kill it without being hit
	// (test-override pattern of the M5 NPC duel).
	for _, e := range world.Entities() {
		if e.Npc != nil {
			disarmNPC(e)
		}
	}
	adapter := game.NewAdapter(world, game.VadoSpawns())
	actor := zone.NewActor(zone.Config{
		ZoneID:   "vado_gris",
		TickRate: 60,
		Verifier: auth.NewVerifier(testKey, "vado_gris"),
		Metrics:  metrics,
	}, adapter, tx)
	stop := make(chan struct{})
	go zone.ReadLoop(tx, actor, stop)
	go actor.Run(stop)
	t.Cleanup(func() {
		close(stop)
		_ = tx.Close()
	})
	return &zoneFixture{addr: tx.LocalAddr(), metrics: metrics, wire: tx, world: world,
		stop: func() { close(stop); tx.Close() }}
}

// disarmNPC makes an NPC harmless: no perception, attack delays it will
// never reach, one health (the same test-override pattern as the M5 duel).
func disarmNPC(e *game.Entity) {
	e.Npc.Def.PerceptionRadius = 0
	e.Npc.Def.AwarenessRadius = 0
	e.Npc.Def.FirstAttackMinTicks = 1 << 20
	e.Npc.Def.FirstAttackMaxTicks = 1 << 20
	e.Npc.Def.AttackGapMinTicks = 1 << 20
	e.Npc.Def.AttackGapMaxTicks = 1 << 20
	e.Health = 1
}

// keepAliveTick advances the bot's input stream (neutral) so a wait loop
// never trips the 10 s silence timeout or starves circle presence.
func keepAliveTick(b *bot) {
	b.mu.Lock()
	var tick uint32
	var yaw uint16
	if n := len(b.snapshots); n > 0 {
		s := b.snapshots[n-1]
		tick = s.ServerTick + 8
		yaw = s.Own.Yaw
	}
	b.mu.Unlock()
	if tick > 0 {
		_ = b.inputBatch(tick, []protocol.Input{{Tick: tick, Yaw: yaw}})
	}
}

// waitCond polls cond until it holds, keeping the session alive with neutral
// inputs every 250 ms (every wait helper builds on this).
func waitCond(t *testing.T, b *bot, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	lastKeepAlive := time.Now()
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		if time.Since(lastKeepAlive) > 250*time.Millisecond {
			keepAliveTick(b)
			lastKeepAlive = time.Now()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// waitFortSpawn waits for the structure SPAWN ("struct:" prefix) and returns
// the fortress net id.
func waitFortSpawn(t *testing.T, b *bot) uint16 {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		for _, e := range b.events {
			if e.Kind == protocol.EventSpawn && len(e.Name) > 7 && e.Name[:7] == "struct:" {
				b.mu.Unlock()
				return e.Target
			}
		}
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no fortress SPAWN event")
	return 0
}

// firstSpawnID returns the net id of the first SPAWN with this name (the
// wire-visible identity of an NPC).
func firstSpawnID(t *testing.T, b *bot, name string, timeout time.Duration) uint16 {
	t.Helper()
	var id uint16
	waitCond(t, b, "spawn of "+name, timeout, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, e := range b.events {
			if e.Kind == protocol.EventSpawn && e.Name == name {
				id = e.Target
				return true
			}
		}
		return false
	})
	return id
}

// spawnCount counts SPAWN events with this name seen so far.
func spawnCount(b *bot, name string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, e := range b.events {
		if e.Kind == protocol.EventSpawn && e.Name == name {
			n++
		}
	}
	return n
}

// deathSeen reports whether the DEATH of this entity arrived on the wire.
func deathSeen(b *bot, id uint16) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.events {
		if e.Kind == protocol.EventDeath && e.Target == id {
			return true
		}
	}
	return false
}

// fortRecord is the fortress record of the latest snapshot.
func fortRecord(b *bot, fortID uint16) (protocol.EntityRecord, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.snapshots) == 0 {
		return protocol.EntityRecord{}, false
	}
	snap := b.snapshots[len(b.snapshots)-1]
	for _, rec := range snap.Entities {
		if rec.NetID == fortID {
			return rec, true
		}
	}
	return protocol.EntityRecord{}, false
}

// waitFortRecord waits until the fortress record of the newest snapshot
// satisfies cond (session kept alive while polling).
func waitFortRecord(t *testing.T, b *bot, fortID uint16, what string,
	cond func(protocol.EntityRecord) bool) protocol.EntityRecord {
	t.Helper()
	var last protocol.EntityRecord
	waitCond(t, b, "fortress record "+what, 15*time.Second, func() bool {
		if rec, ok := fortRecord(b, fortID); ok {
			last = rec
			return cond(rec)
		}
		return false
	})
	return last
}

// waitWarNotice waits for a broadcast war notice (EVENT Despawn of the
// fortress with reason = code | realm<<4).
func waitWarNotice(t *testing.T, b *bot, fortID uint16, code int, realm int,
	timeout time.Duration) protocol.Event {
	t.Helper()
	want := uint8(code&0x0F) | uint8(realm&0x0F)<<4
	var found protocol.Event
	waitCond(t, b, "war notice", timeout, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, e := range b.events {
			if e.Kind == protocol.EventDespawn && e.Target == fortID && e.Reason == want {
				found = e
				return true
			}
		}
		return false
	})
	return found
}

// walkTo moves the bot toward target (aim + forward) until it is within
// stopDist, sending inputs throughout; idle companions are kept alive too
// (the zone kicks sessions silent for 10 s).
func walkTo(t *testing.T, b *bot, target game.Vec3, stopDist float64, timeout time.Duration, idle ...*bot) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	prevTick := uint32(0)
	lastKeepAlive := time.Now()
	for time.Now().Before(deadline) {
		if time.Since(lastKeepAlive) > 250*time.Millisecond {
			for _, other := range idle {
				keepAliveTick(other)
			}
			lastKeepAlive = time.Now()
		}
		b.mu.Lock()
		var snap protocol.Snapshot
		if n := len(b.snapshots); n > 0 {
			snap = b.snapshots[n-1]
		}
		b.mu.Unlock()
		if snap.ServerTick == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		pos := game.Vec3{X: float64(snap.Own.X), Y: float64(snap.Own.Y), Z: float64(snap.Own.Z)}
		dx, dz := target.X-pos.X, target.Z-pos.Z
		if dx*dx+dz*dz <= stopDist*stopDist {
			return // arrived
		}
		yaw := aimYaw(pos, target)
		tick := snap.ServerTick + 8
		inputs := []protocol.Input{{Tick: tick, MoveY: 127, Yaw: yaw}}
		if prevTick > 0 && prevTick < tick {
			inputs = append([]protocol.Input{{Tick: prevTick, MoveY: 127, Yaw: yaw}}, inputs...)
		}
		if err := b.inputBatch(tick, inputs); err != nil {
			t.Fatalf("walk input: %v", err)
		}
		prevTick = tick
		time.Sleep(16 * time.Millisecond)
	}
	t.Fatalf("walk to (%.1f,%.1f) timed out", target.X, target.Z)
}

// swingUntil swings at target (alternating presses while facing it) until
// cond observes the wanted state; inputs flow the whole time.
func swingUntil(t *testing.T, b *bot, target game.Vec3, what string,
	timeout time.Duration, cond func() bool, idle ...*bot) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	prevTick := uint32(0)
	press := 0
	lastKeepAlive := time.Now()
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		if time.Since(lastKeepAlive) > 250*time.Millisecond {
			for _, other := range idle {
				keepAliveTick(other)
			}
			lastKeepAlive = time.Now()
		}
		b.mu.Lock()
		var snap protocol.Snapshot
		if n := len(b.snapshots); n > 0 {
			snap = b.snapshots[n-1]
		}
		b.mu.Unlock()
		if snap.ServerTick == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		pos := game.Vec3{X: float64(snap.Own.X), Y: float64(snap.Own.Y), Z: float64(snap.Own.Z)}
		press++
		var buttons uint16
		if press%2 == 0 {
			buttons = protocol.BtnPrimary
		}
		tick := snap.ServerTick + 8
		inputs := []protocol.Input{{Tick: tick, Yaw: aimYaw(pos, target), Buttons: buttons}}
		if prevTick > 0 && prevTick < tick {
			inputs = append([]protocol.Input{{Tick: prevTick, Yaw: inputs[0].Yaw, Buttons: buttons}}, inputs...)
		}
		if err := b.inputBatch(tick, inputs); err != nil {
			t.Fatalf("swing input: %v", err)
		}
		prevTick = tick
		time.Sleep(33 * time.Millisecond)
	}
	t.Fatalf("never saw %s within %s", what, timeout)
}

// TestFortressCaptainGuardAndNoticesThroughWire: the neutral fort is on the
// wire (structure SPAWN + snapshot record), a defender death raises the
// captain-down notice and clears the captain bit, the guards replenish on
// their timer and the captain respawns into GARRISONED.
func TestFortressCaptainGuardAndNoticesThroughWire(t *testing.T) {
	fx := startFortressZone(t)
	a, _, _, _ := join(t, fx, "char-fa", "FortA")
	fortID := waitFortSpawn(t, a)

	// Initial record: neutral, garrisoned, gate at the test maximum,
	// captain alive (bit 7), no capture.
	rec := waitFortRecord(t, a, fortID, "initial", func(r protocol.EntityRecord) bool {
		return r.Health == 100 && r.Flags&(1<<7) != 0
	})
	if owner, phase := rec.Flags&3, (rec.Flags>>2)&3; owner != 0 || phase != 0 {
		t.Fatalf("initial flags = %#x, want owner0 phase garrisoned", rec.Flags)
	}

	// The neutral garrison is on the wire: 4 Hollow guards + the Ford
	// Captain (spawn events observed by the joining client).
	if got := spawnCount(a, "Hollow Guard"); got != 4 {
		t.Fatalf("Hollow Guard spawns = %d, want 4", got)
	}
	captainID := firstSpawnID(t, a, "Ford Captain", 3*time.Second)

	// A guard falls (its spawn id identifies it) and the garrison replaces
	// it after guard_respawn_s: a fresh Hollow Guard spawn arrives.
	guardID := firstSpawnID(t, a, "Hollow Guard", 3*time.Second)
	guardPos := game.VadoGuardSpawns()[0]
	walkTo(t, a, guardPos, 2.0, 15*time.Second)
	swingUntil(t, a, guardPos, "guard death", 15*time.Second, func() bool {
		return deathSeen(a, guardID)
	})
	waitCond(t, a, "guard replacement", 10*time.Second, func() bool {
		return spawnCount(a, "Hollow Guard") > 4
	})

	// Kill the captain: DEATH on the wire and the captain-down notice with
	// the killer's realm; the captain bit clears (it stays clear through
	// VULNERABLE and any capture attempt).
	walkTo(t, a, game.VadoCaptainSpawn(), 2.0, 15*time.Second)
	swingUntil(t, a, game.VadoCaptainSpawn(), "captain death", 15*time.Second, func() bool {
		return deathSeen(a, captainID)
	})
	waitWarNotice(t, a, fortID, 2 /* captain down */, 1 /* killer realm: Vardheim */, 5*time.Second)
	waitFortRecord(t, a, fortID, "captain gone", func(r protocol.EntityRecord) bool {
		return r.Flags&(1<<7) == 0
	})

	// Retreat out of the circle (the captain spawns inside it) so nobody
	// captures while we watch the respawn.
	walkTo(t, a, game.Vec3{X: 2, Y: 10.2, Z: 0}, 1.5, 15*time.Second)

	// Nobody holds the circle: at captain_respawn_s the captain returns and
	// the fort is garrisoned again (a fresh Ford Captain spawn).
	waitFortRecord(t, a, fortID, "re-garrisoned", func(r protocol.EntityRecord) bool {
		return (r.Flags>>2)&3 == 0 && r.Flags&(1<<7) != 0
	})
	if spawnCount(a, "Ford Captain") < 2 {
		t.Fatalf("respawned captain spawns = %d, want >=2", spawnCount(a, "Ford Captain"))
	}
}

// TestFortressCaptureGateAndOwnerSwitchThroughWire: the gate takes damage
// and breaks with its notices, then a solo capture starts and grows, a
// second realm freezes it (contested), and the completion switches the
// owner, repairs the gate, withdraws the Hollow and spawns the new garrison.
// The choreography keeps each side out of the circle until its phase (the
// original rules make presence drive everything) and routes the gate run
// around the circle.
func TestFortressCaptureGateAndOwnerSwitchThroughWire(t *testing.T) {
	fx := startFortressZone(t)
	a, _, _, _ := join(t, fx, "char-ca", "CapA") // realm1 Vardheim (first join)
	b, _, _, _ := join(t, fx, "char-cb", "CapB") // realm2 Solmarch
	fortID := waitFortSpawn(t, a)
	circle, radius := game.VadoFortCircle()
	gateCenter, _ := game.VadoGate()
	gateApproach := game.Vec3{X: gateCenter.X + 1, Y: gateCenter.Y, Z: 0}

	//1. Vardheim kills the (disarmed) captain: the circle opens.
	captainID := firstSpawnID(t, a, "Ford Captain", 3*time.Second)
	walkTo(t, a, game.VadoCaptainSpawn(), 2.0, 15*time.Second, b)
	swingUntil(t, a, game.VadoCaptainSpawn(), "captain death", 15*time.Second, func() bool {
		return deathSeen(a, captainID)
	}, b)
	waitWarNotice(t, a, fortID, 2 /* captain down */, 1, 5*time.Second)
	waitFortRecord(t, a, fortID, "captain gone", func(r protocol.EntityRecord) bool {
		return r.Flags&(1<<7) == 0
	})
	// The first hit on a defender raised the fort-wide under-attack notice
	// (one per minute across gate and defender hits, like the original).
	waitWarNotice(t, a, fortID, 1 /* under attack */, 1 /* Vardheim */, 5*time.Second)

	//2. Vardheim steps out of the circle (an empty circle must not capture)
	// and waits on the broadcast while Solmarch batters the gate from the
	// north lane that skirts the circle.
	walkTo(t, a, game.Vec3{X: 2, Y: circle.Y, Z: 0}, 1.5, 15*time.Second, b)
	walkTo(t, b, game.Vec3{X: 0, Y: circle.Y, Z: 8}, 2.0, 15*time.Second, a)
	walkTo(t, b, game.Vec3{X: gateCenter.X + 1.5, Y: circle.Y, Z: 8}, 1.0, 15*time.Second, a)
	walkTo(t, b, gateApproach, 0.6, 15*time.Second, a)
	swingUntil(t, b, gateCenter, "gate broken", 30*time.Second, func() bool {
		rec, ok := fortRecord(b, fortID)
		return ok && rec.Health == 0
	}, a)
	waitWarNotice(t, b, fortID, 5 /* gate broken */, 2 /* Solmarch */, 5*time.Second)
	// Vardheim observes the broken gate too (this wait doubles as its
	// keepalive while Solmarch works).
	waitFortRecord(t, a, fortID, "gate broken view", func(r protocol.EntityRecord) bool {
		return r.Health == 0
	})

	//3. Capture: Vardheim alone in the circle starts it; the progress grows
	// (Action percent) with the capturing realm in Yaw.
	walkTo(t, a, circle, radius*0.5, 20*time.Second, b)
	waitWarNotice(t, a, fortID, 3 /* capture started */, 1, 10*time.Second)
	waitFortRecord(t, a, fortID, "progress>0", func(r protocol.EntityRecord) bool {
		return r.Action > 0 && r.Yaw == 1
	})

	//4. Solmarch steps in: contested, the progress freezes above zero.
	walkTo(t, b, circle, radius*0.5, 20*time.Second, a)
	waitWarNotice(t, a, fortID, 4 /* contested */, 1, 10*time.Second)
	frozenRec, ok := fortRecord(a, fortID)
	if !ok {
		t.Fatal("no fortress record to sample the frozen progress")
	}
	frozen := frozenRec.Action
	if frozen == 0 || frozenRec.Yaw != 1 {
		t.Fatalf("frozen record = action %d yaw %d, want a live Vardheim capture",
			frozen, frozenRec.Yaw)
	}
	frozenDeadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(frozenDeadline) {
		if rec, ok := fortRecord(a, fortID); ok && rec.Action != frozen {
			t.Fatalf("progress moved while contested: %d -> %d", frozen, rec.Action)
		}
		keepAliveTick(a)
		keepAliveTick(b)
		time.Sleep(100 * time.Millisecond)
	}

	//5. Solmarch leaves the circle: the capture completes, the owner
	// switches to Vardheim, the gate is repaired and the new garrison
	// spawns while the Hollow is withdrawn.
	walkTo(t, b, game.Vec3{X: 4, Y: circle.Y, Z: 8}, 1.5, 15*time.Second, a)
	waitWarNotice(t, a, fortID, 6 /* fort captured */, 1, 15*time.Second)
	rec := waitFortRecord(t, a, fortID, "owned by Vardheim", func(r protocol.EntityRecord) bool {
		return r.Flags&3 == 1 && (r.Flags>>2)&3 == 3 // owner1, consolidating
	})
	if rec.Health != 100 {
		t.Fatalf("gate after capture = %d, want repaired to 100", rec.Health)
	}
	// The new owner's garrison is on the wire (captain + 4 guards).
	waitCond(t, a, "garrison spawns", 8*time.Second, func() bool {
		return spawnCount(a, "Garrison Captain") >= 1 && spawnCount(a, "Garrison Guard") >= 4
	})
	// Consolidation ends: GARRISONED under the new owner with its captain.
	waitFortRecord(t, a, fortID, "garrisoned by Vardheim", func(r protocol.EntityRecord) bool {
		return r.Flags&3 == 1 && (r.Flags>>2)&3 == 0 && r.Flags&(1<<7) != 0
	})
}
