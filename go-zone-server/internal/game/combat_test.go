package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// TestSectorHitsCapsuleGeometry pins the hit volume against known cases.
func TestSectorHitsCapsuleGeometry(t *testing.T) {
	shape := HitShape{RangeM: 2.6, InnerM: 0, AngleDeg: 100, HeightMin: 0.2, HeightMax: 2.0}
	origin := Vec3{} // feet at y=0, facing -Z (yaw 0)

	cases := []struct {
		name string
		feet Vec3
		want bool
	}{
		{"straight ahead 2m", Vec3{0, 0, -2}, true},
		{"straight ahead at edge 2.9m (range+radius)", Vec3{0, 0, -2.9}, true},
		{"too far 3.2m", Vec3{0, 0, -3.2}, false},
		{"directly behind", Vec3{0, 0, 2}, false},
		{"inside the capsule disc", Vec3{0.1, 0, -0.1}, true},
		{"side within half-angle", Vec3{1.5, 0, -1.5}, true},
		{"far side outside sector", Vec3{3, 0, 0}, false},
		{"elevated target above shape top", Vec3{0, 3, -1}, false},
	}
	for _, tc := range cases {
		if got := SectorHitsCapsule(origin, 0, shape, tc.feet); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

// TestSectorBehindCapsuleHeightWindow: a target whose capsule lies entirely
// below the shape's height window (e.g. crouching geometry) is not hit.
func TestSectorHeightWindow(t *testing.T) {
	shape := HitShape{RangeM: 2.6, AngleDeg: 100, HeightMin: 0.2, HeightMax: 2.0}
	// Origin raised far above the capsule: shape bottom (origin.y+0.2) is above
	// capsule top (feet.y+1.8).
	origin := Vec3{0, 5, -1}
	if SectorHitsCapsule(origin, 0, shape, Vec3{0, 0, -1}) {
		t.Fatal("capsule below the shape window must not be hit")
	}
}

func spawnPair(w *World) (attacker, target *Entity) {
	attacker = w.SpawnPlayer("attacker", 1, Vec3{0, 0, 0}, 0, 1)
	// Target faces the attacker (+Z): a frontal hit, not a backstab crit.
	target = w.SpawnPlayer("target", 2, Vec3{0, 0, -2}, math.Pi, 1)
	w.DrainEvents()
	return
}

// pressPrimary returns the input for one tick with the primary button held.
func pressPrimary(tick uint32) Input {
	return Input{Tick: tick, Buttons: btnPrimary}
}

// TestLightAttackHitDamageChain walks one full attack: press during the first
// tick, windup, active window hit inside the sector, damage applied, HIT event.
func TestLightAttackHitDamageChain(t *testing.T) {
	w := NewWorld(DefaultArena())
	attacker, target := spawnPair(w)

	start := uint32(10)
	inputs := map[uint16]Input{attacker.NetID: pressPrimary(start)}
	w.Step(start, inputs)

	// Windup ticks 11..21 (12 ticks): no damage yet.
	for tick := uint32(11); tick < start+12; tick++ {
		w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
		if target.Health != 100 {
			t.Fatalf("damage during windup at tick %d: %d", tick, target.Health)
		}
	}

	// First active tick: the hit lands.
	active := start + 12
	w.Step(active, map[uint16]Input{attacker.NetID: {Tick: active}})
	if target.Health != 100-90 {
		t.Fatalf("health after hit = %d, want 10", target.Health)
	}
	events := w.DrainEvents()
	var hit *EventBody
	for i := range events {
		if events[i].Kind == protocol.EventHit {
			hit = &events[i]
		}
	}
	if hit == nil {
		t.Fatal("no HIT event")
	}
	if hit.Amount != 90 || hit.Target != target.NetID || hit.Attacker != attacker.NetID {
		t.Fatalf("hit event wrong: %+v", hit)
	}
	if hit.AttackID == 0 {
		t.Fatal("hit must carry the attack id")
	}

	// The rest of the active window must not hit the same target again.
	for tick := active + 1; tick < start+18; tick++ {
		w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
	}
	if target.Health != 10 {
		t.Fatalf("duplicate hit applied: health=%d", target.Health)
	}
}

// TestComboLinksThreeAttacks: pressing in the combo window chains light 1 → 2
// → 3 with the third doing 130 damage.
func TestComboLinksThreeAttacks(t *testing.T) {
	w := NewWorld(DefaultArena())
	attacker, target := spawnPair(w)

	tick := uint32(1)
	// Attack 1.
	w.Step(tick, map[uint16]Input{attacker.NetID: pressPrimary(tick)})
	tick++
	// Link press inside the combo window of attack 1 (window starts at
	// total-combo = 27 ticks after start).
	linkAt := uint32(1) + uint32(LightCombo[0].ComboWindowFrom())
	for ; tick <= linkAt; tick++ {
		w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
	}
	w.Step(tick, map[uint16]Input{attacker.NetID: pressPrimary(tick)})
	if attacker.Combat.Attack != LightCombo[0] || !attacker.Combat.PendingLink {
		t.Fatalf("link not stored at tick %d", tick)
	}
	// Run to the end of attack 1: the next press starts attack 2.
	end1 := uint32(1) + uint32(LightCombo[0].TotalTicks())
	for tick++; tick < end1; tick++ {
		w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
	}
	w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
	if attacker.Combat.Attack != LightCombo[1] {
		t.Fatalf("combo step 2 not started, got %+v", attacker.Combat.Attack)
	}

	// Walk attack 2's active window: second90 damage.
	att2Start := attacker.Combat.ActionTick
	w.Step(att2Start+12, map[uint16]Input{attacker.NetID: {Tick: att2Start + 12}})
	if target.Health != 100-90-90 {
		t.Fatalf("after combo hit 2 health=%d", target.Health)
	}

	// No link: attack 2 ends, action returns to rest.
	end2 := att2Start + uint32(LightCombo[1].TotalTicks())
	for tick = att2Start + 13; tick < end2; tick++ {
		w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
	}
	w.Step(end2, map[uint16]Input{attacker.NetID: {Tick: end2}})
	if attacker.Combat.Action != ActionNone {
		t.Fatalf("action should rest, got %v", attacker.Combat.Action)
	}
}

// TestDeathAndRespawnLoop: a lethal hit emits DEATH+KILL, the player respawns
// after RespawnDelayTicks with full health at the spawn point.
func TestDeathAndRespawnLoop(t *testing.T) {
	w := NewWorld(DefaultArena())
	attacker, target := spawnPair(w)
	target.Health = 50 // within one light hit

	// Lethal hit at the first active tick.
	start := uint32(1)
	w.Step(start, map[uint16]Input{attacker.NetID: pressPrimary(start)})
	for tick := uint32(2); tick < start+12; tick++ {
		w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
	}
	w.Step(start+12, map[uint16]Input{attacker.NetID: {Tick: start + 12}})

	if !target.Dead {
		t.Fatalf("target should be dead, health=%d", target.Health)
	}
	events := w.DrainEvents()
	kinds := map[uint8]int{}
	for _, e := range events {
		kinds[e.Kind]++
	}
	if kinds[protocol.EventDeath] != 1 || kinds[protocol.EventKill] != 1 {
		t.Fatalf("death/kill events missing: %v", kinds)
	}

	// Before the delay nothing happens even with inputs.
	for tick := start + 13; tick < start+RespawnDelayTicks; tick++ {
		w.Step(tick, nil)
	}
	if !target.Dead {
		t.Fatal("must stay dead until the respawn delay passes")
	}
	// The respawn tick itself.
	respawnAt := start + 12 + RespawnDelayTicks
	w.Step(respawnAt, nil)
	if target.Dead || target.Health != target.MaxHealth {
		t.Fatalf("respawn failed: dead=%v health=%d", target.Dead, target.Health)
	}
	if target.Char.Pos != target.SpawnPos {
		t.Fatalf("respawn position %v, want %v", target.Char.Pos, target.SpawnPos)
	}
	var sawRespawn bool
	for _, e := range w.DrainEvents() {
		if e.Kind == protocol.EventRespawn && e.Target == target.NetID {
			sawRespawn = true
		}
	}
	if !sawRespawn {
		t.Fatal("no RESPAWN event")
	}
}

func tick0() uint32 { return 1 }

// TestRewindUsesHistoricalPosition: with a view offset the hit test reads the
// target's position from history, not its current one.
func TestRewindUsesHistoricalPosition(t *testing.T) {
	w := NewWorld(DefaultArena())
	attacker, target := spawnPair(w)

	// The target stands at (0,0,-2) for 80 ticks (inside the sector), then
	// runs straight away (yaw 0 = forward -Z) while the attacker winds up.
	// At the active tick the target's current position is out of range, but
	// the position MaxRewindTicks ago is still inside it.
	attacker.ViewOffsetQ = int16(MaxRewindTicks * 16)
	attacker.TypicalLead = 0
	attacker.RTTTicks = 30 // allows the full 24-tick rewind budget

	// Backpedal while facing the attacker: moves away, stays frontal.
	run := Input{MoveY: -127, Yaw: quantizeYaw(math.Pi)}
	for tick := uint32(1); tick <= 100; tick++ {
		if tick >= 80 {
			run.Tick = tick
			w.Step(tick, map[uint16]Input{target.NetID: run})
		} else {
			w.Step(tick, nil)
		}
	}

	press := uint32(101)
	w.Step(press, map[uint16]Input{attacker.NetID: pressPrimary(press)})
	// Windup 12 ticks while the target keeps running away.
	for tick := press + 1; tick < press+12; tick++ {
		run.Tick = tick
		w.Step(tick, map[uint16]Input{
			attacker.NetID: {Tick: tick},
			target.NetID:   run,
		})
	}
	// Current target position must be outside the sector (range+radius = 3 m).
	if d := distance(target.Char.Pos, attacker.Char.Pos); d <= 3.0 {
		t.Fatalf("setup failed: target only %.2fm away", d)
	}
	// First active tick: the rewind finds the target still near -2 m.
	active := press + 12
	run.Tick = active
	w.Step(active, map[uint16]Input{
		attacker.NetID: {Tick: active},
		target.NetID:   run,
	})
	if target.Health != 100-90 {
		t.Fatalf("rewind hit missing: health=%d (target at %.2fm now)",
			target.Health, distance(target.Char.Pos, attacker.Char.Pos))
	}
	// Sanity: without the view offset the same setup would miss.
	w2 := NewWorld(DefaultArena())
	a2, t2 := spawnPair(w2)
	a2.RTTTicks = 30
	for tick := uint32(1); tick <= 100; tick++ {
		if tick >= 80 {
			run.Tick = tick
			w2.Step(tick, map[uint16]Input{t2.NetID: run})
		} else {
			w2.Step(tick, nil)
		}
	}
	w2.Step(press, map[uint16]Input{a2.NetID: pressPrimary(press)})
	for tick := press + 1; tick <= press+12; tick++ {
		run.Tick = tick
		w2.Step(tick, map[uint16]Input{a2.NetID: {Tick: tick}, t2.NetID: run})
	}
	if t2.Health != 100 {
		t.Fatalf("without rewind the hit must miss, health=%d", t2.Health)
	}
}

// TestRewindBeyondSlackRejects: a view offset further than allowed+slack must
// not produce a hit.
func TestRewindBeyondSlackRejects(t *testing.T) {
	w := NewWorld(DefaultArena())
	attacker, target := spawnPair(w)

	attacker.ViewOffsetQ = int16((MaxRewindTicks + RewindRejectSlackTicks + 5) * 16)
	attacker.TypicalLead = 0
	attacker.RTTTicks = 0

	start := uint32(1)
	w.Step(start, map[uint16]Input{attacker.NetID: pressPrimary(start)})
	for tick := start + 1; tick < start+12; tick++ {
		w.Step(tick, map[uint16]Input{attacker.NetID: {Tick: tick}})
	}
	w.Step(start+12, map[uint16]Input{attacker.NetID: {Tick: start + 12}})

	if target.Health != 100 {
		t.Fatalf("rejected rewind must not damage: health=%d", target.Health)
	}
	if w.HitsRejected() == 0 {
		t.Fatal("HitsRejected counter not incremented")
	}
}

// TestDummyIsImmortalAndHeals: a training dummy never dies and heals fully
// after DummyHealTicks (original zone_bodies.gd behaviour).
func TestDummyIsImmortalAndHeals(t *testing.T) {
	w := NewWorld(DefaultArena())
	attacker := w.SpawnPlayer("p", 1, Vec3{}, 0, 1)
	dummy := w.SpawnDummy(Vec3{0, 0, -2}, math.Pi, 1)
	w.DrainEvents()

	// Three light-1 hits (90 each) leave the dummy at 300-270=30, alive.
	tick := uint32(1)
	w.Step(tick, map[uint16]Input{attacker.NetID: pressPrimary(tick)})
	for round := 0; round < 3; round++ {
		// Run through the attack, then wait for the action to end.
		rel := tick
		for {
			rel++
			w.Step(rel, map[uint16]Input{attacker.NetID: {Tick: rel}})
			if attacker.Combat.Action == ActionNone {
				break
			}
		}
		tick = rel + 1
		w.Step(tick, map[uint16]Input{attacker.NetID: pressPrimary(tick)})
	}
	if dummy.Dead {
		t.Fatal("dummy must be immortal")
	}
	if dummy.Health >= 300 {
		t.Fatalf("dummy took no damage: %d", dummy.Health)
	}
	if dummy.Health < 1 {
		t.Fatalf("dummy health below 1: %d", dummy.Health)
	}

	// Full heal after DummyHealTicks without damage.
	last := w.Tick
	w.Step(last+DummyHealTicks, nil)
	if dummy.Health != 300 {
		t.Fatalf("dummy heal failed: %d", dummy.Health)
	}
}

// TestSpawnDespawnEvents: spawn events are emitted on creation and a despawn
// event on removal.
func TestSpawnDespawnEvents(t *testing.T) {
	w := NewWorld(DefaultArena())
	e := w.SpawnPlayer("ana", 1, Vec3{1, 0, 2}, 0.5, 1)
	events := w.DrainEvents()
	if len(events) != 1 || events[0].Kind != protocol.EventSpawn || events[0].Name != "ana" {
		t.Fatalf("spawn event wrong: %+v", events)
	}
	w.RemoveEntity(e.NetID, protocol.DespawnLeave)
	events = w.DrainEvents()
	if len(events) != 1 || events[0].Kind != protocol.EventDespawn {
		t.Fatalf("despawn event wrong: %+v", events)
	}
	if w.Entity(e.NetID) != nil {
		t.Fatal("entity still registered")
	}
}

// TestSnapshotRecordsExcludeSelf: entity records skip the recipient.
func TestSnapshotRecordsExcludeSelf(t *testing.T) {
	w := NewWorld(DefaultArena())
	a := w.SpawnPlayer("a", 1, Vec3{}, 0, 1)
	b := w.SpawnPlayer("b", 2, Vec3{0, 0, -2}, 0, 1)
	recs := w.EntityRecords(a.NetID)
	if len(recs) != 1 || recs[0].NetID != b.NetID {
		t.Fatalf("records wrong: %+v", recs)
	}
	own := w.BuildOwnState(a, 1)
	if own.Health != 100 || own.MaxHealth != 100 {
		t.Fatalf("own state wrong: %+v", own)
	}
}

func distance(a, b Vec3) float64 {
	return a.Sub(b).Length()
}
