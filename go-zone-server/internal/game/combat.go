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

// Combat rules (data/combat/combat_rules.tres) — the subset the Go slice
// simulates (M6-3C §B/§C). The full rules also carry armor, status effects
// and abilities, which are out of this slice's scope.
// Hit flags of the HIT event (net_messages.gd EntityEvent.HIT_FLAG_*).
const (
	HitFlagCritical    uint8 = 1 << 0
	HitFlagBlocked     uint8 = 1 << 1
	HitFlagParried     uint8 = 1 << 2
	HitFlagGuardBreak  uint8 = 1 << 3
	HitFlagLethal      uint8 = 1 << 4
	HitFlagInterrupted uint8 = 1 << 5
	HitFlagDowned      uint8 = 1 << 6
)

// Melee line-of-sight ray heights (hit_shapes.gd).
const (
	MeleeSightFromHeight = 1.4
	MeleeSightToHeight   = 0.9
)

const (
	CombatStaminaMax             = 1000
	CombatStaminaRegenPerTick    = 3
	CombatStaminaRegenDelayTicks = 36 // stamina_regen_delay_s 0.6 s
	CombatExhaustedRegenPerTick  = 1
	CombatExhaustedExitThreshold = 300
	CombatHoldToHeavyTicks       = 8
	CombatInputBufferTicks       = 8
	CombatParryWindowTicks       = 6
	CombatParryCooldownTicks     = 30
	CombatParryStaggerTicks      = 36 // parry_stagger_s 0.6 s
	CombatGuardBreakStunTicks    = 60 // guard_break_stun_s 1.0 s
	CombatBackstabAngleDeg       = 120.0
	CombatCritMultiplier         = 1.5
	CombatArmorBase              = 1000
)

// AttackDef is one AttackDefinition (data/combat/*/*.tres), converted to
// ticks like the original AttackTicks catalog (M6-3C §B). The player's
// sword_shield attacks and the NPC weapons (npc_guard, npc_hollow,
// npc_captain) share this table.
type AttackDef struct {
	// ID is the catalog u16 of the original CombatCatalog (alphabetical
	// order of the attack ids; 0 = none) carried by HIT events.
	ID                      uint16
	Name                    string
	Heavy                   bool
	WindupTicks             int
	ActiveTicks             int
	RecoveryTicks           int
	ComboWindowTicks        int
	CancelToDodgeFromTicks  int
	StaminaCost             int
	LungeSpeed              float64
	TurnRate                float64
	MoveSpeedScale          float64
	BaseDamage              int
	DamageType              uint8
	HyperArmor              bool
	Unblockable             bool
	StaggerTicks            int
	KnockbackSpeed          float64
	ChargeMinTicks          int
	ChargeMaxTicks          int
	ChargeDamageScale       float64
	ChargeMoveScale         float64
	ChargeTurnRate          float64
	ChargeSpeedScale        float64
	ProjectileID            uint16
	ProjectileSpeedMPS      float64
	StunTicks               int
	OnHitStatusID           uint8
	OnHitStatusApplications int
	Shape                   HitShape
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
		ID: AttackIDSwordLight1, Name: "sword_light_1", WindupTicks: ticksOf(0.2), ActiveTicks: ticksOf(0.1),
		RecoveryTicks: ticksOf(0.3), ComboWindowTicks: ticksOf(0.15),
		CancelToDodgeFromTicks: ticksOf(0.4),
		LungeSpeed:             1.5, TurnRate: 6.0, MoveSpeedScale: 0.3, BaseDamage: 90,
		DamageType: 0, ChargeDamageScale: 1.0, ChargeMoveScale: 0.4, ChargeTurnRate: 4.0,
		ChargeSpeedScale: 1.0, ProjectileSpeedMPS: 45.0, OnHitStatusApplications: 1,
		Shape: swordLightShape,
	},
	{
		ID: AttackIDSwordLight2, Name: "sword_light_2", WindupTicks: ticksOf(0.18), ActiveTicks: ticksOf(0.1),
		RecoveryTicks: ticksOf(0.3), ComboWindowTicks: ticksOf(0.15),
		CancelToDodgeFromTicks: ticksOf(0.38),
		LungeSpeed:             1.5, TurnRate: 6.0, MoveSpeedScale: 0.3, BaseDamage: 90,
		DamageType: 0, ChargeDamageScale: 1.0, ChargeMoveScale: 0.4, ChargeTurnRate: 4.0,
		ChargeSpeedScale: 1.0, ProjectileSpeedMPS: 45.0, OnHitStatusApplications: 1,
		Shape: swordLightShape,
	},
	{
		ID: AttackIDSwordLight3, Name: "sword_light_3", WindupTicks: ticksOf(0.25), ActiveTicks: ticksOf(0.1),
		RecoveryTicks: ticksOf(0.45), ComboWindowTicks: 0,
		CancelToDodgeFromTicks: ticksOf(0.5),
		LungeSpeed:             2.0, TurnRate: 6.0, MoveSpeedScale: 0.2, BaseDamage: 130,
		DamageType: 0, StaggerTicks: ticksOf(0.3),
		ChargeDamageScale: 1.0, ChargeMoveScale: 0.4, ChargeTurnRate: 4.0,
		ChargeSpeedScale: 1.0, ProjectileSpeedMPS: 45.0, OnHitStatusApplications: 1,
		Shape: swordLightShape,
	},
}

// CombatAction mirrors CombatState.Action of the original (subset the Go
// slice simulates; the numeric values are the wire action byte's low nibble).
type CombatAction uint8

const (
	ActionNone    CombatAction = 0
	ActionLight   CombatAction = 1
	ActionHeavy   CombatAction = 2
	ActionCharge  CombatAction = 3
	ActionBlock   CombatAction = 4
	ActionDodge   CombatAction = 5 // not simulated by the Go slice
	ActionStagger CombatAction = 6
	ActionStun    CombatAction = 7
	ActionDead    CombatAction = 8
	ActionAbility CombatAction = 9
	ActionSwap    CombatAction = 10
	ActionDowned  CombatAction = 11 // not simulated by the Go slice
	ActionRevive  CombatAction = 12 // not simulated by the Go slice
	ActionExecute CombatAction = 13 // not simulated by the Go slice
)

// Input buffer kinds (Godot CombatState.BUFFER_*).
const (
	BufferNone        = 0
	BufferPrimary     = 1
	BufferDodge       = 2
	BufferLink        = 3
	BufferAbility1    = 4
	BufferAbility2    = 5
	BufferAbility3    = 6
	BufferSwap        = 7
	BufferConsumable1 = 8
	BufferConsumable2 = 9
	// AbilityTicks.REARM_TICKS: minimum gap left in a slot when a cast is cut
	// before commit (the action byte cannot tell two casts apart).
	AbilityRearmTicks = 6
	// CombatRules.swap_move_scale.
	CombatSwapMoveScale = 0.8
)

// Result of trying to start an action (ActionMachine._try_dodge / try_ability).
const (
	tryRetry   = 0
	tryStarted = 1
	tryDropped = 2
)

// Action phases of ActionMachine.phase (bits 4-5 of the wire action byte).
const (
	PhaseWindup   = 0
	PhaseActive   = 1
	PhaseRecovery = 2
	PhaseNone     = 3
)

// CombatState is the per-character action machine state (M6-3C §C): the
// original ActionMachine subset for light/heavy/charge/block/stagger/stun,
// stamina and the parry window. Players and NPCs share it.
type CombatState struct {
	Action     CombatAction
	Attack     *AttackDef
	ActionTick uint32
	ComboStep  int
	// PendingLink is a PRIMARY press stored during the combo window.
	PendingLink bool
	// AttackID is the catalog u16 of the current (and last) attack (HIT
	// events carry it; 0 = none).
	AttackID uint32
	// HitTargets records which entities were already hit by the current attack.
	HitTargets map[uint16]bool

	// Weapon is the resolved weapon definition (nil = sword_shield).
	Weapon *WeaponDef
	// Stamina is the 0..1000 stamina pool (heavy attacks and blocking spend it).
	Stamina          int
	StaminaRegenTick uint32
	Exhausted        bool
	// ChargeTicks is the charge length (ticks since the press) of a launched
	// heavy attack; the charge factor uses it.
	ChargeTicks int
	// PrimaryHeld counts consecutive real ticks with PRIMARY down (hold to
	// heavy); LightOfPress marks a light attack started by that press.
	PrimaryHeld  int
	LightOfPress bool
	// ChargeStartTick is the tick tryCharge converted the light into CHARGE
	// (the snap-yaw tick of ActionMachine._try_charge).
	ChargeStartTick uint32
	// ParryReadyTick / BlockParryAt implement the block parry window: a real
	// BLOCK edge opens a CombatParryWindowTicks window when the cooldown has
	// passed (BlockParryAt = the tick it opened, 0 = none).
	ParryReadyTick uint32
	BlockParryAt   uint32
	// CCUntilTick is the end (exclusive) of STAGGER/STUN.
	CCUntilTick uint32
	// NoStamina marks the last action attempt failed for lack of stamina.
	NoStamina bool
	// KnockbackX/Z is the horizontal knockback (m/s) of a STAGGER, decaying
	// linearly until CCUntilTick.
	KnockbackX, KnockbackZ float64
	// ActionDir is the quantized yaw of a dodge or an ability advance.
	ActionDir uint16
	// AltWeapon is the weapon in the other slot (nil = no swap).
	AltWeapon *WeaponDef
	// Buffered is the single input-buffer slot: bits 0-3 kind (Buffer*),
	// bits 4-7 ticks left.
	Buffered uint8
	// AbilityReady holds the first tick each ability slot is ready again:
	// 0..2 the active weapon, 3..5 the other slot's weapon.
	AbilityReady [6]uint32
	// Ability/AbilitySlot are the ability in progress (ACTION_ABILITY).
	Ability     *AbilityDef
	AbilitySlot int
	// MoveEffectIDs/Until are the two movement effect slots (slow/root).
	MoveEffectIDs   [2]uint8
	MoveEffectUntil [2]uint32
	// ConsumableReadyTick/Charges belong to the shared consumable cooldown.
	ConsumableReadyTick uint32
	ConsumableCharges   uint8
}

// NewCombatState returns a character at rest with full stamina and the
// default (sword_shield) weapon.
func NewCombatState() *CombatState {
	return &CombatState{
		Stamina: CombatStaminaMax, Weapon: SwordShieldWeapon(),
		HitTargets: map[uint16]bool{},
	}
}

// Reset returns the state to rest (respawn): full stamina, no action, no
// control, combo restart, weapon kept.
func (c *CombatState) Reset() {
	c.Action = ActionNone
	c.Attack = nil
	c.ActionTick = 0
	c.ComboStep = 0
	c.PendingLink = false
	c.AttackID = 0
	c.HitTargets = map[uint16]bool{}
	c.Stamina = CombatStaminaMax
	c.StaminaRegenTick = 0
	c.Exhausted = false
	c.ChargeTicks = 0
	c.PrimaryHeld = 0
	c.LightOfPress = false
	c.ParryReadyTick = 0
	c.BlockParryAt = 0
	c.ChargeStartTick = 0
	c.CCUntilTick = 0
	c.NoStamina = false
	c.KnockbackX, c.KnockbackZ = 0, 0
	c.ActionDir = 0
	c.Buffered = 0
	c.Ability = nil
	c.AbilitySlot = 0
	c.AbilityReady = [6]uint32{}
	c.MoveEffectIDs = [2]uint8{}
	c.MoveEffectUntil = [2]uint32{}
	c.ConsumableReadyTick = 0
}

// WeaponOf returns the resolved weapon (sword_shield when unset).
func (c *CombatState) weapon() *WeaponDef {
	if c.Weapon != nil {
		return c.Weapon
	}
	return SwordShieldWeapon()
}

// SetWeapon assigns the weapon and resets the action state to rest.
func (c *CombatState) SetWeapon(w *WeaponDef) {
	c.Weapon = w
	c.AltWeapon = nil
	c.Reset()
}

// SetDualWeapon assigns the two weapon slots (primary in hand, alt for the
// swap) and resets the action state.
func (c *CombatState) SetDualWeapon(primary, alt *WeaponDef) {
	c.Weapon = primary
	c.AltWeapon = alt
	c.Reset()
}

// weapon resolves the active weapon (sword_shield when unset) — kept for the
// existing call sites; see WeaponDef below.
func (c *CombatState) activeWeapon() *WeaponDef { return c.weapon() }

// SwapWeapons swaps the two weapon slots and the ability cooldown halves.
func (c *CombatState) SwapWeapons() {
	if c.AltWeapon == nil {
		return
	}
	c.Weapon, c.AltWeapon = c.AltWeapon, c.Weapon
	for i := 0; i < 3; i++ {
		c.AbilityReady[i], c.AbilityReady[3+i] = c.AbilityReady[3+i], c.AbilityReady[i]
	}
}

// BufferKind / BufferTicksLeft decode the single input buffer slot.
func (c *CombatState) BufferKind() int      { return int(c.Buffered & 15) }
func (c *CombatState) BufferTicksLeft() int { return int(c.Buffered >> 4) }

func (c *CombatState) storeBuffer(kind int) {
	if kind <= 0 || kind > 15 {
		return
	}
	ticks := CombatInputBufferTicks
	if ticks < 1 {
		ticks = 1
	}
	if ticks > 15 {
		ticks = 15
	}
	c.Buffered = uint8(kind&15) | uint8(ticks<<4)
}

func (c *CombatState) clearLink() {
	c.PendingLink = false
	c.Buffered = 0
}

// InvulnerableAt mirrors ActionMachine.is_invulnerable: the DODGE's
// invulnerability ticks [from, to) since the dodge started.
func (c *CombatState) InvulnerableAt(tick uint32) bool {
	if c.Action != ActionDodge {
		return false
	}
	w := c.weapon()
	if w == nil || w.Dodge == nil {
		return false
	}
	return w.Dodge.InvulnerableAt(int(tick - c.ActionTick))
}

// IsBlockingChannel mirrors AbilityRules.is_blocking_channel (shield wall).
func (c *CombatState) IsBlockingChannel(tick uint32) bool {
	if c.Action != ActionAbility || c.Ability == nil || !c.Ability.Channel || !c.Ability.Blocks {
		return false
	}
	rel := int(tick - c.ActionTick)
	return rel >= c.Ability.CastTicks && rel < c.Ability.ActiveTo()
}

// Rooted reports whether any movement effect slot roots the character.
func (c *CombatState) Rooted() bool {
	for i := 0; i < 2; i++ {
		if c.MoveEffectIDs[i] == 0 {
			continue
		}
		if st := StatusByID(c.MoveEffectIDs[i]); st != nil && (st.Kind == StatusKindRoot || st.MoveSpeedScale <= 0) {
			return true
		}
	}
	return false
}

// Relative is the tick offset since the current action started (-1 at rest).
func (c *CombatState) Relative(tick uint32) int {
	if c.Action == ActionNone {
		return -1
	}
	return int(tick - c.ActionTick)
}

// IsAttackAction mirrors hfsm _is_attack_action: LIGHT, HEAVY or CHARGE.
func (c *CombatState) IsAttackAction() bool {
	return c.Action == ActionLight || c.Action == ActionHeavy || c.Action == ActionCharge
}

// PhaseAt mirrors ActionMachine.phase: windup [0, windup), active
// [windup, active_to), recovery, none.
func (c *CombatState) PhaseAt(tick uint32) int {
	if c.Action == ActionCharge {
		return PhaseWindup
	}
	if c.Action == ActionAbility {
		ab := c.Ability
		if ab == nil {
			return PhaseNone
		}
		rel := int(tick - c.ActionTick)
		if rel < ab.CastTicks {
			return PhaseWindup
		}
		if rel < ab.ActiveTo() {
			return PhaseActive
		}
		return PhaseRecovery
	}
	if (c.Action != ActionLight && c.Action != ActionHeavy) || c.Attack == nil {
		return PhaseNone
	}
	rel := int(tick - c.ActionTick)
	if rel < c.Attack.WindupTicks {
		return PhaseWindup
	}
	if rel < c.Attack.ActiveTo() {
		return PhaseActive
	}
	return PhaseRecovery
}

// ActiveAttackAt returns the attack in its active window at tick (nil if none).
func (c *CombatState) ActiveAttackAt(tick uint32) *AttackDef {
	if c.Action != ActionLight && c.Action != ActionHeavy {
		return nil
	}
	atk := c.Attack
	if atk == nil {
		return nil
	}
	rel := int(tick - c.ActionTick)
	if rel >= atk.ActiveFrom() && rel < atk.ActiveTo() {
		return atk
	}
	return nil
}

// ActiveAbilityHitAt returns the melee hit of an ability in its active
// window at tick (shield_bash / shield_rush); nil when the ability has no
// sector shape or is outside [cast, cast+active).
func (c *CombatState) ActiveAbilityHitAt(tick uint32) *AttackDef {
	if c.Action != ActionAbility || c.Ability == nil {
		return nil
	}
	ab := c.Ability
	if ab.Hit == nil || ab.Hit.Shape.RangeM <= 0 {
		return nil
	}
	rel := int(tick - c.ActionTick)
	if rel >= ab.ActiveFrom() && rel < ab.ActiveTo() {
		return ab.Hit
	}
	return nil
}

// HyperArmorAt is Combatant.frozen.hyper_armor: the character is in the
// active window of an attack or ability hit with hyper armor (it ignores
// stagger/knockback).
func (c *CombatState) HyperArmorAt(tick uint32) bool {
	if atk := c.ActiveAttackAt(tick); atk != nil && atk.HyperArmor {
		return true
	}
	if atk := c.ActiveAbilityHitAt(tick); atk != nil && atk.HyperArmor {
		return true
	}
	return false
}

// ActionByteAt is the wire action byte of docs/abilities.md section 5.5:
// bits 0-3 the action, 4-5 the phase, 6-7 the light combo step (0..2).
func (c *CombatState) ActionByteAt(tick uint32) uint8 {
	step := 0
	switch c.Action {
	case ActionLight:
		// ComboStep is the NEXT combo index; the current one is step-1 mod n.
		n := len(c.weapon().LightCombo)
		if n > 0 {
			step = (c.ComboStep + n - 1) % n
		}
	case ActionAbility:
		// Bits 6-7 carry the ability slot (0-2; 3 = consumable).
		if c.Ability != nil && c.Ability.ConsumableIndex >= 0 {
			step = 3
		} else {
			step = c.AbilitySlot & 3
		}
	}
	return uint8(c.Action&15) | uint8(c.PhaseAt(tick)&3)<<4 | uint8(step&3)<<6
}

// Step advances the action machine one tick (ActionMachine.step subset plus
// DODGE, ABILITIES, SWAP and the single input buffer) and returns how the
// character must move this tick. prevButtons is the previous tick's button
// mask (edges derive from it).
func (c *CombatState) Step(in Input, grounded bool, tick uint32, prevButtons uint16) ActionOutput {
	w := c.weapon()
	down := in.Buttons &^ btnSubstituted
	justPressed := down &^ prevButtons
	// real is false for the zone's substituted input (a tick the client did
	// not send): it repeats the last buttons but must not count the hold to
	// heavy nor launch a charge at the maximum.
	real := in.Buttons&btnSubstituted == 0
	c.NoStamina = false
	// Movement effect slots (slow/root) expire on their end tick before the
	// action output is built (AbilityRules.expire_move_effects).
	c.ExpireMoveEffects(tick)

	// 1. actions that end.
	c.finishExpired(tick, w, grounded)
	// 4a: a channel released (real input) ends before the commit without
	// spending its cooldown (it leaves the REARM_TICKS margin instead).
	if real {
		c.endChannelByInput(tick, down, in)
	}
	// 2. stamina regeneration (not while blocking, charging, dodging or in a
	// blocking channel).
	c.regenStamina(tick, w)
	// 4b. the single-slot input buffer (priority over this tick's edges).
	c.runBuffer(tick, w, grounded, in, down, real)
	w = c.weapon()

	// 4c: new edges by priority DODGE > ABILITY_1..3 > PRIMARY > SWAP > BLOCK.
	if justPressed&btnDodge != 0 {
		if c.tryDodge(tick, w, in, grounded) == tryRetry {
			c.storeBuffer(BufferDodge)
		}
	}
	for slot := 0; slot < 3; slot++ {
		if justPressed&(btnAbility1<<uint(slot)) != 0 {
			if c.tryAbility(slot, tick, w, grounded, in, down, false) == tryRetry {
				c.storeBuffer(BufferAbility1 + slot)
			}
		}
	}
	for idx := 0; idx < 2; idx++ {
		btn := uint16(btnConsum1)
		if idx == 1 {
			btn = btnConsum2
		}
		if justPressed&btn != 0 {
			if c.tryConsumable(idx, tick, w, grounded, in, down, false) == tryRetry {
				c.storeBuffer(BufferConsumable1 + idx)
			}
		}
	}

	// PRIMARY: edge, held and released. A press while blocking starts the
	// attack and lowers the shield.
	if down&btnPrimary != 0 {
		if justPressed&btnPrimary != 0 {
			if c.Action != ActionCharge {
				c.PrimaryHeld = 1
				if c.canStartAttack(tick, w, grounded) {
					c.tryStartLight(tick, w)
				} else if c.Action == ActionLight && c.Attack != nil && c.Attack.ComboWindowTicks > 0 {
					// Combo link: buffered and applied when the recovery ends.
					end := c.ActionTick + uint32(c.Attack.TotalTicks())
					if tick >= end-uint32(c.Attack.ComboWindowTicks+CombatInputBufferTicks) {
						c.PendingLink = true
						// _buffer_primary stores the link kind raw (no ticks):
						// a link waits for the light attack to end.
						c.Buffered = uint8(BufferLink)
					} else {
						c.storeBuffer(BufferPrimary)
					}
				} else {
					c.storeBuffer(BufferPrimary)
				}
			}
		} else if c.PrimaryHeld > 0 && real {
			if c.PrimaryHeld < 255 {
				c.PrimaryHeld++
			}
			if c.Action == ActionLight && c.LightOfPress &&
				c.PrimaryHeld >= CombatHoldToHeavyTicks && c.Attack != nil {
				if rel := int(tick - c.ActionTick); rel < c.Attack.WindupTicks {
					c.tryCharge(tick, w)
				}
			}
		}
	} else {
		c.PrimaryHeld = 0
		c.LightOfPress = false
	}

	// CHARGE: release (after the minimum) or maximum launches the heavy.
	c.runCharge(tick, w, down, real)

	// SWAP: legal when no windup/active/cast is in progress.
	if justPressed&btnSwapWpn != 0 {
		if c.trySwap(tick, w) == tryRetry {
			c.storeBuffer(BufferSwap)
		}
	}

	// BLOCK: level-based, starts from NONE only; a real edge opens the parry
	// window when the cooldown has passed (ActionMachine._run_block).
	blockDown := down&btnBlock != 0
	if c.Action == ActionBlock {
		if !blockDown || !grounded || !w.CanBlock {
			c.toNone()
		}
	} else if c.Action == ActionNone && blockDown && grounded && w.CanBlock && !c.Exhausted {
		c.Action = ActionBlock
		c.Attack = nil
		c.ActionTick = tick
		c.BlockParryAt = 0
		if justPressed&btnBlock != 0 && tick >= c.ParryReadyTick && CombatParryWindowTicks > 0 {
			c.ParryReadyTick = tick + CombatParryCooldownTicks
			c.BlockParryAt = tick
		}
	}

	// Step 5: commit (ability cast tick: cooldown, stamina restore...).
	c.commitAbility(tick)

	if c.Action == ActionNone {
		out := RestOutput()
		c.applyMoveEffectsToOutput(&out)
		return out
	}
	return c.output(tick, w)
}

// canStartAttack mirrors ActionMachine._can_start_attack: on the ground and
// in NONE, BLOCK, in the cancelable part of a DODGE or in an ABILITY's
// cancel_to_attack window.
func (c *CombatState) canStartAttack(tick uint32, w *WeaponDef, grounded bool) bool {
	if !grounded {
		return false
	}
	switch c.Action {
	case ActionNone, ActionBlock:
		return true
	case ActionDodge:
		return w != nil && w.Dodge != nil && tick >= c.ActionTick+uint32(w.Dodge.CancelToAttackFromTicks)
	case ActionAbility:
		if c.Ability == nil {
			return true
		}
		lim := c.Ability.ActiveTo()
		if c.Ability.CancelToAttackFromTicks < lim {
			lim = c.Ability.CancelToAttackFromTicks
		}
		return int(tick-c.ActionTick) >= lim
	}
	return false
}

// dodgeYaw mirrors ActionMachine._dodge_yaw: the movement direction relative
// to the camera, or backward (look_yaw + PI) without movement.
func dodgeYaw(in Input) float64 {
	mx, my := in.Move()
	if math.Hypot(mx, my) < 0.1 {
		return in.LookYaw() + math.Pi
	}
	return in.LookYaw() + math.Atan2(-mx, my)
}

// tryDodge mirrors ActionMachine._try_dodge: allowed from NONE, BLOCK,
// CHARGE or after the attack/ability cancel_to_dodge tick; a press that
// cannot start now goes to the buffer (tryRetry); lack of stamina/exhaustion
// drops it (tryDropped, NoStamina flag).
func (c *CombatState) tryDodge(tick uint32, w *WeaponDef, in Input, grounded bool) int {
	if w == nil || w.Dodge == nil {
		return tryDropped
	}
	dodge := w.Dodge
	allowed := false
	switch c.Action {
	case ActionNone, ActionBlock, ActionCharge:
		allowed = true
	case ActionLight, ActionHeavy:
		allowed = c.Attack != nil && int(tick-c.ActionTick) >= c.Attack.CancelToDodgeFromTicks
	case ActionAbility:
		allowed = c.Ability == nil || int(tick-c.ActionTick) >= c.Ability.CancelToDodgeFromTicks
	}
	if !allowed || !grounded {
		return tryRetry
	}
	if c.Exhausted || c.Stamina < dodge.StaminaCost {
		c.NoStamina = true
		return tryDropped
	}
	c.drainStamina(dodge.StaminaCost, tick)
	c.closeChannel(tick, false)
	c.clearLink()
	c.LightOfPress = false
	c.Action = ActionDodge
	c.Attack = nil
	c.Ability = nil
	c.ActionTick = tick
	c.ComboStep = 0
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.KnockbackX, c.KnockbackZ = 0, 0
	c.CCUntilTick = 0
	c.ActionDir = quantizeYaw(dodgeYaw(in))
	return tryStarted
}

// abilityButton is the input bit of ability slot 0..2.
func abilityButton(slot int) uint16 { return btnAbility1 << uint(slot) }

// actionAllowsAbility mirrors AbilityRules.action_allows_ability.
func (c *CombatState) actionAllowsAbility(tick uint32, w *WeaponDef) bool {
	switch c.Action {
	case ActionNone, ActionBlock, ActionCharge:
		return true
	case ActionDodge:
		return w != nil && w.Dodge != nil && tick >= c.ActionTick+uint32(w.Dodge.CancelToAttackFromTicks)
	case ActionLight, ActionHeavy:
		return c.Attack == nil || int(tick-c.ActionTick) >= c.Attack.ActiveTo()
	case ActionAbility:
		if c.Ability == nil {
			return true
		}
		lim := c.Ability.ActiveTo()
		if c.Ability.CancelToAttackFromTicks < lim {
			lim = c.Ability.CancelToAttackFromTicks
		}
		return int(tick-c.ActionTick) >= lim
	}
	return false
}

// tryAbility mirrors AbilityRules.try_ability / _try_start.
func (c *CombatState) tryAbility(slot int, tick uint32, w *WeaponDef, grounded bool, in Input, down uint16, fromBuffer bool) int {
	if w == nil || slot < 0 || slot >= 3 || w.Abilities[slot] == nil {
		return tryDropped
	}
	ab := w.Abilities[slot]
	if ab.DashDistanceM > 0 && c.Rooted() {
		return tryDropped
	}
	if ab.Blocks && c.Exhausted {
		c.NoStamina = true
		return tryDropped
	}
	if fromBuffer && ab.Channel && ab.ChannelHold && down&abilityButton(slot) == 0 {
		return tryDropped
	}
	if tick < c.AbilityReady[slot] {
		return tryRetry
	}
	if !c.actionAllowsAbility(tick, w) {
		return tryRetry
	}
	if !grounded && !ab.UsableInAir {
		return tryRetry
	}
	c.closeChannel(tick, false)
	c.clearLink()
	c.LightOfPress = false
	c.Action = ActionAbility
	c.Ability = ab
	c.AbilitySlot = slot
	c.Attack = nil
	c.ActionTick = tick
	c.ActionDir = quantizeYaw(abilityDashYaw(ab, in))
	c.ComboStep = 0
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.KnockbackX, c.KnockbackZ = 0, 0
	c.CCUntilTick = 0
	c.HitTargets = map[uint16]bool{}
	return tryStarted
}

// chargesOf returns the consumable charges (4 bits each).
func (c *CombatState) chargesOf(index int) int {
	if index < 0 || index >= 2 {
		return 0
	}
	return int(c.ConsumableCharges>>(4*uint(index))) & 15
}

// setCharges sets the 4-bit charge count of consumable slot index.
func (c *CombatState) setCharges(index, charges int) {
	if index < 0 || index >= 2 {
		return
	}
	if charges < 0 {
		charges = 0
	}
	if charges > 15 {
		charges = 15
	}
	shift := 4 * uint(index)
	c.ConsumableCharges = (c.ConsumableCharges &^ (15 << shift)) | uint8(charges<<shift)
}

// tryConsumable mirrors AbilityRules.try_consumable / _try_start for the two
// consumables of the rules (catalog ids 4 potion_health, 5 potion_stamina):
// needs a charge and the shared consumable cooldown; the slot cooldown /
// charge is consumed at the commit tick.
func (c *CombatState) tryConsumable(index int, tick uint32, w *WeaponDef, grounded bool, in Input, down uint16, fromBuffer bool) int {
	if index < 0 || index >= 2 {
		return tryDropped
	}
	var ab *AbilityDef
	if index == 0 {
		ab = abilityPotionHealth
	} else {
		ab = abilityPotionStamina
	}
	if c.chargesOf(index) <= 0 {
		return tryDropped
	}
	if fromBuffer && ab.Channel && ab.ChannelHold && down&(btnConsum1<<uint(index)) == 0 {
		return tryDropped
	}
	if tick < c.ConsumableReadyTick {
		return tryRetry
	}
	if !c.actionAllowsAbility(tick, w) {
		return tryRetry
	}
	if !grounded && !ab.UsableInAir {
		return tryRetry
	}
	c.closeChannel(tick, false)
	c.clearLink()
	c.LightOfPress = false
	c.Action = ActionAbility
	c.Ability = ab
	c.AbilitySlot = 3 // consumable step bits in the action byte
	c.Attack = nil
	c.ActionTick = tick
	c.ActionDir = quantizeYaw(abilityDashYaw(ab, in))
	c.ComboStep = 0
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.KnockbackX, c.KnockbackZ = 0, 0
	c.CCUntilTick = 0
	c.HitTargets = map[uint16]bool{}
	return tryStarted
}

// abilityDashYaw mirrors AbilityRules._dash_yaw (0 look yaw, 1 backward, 2
// following the movement like the dodge).
func abilityDashYaw(ab *AbilityDef, in Input) float64 {
	switch ab.DashDirection {
	case 1:
		return in.LookYaw() + math.Pi
	case 2:
		return dodgeYaw(in)
	}
	return in.LookYaw()
}

// commitAbility mirrors AbilityRules.commit: on the cast tick a non-channel
// ability sets its slot cooldown and restores stamina (channels set their
// cooldown when they end).
func (c *CombatState) commitAbility(tick uint32) {
	if c.Action != ActionAbility || c.Ability == nil {
		return
	}
	ab := c.Ability
	if int(tick-c.ActionTick) != ab.CastTicks {
		return
	}
	if ab.ConsumableIndex >= 0 {
		// Rule 5: a consumable spends one charge and sets the shared
		// cooldown at its commit tick.
		c.setCharges(ab.ConsumableIndex, c.chargesOf(ab.ConsumableIndex)-1)
		c.ConsumableReadyTick = tick + CombatConsumableCooldownTicks
	} else if !ab.Channel && ab.CooldownTicks > 0 {
		c.AbilityReady[c.AbilitySlot] = tick + uint32(ab.CooldownTicks)
	}
	if ab.StaminaRestore > 0 {
		c.Stamina += ab.StaminaRestore
		if c.Stamina > CombatStaminaMax {
			c.Stamina = CombatStaminaMax
		}
		if c.Exhausted && c.Stamina > CombatExhaustedExitThreshold {
			c.Exhausted = false
		}
	}
}

// closeChannel mirrors AbilityRules.close_channel: a committed channel that
// ends or is cut sets its slot cooldown.
func (c *CombatState) closeChannel(tick uint32, afterStep bool) {
	if c.Action != ActionAbility || c.Ability == nil || !c.Ability.Channel {
		return
	}
	ab := c.Ability
	elapsed := int(tick - c.ActionTick)
	committed := elapsed > ab.CastTicks
	if afterStep {
		committed = elapsed >= ab.CastTicks
	}
	if !committed || ab.CooldownTicks <= 0 || ab.ConsumableIndex >= 0 {
		return
	}
	if c.AbilitySlot >= 0 && c.AbilitySlot < len(c.AbilityReady) {
		c.AbilityReady[c.AbilitySlot] = tick + uint32(ab.CooldownTicks)
	}
}

// rearmAfterInterrupt mirrors AbilityRules.rearm_after_interrupt: a cast cut
// before the commit leaves REARM_TICKS in its slot.
func (c *CombatState) rearmAfterInterrupt(tick uint32) {
	if c.Action != ActionAbility || c.Ability == nil {
		return
	}
	ready := tick + AbilityRearmTicks
	if c.Ability.ConsumableIndex >= 0 {
		if c.ConsumableReadyTick < ready {
			c.ConsumableReadyTick = ready
		}
		return
	}
	if c.AbilitySlot < 0 || c.AbilitySlot >= len(c.AbilityReady) {
		return
	}
	if c.AbilityReady[c.AbilitySlot] < ready {
		c.AbilityReady[c.AbilitySlot] = ready
	}
}

// endChannelByInput mirrors AbilityRules.end_by_input for a held channel.
func (c *CombatState) endChannelByInput(tick uint32, down uint16, in Input) {
	if c.Action != ActionAbility || c.Ability == nil || !c.Ability.Channel {
		return
	}
	ab := c.Ability
	elapsed := int(tick - c.ActionTick)
	if elapsed < ab.CastTicks {
		return
	}
	released := ab.ChannelHold && down&abilityButton(c.AbilitySlot) == 0
	mx, my := in.Move()
	moved := ab.ChannelBreaksOnMove && math.Hypot(mx, my) >= 0.1
	if !released && !moved {
		return
	}
	if elapsed <= ab.CastTicks {
		if ready := tick + AbilityRearmTicks; ab.ConsumableIndex >= 0 {
			if c.ConsumableReadyTick < ready {
				c.ConsumableReadyTick = ready
			}
		} else if c.AbilityReady[c.AbilitySlot] < ready {
			c.AbilityReady[c.AbilitySlot] = ready
		}
	}
	c.closeChannel(tick, false)
	c.toNone()
}

// trySwap mirrors AbilityRules.try_swap: NONE, BLOCK, attack/ability recovery
// (after active_to) or a dodge past cancel_to_attack swap the weapons and
// the two halves of the ability cooldowns; otherwise it goes to the buffer.
func (c *CombatState) trySwap(tick uint32, w *WeaponDef) int {
	if c.AltWeapon == nil {
		return tryDropped
	}
	allowed := false
	switch c.Action {
	case ActionNone, ActionBlock:
		allowed = true
	case ActionLight, ActionHeavy:
		allowed = c.Attack == nil || int(tick-c.ActionTick) >= c.Attack.ActiveTo()
	case ActionAbility:
		allowed = c.Ability == nil || int(tick-c.ActionTick) >= c.Ability.ActiveTo()
	case ActionDodge:
		allowed = w != nil && w.Dodge != nil && tick >= c.ActionTick+uint32(w.Dodge.CancelToAttackFromTicks)
	}
	if !allowed {
		return tryRetry
	}
	c.closeChannel(tick, false)
	c.clearLink()
	c.LightOfPress = false
	c.Action = ActionSwap
	c.Attack = nil
	c.Ability = nil
	c.ActionTick = tick
	c.ComboStep = 0
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.KnockbackX, c.KnockbackZ = 0, 0
	c.CCUntilTick = 0
	c.SwapWeapons()
	return tryStarted
}

// runBuffer executes the single buffered action when it becomes possible,
// otherwise ages it (a link that is no longer in a light attack becomes a
// stored press; an expired press outside a light attack resets the combo).
func (c *CombatState) runBuffer(tick uint32, w *WeaponDef, grounded bool, in Input, down uint16, real bool) {
	kind := c.BufferKind()
	if kind == 0 {
		return
	}
	done := false
	switch kind {
	case BufferDodge:
		done = c.tryDodge(tick, w, in, grounded) != tryRetry
	case BufferPrimary, BufferLink:
		if c.canStartAttack(tick, w, grounded) {
			done = c.tryStartLight(tick, w)
		}
	case BufferAbility1, BufferAbility2, BufferAbility3:
		done = c.tryAbility(kind-BufferAbility1, tick, w, grounded, in, down, true) != tryRetry
	case BufferConsumable1, BufferConsumable2:
		done = c.tryConsumable(kind-BufferConsumable1, tick, w, grounded, in, down, true) != tryRetry
	case BufferSwap:
		done = c.trySwap(tick, w) != tryRetry
	default:
		done = true
	}
	if done {
		c.Buffered = 0
		c.PendingLink = false
		return
	}
	if kind == BufferLink {
		if c.Action != ActionLight {
			c.storeBuffer(BufferPrimary)
		}
		return
	}
	left := c.BufferTicksLeft() - 1
	if left <= 0 {
		c.Buffered = 0
		if c.Action != ActionLight {
			c.ComboStep = 0
		}
		return
	}
	c.Buffered = uint8(kind&15) | uint8(left<<4)
}

// finishExpired ends Light/Heavy (linking the stored combo press or going to
// rest) and Stagger/Stun.
func (c *CombatState) finishExpired(tick uint32, w *WeaponDef, grounded bool) {
	switch c.Action {
	case ActionLight, ActionHeavy:
		if c.Attack == nil || int(tick-c.ActionTick) >= c.Attack.TotalTicks() {
			// A stored link (PendingLink / BUFFER_LINK) chains the next light
			// through the buffer in this same tick (runBuffer), like
			// ActionMachine._finish_expired + _run_buffer.
			linked := c.Action == ActionLight && len(w.LightCombo) > 0 &&
				(c.PendingLink || c.BufferKind() == BufferLink)
			c.toNone()
			if !linked {
				if c.BufferKind() == BufferLink {
					c.Buffered = 0
				}
				c.ComboStep = 0
			}
		}
	case ActionDodge:
		if w == nil || w.Dodge == nil || tick >= c.ActionTick+uint32(w.Dodge.DurationTicks) {
			c.toNone()
		}
	case ActionAbility:
		if c.Ability == nil {
			c.toNone()
		} else if c.Ability.Channel {
			if tick >= c.ActionTick+uint32(c.Ability.ActiveTo()) {
				c.closeChannel(tick, false)
				c.toNone()
			}
		} else if tick >= c.ActionTick+uint32(c.Ability.TotalTicks) {
			c.toNone()
		}
	case ActionSwap:
		if tick >= c.ActionTick+CombatSwapTicks {
			c.toNone()
		}
	case ActionStagger, ActionStun:
		if tick >= c.CCUntilTick {
			c.toNone()
		}
	}
}

func (c *CombatState) toNone() {
	c.Action = ActionNone
	c.Attack = nil
	c.Ability = nil
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.PendingLink = false
	c.LightOfPress = false
	c.KnockbackX, c.KnockbackZ = 0, 0
}

// tryStartLight starts the next light combo step if the stamina allows.
func (c *CombatState) tryStartLight(tick uint32, w *WeaponDef) bool {
	if len(w.LightCombo) == 0 {
		return false
	}
	idx := c.ComboStep
	if idx >= len(w.LightCombo) {
		idx = len(w.LightCombo) - 1
	}
	atk := w.LightCombo[idx]
	if atk.StaminaCost > 0 && c.Stamina < atk.StaminaCost {
		c.NoStamina = true
		return true // the press is consumed (dropped for lack of stamina)
	}
	if atk.StaminaCost > 0 {
		c.drainStamina(atk.StaminaCost, tick)
	}
	c.startLightWith(tick, w, atk, idx)
	return true
}

func (c *CombatState) startLight(tick uint32, w *WeaponDef) {
	if len(w.LightCombo) == 0 {
		return
	}
	idx := c.ComboStep
	if idx >= len(w.LightCombo) {
		idx = len(w.LightCombo) - 1
	}
	c.startLightWith(tick, w, w.LightCombo[idx], idx)
}

func (c *CombatState) startLightWith(tick uint32, w *WeaponDef, atk *AttackDef, idx int) {
	c.Action = ActionLight
	c.Attack = atk
	c.ActionTick = tick
	c.ComboStep = (idx + 1) % len(w.LightCombo)
	c.PendingLink = false
	c.AttackID = uint32(atk.ID)
	c.HitTargets = map[uint16]bool{}
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	// Holding the button that started this light turns it into a charge.
	c.LightOfPress = c.PrimaryHeld > 0
}

// tryCharge converts the light attack started by the held press into the
// heavy attack's charge while still in its windup (ActionMachine._try_charge).
func (c *CombatState) tryCharge(tick uint32, w *WeaponDef) {
	if w.Heavy == nil || c.Exhausted {
		return
	}
	if w.Heavy.StaminaCost > 0 && c.Stamina < w.Heavy.StaminaCost {
		c.NoStamina = true
		return
	}
	c.PendingLink = false
	c.LightOfPress = false
	c.Action = ActionCharge
	c.Attack = w.Heavy
	c.ChargeTicks = 0
	c.ChargeStartTick = tick
	c.AttackID = uint32(w.Heavy.ID)
	c.HitTargets = map[uint16]bool{}
	// ActionTick is kept: the charge counts from the press (ActionMachine).
}

// runCharge releases the heavy on release (waiting for the minimum charge) or
// on reaching the maximum charge.
func (c *CombatState) runCharge(tick uint32, w *WeaponDef, down uint16, real bool) {
	if c.Action != ActionCharge {
		return
	}
	heavy := c.Attack
	if heavy == nil {
		c.toNone()
		return
	}
	charge := int(tick - c.ActionTick)
	live := down&btnPrimary != 0 && c.PrimaryHeld > 0
	if live {
		if real && charge >= heavy.ChargeMaxTicks {
			c.launchHeavy(tick, heavy)
		} else if !real && charge >= heavy.ChargeMaxTicks+CombatInputBufferTicks {
			// The client went silent with the charge at maximum: cancel
			// without launching or spending (action_machine._run_charge).
			c.toNone()
		}
		return
	}
	if charge >= heavy.ChargeMinTicks {
		c.launchHeavy(tick, heavy)
	}
}

func (c *CombatState) launchHeavy(tick uint32, heavy *AttackDef) {
	if heavy.StaminaCost > 0 && c.Stamina < heavy.StaminaCost {
		c.NoStamina = true
		c.toNone()
		return
	}
	if heavy.StaminaCost > 0 {
		c.drainStamina(heavy.StaminaCost, tick)
	}
	charge := int(tick - c.ActionTick)
	if charge > heavy.ChargeMaxTicks {
		charge = heavy.ChargeMaxTicks
	}
	c.ChargeTicks = charge
	c.Action = ActionHeavy
	c.Attack = heavy
	c.ActionTick = tick
	c.ComboStep = 0
	c.AttackID = uint32(heavy.ID)
	c.HitTargets = map[uint16]bool{}
	c.ChargeStartTick = 0
	// primary_held is not cleared on launch (ActionMachine._launch_heavy): a
	// button still held keeps counting until it is released.
}

func (c *CombatState) regenStamina(tick uint32, w *WeaponDef) {
	if tick < c.StaminaRegenTick {
		return
	}
	if c.Action == ActionBlock || c.Action == ActionCharge || c.Action == ActionDodge ||
		c.IsBlockingChannel(tick) {
		return
	}
	if c.Stamina < CombatStaminaMax {
		rate := CombatStaminaRegenPerTick
		if c.Exhausted {
			rate = CombatExhaustedRegenPerTick
		}
		c.Stamina += rate
		if c.Stamina > CombatStaminaMax {
			c.Stamina = CombatStaminaMax
		}
	}
	if c.Exhausted && c.Stamina > CombatExhaustedExitThreshold {
		c.Exhausted = false
	}
}

// drainStamina subtracts amount (never below 0), delays regeneration and
// triggers exhaustion on reaching 0 (ActionMachine.drain_stamina).
func (c *CombatState) drainStamina(amount int, tick uint32) {
	if amount <= 0 {
		return
	}
	c.Stamina -= amount
	if c.Stamina < 0 {
		c.Stamina = 0
	}
	c.StaminaRegenTick = tick + uint32(CombatStaminaRegenDelayTicks)
	if c.Stamina == 0 {
		c.Exhausted = true
	}
}

// ImposeStagger interrupts the current action with STAGGER until untilTick
// (exclusive) and a decaying horizontal knockback (ActionMachine.impose_stagger).
func (c *CombatState) ImposeStagger(tick, untilTick uint32, knockback Vec3) {
	if c.Action == ActionDead || c.Action == ActionDowned {
		return
	}
	c.leaveImposed(tick)
	c.Action = ActionStagger
	c.Attack = nil
	c.Ability = nil
	c.ActionTick = tick
	c.CCUntilTick = untilTick
	c.Buffered = 0
	c.PendingLink = false
	c.PrimaryHeld = 0
	c.LightOfPress = false
	c.ComboStep = 0
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.BlockParryAt = 0
	c.KnockbackX, c.KnockbackZ = knockback.X, knockback.Z
}

// leaveImposed mirrors ActionMachine._leave_imposed: a committed channel cut
// by an imposed action sets its cooldown; the transient input state clears.
func (c *CombatState) leaveImposed(tick uint32) {
	c.closeChannel(tick, true)
	c.Buffered = 0
	c.PendingLink = false
	c.ComboStep = 0
	c.PrimaryHeld = 0
	c.LightOfPress = false
}

// Interruptible mirrors CombatDirector.is_interruptible: the cast phase
// [0, cast) of a consumable or an ability with interrupt_on_damage.
func (c *CombatState) Interruptible(tick uint32) bool {
	if c.Action != ActionAbility || c.Ability == nil {
		return false
	}
	ab := c.Ability
	if ab.ConsumableIndex < 0 && !ab.InterruptOnDamage {
		return false
	}
	return int(tick-c.ActionTick) < ab.CastTicks
}

// ImposeInterrupt mirrors ActionMachine.impose_interrupt: a cast cut before
// its commit leaves REARM_TICKS in its slot and returns to NONE.
func (c *CombatState) ImposeInterrupt(tick uint32) bool {
	if !c.Interruptible(tick) {
		return false
	}
	c.rearmAfterInterrupt(tick)
	c.leaveImposed(tick)
	c.toNone()
	return true
}

// ImposeMoveEffect mirrors ActionMachine.impose_move_effect: occupies the
// slot of effectID (extending it), else a free slot, else the earliest end.
func (c *CombatState) ImposeMoveEffect(effectID uint8, untilTick uint32) {
	if effectID == 0 {
		return
	}
	for i := 0; i < 2; i++ {
		if c.MoveEffectIDs[i] == effectID {
			if untilTick > c.MoveEffectUntil[i] {
				c.MoveEffectUntil[i] = untilTick
			}
			return
		}
	}
	for i := 0; i < 2; i++ {
		if c.MoveEffectIDs[i] == 0 {
			c.MoveEffectIDs[i] = effectID
			c.MoveEffectUntil[i] = untilTick
			return
		}
	}
	earliest := 0
	for i := 1; i < 2; i++ {
		if c.MoveEffectUntil[i] < c.MoveEffectUntil[earliest] {
			earliest = i
		}
	}
	c.MoveEffectIDs[earliest] = effectID
	c.MoveEffectUntil[earliest] = untilTick
}

// RemoveMoveEffect empties the slot holding effectID.
func (c *CombatState) RemoveMoveEffect(effectID uint8) {
	for i := 0; i < 2; i++ {
		if c.MoveEffectIDs[i] == effectID {
			c.MoveEffectIDs[i] = 0
			c.MoveEffectUntil[i] = 0
		}
	}
}

// ClearMoveEffects empties both movement effect slots.
func (c *CombatState) ClearMoveEffects() {
	c.MoveEffectIDs = [2]uint8{}
	c.MoveEffectUntil = [2]uint32{}
}

// ExpireMoveEffects clears slots whose end tick is reached.
func (c *CombatState) ExpireMoveEffects(tick uint32) {
	for i := 0; i < 2; i++ {
		if c.MoveEffectIDs[i] != 0 && c.MoveEffectUntil[i] <= tick {
			c.MoveEffectIDs[i] = 0
			c.MoveEffectUntil[i] = 0
		}
	}
}

// MoveSpeedFactor mirrors AbilityRules.apply_move_effects: slowest * fastest
// over the occupied slots (1.0 with none).
func (c *CombatState) MoveSpeedFactor() float64 {
	if c.MoveEffectIDs[0] == 0 && c.MoveEffectIDs[1] == 0 {
		return 1.0
	}
	slowest, fastest := 1.0, 1.0
	for i := 0; i < 2; i++ {
		id := c.MoveEffectIDs[i]
		if id == 0 {
			continue
		}
		st := StatusByID(id)
		if st == nil {
			continue
		}
		if st.MoveSpeedScale < slowest {
			slowest = st.MoveSpeedScale
		}
		if st.MoveSpeedScale > fastest {
			fastest = st.MoveSpeedScale
		}
	}
	if slowest < 0 {
		slowest = 0
	}
	return slowest * fastest
}

func (c *CombatState) applyMoveEffectsToOutput(out *ActionOutput) {
	if c.MoveEffectIDs[0] == 0 && c.MoveEffectIDs[1] == 0 {
		return
	}
	rooted := false
	for i := 0; i < 2; i++ {
		id := c.MoveEffectIDs[i]
		if id == 0 {
			continue
		}
		if st := StatusByID(id); st != nil && (st.Kind == StatusKindRoot || st.MoveSpeedScale <= 0) {
			rooted = true
		}
	}
	factor := c.MoveSpeedFactor()
	if factor < 0 {
		factor = 0
	}
	if factor == 0 {
		rooted = true
	}
	out.SpeedFactor *= factor
	if rooted {
		out.Rooted = true
		out.AllowJump = false
	}
}

// ImposeStun interrupts with STUN until untilTick (exclusive).
func (c *CombatState) ImposeStun(tick, untilTick uint32) {
	if c.Action == ActionDead || c.Action == ActionDowned {
		return
	}
	c.leaveImposed(tick)
	c.Action = ActionStun
	c.Attack = nil
	c.Ability = nil
	c.ActionTick = tick
	c.CCUntilTick = untilTick
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.BlockParryAt = 0
	c.KnockbackX, c.KnockbackZ = 0, 0
}

// ImposeDeath cuts whatever the character was doing: DEAD until the
// respawn Reset (ActionMachine.impose_death). The action tick is the death
// tick.
func (c *CombatState) ImposeDeath(tick uint32) {
	c.leaveImposed(tick)
	c.Action = ActionDead
	c.Attack = nil
	c.Ability = nil
	c.ActionTick = tick
	c.CCUntilTick = 0
	c.ChargeTicks = 0
	c.ChargeStartTick = 0
	c.BlockParryAt = 0
	c.KnockbackX, c.KnockbackZ = 0, 0
}

// ParryWindowAt is ActionMachine.is_parry_window: the block is in the
// CombatParryWindowTicks window opened by its starting edge.
func (c *CombatState) ParryWindowAt(tick uint32) bool {
	if c.Action != ActionBlock || c.BlockParryAt == 0 || c.ActionTick != c.BlockParryAt {
		return false
	}
	elapsed := int64(tick) - int64(c.BlockParryAt)
	return elapsed >= 0 && elapsed < CombatParryWindowTicks
}

// IsPhysicalDamage reports whether the shield can stop the damage type
// (DamageFormula.is_physical: slashing, piercing, blunt).
func IsPhysicalDamage(damageType uint8) bool { return damageType <= 2 }

// output mirrors ActionMachine._fill_output for the simulated actions.
func (c *CombatState) output(tick uint32, w *WeaponDef) ActionOutput {
	out := c.outputBase(tick, w)
	c.applyMoveEffectsToOutput(&out)
	return out
}

func (c *CombatState) outputBase(tick uint32, w *WeaponDef) ActionOutput {
	out := RestOutput()
	switch c.Action {
	case ActionLight, ActionHeavy:
		atk := c.Attack
		if atk == nil {
			return out
		}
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
	case ActionCharge:
		heavy := c.Attack
		if heavy == nil {
			return out
		}
		out.ScaledMovement = true
		out.MoveScale = heavy.ChargeMoveScale
		out.TurnRate = heavy.ChargeTurnRate
		out.AllowJump = false
		out.AllowSprint = false
		if c.ChargeStartTick != 0 && tick == c.ChargeStartTick {
			out.SnapYaw = true
		}
	case ActionBlock:
		out.ScaledMovement = true
		out.MoveScale = w.BlockMoveScale
		out.TurnRate = w.BlockTurnRate
		out.AllowSprint = false
	case ActionDodge:
		if w == nil || w.Dodge == nil {
			return out
		}
		rel := int(tick - c.ActionTick)
		heading := dequantizeYaw(c.ActionDir)
		speed := w.Dodge.SpeedAt(rel)
		out.ScaledMovement = true
		out.ForcedVelocity = true
		out.Velocity = Vec3{X: -math.Sin(heading) * speed, Z: -math.Cos(heading) * speed}
		out.MoveScale = 0
		out.TurnRate = 0
		out.AllowJump = false
		out.AllowSprint = false
	case ActionAbility:
		ab := c.Ability
		if ab == nil {
			return out
		}
		out.ScaledMovement = true
		out.MoveScale = ab.MoveSpeedScale
		out.AllowJump = false
		out.AllowSprint = false
		rel := int(tick - c.ActionTick)
		if rel == 0 {
			out.SnapYaw = true
		}
		if ab.IsDashing(rel) {
			heading := dequantizeYaw(c.ActionDir)
			speed := ab.DashSpeedAt(rel)
			out.ForcedVelocity = true
			out.Velocity = Vec3{X: -math.Sin(heading) * speed, Z: -math.Cos(heading) * speed}
			out.MoveScale = 0
			out.TurnRate = 0
		} else if rel < ab.ActiveTo() {
			out.TurnRate = ab.TurnRate
			if !ab.Channel || rel < ab.CastTicks {
				out.LungeSpeed = ab.LungeSpeed
			}
		} else {
			out.TurnRate = 0
		}
	case ActionSwap:
		out.ScaledMovement = true
		out.MoveScale = CombatSwapMoveScale
		out.TurnRate = -1
		out.AllowJump = false
		out.AllowSprint = false
	case ActionStagger:
		out.ScaledMovement = true
		out.MoveScale = 0
		out.TurnRate = 0
		out.AllowJump = false
		out.AllowSprint = false
		if c.CCUntilTick > c.ActionTick && (c.KnockbackX != 0 || c.KnockbackZ != 0) {
			dur := float64(c.CCUntilTick - c.ActionTick)
			f := float64(int(c.CCUntilTick)-int(tick)) / dur
			if f < 0 {
				f = 0
			}
			if f > 1 {
				f = 1
			}
			out.ForcedVelocity = true
			out.Velocity = Vec3{X: c.KnockbackX * f, Z: c.KnockbackZ * f}
		}
	case ActionStun, ActionDead:
		out.ScaledMovement = true
		out.MoveScale = 0
		out.TurnRate = 0
		out.AllowJump = false
		out.AllowSprint = false
	}
	return out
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

// --- Damage formula (scripts/shared/combat/damage_formula.gd) ---------------

// DamageResult is DamageFormula.Result.
type DamageResult struct {
	Damage      int
	Absorbed    int
	StaminaCost int
	Critical    bool
	GuardBreak  bool
}

// ChargeFactor is DamageFormula.charge_factor: lerp(1, scale, progress)
// clamped to [0, 1]; 1 for an attack without charge or below the minimum.
func ChargeFactor(chargeTicks, chargeMin, chargeMax int, chargeDamageScale float64) float64 {
	if chargeMax <= chargeMin {
		return 1.0
	}
	progress := float64(chargeTicks-chargeMin) / float64(chargeMax-chargeMin)
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	return 1.0 + (chargeDamageScale-1.0)*progress
}

// DamageInput is the full DamageFormula.compute argument set (M6-4 §D):
// charge, critical (backstab), block mitigation/stamina, armor class/ref,
// resistance permille and status modifiers (damage_scale, mitigation_penalty).
type DamageInput struct {
	BaseDamage            int
	ChargeTicks           int
	ChargeMinTicks        int
	ChargeMaxTicks        int
	ChargeDamageScale     float64
	Critical              bool
	Blocked               bool
	BlockMitigation       float64
	BlockStaminaPerDamage float64
	DefenderStamina       int
	Armor                 int
	CritMultiplier        float64 // 0 = CombatCritMultiplier
	DamageScale           float64 // 0 = 1.0
	MitigationPenalty     float64
	ArmorRef              int
	Resistance            int // permille
}

// ArmorScale mirrors DamageFormula.armor_scale: (1000+ref)/(1000+armor).
func ArmorScale(armor, armorRef int) float64 {
	if armor < 0 {
		armor = 0
	}
	if armorRef < 0 {
		armorRef = 0
	}
	return float64(CombatArmorBase+armorRef) / float64(CombatArmorBase+armor)
}

// ResistanceFactor mirrors DamageFormula.resistance_factor: 1 - clamp(r,0,1000)/1000.
func ResistanceFactor(resistance int) float64 {
	if resistance < 0 {
		resistance = 0
	}
	if resistance > 1000 {
		resistance = 1000
	}
	return 1.0 - float64(resistance)/1000.0
}

// IsElementalDamage reports whether the elemental armor mitigates the type
// (fire 3, frost 4, light 5).
func IsElementalDamage(damageType uint8) bool { return damageType >= 3 && damageType <= 5 }

// ArmorClassOf mirrors DamageFormula.armor_class_of.
func ArmorClassOf(damageType uint8, physicalArmor, elementalArmor int) int {
	if IsElementalDamage(damageType) {
		return elementalArmor
	}
	return physicalArmor
}

// ComputeDamageFull ports DamageFormula.compute exactly (golden vectors in
// testdata/damage_formula_vectors.json).
func ComputeDamageFull(in DamageInput) DamageResult {
	var res DamageResult
	res.Critical = in.Critical
	critMul := in.CritMultiplier
	if critMul == 0 {
		critMul = CombatCritMultiplier
	}
	damageScale := in.DamageScale
	if damageScale < 0 {
		damageScale = 0
	}
	gross := float64(in.BaseDamage) * ChargeFactor(in.ChargeTicks, in.ChargeMinTicks, in.ChargeMaxTicks, in.ChargeDamageScale)
	if in.Critical {
		gross *= critMul
	}
	gross *= damageScale
	absorbed := 0.0
	if in.Blocked {
		penalty := in.MitigationPenalty
		if penalty < 0 {
			penalty = 0
		}
		mitigation := in.BlockMitigation - penalty
		if mitigation < 0 {
			mitigation = 0
		}
		if mitigation > 1 {
			mitigation = 1
		}
		mitigated := gross * mitigation
		needed := int(math.Round(mitigated * in.BlockStaminaPerDamage))
		available := in.DefenderStamina
		if available < 0 {
			available = 0
		}
		if available >= needed {
			absorbed = mitigated
			res.StaminaCost = needed
		} else {
			if needed > 0 {
				absorbed = mitigated * float64(available) / float64(needed)
			}
			res.StaminaCost = available
			res.GuardBreak = true
		}
		res.Absorbed = int(math.Round(absorbed))
	}
	remaining := gross - absorbed
	if remaining > 0.001 {
		scaled := remaining * ArmorScale(in.Armor, in.ArmorRef)
		if in.Resistance != 0 {
			scaled *= ResistanceFactor(in.Resistance)
		}
		res.Damage = int(math.Round(scaled))
		if res.Damage < 1 {
			res.Damage = 1
		}
	}
	return res
}

// ComputeDamageFormula ports DamageFormula.compute with the default
// multiplier/scale/armor-free arguments (existing call sites).
func ComputeDamageFormula(baseDamage, chargeTicks, chargeMin, chargeMax int,
	chargeDamageScale float64, critical, blocked bool, blockMitigation, blockStaminaPerDamage float64,
	defenderStamina int) DamageResult {
	return ComputeDamageFull(DamageInput{
		BaseDamage: baseDamage, ChargeTicks: chargeTicks, ChargeMinTicks: chargeMin,
		ChargeMaxTicks: chargeMax, ChargeDamageScale: chargeDamageScale,
		Critical: critical, Blocked: blocked, BlockMitigation: blockMitigation,
		BlockStaminaPerDamage: blockStaminaPerDamage, DefenderStamina: defenderStamina,
		DamageScale: 1.0,
	})
}

// IsBackstab ports DamageFormula.is_backstab: the attacker is behind the
// victim when more than angleDeg from the victim's body yaw, horizontally
// (at the exact edge it is not; no horizontal direction is not a backstab).
func IsBackstab(attackerPos, victimPos Vec3, victimYaw float64, angleDeg float64) bool {
	dx, dz := attackerPos.X-victimPos.X, attackerPos.Z-victimPos.Z
	dist := math.Hypot(dx, dz)
	if dist < 0.0001 {
		return false
	}
	fx, fz := -math.Sin(victimYaw), -math.Cos(victimYaw)
	cos := (fx*dx + fz*dz) / dist
	if cos > 1 {
		cos = 1
	}
	if cos < -1 {
		cos = -1
	}
	return math.Acos(cos) > angleDeg*math.Pi/180
}

// InFront ports HitShapes.is_in_front: the attacker is inside the frontal
// cone of the defender (total coneDeg).
func InFront(defenderPos Vec3, defenderYaw float64, attackerPos Vec3, coneDeg float64) bool {
	dx, dz := attackerPos.X-defenderPos.X, attackerPos.Z-defenderPos.Z
	dist := math.Hypot(dx, dz)
	if dist < 0.0001 {
		return true
	}
	fx, fz := -math.Sin(defenderYaw), -math.Cos(defenderYaw)
	cos := (fx*dx + fz*dz) / dist
	if cos > 1 {
		cos = 1
	}
	if cos < -1 {
		cos = -1
	}
	return math.Acos(cos) <= coneDeg*math.Pi/180*0.5+1e-9
}

// dequantizeYaw is the inverse of quantizeYaw (radians in [0, TAU)).
func dequantizeYaw(q uint16) float64 {
	return float64(q) / 65536 * 2 * math.Pi
}
