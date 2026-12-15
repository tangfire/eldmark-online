package game

import (
	"math"
)

// Attack timing is converted from seconds at 60 Hz with roundi(s*60), the same
// conversion CombatCatalog performs in scripts/shared/combat/attack_ticks.gd.
func ticksOf(seconds float64) int {
	return int(math.Round(seconds * 60))
}

// HitShape is scripts/shared/combat/hit_shape.gd (sector volume).
type HitShape struct {
	RangeM    float64
	InnerM    float64
	AngleDeg  float64
	HeightMin float64
	HeightMax float64
}

// Character capsule, equal to the Collision node (hit_shapes.gd constants).
const (
	CapsuleRadius = 0.4
	CapsuleHeight = 1.8
)

// AttackDef is one AttackDefinition (data/combat/sword_shield/*.tres).
type AttackDef struct {
	Name             string
	WindupTicks      int
	ActiveTicks      int
	RecoveryTicks    int
	ComboWindowTicks int
	LungeSpeed       float64
	TurnRate         float64
	MoveSpeedScale   float64
	BaseDamage       int
	DamageType       uint8
	Shape            HitShape
}

// TotalTicks is windup + active + recovery.
func (a *AttackDef) TotalTicks() int { return a.WindupTicks + a.ActiveTicks + a.RecoveryTicks }

// ActiveFrom/ActiveTo are the [from, to) hit window relative to action start.
func (a *AttackDef) ActiveFrom() int { return a.WindupTicks }
func (a *AttackDef) ActiveTo() int   { return a.WindupTicks + a.ActiveTicks }

// ComboWindowFrom is the first recovery tick in which a press links the next attack.
func (a *AttackDef) ComboWindowFrom() int {
	if a.ComboWindowTicks == 0 {
		return a.TotalTicks()
	}
	return a.TotalTicks() - a.ComboWindowTicks
}

var swordLightShape = HitShape{
	RangeM: 2.6, InnerM: 0, AngleDeg: 100, HeightMin: 0.2, HeightMax: 2.0,
}

// LightCombo is the sword_shield light combo (data/combat/sword_shield/*.tres).
var LightCombo = []*AttackDef{
	{
		Name: "sword_light_1", WindupTicks: ticksOf(0.2), ActiveTicks: ticksOf(0.1),
		RecoveryTicks: ticksOf(0.3), ComboWindowTicks: ticksOf(0.15),
		LungeSpeed: 1.5, TurnRate: 6.0, MoveSpeedScale: 0.3, BaseDamage: 90,
		DamageType: 0, Shape: swordLightShape,
	},
	{
		Name: "sword_light_2", WindupTicks: ticksOf(0.18), ActiveTicks: ticksOf(0.1),
		RecoveryTicks: ticksOf(0.3), ComboWindowTicks: ticksOf(0.15),
		LungeSpeed: 1.5, TurnRate: 6.0, MoveSpeedScale: 0.3, BaseDamage: 90,
		DamageType: 0, Shape: swordLightShape,
	},
	{
		Name: "sword_light_3", WindupTicks: ticksOf(0.25), ActiveTicks: ticksOf(0.1),
		RecoveryTicks: ticksOf(0.45), ComboWindowTicks: 0,
		LungeSpeed: 2.0, TurnRate: 6.0, MoveSpeedScale: 0.2, BaseDamage: 130,
		DamageType: 0, Shape: swordLightShape,
	},
}

// CombatAction mirrors ActionMachine's action slots (subset: none, light).
type CombatAction uint8

const (
	ActionNone  CombatAction = 0
	ActionLight CombatAction = 1
)

// CombatState is the per-character action machine state used by the Go slice.
type CombatState struct {
	Action     CombatAction
	Attack     *AttackDef
	ActionTick uint32
	ComboStep  int
	// PendingLink is a PRIMARY press stored during the combo window.
	PendingLink bool
	// AttackID uniquely identifies the current (and last) attack for hit dedupe.
	AttackID uint32
	// HitTargets records which entities were already hit by the current attack.
	HitTargets map[uint16]bool
	// NextAttackID hands out unique attack ids.
	nextAttackID uint32
}

// NewCombatState returns a character at rest.
func NewCombatState() *CombatState {
	return &CombatState{HitTargets: map[uint16]bool{}}
}

// Reset returns the state to rest (respawn).
func (c *CombatState) Reset() {
	c.Action = ActionNone
	c.Attack = nil
	c.PendingLink = false
	c.HitTargets = map[uint16]bool{}
}

// Relative is the tick offset since the current action started (0 when at rest).
func (c *CombatState) Relative(tick uint32) int {
	if c.Action == ActionNone {
		return -1
	}
	return int(tick - c.ActionTick)
}

// Step advances the action machine one tick and returns the movement output
// (ActionMachine.step + _fill_output subset). prevButtons is the character's
// button mask of the previous tick (before this input was applied).
func (c *CombatState) Step(in Input, grounded bool, tick uint32, prevButtons uint16) ActionOutput {
	justPressed := in.Buttons &^ prevButtons

	if c.Action != ActionNone {
		rel := int(tick - c.ActionTick)
		atk := c.Attack
		if rel >= atk.TotalTicks() {
			// Action over: link the stored press or return to rest.
			if c.PendingLink && grounded {
				c.startLight(in, tick)
			} else {
				c.Action = ActionNone
				c.Attack = nil
				c.PendingLink = false
			}
		} else if justPressed&btnPrimary != 0 && rel >= atk.ComboWindowFrom() {
			c.PendingLink = true
		}
	}

	if c.Action == ActionNone {
		if justPressed&btnPrimary != 0 && grounded {
			c.startLight(in, tick)
		} else {
			return RestOutput()
		}
	}

	return c.output(tick)
}

// output mirrors _fill_output for a light attack.
func (c *CombatState) output(tick uint32) ActionOutput {
	out := RestOutput()
	atk := c.Attack
	out.ScaledMovement = true
	out.MoveScale = atk.MoveSpeedScale
	out.AllowJump = false
	out.AllowSprint = false
	rel := int(tick - c.ActionTick)
	if rel < atk.ActiveTo() {
		out.LungeSpeed = atk.LungeSpeed
		out.TurnRate = atk.TurnRate
		if rel == 0 {
			out.SnapYaw = true
		}
	} else {
		out.TurnRate = 0
	}
	return out
}

// startLight begins the next combo step (mirror of _try_start_light).
func (c *CombatState) startLight(in Input, tick uint32) {
	index := c.ComboStep
	if index >= len(LightCombo) {
		index = len(LightCombo) - 1
	}
	atk := LightCombo[index]
	c.Action = ActionLight
	c.Attack = atk
	c.ActionTick = tick
	c.ComboStep = (index + 1) % len(LightCombo)
	c.PendingLink = false
	c.nextAttackID++
	c.AttackID = c.nextAttackID
	c.HitTargets = map[uint16]bool{}
}

// SectorHitsCapsule ports HitShapes.sector_hits_capsule exactly: a horizontal
// sector from origin at yaw against a vertical capsule resting at feet.
func SectorHitsCapsule(origin Vec3, yaw float64, shape HitShape, feet Vec3) bool {
	const eps = 1e-6
	// Height.
	shapeBottom := origin.Y + shape.HeightMin
	shapeTop := origin.Y + shape.HeightMax
	if shapeBottom > feet.Y+CapsuleHeight+eps || shapeTop < feet.Y-eps {
		return false
	}
	// Horizontal distance to the axis.
	dx := feet.X - origin.X
	dz := feet.Z - origin.Z
	distance := math.Hypot(dx, dz)
	if distance > shape.RangeM+CapsuleRadius+eps {
		return false
	}
	if distance < shape.InnerM-CapsuleRadius-eps {
		return false
	}
	// Angle: with the origin inside the capsule's disc there is no direction.
	if distance <= CapsuleRadius {
		return true
	}
	fx, fz := -math.Sin(yaw), -math.Cos(yaw)
	cosAngle := (fx*dx + fz*dz) / distance
	angle := math.Acos(math.Max(-1, math.Min(1, cosAngle)))
	limit := shape.AngleDeg*math.Pi/180*0.5 + math.Asin(math.Min(1, CapsuleRadius/distance))
	return angle <= limit+eps
}

// SectorHitsBox approximates HitShapes.sector_hits_box for the slice's
// axis-aligned gate box (docs/fortress.md3.3): the swing's height band must
// overlap the box, the box point closest to the origin must lie within the
// sector's range, and the direction to it within the half-angle. The gate
// never moves, so callers pass the attacker's current swing origin (no
// rewind for structures).
func SectorHitsBox(origin Vec3, yaw float64, shape HitShape, center, half Vec3) bool {
	const eps = 1e-6
	// Height overlap of the swing band and the box.
	shapeBottom := origin.Y + shape.HeightMin
	shapeTop := origin.Y + shape.HeightMax
	boxBottom := center.Y - half.Y
	boxTop := center.Y + half.Y
	if shapeBottom > boxTop+eps || shapeTop < boxBottom-eps {
		return false
	}
	// Closest point of the box to the origin (XZ).
	clampX := math.Max(center.X-half.X, math.Min(origin.X, center.X+half.X))
	clampZ := math.Max(center.Z-half.Z, math.Min(origin.Z, center.Z+half.Z))
	dx, dz := clampX-origin.X, clampZ-origin.Z
	dist := math.Hypot(dx, dz)
	if dist > shape.RangeM+eps {
		return false
	}
	if shape.InnerM > 0 && dist < shape.InnerM-eps {
		return false
	}
	if dist <= eps {
		return true // the origin is on the box: inside the sector by definition
	}
	fx, fz := -math.Sin(yaw), -math.Cos(yaw)
	cosAngle := (fx*dx + fz*dz) / dist
	angle := math.Acos(math.Max(-1, math.Min(1, cosAngle)))
	return angle <= shape.AngleDeg*math.Pi/180*0.5+eps
}
