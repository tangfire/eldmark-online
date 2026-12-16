// Package game implements the Eldmark gameplay rules on top of the zone
// runtime: movement, combat and world state. The numeric rules are ported
// from eldmark-original's shared GDScript (scripts/shared/player_character.gd,
// scripts/shared/combat/*) with simplified collision (see architecture/SIMULATION.md
// strategy B): a flat ground plane at y=0 plus axis-aligned arena walls. Godot
// CharacterBody3D physics is not available in Go.
package game

import "math"

// Movement constants, ported from scripts/shared/player_character.gd.
const (
	RunSpeed           = 5.0
	SprintSpeed        = 7.5
	BackwardMultiplier = 0.65
	StrafeMultiplier   = 0.9
	GroundAcceleration = 45.0
	GroundDeceleration = 60.0
	AirAcceleration    = 6.0
	Gravity            = 22.0
	JumpVelocity       = 8.0
	TurnSpeed          = 14.0
	TerminalVelocity   = 50.0
	JumpBufferWindow   = 6
	CoyoteWindow       = 6

	// FACING_MIN_WISH: below this wish length the character does not turn.
	FacingMinWish = 0.1
	// MinWishDirection: below this the wish has no direction at all.
	MinWishDirection = 0.001
	// FloorSnap mirrors Godot's floor_snap_length (0.35 m).
	FloorSnap = 0.35

	// TickDelta is the fixed simulation step (60 Hz).
	TickDelta = 1.0 / 60.0
)

// Vec3 is a minimal 3D vector (float64, matching GDScript's float precision).
type Vec3 struct {
	X, Y, Z float64
}

func (v Vec3) Add(o Vec3) Vec3      { return Vec3{v.X + o.X, v.Y + o.Y, v.Z + o.Z} }
func (v Vec3) Sub(o Vec3) Vec3      { return Vec3{v.X - o.X, v.Y - o.Y, v.Z - o.Z} }
func (v Vec3) Scale(s float64) Vec3 { return Vec3{v.X * s, v.Y * s, v.Z * s} }
func (v Vec3) Dot(o Vec3) float64   { return v.X*o.X + v.Y*o.Y + v.Z*o.Z }
func (v Vec3) LengthSq() float64    { return v.Dot(v) }
func (v Vec3) Length() float64      { return math.Sqrt(v.LengthSq()) }

// LimitLength clamps the vector to at most max length (Vector3.limit_length).
func (v Vec3) LimitLength(max float64) Vec3 {
	l := v.Length()
	if l > max && l > 0 {
		return v.Scale(max / l)
	}
	return v
}

// MoveToward steps toward target by at most maxDelta (Vector3.move_toward).
func (v Vec3) MoveToward(target Vec3, maxDelta float64) Vec3 {
	delta := target.Sub(v)
	d := delta.Length()
	if d <= maxDelta || d == 0 {
		return target
	}
	return v.Add(delta.Scale(maxDelta / d))
}

// WrapPi wraps to [-PI, PI] (Godot's wrapf(x, -PI, PI)).
func WrapPi(x float64) float64 {
	r := math.Mod(x+math.Pi, 2*math.Pi)
	if r < 0 {
		r += 2 * math.Pi
	}
	return r - math.Pi
}

// RotateToward moves from toward to by at most delta along the shortest path
// (Godot's global rotate_toward).
func RotateToward(from, to, delta float64) float64 {
	diff := WrapPi(to - from)
	if math.Abs(diff) <= delta {
		return to
	}
	sign := 1.0
	if diff < 0 {
		sign = -1
	}
	return from + sign*delta
}

// CharState is the movement-relevant state of one character, mirroring the
// members PlayerCharacter.simulate reads.
type CharState struct {
	Pos Vec3
	Vel Vec3
	Yaw float64
	// Grounded is whether the character was on the ground when the last tick ended.
	Grounded bool
	// Realm is the character's faction (0 = NPC/neutral,1..3 = realm),
	// copied from Entity.Side each step so the shared collision query can
	// apply the fort gate's per-realm rule (fort_gate.gd layers_for).
	Realm int
	// PrevButtons is the button mask of the last applied input (rising edges).
	PrevButtons uint16
	// LastInputTick is the tick of the last applied input.
	LastInputTick uint32
	// CoyoteTicks counts air ticks remaining in which jumping is still allowed.
	CoyoteTicks int
	// JumpBufferTicks counts remaining ticks of a buffered jump press.
	JumpBufferTicks int
}

// Arena is the simplified collision world: a flat floor at FloorY and
// rectangular walls — or, when Geometry is set, the exported static
// collision of the real map (heightfield + shapes; collision_geometry.go).
type Arena struct {
	// HalfX/ halfZ bound the walkable area (walls at +/-HalfX, +/-HalfZ).
	// Ignored when Geometry is set: the map's own limit shapes bound it.
	HalfX, HalfZ float64
	// FloorY is the height of the flat ground plane. The test arenas use 0;
	// the real vado_gris fort courtyard plateau sits at y=10.2 (measured,
	// see architecture/SIMULATION.md), so gameplay there must not run at y=0
	// or everything spawns below the visible terrain.
	FloorY float64
	// Geometry, when non-nil, replaces the flat floor and rectangular
	// bounds with the exported collision of the real map (M6-1B): floor
	// probes query the heightfield + box top faces, and the capsule slides
	// along the real walls/crates instead of the +/-HalfX rectangle.
	Geometry *Geometry
	// GateState is the fort gate's movement state for this tick (owner and
	// breakage); nil treats the gate as neutral-closed. The world refreshes
	// it from its fortress before each movement step.
	GateState *GateBlocker
}

// DefaultArena is the first playable arena: a 60 x 60 m flat square at y=0.
func DefaultArena() Arena { return Arena{HalfX: 30, HalfZ: 30} }

// VadoCourtyard is the fort courtyard of the real vado_gris map: Terrain3D
// heights there measure 10.14-10.26 m across +/-20 m, so the flat floor model
// fits the plateau (bounded to +/-16 m to stay on it). The fort's tower
// collision occupies roughly x in [-4,4], z in [-4,4] and is not modeled.
func VadoCourtyard() Arena {
	// HalfX20: the courtyard reaches the west wall where the FortGate sits
	// (client scene: Fuerte at origin, gate at x=-20); HalfZ stays16.
	return Arena{HalfX: 20, HalfZ: 16, FloorY: 10.2}
}

// ActionOutput is ActionMachine.Output for the subset of actions the Go slice
// implements (none and light attack). See scripts/shared/combat/action_machine.gd.
type ActionOutput struct {
	// ScaledMovement: inside an action the target speed is wish*run*moveScale.
	ScaledMovement bool
	MoveScale      float64
	LungeSpeed     float64
	// TurnRate < 0 means "turn with the camera at TurnSpeed when moving".
	TurnRate    float64
	SnapYaw     bool
	AllowJump   bool
	AllowSprint bool
	// ForcedVelocity imposes horizontal velocity without acceleration (dodge/push).
	ForcedVelocity bool
	Velocity       Vec3
	SpeedFactor    float64
	Rooted         bool
}

// RestOutput is the neutral action output (no action in progress).
func RestOutput() ActionOutput {
	return ActionOutput{
		MoveScale:   1,
		TurnRate:    -1,
		AllowJump:   true,
		AllowSprint: true,
		SpeedFactor: 1,
	}
}

// Simulate advances one character one tick with the given input. It is
// deterministic: no clock, no randomness, no global state. delta must be
// TickDelta. The action output comes from the combat state machine.
func (c *CharState) Simulate(in Input, action ActionOutput, arena Arena) {
	wasGrounded := c.Grounded

	// Desired direction on the horizontal plane, relative to the camera yaw.
	// Godot convention: yaw 0 faces -Z; forward = (-sin, 0, -cos), right = (cos, 0, -sin).
	yaw := in.LookYaw()
	forward := Vec3{-math.Sin(yaw), 0, -math.Cos(yaw)}
	right := Vec3{math.Cos(yaw), 0, -math.Sin(yaw)}
	mx, my := in.Move()
	wish := right.Scale(mx).Add(forward.Scale(my)).LimitLength(1)
	wishLen := wish.Length()

	// Orientation.
	newYaw := c.Yaw
	switch {
	case action.SnapYaw:
		newYaw = WrapPi(in.LookYaw())
	case action.TurnRate >= 0:
		newYaw = WrapPi(RotateToward(c.Yaw, in.LookYaw(), action.TurnRate*TickDelta))
	case wishLen > FacingMinWish:
		newYaw = WrapPi(RotateToward(c.Yaw, in.LookYaw(), TurnSpeed*TickDelta))
	}
	c.Yaw = newYaw

	horizontal := Vec3{c.Vel.X, 0, c.Vel.Z}
	if action.ForcedVelocity {
		c.Vel.X = action.Velocity.X
		c.Vel.Z = action.Velocity.Z
	} else {
		var target Vec3
		if action.ScaledMovement {
			target = wish.Scale(RunSpeed * action.MoveScale)
			if action.LungeSpeed != 0 {
				lunge := Vec3{-math.Sin(c.Yaw), 0, -math.Cos(c.Yaw)}
				target = target.Add(lunge.Scale(action.LungeSpeed))
			}
		} else {
			speed := RunSpeed
			if action.AllowSprint && in.HasButton(btnSprint) && my > 0.5 && c.Grounded {
				speed = SprintSpeed
			}
			if my < 0 {
				speed *= BackwardMultiplier
			}
			if math.Abs(mx) > math.Abs(my) {
				speed *= StrafeMultiplier
			}
			target = wish.Scale(speed)
		}
		target = target.Scale(action.SpeedFactor)

		rate := AirAcceleration
		if c.Grounded {
			slowingDown := horizontal.Dot(target) < horizontal.LengthSq()
			if slowingDown {
				rate = GroundDeceleration
			} else {
				rate = GroundAcceleration
			}
		} else if wishLen > MinWishDirection && !action.Rooted &&
			!(action.ScaledMovement && action.MoveScale <= 0) {
			// In the air there is no braking in the wished direction: preserve
			// carried speed, only turn or add speed up to the target.
			wishDir := wish.Scale(1 / wishLen)
			carried := horizontal.Dot(wishDir)
			if carried > target.Length() {
				target = wishDir.Scale(carried)
			}
		}
		horizontal = horizontal.MoveToward(target, rate*TickDelta)
		c.Vel.X = horizontal.X
		c.Vel.Z = horizontal.Z
	}

	// Gravity with limited fall speed.
	if !c.Grounded {
		c.Vel.Y = math.Max(c.Vel.Y-Gravity*TickDelta, -TerminalVelocity)
	}

	// Jump: rising edge enters the buffer; jumps with ground or coyote time.
	justPressed := in.Buttons &^ c.PrevButtons
	if c.JumpBufferTicks > 0 {
		c.JumpBufferTicks--
	}
	if justPressed&btnJump != 0 {
		c.JumpBufferTicks = JumpBufferWindow
	}
	jumpedNow := false
	if action.AllowJump && c.JumpBufferTicks > 0 && (c.Grounded || c.CoyoteTicks > 0) {
		c.Vel.Y = JumpVelocity
		c.JumpBufferTicks = 0
		jumpedNow = true
	}

	c.moveAndSlide(arena)
	c.Grounded = c.computeGrounded(wasGrounded, arena)

	// Coyote time refilled on the ground, consumed in the air.
	switch {
	case jumpedNow:
		c.CoyoteTicks = 0
	case c.Grounded || wasGrounded:
		c.CoyoteTicks = CoyoteWindow
	default:
		if c.CoyoteTicks > 0 {
			c.CoyoteTicks--
		}
	}
	c.PrevButtons = in.Buttons &^ btnSubstituted
	c.LastInputTick = in.Tick
}

// moveAndSlide replaces Godot's CharacterBody3D.move_and_slide with the
// simplified collision model: integrate, then either slide along the real
// exported shapes (Geometry) or keep the floor at FloorY and clamp to the
// arena rectangle.
func (c *CharState) moveAndSlide(arena Arena) {
	c.Pos.X += c.Vel.X * TickDelta
	c.Pos.Y += c.Vel.Y * TickDelta
	c.Pos.Z += c.Vel.Z * TickDelta
	if arena.Geometry != nil {
		arena.Geometry.SlideCapsuleEx(&c.Pos, &c.Vel, c.Realm, arena.GateState)
		return
	}
	// Walls: clamp the axis and zero its velocity component (slide).
	if c.Pos.X > arena.HalfX {
		c.Pos.X = arena.HalfX
		c.Vel.X = 0
	} else if c.Pos.X < -arena.HalfX {
		c.Pos.X = -arena.HalfX
		c.Vel.X = 0
	}
	if c.Pos.Z > arena.HalfZ {
		c.Pos.Z = arena.HalfZ
		c.Vel.Z = 0
	} else if c.Pos.Z < -arena.HalfZ {
		c.Pos.Z = -arena.HalfZ
		c.Vel.Z = 0
	}
}

// computeGrounded decides floor contact after the move: on the floor at or
// below arena.FloorY, or (only while the previous tick was on the floor)
// falling within the snap distance. Godot's move_and_slide snaps a body that
// never left the floor (step-downs within floor_snap_length) but never snaps
// a jumping body back mid-air; snapping unconditionally would land jumps up to
// 0.35 m early. With Geometry the floor is the exported surface under the
// capsule (heightfield, walkway slabs, ramp slopes...) probed at the feet.
func (c *CharState) computeGrounded(wasGrounded bool, arena Arena) bool {
	floor := arena.FloorY
	if arena.Geometry != nil {
		f, _, ok := arena.Geometry.FloorAt(c.Pos.X, c.Pos.Z, c.Pos.Y, FloorSnap)
		if !ok {
			return false // no surface in reach: falling
		}
		floor = f
	}
	if c.Pos.Y <= floor {
		if c.Pos.Y < floor {
			c.Pos.Y = floor
		}
		if c.Vel.Y < 0 {
			c.Vel.Y = 0
		}
		return true
	}
	// Rising (jumping) never snaps to the floor.
	if c.Vel.Y > 0 {
		return false
	}
	if wasGrounded && c.Pos.Y <= floor+FloorSnap {
		c.Pos.Y = floor
		c.Vel.Y = 0
		return true
	}
	return false
}
