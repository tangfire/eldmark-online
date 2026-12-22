package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §B: player dodge (standard_dodge.tres baked by the Godot catalog):
// 27 ticks, invulnerability [3,18), 4.5 m, 300 stamina, cancel into attack
// from tick 18; direction from the movement input (backward when idle),
// held button does not repeat, collision respected, i-frames stop hits and
// leave the attack alive for later active ticks.

func dodgeInput(tick uint32, mx, my int8, yaw float64) Input {
	return Input{Tick: tick, Buttons: btnDodge, MoveX: mx, MoveY: my, Yaw: quantizeYaw(yaw)}
}

func TestDodgeGoldenTimingDirectionAndStamina(t *testing.T) {
	// Golden dodge shape from the Godot catalog.
	d := standardDodge
	if d.DurationTicks != 27 || d.InvulnerableFromTicks != 3 || d.InvulnerableToTicks != 18 ||
		d.StaminaCost != 300 || d.CancelToAttackFromTicks != 18 || len(d.Speeds) != 27 {
		t.Fatalf("standard dodge = %+v", d)
	}
	sum := 0.0
	for _, v := range d.Speeds {
		sum += v / 60.0
	}
	if !nearly(sum, 4.5) {
		t.Fatalf("dodge speed table covers %.4f m, want 4.5", sum)
	}

	c := NewCombatState()
	// Idle input: dodges backward relative to the look yaw (yaw 0 -> +Z).
	out := c.Step(dodgeInput(1, 0, 0, 0), true, 1, 0)
	if c.Action != ActionDodge || c.ActionTick != 1 || c.ActionDir != quantizeYaw(math.Pi) {
		t.Fatalf("dodge start: action=%v tick=%d dir=%d", c.Action, c.ActionTick, c.ActionDir)
	}
	if c.Stamina != CombatStaminaMax-300 {
		t.Fatalf("stamina = %d, want 700", c.Stamina)
	}
	if !out.ForcedVelocity || out.MoveScale != 0 || out.TurnRate != 0 || out.AllowJump || out.AllowSprint {
		t.Fatalf("dodge output = %+v", out)
	}
	wantVel := Vec3{X: -math.Sin(math.Pi) * d.Speeds[0], Z: -math.Cos(math.Pi) * d.Speeds[0]}
	if !nearly(out.Velocity.X, wantVel.X) || !nearly(out.Velocity.Z, wantVel.Z) {
		t.Fatalf("dodge velocity = %+v, want %+v", out.Velocity, wantVel)
	}
	if c.ActionByteAt(1) != uint8(ActionDodge)|uint8(PhaseNone)<<4 {
		t.Fatalf("dodge action byte = 0x%02x", c.ActionByteAt(1))
	}

	// Invulnerability window [3,18) inclusive/exclusive boundaries.
	cases := []struct {
		rel  int
		want bool
	}{{0, false}, {2, false}, {3, true}, {10, true}, {17, true}, {18, false}, {26, false}}
	for _, tc := range cases {
		if got := c.InvulnerableAt(1 + uint32(tc.rel)); got != tc.want {
			t.Errorf("InvulnerableAt(rel=%d) = %v, want %v", tc.rel, got, tc.want)
		}
	}
	// Stamina does not regenerate during the dodge; the dodge ends at tick 28.
	for tick := uint32(2); tick < 28; tick++ {
		c.Step(Input{Tick: tick}, true, tick, 0)
		if c.Action != ActionDodge {
			t.Fatalf("dodge ended early at tick %d", tick)
		}
		if c.Stamina != 700 {
			t.Fatalf("stamina regenerated during dodge at tick %d: %d", tick, c.Stamina)
		}
	}
	c.Step(Input{Tick: 28}, true, 28, 0)
	if c.Action != ActionNone {
		t.Fatalf("dodge did not end at duration: %v", c.Action)
	}

	// Direction from the movement input relative to the look yaw (yaw 0:
	// forward = -Z): forward, right (+X), left (-X).
	for _, tc := range []struct {
		name string
		mx   int8
		my   int8
		want Vec3
	}{
		{"forward", 0, 127, Vec3{Z: -1}},
		{"right", 127, 0, Vec3{X: 1}},
		{"left", -127, 0, Vec3{X: -1}},
		{"back-right", 90, -90, Vec3{X: 1, Z: 1}},
	} {
		c2 := NewCombatState()
		o := c2.Step(dodgeInput(1, tc.mx, tc.my, 0), true, 1, 0)
		l := math.Hypot(o.Velocity.X, o.Velocity.Z)
		if l == 0 || o.Velocity.X/l*tc.want.X+o.Velocity.Z/l*tc.want.Z < 0.999 {
			t.Errorf("%s: dodge velocity dir = (%.3f,%.3f), want %+v", tc.name, o.Velocity.X/l, o.Velocity.Z/l, tc.want)
		}
	}

	// Holding DODGE does not chain: one dodge, one stamina cost.
	c3 := NewCombatState()
	prev := uint16(0)
	for tick := uint32(1); tick <= 70; tick++ {
		c3.Step(Input{Tick: tick, Buttons: btnDodge}, true, tick, prev)
		prev = btnDodge
		if tick < 28 && c3.Action != ActionDodge {
			t.Fatalf("held dodge ended at %d", tick)
		}
		if tick >= 28 && c3.Action == ActionDodge {
			t.Fatalf("held button restarted a dodge at tick %d", tick)
		}
		if tick == 28 && c3.Stamina != 700 {
			t.Fatalf("held dodge spent more than once: stamina=%d at tick 28, want 700", c3.Stamina)
		}
	}
}

func TestDodgeStaminaExhaustionAndCancelIntoAttack(t *testing.T) {
	// 299 stamina: the dodge is dropped (NoStamina) and nothing is spent.
	c := NewCombatState()
	c.Stamina = 299
	c.StaminaRegenTick = 10 // regen comes after the inputs: isolate the cost gate
	c.Step(dodgeInput(1, 0, 0, 0), true, 1, 0)
	if c.Action != ActionNone || c.Stamina != 299 || !c.NoStamina {
		t.Fatalf("insufficient stamina: action=%v stamina=%d noStamina=%v", c.Action, c.Stamina, c.NoStamina)
	}
	// Exactly 300: allowed, stamina 0 -> exhausted; another dodge is blocked.
	c2 := NewCombatState()
	c2.Stamina = 300
	c2.StaminaRegenTick = 10
	c2.Step(dodgeInput(1, 0, 0, 0), true, 1, 0)
	if c2.Action != ActionDodge || c2.Stamina != 0 || !c2.Exhausted {
		t.Fatalf("exact cost dodge: action=%v stamina=%d exhausted=%v", c2.Action, c2.Stamina, c2.Exhausted)
	}
	c3 := NewCombatState()
	c3.drainStamina(1000, 1) // exhausted at 0
	c3.Step(dodgeInput(2, 0, 0, 0), true, 2, 0)
	if c3.Action != ActionNone || !c3.NoStamina {
		t.Fatalf("exhausted dodge allowed: action=%v noStamina=%v", c3.Action, c3.NoStamina)
	}
	// Dodge cannot start in the air.
	c4 := NewCombatState()
	c4.Step(dodgeInput(1, 0, 0, 0), false, 1, 0)
	if c4.Action != ActionNone {
		t.Fatalf("air dodge allowed: %v", c4.Action)
	}

	// Cancel into an attack: allowed from tick action_tick+18.
	c5 := NewCombatState()
	c5.Step(dodgeInput(1, 0, 0, 0), true, 1, 0)
	c5.Step(Input{Tick: 18, Buttons: btnPrimary}, true, 18, 0)
	if c5.Action != ActionDodge || c5.BufferKind() != BufferPrimary {
		t.Fatalf("early attack press: action=%v buffer=%d", c5.Action, c5.BufferKind())
	}
	c5.Step(Input{Tick: 19}, true, 19, btnPrimary)
	if c5.Action != ActionLight || c5.ActionTick != 19 {
		t.Fatalf("buffered attack did not start at the cancel tick: action=%v tick=%d", c5.Action, c5.ActionTick)
	}
	c6 := NewCombatState()
	c6.Step(dodgeInput(1, 0, 0, 0), true, 1, 0)
	c6.Step(Input{Tick: 19, Buttons: btnPrimary}, true, 19, 0)
	if c6.Action != ActionLight || c6.ActionTick != 19 {
		t.Fatalf("direct attack at cancel tick: action=%v tick=%d", c6.Action, c6.ActionTick)
	}
	// Blocking or charging can be canceled into a dodge immediately.
	c7 := NewCombatState()
	c7.Step(Input{Tick: 1, Buttons: btnBlock}, true, 1, 0)
	c7.Step(dodgeInput(2, 0, 0, 0), true, 2, btnBlock)
	if c7.Action != ActionDodge {
		t.Fatalf("block did not cancel into dodge: %v", c7.Action)
	}
}

func TestDodgeInputBufferRetryAndExpiry(t *testing.T) {
	// Light attack started at tick 1: cancel_to_dodge_from_ticks = 24
	// (sword_light_1). A dodge pressed 7 ticks before the window is buffered
	// and starts at tick 25; a press far earlier expires after 8 ticks.
	c := NewCombatState()
	c.Step(Input{Tick: 1, Buttons: btnPrimary}, true, 1, 0)
	if c.Action != ActionLight || c.Attack != LightCombo[0] {
		t.Fatalf("light not started: %v", c.Action)
	}
	// Tick 18 (rel 17): retry -> buffered.
	c.Step(Input{Tick: 18, Buttons: btnDodge}, true, 18, 0)
	if c.Action != ActionLight || c.BufferKind() != BufferDodge {
		t.Fatalf("dodge press during windup: action=%v buffer=%d", c.Action, c.BufferKind())
	}
	started := uint32(0)
	for tick := uint32(19); tick <= 30; tick++ {
		c.Step(Input{Tick: tick}, true, tick, 0)
		if c.Action == ActionDodge {
			started = tick
			break
		}
	}
	if started != 25 { // action_tick 1 + cancel_to_dodge_from_ticks 24
		t.Fatalf("buffered dodge started at %d, want 25", started)
	}

	// Far too early: the buffer expires after input_buffer_ticks (8).
	c2 := NewCombatState()
	c2.Step(Input{Tick: 1, Buttons: btnPrimary}, true, 1, 0)
	c2.Step(Input{Tick: 5, Buttons: btnDodge}, true, 5, 0)
	if c2.BufferKind() != BufferDodge {
		t.Fatalf("buffer not stored: %d", c2.BufferKind())
	}
	for tick := uint32(6); tick <= 40; tick++ {
		c2.Step(Input{Tick: tick}, true, tick, 0)
		if c2.Action == ActionDodge {
			t.Fatalf("expired buffer started a dodge at tick %d", tick)
		}
	}
	if c2.Buffered != 0 {
		t.Fatalf("buffer did not expire: %+v", c2.Buffered)
	}
}

func TestDodgeIFramesAgainstHitsAndAttackStaysAlive(t *testing.T) {
	light := LightCombo[0]
	// Target dodging with ActionTick set so the hit tick lands at relative
	// tick rel: dodge started at tick-rel.
	for _, tc := range []struct {
		name    string
		rel     int
		wantHit bool
	}{
		{"before i-frames (rel 2)", 2, true},
		{"first i-frame (rel 3)", 3, false},
		{"middle (rel 10)", 10, false},
		{"last i-frame (rel 17)", 17, false},
		{"after i-frames (rel 18)", 18, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := NewWorld(DefaultArena())
			atk := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
			def := w.SpawnPlayer("D", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
			def.MaxHealth, def.Health = 10_000, 10_000
			const tick = uint32(100)
			swingingEntity(atk, light, tick)
			def.Combat.Action = ActionDodge
			def.Combat.ActionTick = tick - uint32(tc.rel)
			def.Combat.Stamina = 700
			w.DrainEvents()
			w.resolveHits(tick)
			hits := 0
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit {
					hits++
				}
			}
			if tc.wantHit {
				if hits != 1 || def.Health != 10_000-90 {
					t.Fatalf("rel %d: hits=%d health=%d, want hit for 90", tc.rel, hits, def.Health)
				}
			} else {
				if hits != 0 || def.Health != 10_000 || w.HitsResolved() != 0 {
					t.Fatalf("rel %d: hits=%d health=%d resolved=%d, want no effect", tc.rel, hits, def.Health, w.HitsResolved())
				}
				if atk.Combat.HitTargets[def.NetID] {
					t.Fatalf("rel %d: invulnerable target marked as hit (attack would not stay alive)", tc.rel)
				}
			}
		})
	}

	// The attack stays alive across an invulnerable active tick and lands on
	// the first active tick after the i-frames: attacker light starts at 10
	// (active 22..27); defender dodges at 5 (i-frames 8..22, rel 3..17 ->
	// ticks 8..22). Tick 22 is invulnerable; tick 23 is vulnerable.
	w := NewWorld(DefaultArena())
	atk := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	def := w.SpawnPlayer("D", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
	def.MaxHealth, def.Health = 10_000, 10_000
	w.DrainEvents()
	var hitTick uint32
	var hitAmount uint16
	for tick := uint32(1); tick <= 40; tick++ {
		in := map[uint16]Input{}
		if tick == 5 {
			in[def.NetID] = dodgeInput(tick, 0, 0, math.Pi) // dodge backward: away from attacker
		}
		if tick == 10 {
			in[atk.NetID] = Input{Tick: tick, Buttons: btnPrimary}
		}
		// Keep the defender in place in the attacker's sector by holding
		// position? The dodge moves it backward ~4.5 m, so instead verify
		// the attack survives the invulnerable tick with the positions frozen:
		if tick > 5 {
			def.Char.Pos = Vec3{0, 0, -2}
			def.Char.Vel = Vec3{}
		}
		w.Step(tick, in)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == atk.NetID && ev.Target == def.NetID {
				if hitTick == 0 {
					hitTick = tick
					hitAmount = ev.Amount
				}
			}
		}
	}
	if hitTick != 23 || hitAmount != 90 {
		t.Fatalf("attack after i-frames: hit tick=%d amount=%d, want tick 23 / 90", hitTick, hitAmount)
	}
}

func TestDodgeMovementDistanceAndCollision(t *testing.T) {
	// Flat ground: the 27-tick dodge covers 4.5 m along its direction.
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	start := p.Char.Pos
	w.DrainEvents()
	for tick := uint32(1); tick <= 27; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[p.NetID] = Input{Tick: tick, Buttons: btnDodge, Yaw: quantizeYaw(0)} // no move: backward +Z
		}
		w.Step(tick, in)
	}
	dist := distance3(p.Char.Pos, start)
	if math.Abs(dist-4.5) > 0.05 {
		t.Fatalf("flat dodge distance = %.3f m, want 4.5", dist)
	}
	if p.Char.Pos.Z < 4.0 {
		t.Fatalf("idle dodge went the wrong way: pos=%+v", p.Char.Pos)
	}

	// Wall: a dodge into a wall box stops at the capsule and never crosses.
	wall := wallGeometry(Vec3{1.2, 2, 0}, Vec3{0.2, 2, 3})
	w2 := NewWorld(Arena{FloorY: 0, Geometry: wall})
	p2 := w2.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	maxX := 0.0
	for tick := uint32(1); tick <= 40; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			// forward (+X): look yaw -PI/2 -> forward = (-sin(-pi/2), -cos(-pi/2)) = (+1, 0)
			in[p2.NetID] = Input{Tick: tick, Buttons: btnDodge, MoveY: 127, Yaw: quantizeYaw(-math.Pi / 2)}
		}
		w2.Step(tick, in)
		if p2.Char.Pos.X > maxX {
			maxX = p2.Char.Pos.X
		}
	}
	if maxX > 1.0-0.35 {
		t.Fatalf("dodge crossed into the wall: maxX=%.3f", maxX)
	}
	if p2.Char.Pos.X < 0.05 {
		t.Fatalf("dodge did not move toward the wall at all: x=%.3f", p2.Char.Pos.X)
	}

	// Closed gate (VadoArena): dodging into the west gate stops before it.
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w3 := NewWorld(arena)
	w3.Arena.GateState = &GateBlocker{Owner: SideNeutral, Broken: false}
	p3 := w3.SpawnPlayer("P", SideVardheim, Vec3{-15.5, 10.2, 0}, math.Pi/2, 0) // faces -X toward the gate at x=-20
	p3.Char.Grounded = true
	minX := 0.0
	for tick := uint32(1); tick <= 40; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[p3.NetID] = Input{Tick: tick, Buttons: btnDodge, MoveY: 127, Yaw: quantizeYaw(math.Pi / 2)}
		}
		w3.Step(tick, in)
		if p3.Char.Pos.X < minX {
			minX = p3.Char.Pos.X
		}
	}
	if minX < -19.9 {
		t.Fatalf("dodge went through the closed gate: minX=%.3f", minX)
	}
	if minX > -18.5 {
		t.Fatalf("dodge did not move toward the gate: minX=%.3f", minX)
	}

	// Walkway (VadoArena): dodging along the walkway keeps the floor (no
	// fall-through and no teleport); the per-tick step stays bounded.
	w4 := NewWorld(arena)
	p4 := w4.SpawnPlayer("P", SideVardheim, Vec3{5, 13.55, -18.5}, 0, 0)
	p4.Char.Grounded = true
	prev := p4.Char.Pos
	maxStep := 0.0
	maxDrop := 0.0
	for tick := uint32(1); tick <= 40; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			// dodge along +X (look yaw -PI/2, move forward)
			in[p4.NetID] = Input{Tick: tick, Buttons: btnDodge, MoveY: 127, Yaw: quantizeYaw(-math.Pi / 2)}
		}
		w4.Step(tick, in)
		step := distance3(p4.Char.Pos, prev)
		if step > maxStep {
			maxStep = step
		}
		if math.Abs(p4.Char.Pos.Y-13.55) > maxDrop {
			maxDrop = math.Abs(p4.Char.Pos.Y - 13.55)
		}
		prev = p4.Char.Pos
	}
	if maxStep > 0.4 {
		t.Fatalf("dodge step exceeded the speed bound (teleport?): %.3f m/tick", maxStep)
	}
	if maxDrop > 0.3 {
		t.Fatalf("dodge on the walkway left its floor: |dy|=%.3f", maxDrop)
	}
}
