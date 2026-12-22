package game

// M6-3C §B: weapon/attack tables aligned with the original Eldmark resources
// (data/combat/npc/*.tres, data/combat/sword_shield/*.tres,
// data/combat/combat_rules.tres). TestNpcCombatGoldenVectors compares these
// tables field by field with the golden vector file exported from the
// original .tres resources by tools/export_npc_combat.go.

// WeaponDef mirrors WeaponDefinition (subset the slice uses).
type WeaponDef struct {
	ID                    string
	CatalogID             uint16
	Name                  string
	LightCombo            []*AttackDef
	Heavy                 *AttackDef
	BlockAngleDeg         float64
	BlockMitigation       float64
	BlockMoveScale        float64
	BlockTurnRate         float64
	BlockStaminaPerDamage float64
	CanBlock              bool
	Dodge                 *DodgeDef
	Abilities             [3]*AbilityDef
	BackstabMultiplier    float64
}

// NPC attack shapes (data/combat/npc/shapes/*.tres).
var (
	npcShapeGuard        = HitShape{RangeM: 2.6, InnerM: 0, AngleDeg: 100, HeightMin: 0.2, HeightMax: 2.0}
	npcShapeHollow       = HitShape{RangeM: 2.4, InnerM: 0, AngleDeg: 90, HeightMin: 0.2, HeightMax: 2.0}
	npcShapeCaptainSweep = HitShape{RangeM: 3.2, InnerM: 0, AngleDeg: 170, HeightMin: 0.2, HeightMax: 2.2}
	npcShapeCaptainCrush = HitShape{RangeM: 3.5, InnerM: 0, AngleDeg: 120, HeightMin: 0.2, HeightMax: 2.2}
)

// Catalog u16 attack IDs: the original CombatCatalog assigns 1..n in
// alphabetical order of the attack id; these are the attacks of this zone.
const (
	AttackIDBowDrawn           uint16 = 1
	AttackIDBowQuick           uint16 = 2
	AttackIDNpcCaptainCrush    uint16 = 3
	AttackIDNpcCaptainSweep    uint16 = 4
	AttackIDNpcGuardBash       uint16 = 5
	AttackIDNpcGuardSlash      uint16 = 6
	AttackIDNpcGuardianHalberd uint16 = 7
	AttackIDNpcGuardianThrust  uint16 = 8
	AttackIDNpcHollowSlam      uint16 = 9
	AttackIDNpcHollowSwipe     uint16 = 10
	AttackIDSwordHeavy         uint16 = 11
	AttackIDSwordLight1        uint16 = 12
	AttackIDSwordLight2        uint16 = 13
	AttackIDSwordLight3        uint16 = 14
)

// npc_guard (data/combat/npc/npc_guard*.tres).
var (
	attackNpcGuardSlash = &AttackDef{
		ID: AttackIDNpcGuardSlash, Name: "npc_guard_slash",
		WindupTicks: ticksOf(0.45), ActiveTicks: ticksOf(0.1), RecoveryTicks: ticksOf(0.7),
		CancelToDodgeFromTicks: ticksOf(0.85),
		LungeSpeed:             1.5, TurnRate: 5.0, MoveSpeedScale: 0.2,
		BaseDamage: 85, DamageType: 0, ChargeDamageScale: 1.0, ChargeMoveScale: 0.4,
		ChargeTurnRate: 4.0, ChargeSpeedScale: 1.0, OnHitStatusApplications: 1, ProjectileSpeedMPS: 45.0, Shape: npcShapeGuard,
	}
	attackNpcGuardBash = &AttackDef{
		ID: AttackIDNpcGuardBash, Name: "npc_guard_bash", Heavy: true,
		WindupTicks: ticksOf(0.7), ActiveTicks: ticksOf(0.12), RecoveryTicks: ticksOf(0.9),
		CancelToDodgeFromTicks: ticksOf(1.7),
		StaminaCost:            150, LungeSpeed: 1.5, TurnRate: 4.0, MoveSpeedScale: 0.2,
		BaseDamage: 150, DamageType: 2, HyperArmor: true,
		StaggerTicks: ticksOf(0.5), KnockbackSpeed: 3.0,
		ChargeMinTicks: ticksOf(0.35), ChargeMaxTicks: ticksOf(0.6), ChargeDamageScale: 1.0,
		ChargeMoveScale: 0.3, ChargeTurnRate: 5.0, ChargeSpeedScale: 1.0, OnHitStatusApplications: 1, ProjectileSpeedMPS: 45.0, Shape: npcShapeGuard,
	}
	weaponNpcGuard = &WeaponDef{
		ID:            "npc_guard",
		CatalogID:     3,
		Name:          "npc_guard",
		LightCombo:    []*AttackDef{attackNpcGuardSlash, attackNpcGuardSlash, attackNpcGuardSlash},
		Heavy:         attackNpcGuardBash,
		BlockAngleDeg: 120.0, BlockMitigation: 1.0, BlockMoveScale: 0.5, BlockTurnRate: 8.0,
		BlockStaminaPerDamage: 1.0, CanBlock: true,
		Dodge: standardDodge, BackstabMultiplier: 1.5,
	}
)

// npc_hollow (data/combat/npc/npc_hollow*.tres).
var (
	attackNpcHollowSwipe = &AttackDef{
		ID: AttackIDNpcHollowSwipe, Name: "npc_hollow_swipe",
		WindupTicks: ticksOf(0.5), ActiveTicks: ticksOf(0.12), RecoveryTicks: ticksOf(0.75),
		CancelToDodgeFromTicks: ticksOf(0.9),
		LungeSpeed:             1.2, TurnRate: 5.0, MoveSpeedScale: 0.2,
		BaseDamage: 70, DamageType: 0, ChargeDamageScale: 1.0, ChargeMoveScale: 0.4,
		ChargeTurnRate: 4.0, ChargeSpeedScale: 1.0, OnHitStatusApplications: 1, ProjectileSpeedMPS: 45.0, Shape: npcShapeHollow,
	}
	attackNpcHollowSlam = &AttackDef{
		ID: AttackIDNpcHollowSlam, Name: "npc_hollow_slam", Heavy: true,
		WindupTicks: ticksOf(0.75), ActiveTicks: ticksOf(0.15), RecoveryTicks: ticksOf(0.9),
		CancelToDodgeFromTicks: ticksOf(1.8),
		StaminaCost:            150, LungeSpeed: 1.5, TurnRate: 4.0, MoveSpeedScale: 0.2,
		BaseDamage: 160, DamageType: 2, HyperArmor: true,
		StaggerTicks: ticksOf(0.5), KnockbackSpeed: 3.0,
		ChargeMinTicks: ticksOf(0.35), ChargeMaxTicks: ticksOf(0.6), ChargeDamageScale: 1.0,
		ChargeMoveScale: 0.3, ChargeTurnRate: 5.0, ChargeSpeedScale: 1.0, OnHitStatusApplications: 1, ProjectileSpeedMPS: 45.0, Shape: npcShapeHollow,
	}
	weaponNpcHollow = &WeaponDef{
		ID:            "npc_hollow",
		CatalogID:     5,
		Name:          "npc_hollow",
		LightCombo:    []*AttackDef{attackNpcHollowSwipe, attackNpcHollowSwipe, attackNpcHollowSwipe},
		Heavy:         attackNpcHollowSlam,
		BlockAngleDeg: 120.0, BlockMitigation: 0.9, BlockMoveScale: 0.5, BlockTurnRate: 8.0,
		BlockStaminaPerDamage: 1.0, CanBlock: true,
		Dodge: standardDodge, BackstabMultiplier: 1.5,
	}
)

// npc_captain (data/combat/npc/npc_captain*.tres): the captains' sweep and
// their unblockable crush (the special attack every special_every attacks).
var (
	attackNpcCaptainSweep = &AttackDef{
		ID: AttackIDNpcCaptainSweep, Name: "npc_captain_sweep",
		WindupTicks: ticksOf(0.6), ActiveTicks: ticksOf(0.15), RecoveryTicks: ticksOf(0.8),
		CancelToDodgeFromTicks: ticksOf(1.0),
		LungeSpeed:             1.0, TurnRate: 4.5, MoveSpeedScale: 0.2,
		BaseDamage: 110, DamageType: 0, StaggerTicks: ticksOf(0.3),
		ChargeDamageScale: 1.0, ChargeMoveScale: 0.4, ChargeTurnRate: 4.0,
		ChargeSpeedScale: 1.0, OnHitStatusApplications: 1,
		ProjectileSpeedMPS: 45.0, Shape: npcShapeCaptainSweep,
	}
	attackNpcCaptainCrush = &AttackDef{
		ID: AttackIDNpcCaptainCrush, Name: "npc_captain_crush", Heavy: true,
		WindupTicks: ticksOf(1.0), ActiveTicks: ticksOf(0.2), RecoveryTicks: ticksOf(1.2),
		CancelToDodgeFromTicks: ticksOf(2.4),
		StaminaCost:            150, LungeSpeed: 2.0, TurnRate: 3.0, MoveSpeedScale: 0.2,
		BaseDamage: 300, DamageType: 2, HyperArmor: true, Unblockable: true,
		StaggerTicks: ticksOf(0.8), KnockbackSpeed: 6.0,
		ChargeMinTicks: ticksOf(0.35), ChargeMaxTicks: ticksOf(0.5), ChargeDamageScale: 1.0,
		ChargeMoveScale: 0.2, ChargeTurnRate: 4.0, ChargeSpeedScale: 1.0, OnHitStatusApplications: 1, ProjectileSpeedMPS: 45.0, Shape: npcShapeCaptainCrush,
	}
	weaponNpcCaptain = &WeaponDef{
		ID:            "npc_captain",
		CatalogID:     2,
		Name:          "npc_captain",
		LightCombo:    []*AttackDef{attackNpcCaptainSweep, attackNpcCaptainSweep, attackNpcCaptainSweep},
		Heavy:         attackNpcCaptainCrush,
		BlockAngleDeg: 120.0, BlockMitigation: 1.0, BlockMoveScale: 0.5, BlockTurnRate: 8.0,
		BlockStaminaPerDamage: 1.0, CanBlock: true,
		Dodge: standardDodge, BackstabMultiplier: 1.5,
	}
)

// sword_shield (data/combat/sword_shield/sword_shield.tres): the player's
// weapon. Its light combo is LightCombo (combat.go); the heavy and block
// values were not in the M5 slice before M6-3C.
var (
	attackSwordHeavy = &AttackDef{
		ID: AttackIDSwordHeavy, Name: "sword_heavy", Heavy: true,
		WindupTicks: ticksOf(0.4), ActiveTicks: ticksOf(0.12), RecoveryTicks: ticksOf(0.55),
		CancelToDodgeFromTicks: ticksOf(0.7),
		StaminaCost:            150, LungeSpeed: 2.5, TurnRate: 6.0, MoveSpeedScale: 0.2,
		BaseDamage: 180, DamageType: 0, HyperArmor: true,
		StaggerTicks: ticksOf(0.5), KnockbackSpeed: 4.0,
		ChargeMinTicks: ticksOf(0.35), ChargeMaxTicks: ticksOf(1.2), ChargeDamageScale: 1.7,
		ChargeMoveScale: 0.4, ChargeTurnRate: 4.0, ChargeSpeedScale: 1.0, OnHitStatusApplications: 1, ProjectileSpeedMPS: 45.0, Shape: swordLightShape,
	}
	swordShieldWeapon = &WeaponDef{
		ID:            "sword_shield",
		CatalogID:     6,
		Name:          "sword_shield",
		LightCombo:    LightCombo,
		Heavy:         attackSwordHeavy,
		BlockAngleDeg: 120.0, BlockMitigation: 1.0, BlockMoveScale: 0.5, BlockTurnRate: 8.0,
		BlockStaminaPerDamage: 1.0, CanBlock: true,
		Dodge:              standardDodge,
		Abilities:          [3]*AbilityDef{abilityShieldBash, abilityShieldRush, abilityShieldWall},
		BackstabMultiplier: 1.5,
	}
	// bow (data/combat/bow/bow.tres): light bow_quick, heavy bow_drawn
	// (charged shot), no shield; same standard dodge. Ability slots 0-2:
	// bow_volley, bow_slowing_shot, bow_evasive_shot.
	bowWeapon = &WeaponDef{
		ID:            "bow",
		CatalogID:     1,
		Name:          "bow",
		LightCombo:    []*AttackDef{attackBowQuick},
		Heavy:         attackBowDrawn,
		BlockAngleDeg: 120.0, BlockMitigation: 1.0, BlockMoveScale: 0.5, BlockTurnRate: 8.0,
		BlockStaminaPerDamage: 1.0, CanBlock: false,
		Dodge:              standardDodge,
		Abilities:          [3]*AbilityDef{abilityBowVolley, abilityBowSlowingShot, abilityBowEvasiveShot},
		BackstabMultiplier: 1.5,
	}
)

// SwordShieldWeapon is the player's weapon (read-only).
func SwordShieldWeapon() *WeaponDef { return swordShieldWeapon }

var npcWeapons = map[string]*WeaponDef{
	"npc_guard":   weaponNpcGuard,
	"npc_hollow":  weaponNpcHollow,
	"npc_captain": weaponNpcCaptain,
}

// NpcWeapon resolves a weapon_id of the original combat catalog (nil if
// unknown).
func NpcWeapon(id string) *WeaponDef { return npcWeapons[id] }

// AllAttacks lists every attack definition by its original name (the golden
// vector test compares them; HIT events carry the catalog ID).
var allAttacks = map[string]*AttackDef{
	"npc_captain_crush": attackNpcCaptainCrush,
	"npc_captain_sweep": attackNpcCaptainSweep,
	"npc_guard_bash":    attackNpcGuardBash,
	"npc_guard_slash":   attackNpcGuardSlash,
	"npc_hollow_slam":   attackNpcHollowSlam,
	"npc_hollow_swipe":  attackNpcHollowSwipe,
	"sword_heavy":       attackSwordHeavy,
	"sword_light_1":     LightCombo[0],
	"sword_light_2":     LightCombo[1],
	"sword_light_3":     LightCombo[2],
}

// AttackByID resolves a catalog attack id.
func AttackByID(id uint16) *AttackDef {
	for _, a := range allAttacks {
		if a.ID == id {
			return a
		}
	}
	return nil
}

// NpcWeaponReach is the range (m) of the first light attack of the weapon
// (hfsm _light_reach) and of the heavy attack (hfsm _heavy_reach).
func (w *WeaponDef) LightReach() float64 {
	if w != nil && len(w.LightCombo) > 0 {
		return w.LightCombo[0].Shape.RangeM
	}
	return NpcAttackReach
}

func (w *WeaponDef) HeavyReach() float64 {
	if w != nil && w.Heavy != nil {
		return w.Heavy.Shape.RangeM
	}
	return NpcAttackReach
}
