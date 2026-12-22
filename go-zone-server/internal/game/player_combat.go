package game

// M6-4 player combat definitions: dodge, bow, abilities, status effects and
// projectiles, aligned with the real Godot CombatCatalog
// (testdata/player_combat_v2.json, exported by
// godot-client/tools/export_combat_golden.gd).

// Catalog IDs of the original tables (alphabetical order).
const (
	WeaponIDBow         uint16 = 1
	WeaponIDNpcCaptain  uint16 = 2
	WeaponIDNpcGuard    uint16 = 3
	WeaponIDNpcGuardian uint16 = 4
	WeaponIDNpcHollow   uint16 = 5
	WeaponIDSwordShield uint16 = 6

	AbilityIDBowEvasiveShot uint8 = 1
	AbilityIDBowSlowingShot uint8 = 2
	AbilityIDBowVolley      uint8 = 3
	AbilityIDPotionHealth   uint8 = 4
	AbilityIDPotionStamina  uint8 = 5
	AbilityIDShieldBash     uint8 = 6
	AbilityIDShieldRush     uint8 = 7
	AbilityIDShieldWall     uint8 = 8

	StatusIDBleed       uint8 = 1
	StatusIDFortified   uint8 = 2
	StatusIDLifesteal   uint8 = 3
	StatusIDPotionRegen uint8 = 4
	StatusIDRooted      uint8 = 5
	StatusIDSlowed      uint8 = 6
	StatusIDUnstoppable uint8 = 7
	StatusIDVulnerable  uint8 = 8
	StatusIDWeakened    uint8 = 9
	StatusIDWounded     uint8 = 10

	ProjectileIDArrow uint16 = 1
)

// Rules from data/combat/combat_rules.tres (baked ticks) used by the player
// combat slice beyond the constants already in combat.go.
const (
	CombatSwapTicks                    = 24
	CombatConsumableCooldownTicks      = 1200
	CombatDownedTicks                  = 1200
	CombatReviveTicks                  = 180
	CombatExecuteTicks                 = 60
	CombatArmorReference               = 393
	CombatArmorReferenceElemental      = 347
	CombatAbilityBlockAngleDeg         = 180.0
	CombatAbilityBlockStaminaPerDamage = 0.6
	CombatMaxProjectilesPerShooter     = 8
	CombatMaxProjectilesPerZone        = 64
	CombatStructureSlashMultiplier     = 0.35
	CombatStructurePierceMultiplier    = 0.2
	CombatStructureBluntMultiplier     = 1.0
	CombatStructureElementalMultiplier = 0.6
	CombatConsumableSlots              = 2
)

// DodgeDef mirrors DodgeTicks: the baked per-tick speeds of a weapon dodge.
type DodgeDef struct {
	DurationTicks           int
	InvulnerableFromTicks   int
	InvulnerableToTicks     int
	DistanceM               float64
	StaminaCost             int
	CancelToAttackFromTicks int
	Speeds                  []float64
}

// SpeedAt is DodgeTicks.speed_at: the forced speed (m/s) at relative tick.
func (d *DodgeDef) SpeedAt(rel int) float64 {
	if d == nil || rel < 0 || len(d.Speeds) == 0 {
		return 0.0
	}
	if rel >= len(d.Speeds) {
		rel = len(d.Speeds) - 1
	}
	return d.Speeds[rel]
}

// InvulnerableAt reports whether relative tick rel lies in [from, to).
func (d *DodgeDef) InvulnerableAt(rel int) bool {
	return d != nil && rel >= d.InvulnerableFromTicks && rel < d.InvulnerableToTicks
}

// AbilityDef mirrors AbilityTicks (weapon abilities and consumables).
type AbilityDef struct {
	ID                      uint8
	Name                    string
	Slot                    int
	WeaponID                uint16
	ConsumableIndex         int
	CastTicks               int
	ActiveTicks             int
	RecoveryTicks           int
	TotalTicks              int
	CooldownTicks           int
	Channel                 bool
	ChannelHold             bool
	ChannelBreaksOnMove     bool
	CancelToDodgeFromTicks  int
	CancelToAttackFromTicks int
	MoveSpeedScale          float64
	TurnRate                float64
	LungeSpeed              float64
	DashDistanceM           float64
	DashFromTicks           int
	DashToTicks             int
	DashDirection           int
	DashSpeeds              []float64
	UsableInAir             bool
	StaminaRestore          int
	Blocks                  bool
	ProjectileID            uint16
	ProjectileCount         int
	ProjectileSpreadDeg     float64
	ProjectileSpeedMPS      float64
	Hit                     *AttackDef
	SelfStatusID            uint8
	SelfStatusApplications  int
	SelfHeal                int
	InterruptOnDamage       bool
	WallHalfExtents         Vec3
	WallForwardM            float64
}

// ActiveFrom / ActiveTo are the [from, to) active (or channel) window.
func (a *AbilityDef) ActiveFrom() int { return a.CastTicks }
func (a *AbilityDef) ActiveTo() int   { return a.CastTicks + a.ActiveTicks }

// IsDashing / DashSpeedAt mirror AbilityTicks.is_dashing / dash_speed_at.
func (a *AbilityDef) IsDashing(rel int) bool {
	return a.DashDistanceM > 0 && rel >= a.DashFromTicks && rel < a.DashToTicks
}

func (a *AbilityDef) DashSpeedAt(rel int) float64 {
	idx := rel - a.DashFromTicks
	if idx < 0 || idx >= len(a.DashSpeeds) {
		return 0.0
	}
	return a.DashSpeeds[idx]
}

// StatusDef mirrors StatusTicks.
type StatusDef struct {
	ID             uint8
	Name           string
	Kind           int
	MoveSpeedScale float64
	DurationTicks  int
	Stacking       int
	MaxStacks      int
	PulseTicks     int
	PulseAmount    int
	DamageType     uint8
	Magnitude      float64
}

// Status kinds (StatusEffectDefinition.Kind).
const (
	StatusKindBleed = iota
	StatusKindHealOverTime
	StatusKindSlow
	StatusKindRoot
	StatusKindStun
	StatusKindSilence
	StatusKindFortify
	StatusKindVulnerable
	StatusKindWeakened
	StatusKindWounded
	StatusKindLifesteal
	StatusKindUnstoppable
)

// IsMovement reports whether the status occupies a movement effect slot.
func (s *StatusDef) IsMovement() bool {
	return s.Kind == StatusKindSlow || s.Kind == StatusKindRoot
}

// ProjectileDef mirrors ProjectileTicks.
type ProjectileDef struct {
	ID            uint16
	Name          string
	Gravity       float64
	RadiusM       float64
	LifetimeTicks int
}

var (
	weaponsByCatalogID = map[uint16]*WeaponDef{}
	abilitiesByID      = map[uint8]*AbilityDef{}
	statusesByID       = map[uint8]*StatusDef{}
	projectilesByID    = map[uint16]*ProjectileDef{}
)

func init() {
	for _, w := range []*WeaponDef{bowWeapon, swordShieldWeapon, weaponNpcGuard, weaponNpcHollow, weaponNpcCaptain} {
		if w.CatalogID != 0 {
			weaponsByCatalogID[w.CatalogID] = w
		}
	}
	for _, a := range []*AbilityDef{
		abilityBowEvasiveShot, abilityBowSlowingShot, abilityBowVolley,
		abilityPotionHealth, abilityPotionStamina,
		abilityShieldBash, abilityShieldRush, abilityShieldWall,
	} {
		abilitiesByID[a.ID] = a
	}
	for _, s := range []*StatusDef{
		statusBleed, statusFortified, statusLifesteal, statusPotionRegen,
		statusRooted, statusSlowed, statusUnstoppable, statusVulnerable,
		statusWeakened, statusWounded,
	} {
		statusesByID[s.ID] = s
	}
	projectilesByID[projectileArrow.ID] = projectileArrow
}

// WeaponByCatalogID resolves a weapon catalog id (nil if unknown).
func WeaponByCatalogID(id uint16) *WeaponDef { return weaponsByCatalogID[id] }

// AbilityByID resolves an ability catalog id (nil if unknown).
func AbilityByID(id uint8) *AbilityDef { return abilitiesByID[id] }

// StatusByID resolves a status catalog id (nil if unknown).
func StatusByID(id uint8) *StatusDef { return statusesByID[id] }

// ProjectileByID resolves a projectile catalog id (nil if unknown).
func ProjectileByID(id uint16) *ProjectileDef { return projectilesByID[id] }

// BowWeapon is the bow definition (read-only).
func BowWeapon() *WeaponDef { return bowWeapon }
