package game

import (
	"math"
	"testing"
)

func newChar() *CharState {
	return &CharState{Pos: Vec3{}, Yaw: 0, Grounded: true}
}

// TestRunForwardMatchesSpeed: with a forward wish the character accelerates to
// run speed (5 m/s) and moves along -Z (yaw 0 faces -Z in Godot convention).
func TestRunForwardMatchesSpeed(t *testing.T) {
	c := newChar()
	arena := DefaultArena()
	in := Input{MoveY: 127} // forward, quantized full
	for i := 0; i < 60; i++ {
		in.Tick = uint32(i + 1)
		c.Simulate(in, RestOutput(), arena)
	}
	// After 1 s: acceleration reaches 5 m/s in 5/45 s, so distance is close to
	// but slightly below 5 m; assert the qualitative window.
	if c.Vel.Z > -4.9 || c.Vel.Z < -5.01 {
		t.Fatalf("velocity after 1s = %v, want ~-5", c.Vel.Z)
	}
	if c.Pos.Z > -4.5 || c.Pos.Z > -0.0 {
		t.Fatalf("position after 1s = %v, want negative and near -4.7", c.Pos.Z)
	}
	if !c.Grounded {
		t.Fatal("must stay grounded")
	}
	if math.Abs(c.Pos.X) > 1e-9 {
		t.Fatalf("no lateral drift expected, got %v", c.Pos.X)
	}
}

// TestSprintRequiresGroundedForwardPress verifies the sprint rules: sprint only
// with the button, forward wish > 0.5 and grounded.
func TestSprintRequiresGroundedForwardPress(t *testing.T) {
	arena := DefaultArena()

	// Sprint on the ground.
	c := newChar()
	in := Input{MoveY: 127, Buttons: btnSprint}
	for i := 0; i < 60; i++ {
		in.Tick = uint32(i + 1)
		c.Simulate(in, RestOutput(), arena)
	}
	if c.Vel.Z > -7.4 {
		t.Fatalf("sprint speed not reached: %v", c.Vel.Z)
	}

	// Same input in the air must not add sprint speed (momentum preserved).
	c2 := newChar()
	c2.Grounded = false
	c2.Pos.Y = 5
	c2.Vel.Z = -5 // carried run speed
	in2 := Input{MoveY: 127, Buttons: btnSprint}
	for i := 0; i < 30; i++ {
		in2.Tick = uint32(i + 1)
		c2.Simulate(in2, RestOutput(), arena)
	}
	// Air control may add speed up to the (non-sprint) target of 5 m/s but not 7.5.
	if c2.Vel.Z < -5.01 {
		t.Fatalf("air speed must not jump to sprint: %v", c2.Vel.Z)
	}
}

// TestJumpBufferAndLanding: a jump press leaves the ground, gravity pulls back,
// the character lands and is grounded again.
func TestJumpBufferAndLanding(t *testing.T) {
	c := newChar()
	arena := DefaultArena()
	in := Input{Tick: 1, Buttons: btnJump}
	c.Simulate(in, RestOutput(), arena)
	if c.Grounded {
		t.Fatal("jump must leave the floor on the press tick")
	}
	if c.Vel.Y != JumpVelocity {
		t.Fatalf("jump velocity = %v, want %v", c.Vel.Y, JumpVelocity)
	}
	// No gravity on the jump tick itself (grounded was true at start).
	if c.Pos.Y <= 0 {
		t.Fatalf("must rise, y=%v", c.Pos.Y)
	}

	landed := -1
	for i := 2; i < 120; i++ {
		in = Input{Tick: uint32(i)}
		c.Simulate(in, RestOutput(), arena)
		if c.Grounded {
			landed = i
			break
		}
	}
	if landed < 0 {
		t.Fatal("never landed")
	}
	if c.Pos.Y != 0 || c.Vel.Y != 0 {
		t.Fatalf("landing must zero y/vel, got %v %v", c.Pos.Y, c.Vel.Y)
	}
	// Coyote window refilled on the ground.
	if c.CoyoteTicks != CoyoteWindow {
		t.Fatalf("coyote = %d, want %d", c.CoyoteTicks, CoyoteWindow)
	}
}

// TestCoyoteTimeAllowsJumpAfterEdge: walking off... (flat arena: simulate by
// starting airborne with coyote left from the previous ground tick).
func TestCoyoteTimeAllowsJumpAfterEdge(t *testing.T) {
	c := newChar()
	arena := DefaultArena()
	// One grounded tick refills coyote, then become airborne.
	c.Simulate(Input{Tick: 1}, RestOutput(), arena)
	if c.CoyoteTicks != CoyoteWindow {
		t.Fatalf("coyote refill = %d", c.CoyoteTicks)
	}
	// Force airborne (as if the floor ended) without jumping.
	c.Pos.Y = 1.0
	c.Vel.Y = -1
	c.Grounded = false
	// Consume 2 air ticks: coyote decreases.
	for i := 2; i <= 3; i++ {
		c.Simulate(Input{Tick: uint32(i)}, RestOutput(), arena)
	}
	if c.CoyoteTicks != CoyoteWindow-2 {
		t.Fatalf("coyote consumed = %d", c.CoyoteTicks)
	}
	// Jump press while airborne but within coyote: allowed.
	yBefore := c.Pos.Y
	c.Simulate(Input{Tick: 4, Buttons: btnJump}, RestOutput(), arena)
	if c.Vel.Y != JumpVelocity {
		t.Fatalf("coyote jump not applied (y=%v vel=%v)", yBefore, c.Vel.Y)
	}
	if c.CoyoteTicks != 0 {
		t.Fatal("jumping exhausts coyote")
	}
}

// TestArenaWallsClampPosition: the simplified collision keeps the character
// inside the arena and slides along the wall.
func TestArenaWallsClampPosition(t *testing.T) {
	c := newChar()
	arena := Arena{HalfX: 5, HalfZ: 5}
	// Face +X (yaw = -PI/2 gives forward = (cos(-PI/2)? ...) use wish directly:
	// yaw 0 forward is -Z; strafe right (move.x=127) moves along +X.
	in := Input{MoveX: 127}
	for i := 0; i < 600; i++ {
		in.Tick = uint32(i + 1)
		c.Simulate(in, RestOutput(), arena)
	}
	if c.Pos.X > arena.HalfX+1e-9 {
		t.Fatalf("x beyond wall: %v", c.Pos.X)
	}
	if c.Pos.X < arena.HalfX-0.5 {
		t.Fatalf("expected to reach the wall, x=%v", c.Pos.X)
	}
	// Velocity into the wall is zeroed (slide).
	if c.Vel.X > 0 {
		t.Fatalf("velocity into wall not zeroed: %v", c.Vel.X)
	}
}

// TestTurnTowardCamera: with movement the character turns toward the input yaw.
func TestTurnTowardCamera(t *testing.T) {
	c := newChar()
	arena := DefaultArena()
	target := math.Pi / 2 // camera yaw90 degrees
	in := Input{MoveY: 127, Yaw: quantize(target)}
	for i := 0; i < 60; i++ {
		in.Tick = uint32(i + 1)
		c.Simulate(in, RestOutput(), arena)
	}
	if math.Abs(WrapPi(c.Yaw-target)) > 1e-6 {
		t.Fatalf("yaw = %v, want %v", c.Yaw, target)
	}
}

func quantize(y float64) uint16 {
	return QuantizeYaw(y)
}

// TestActionMachineLightAttackOutput: during a light attack movement is scaled,
// jumping/sprinting are blocked, yaw snaps on the first tick and the lunge
// applies until the end of the active window.
func TestActionMachineLightAttackOutput(t *testing.T) {
	c := NewCombatState()
	in := Input{Tick: 10, Buttons: btnPrimary}
	out := c.Step(in, true, 10, 0)
	if c.Action != ActionLight || c.Attack != LightCombo[0] {
		t.Fatalf("attack not started: %+v", c)
	}
	if !out.SnapYaw || !out.ScaledMovement || out.MoveScale != 0.3 {
		t.Fatalf("start output wrong: %+v", out)
	}
	if out.AllowJump || out.AllowSprint {
		t.Fatal("attack must block jump and sprint")
	}
	if out.LungeSpeed != 1.5 || out.TurnRate != 6.0 {
		t.Fatalf("lunge/turn wrong: %+v", out)
	}

	// During recovery (after active window) the turn is locked to 0 and there
	// is no lunge.
	recoveryTick := uint32(10 + LightCombo[0].ActiveTo() + 1)
	out = c.Step(Input{Tick: recoveryTick}, true, recoveryTick, 0)
	if out.LungeSpeed != 0 || out.TurnRate != 0 {
		t.Fatalf("recovery output wrong: %+v", out)
	}

	// A press inside the combo window links the next attack.
	linkTick := uint32(10 + LightCombo[0].ComboWindowFrom())
	out = c.Step(Input{Tick: linkTick, Buttons: btnPrimary}, true, linkTick, 0)
	if !c.PendingLink {
		t.Fatal("press in combo window must be stored")
	}
	endTick := uint32(10 + LightCombo[0].TotalTicks())
	out = c.Step(Input{Tick: endTick}, true, endTick, 0)
	if c.Action != ActionLight || c.Attack != LightCombo[1] {
		t.Fatalf("combo link failed: action=%v attack=%v", c.Action, c.Attack)
	}
	_ = out

	// Without a stored press the action ends at total ticks.
	c2 := NewCombatState()
	c2.Step(Input{Tick: 1, Buttons: btnPrimary}, true, 1, 0)
	after := uint32(1 + LightCombo[0].TotalTicks())
	out = c2.Step(Input{Tick: after}, true, after, 0)
	if c2.Action != ActionNone {
		t.Fatalf("action must end, got %v", c2.Action)
	}
	if out.ScaledMovement {
		t.Fatal("rest output after end")
	}
}

// TestAttackRequiresGrounded: pressing primary in the air does nothing.
func TestAttackRequiresGrounded(t *testing.T) {
	c := NewCombatState()
	out := c.Step(Input{Tick: 5, Buttons: btnPrimary}, false, 5, 0)
	if c.Action != ActionNone || out.ScaledMovement {
		t.Fatalf("airborne attack started: %+v", out)
	}
}

// TestSubstitutedInputDoesNotTriggerAttack: the server-set substituted bit must
// not count as a press (no invented attacks through packet loss).
func TestSubstitutedInputDoesNotTriggerAttack(t *testing.T) {
	c := NewCombatState()
	// First, a real press starts an attack and is applied to prev buttons.
	c.Step(Input{Tick: 5, Buttons: btnPrimary}, true, 5, 0)
	// End the action.
	end := uint32(5 + LightCombo[0].TotalTicks())
	c.Step(Input{Tick: end}, true, end, btnPrimary)
	if c.Action != ActionNone {
		t.Fatalf("action should have ended: %v", c.Action)
	}
	// A substituted copy of the primary-holding input arrives: prevButtons
	// already contains PRIMARY, so no new edge.
	sub := Input{Tick: end + 1, Buttons: btnPrimary | btnSubstituted}
	out := c.Step(sub, true, end+1, btnPrimary)
	if c.Action != ActionNone {
		t.Fatalf("substituted input invented an attack: %+v", out)
	}
}
