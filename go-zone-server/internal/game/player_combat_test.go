package game

import (
	_ "embed"
	"encoding/json"
	"testing"
)

// M6-4 golden catalog: godot-client/tools/export_combat_golden.gd dumps the
// real Godot CombatCatalog.tables() (baked ticks of every attack, weapon,
// dodge curve, ability, status and projectile) into
// testdata/player_combat_v2.json. This test pins the Go tables to it.

//go:embed testdata/player_combat_v2.json
var playerCombatGoldenJSON []byte

type gAttack struct {
	ID                      uint16  `json:"id"`
	Name                    string  `json:"name"`
	Heavy                   bool    `json:"heavy"`
	WindupTicks             int     `json:"windup_ticks"`
	ActiveTicks             int     `json:"active_ticks"`
	RecoveryTicks           int     `json:"recovery_ticks"`
	TotalTicks              int     `json:"total_ticks"`
	ComboWindowTicks        int     `json:"combo_window_ticks"`
	CancelToDodge           int     `json:"cancel_to_dodge_from_ticks"`
	StaminaCost             int     `json:"stamina_cost"`
	LungeSpeed              float64 `json:"lunge_speed"`
	TurnRate                float64 `json:"turn_rate"`
	MoveSpeedScale          float64 `json:"move_speed_scale"`
	ChargeMinTicks          int     `json:"charge_min_ticks"`
	ChargeMaxTicks          int     `json:"charge_max_ticks"`
	ChargeMoveScale         float64 `json:"charge_move_scale"`
	ChargeTurnRate          float64 `json:"charge_turn_rate"`
	ChargeSpeedScale        float64 `json:"charge_speed_scale"`
	ProjectileID            uint16  `json:"projectile_id"`
	ProjectileSpeedMPS      float64 `json:"projectile_speed_mps"`
	Shape                   gShape  `json:"shape"`
	BaseDamage              int     `json:"base_damage"`
	DamageType              uint8   `json:"damage_type"`
	HyperArmor              bool    `json:"hyper_armor"`
	Unblockable             bool    `json:"unblockable"`
	StaggerTicks            int     `json:"stagger_ticks"`
	KnockbackSpeed          float64 `json:"knockback_speed"`
	ChargeDamageScale       float64 `json:"charge_damage_scale"`
	StunTicks               int     `json:"stun_ticks"`
	OnHitStatusID           uint8   `json:"on_hit_status_id"`
	OnHitStatusApplications int     `json:"on_hit_status_applications"`
}

type gShape struct {
	RangeM    float64 `json:"range_m"`
	InnerM    float64 `json:"inner_m"`
	AngleDeg  float64 `json:"angle_deg"`
	HeightMin float64 `json:"height_min"`
	HeightMax float64 `json:"height_max"`
}

func (s gShape) hitShape() HitShape {
	return HitShape{RangeM: s.RangeM, InnerM: s.InnerM, AngleDeg: s.AngleDeg, HeightMin: s.HeightMin, HeightMax: s.HeightMax}
}

type gDodge struct {
	DurationTicks           int       `json:"duration_ticks"`
	InvulnerableFromTicks   int       `json:"invulnerable_from_ticks"`
	InvulnerableToTicks     int       `json:"invulnerable_to_ticks"`
	DistanceM               float64   `json:"distance_m"`
	StaminaCost             int       `json:"stamina_cost"`
	CancelToAttackFromTicks int       `json:"cancel_to_attack_from_ticks"`
	Speeds                  []float64 `json:"speeds"`
}

type gWeapon struct {
	ID                    uint16  `json:"id"`
	LightIDs              []int   `json:"light_ids"`
	HeavyID               int     `json:"heavy_id"`
	BlockMoveScale        float64 `json:"block_move_scale"`
	BlockTurnRate         float64 `json:"block_turn_rate"`
	BlockAngleDeg         float64 `json:"block_angle_deg"`
	BlockMitigation       float64 `json:"block_mitigation"`
	BlockStaminaPerDamage float64 `json:"block_stamina_per_damage"`
	CanBlock              bool    `json:"can_block"`
	AbilityIDs            []int   `json:"ability_ids"`
	BackstabMultiplier    float64 `json:"backstab_multiplier"`
	Dodge                 gDodge  `json:"dodge"`
}

type gAbility struct {
	ID                     int        `json:"id"`
	Slot                   int        `json:"slot"`
	WeaponID               int        `json:"weapon_id"`
	ConsumableIndex        int        `json:"consumable_index"`
	CastTicks              int        `json:"cast_ticks"`
	ActiveTicks            int        `json:"active_ticks"`
	RecoveryTicks          int        `json:"recovery_ticks"`
	TotalTicks             int        `json:"total_ticks"`
	CooldownTicks          int        `json:"cooldown_ticks"`
	Channel                bool       `json:"channel"`
	ChannelHold            bool       `json:"channel_hold"`
	ChannelBreaksOnMove    bool       `json:"channel_breaks_on_move"`
	CancelToDodge          int        `json:"cancel_to_dodge_from_ticks"`
	CancelToAttack         int        `json:"cancel_to_attack_from_ticks"`
	MoveSpeedScale         float64    `json:"move_speed_scale"`
	TurnRate               float64    `json:"turn_rate"`
	LungeSpeed             float64    `json:"lunge_speed"`
	DashDistanceM          float64    `json:"dash_distance_m"`
	DashFromTicks          int        `json:"dash_from_ticks"`
	DashToTicks            int        `json:"dash_to_ticks"`
	DashDirection          int        `json:"dash_direction"`
	DashSpeeds             []float64  `json:"dash_speeds"`
	UsableInAir            bool       `json:"usable_in_air"`
	StaminaRestore         int        `json:"stamina_restore"`
	Blocks                 bool       `json:"blocks"`
	ProjectileID           uint16     `json:"projectile_id"`
	ProjectileCount        int        `json:"projectile_count"`
	ProjectileSpreadDeg    float64    `json:"projectile_spread_deg"`
	ProjectileSpeedMPS     float64    `json:"projectile_speed_mps"`
	Hit                    gAttack    `json:"hit"`
	SelfStatusID           uint8      `json:"self_status_id"`
	SelfStatusApplications int        `json:"self_status_applications"`
	SelfHeal               int        `json:"self_heal"`
	InterruptOnDamage      bool       `json:"interrupt_on_damage"`
	WallHalfExtents        [3]float64 `json:"wall_half_extents"`
	WallForwardM           float64    `json:"wall_forward_m"`
}

type gStatus struct {
	ID             uint8   `json:"id"`
	Name           string  `json:"name"`
	Kind           int     `json:"kind"`
	MoveSpeedScale float64 `json:"move_speed_scale"`
	DurationTicks  int     `json:"duration_ticks"`
	Stacking       int     `json:"stacking"`
	MaxStacks      int     `json:"max_stacks"`
	PulseTicks     int     `json:"pulse_ticks"`
	PulseAmount    int     `json:"pulse_amount"`
	DamageType     uint8   `json:"damage_type"`
	Magnitude      float64 `json:"magnitude"`
}

type gProjectile struct {
	ID            uint16  `json:"id"`
	Gravity       float64 `json:"gravity"`
	RadiusM       float64 `json:"radius_m"`
	LifetimeTicks int     `json:"lifetime_ticks"`
}

type gRules struct {
	StaminaMax                   int     `json:"stamina_max"`
	StaminaRegenPerTick          int     `json:"stamina_regen_per_tick"`
	StaminaRegenDelayTicks       int     `json:"stamina_regen_delay_ticks"`
	ExhaustedRegenPerTick        int     `json:"exhausted_regen_per_tick"`
	ExhaustedExitThreshold       int     `json:"exhausted_exit_threshold"`
	HoldToHeavyTicks             int     `json:"hold_to_heavy_ticks"`
	InputBufferTicks             int     `json:"input_buffer_ticks"`
	ParryWindowTicks             int     `json:"parry_window_ticks"`
	ParryCooldownTicks           int     `json:"parry_cooldown_ticks"`
	ParryStaggerS                float64 `json:"parry_stagger_s"`
	GuardBreakStunS              float64 `json:"guard_break_stun_s"`
	BackstabAngleDeg             float64 `json:"backstab_angle_deg"`
	CritMultiplier               float64 `json:"crit_multiplier"`
	SwapTicks                    int     `json:"swap_ticks"`
	ConsumableCooldownTicks      int     `json:"consumable_cooldown_ticks"`
	DownedTicks                  int     `json:"downed_ticks"`
	ReviveTicks                  int     `json:"revive_ticks"`
	ExecuteTicks                 int     `json:"execute_ticks"`
	StructureSlashMultiplier     float64 `json:"structure_slash_multiplier"`
	StructurePierceMultiplier    float64 `json:"structure_pierce_multiplier"`
	StructureBluntMultiplier     float64 `json:"structure_blunt_multiplier"`
	StructureElementalMultiplier float64 `json:"structure_elemental_multiplier"`
	ArmorReference               int     `json:"armor_reference"`
	ArmorReferenceElemental      int     `json:"armor_reference_elemental"`
	AbilityBlockAngleDeg         float64 `json:"ability_block_angle_deg"`
	AbilityBlockStaminaPerDamage float64 `json:"ability_block_stamina_per_damage"`
	MaxProjectilesPerShooter     int     `json:"max_projectiles_per_shooter"`
	MaxProjectilesPerZone        int     `json:"max_projectiles_per_zone"`
	ConsumableIDs                []int   `json:"consumable_ids"`
	DefaultTemplateID            int     `json:"default_template_id"`
}

type gCatalog struct {
	Rules         gRules                 `json:"rules"`
	Attacks       map[string]gAttack     `json:"attacks"`
	AttackIDs     map[string]int         `json:"attack_ids"`
	WeaponIDs     map[string]int         `json:"weapon_ids"`
	AbilityIDs    map[string]int         `json:"ability_ids"`
	StatusIDs     map[string]int         `json:"status_ids"`
	ProjectileIDs map[string]int         `json:"projectile_ids"`
	Weapons       map[string]gWeapon     `json:"weapons"`
	Abilities     map[string]gAbility    `json:"abilities"`
	Statuses      map[string]gStatus     `json:"statuses"`
	Projectiles   map[string]gProjectile `json:"projectiles"`
}

func loadPlayerCombatGolden(t *testing.T) gCatalog {
	t.Helper()
	var g gCatalog
	if err := json.Unmarshal(playerCombatGoldenJSON, &g); err != nil {
		t.Fatalf("player combat golden: %v", err)
	}
	return g
}

func TestPlayerCombatGoldenCatalog(t *testing.T) {
	g := loadPlayerCombatGolden(t)
	r := g.Rules
	if CombatStaminaMax != r.StaminaMax || CombatStaminaRegenPerTick != r.StaminaRegenPerTick ||
		CombatStaminaRegenDelayTicks != r.StaminaRegenDelayTicks ||
		CombatExhaustedRegenPerTick != r.ExhaustedRegenPerTick ||
		CombatExhaustedExitThreshold != r.ExhaustedExitThreshold ||
		CombatHoldToHeavyTicks != r.HoldToHeavyTicks || CombatInputBufferTicks != r.InputBufferTicks ||
		CombatParryWindowTicks != r.ParryWindowTicks || CombatParryCooldownTicks != r.ParryCooldownTicks ||
		!nearly(CombatBackstabAngleDeg, r.BackstabAngleDeg) ||
		!nearly(CombatCritMultiplier, r.CritMultiplier) ||
		CombatSwapTicks != r.SwapTicks || CombatConsumableCooldownTicks != r.ConsumableCooldownTicks ||
		CombatDownedTicks != r.DownedTicks || CombatReviveTicks != r.ReviveTicks ||
		CombatExecuteTicks != r.ExecuteTicks ||
		CombatArmorReference != r.ArmorReference || CombatArmorReferenceElemental != r.ArmorReferenceElemental ||
		!nearly(CombatAbilityBlockAngleDeg, r.AbilityBlockAngleDeg) ||
		!nearly(CombatAbilityBlockStaminaPerDamage, r.AbilityBlockStaminaPerDamage) ||
		CombatMaxProjectilesPerShooter != r.MaxProjectilesPerShooter ||
		CombatMaxProjectilesPerZone != r.MaxProjectilesPerZone ||
		!nearly(CombatStructureSlashMultiplier, r.StructureSlashMultiplier) ||
		!nearly(CombatStructurePierceMultiplier, r.StructurePierceMultiplier) ||
		!nearly(CombatStructureBluntMultiplier, r.StructureBluntMultiplier) ||
		!nearly(CombatStructureElementalMultiplier, r.StructureElementalMultiplier) {
		t.Fatalf("combat rules drift against the Godot catalog: %+v", r)
	}

	// Attack catalog IDs: the full Godot catalog (14 attacks) defines the
	// canonical IDs the zone sends in HIT events.
	attacksByName := map[string]*AttackDef{}
	for name, a := range allAttacks {
		attacksByName[name] = a
	}
	attacksByName["bow_quick"] = attackBowQuick
	attacksByName["bow_drawn"] = attackBowDrawn
	for name, want := range g.Attacks {
		got := attacksByName[name]
		if got == nil {
			continue // npc_guardian_* are outside this zone's slice
		}
		if int(got.ID) != int(want.ID) || int(g.AttackIDs[name]) != int(want.ID) {
			t.Errorf("attack %s catalog id go=%d golden=%d map=%d", name, got.ID, want.ID, g.AttackIDs[name])
		}
		if got.Name != want.Name || got.Heavy != want.Heavy ||
			got.WindupTicks != want.WindupTicks || got.ActiveTicks != want.ActiveTicks ||
			got.RecoveryTicks != want.RecoveryTicks || got.TotalTicks() != want.TotalTicks ||
			got.ComboWindowTicks != want.ComboWindowTicks ||
			got.CancelToDodgeFromTicks != want.CancelToDodge ||
			got.StaminaCost != want.StaminaCost ||
			!nearly(got.LungeSpeed, want.LungeSpeed) || !nearly(got.TurnRate, want.TurnRate) ||
			!nearly(got.MoveSpeedScale, want.MoveSpeedScale) ||
			got.ChargeMinTicks != want.ChargeMinTicks || got.ChargeMaxTicks != want.ChargeMaxTicks ||
			!nearly(got.ChargeDamageScale, want.ChargeDamageScale) ||
			!nearly(got.ChargeMoveScale, want.ChargeMoveScale) ||
			!nearly(got.ChargeTurnRate, want.ChargeTurnRate) ||
			!nearly(got.ChargeSpeedScale, want.ChargeSpeedScale) ||
			got.ProjectileID != want.ProjectileID || !nearly(got.ProjectileSpeedMPS, want.ProjectileSpeedMPS) ||
			got.BaseDamage != want.BaseDamage || got.DamageType != want.DamageType ||
			got.HyperArmor != want.HyperArmor || got.Unblockable != want.Unblockable ||
			got.StaggerTicks != want.StaggerTicks || !nearly(got.KnockbackSpeed, want.KnockbackSpeed) ||
			got.StunTicks != want.StunTicks || got.OnHitStatusID != want.OnHitStatusID ||
			got.OnHitStatusApplications != want.OnHitStatusApplications {
			t.Errorf("attack %s drift:\n go     %+v\n golden %+v", name, *got, want)
		}
		if got.Shape != want.Shape.hitShape() {
			t.Errorf("attack %s shape = %+v, want %+v", name, got.Shape, want.Shape.hitShape())
		}
	}

	// Weapons (bow + sword_shield + the three NPC weapons of this zone).
	weapons := map[string]*WeaponDef{
		"sword_shield": swordShieldWeapon, "bow": bowWeapon,
		"npc_guard": weaponNpcGuard, "npc_hollow": weaponNpcHollow, "npc_captain": weaponNpcCaptain,
	}
	for name, want := range g.Weapons {
		got := weapons[name]
		if got == nil {
			continue // npc_guardian is outside this zone's slice
		}
		if got.Name != name || int(got.CatalogID) != int(want.ID) || int(g.WeaponIDs[name]) != int(want.ID) {
			t.Errorf("weapon %s catalog id go=%d golden=%d map=%d", name, got.CatalogID, want.ID, g.WeaponIDs[name])
		}
		if len(got.LightCombo) != len(want.LightIDs) {
			t.Errorf("weapon %s light count go=%d golden=%d", name, len(got.LightCombo), len(want.LightIDs))
		} else {
			for i, id := range want.LightIDs {
				if int(got.LightCombo[i].ID) != id {
					t.Errorf("weapon %s light[%d] id=%d want %d", name, i, got.LightCombo[i].ID, id)
				}
			}
		}
		if got.Heavy == nil || int(got.Heavy.ID) != want.HeavyID {
			t.Errorf("weapon %s heavy id mismatch (want %d)", name, want.HeavyID)
		}
		if !nearly(got.BlockMoveScale, want.BlockMoveScale) || !nearly(got.BlockTurnRate, want.BlockTurnRate) ||
			!nearly(got.BlockAngleDeg, want.BlockAngleDeg) || !nearly(got.BlockMitigation, want.BlockMitigation) ||
			!nearly(got.BlockStaminaPerDamage, want.BlockStaminaPerDamage) ||
			got.CanBlock != want.CanBlock || !nearly(got.BackstabMultiplier, want.BackstabMultiplier) {
			t.Errorf("weapon %s fields drift: %+v vs %+v", name, got, want)
		}
		for slot, id := range want.AbilityIDs {
			if id == 0 {
				if got.Abilities[slot] != nil {
					t.Errorf("weapon %s ability[%d] = %v, want empty", name, slot, got.Abilities[slot])
				}
				continue
			}
			if slot >= len(got.Abilities) || got.Abilities[slot] == nil || int(got.Abilities[slot].ID) != id {
				t.Errorf("weapon %s ability[%d] = %v, want id %d", name, slot, got.Abilities[slot], id)
			}
		}
		if want.Dodge.DurationTicks > 0 && name == "sword_shield" {
			d := got.Dodge
			if d == nil || d.DurationTicks != want.Dodge.DurationTicks ||
				d.InvulnerableFromTicks != want.Dodge.InvulnerableFromTicks ||
				d.InvulnerableToTicks != want.Dodge.InvulnerableToTicks ||
				!nearly(d.DistanceM, want.Dodge.DistanceM) || d.StaminaCost != want.Dodge.StaminaCost ||
				d.CancelToAttackFromTicks != want.Dodge.CancelToAttackFromTicks ||
				len(d.Speeds) != len(want.Dodge.Speeds) {
				t.Errorf("standard dodge drift: go=%+v golden=%+v", d, want.Dodge)
			} else {
				sum := 0.0
				for i := range d.Speeds {
					if !nearly(d.Speeds[i], want.Dodge.Speeds[i]) {
						t.Errorf("dodge speed[%d] = %.9f, want %.9f", i, d.Speeds[i], want.Dodge.Speeds[i])
					}
					sum += d.Speeds[i] / 60.0
				}
				if !nearly(sum, d.DistanceM) {
					t.Errorf("dodge speeds sum to %.6f m, want distance %.6f m", sum, d.DistanceM)
				}
			}
		}
		if name == "bow" && got.Dodge != standardDodge {
			t.Error("bow must share the standard dodge")
		}
	}

	// Abilities (all 8: three per weapon + two consumables).
	for name, want := range g.Abilities {
		got := AbilityByID(uint8(want.ID))
		if got == nil || got.Name != name || int(g.AbilityIDs[name]) != want.ID {
			t.Fatalf("ability %s id %d missing/mismatched: %+v", name, want.ID, got)
		}
		if int(got.ID) != want.ID || got.Slot != want.Slot || int(got.WeaponID) != want.WeaponID ||
			got.ConsumableIndex != want.ConsumableIndex ||
			got.CastTicks != want.CastTicks || got.ActiveTicks != want.ActiveTicks ||
			got.RecoveryTicks != want.RecoveryTicks || got.TotalTicks != want.TotalTicks ||
			got.CooldownTicks != want.CooldownTicks || got.Channel != want.Channel ||
			got.ChannelHold != want.ChannelHold || got.ChannelBreaksOnMove != want.ChannelBreaksOnMove ||
			got.CancelToDodgeFromTicks != want.CancelToDodge || got.CancelToAttackFromTicks != want.CancelToAttack ||
			!nearly(got.MoveSpeedScale, want.MoveSpeedScale) || !nearly(got.TurnRate, want.TurnRate) ||
			!nearly(got.LungeSpeed, want.LungeSpeed) || !nearly(got.DashDistanceM, want.DashDistanceM) ||
			got.DashFromTicks != want.DashFromTicks || got.DashToTicks != want.DashToTicks ||
			got.DashDirection != want.DashDirection || len(got.DashSpeeds) != len(want.DashSpeeds) ||
			got.UsableInAir != want.UsableInAir || got.StaminaRestore != want.StaminaRestore ||
			got.Blocks != want.Blocks || got.ProjectileID != want.ProjectileID ||
			got.ProjectileCount != want.ProjectileCount ||
			!nearly(got.ProjectileSpreadDeg, want.ProjectileSpreadDeg) ||
			!nearly(got.ProjectileSpeedMPS, want.ProjectileSpeedMPS) ||
			got.SelfStatusID != want.SelfStatusID || got.SelfStatusApplications != want.SelfStatusApplications ||
			got.SelfHeal != want.SelfHeal || got.InterruptOnDamage != want.InterruptOnDamage ||
			!nearly(got.WallHalfExtents.X, want.WallHalfExtents[0]) ||
			!nearly(got.WallHalfExtents.Y, want.WallHalfExtents[1]) ||
			!nearly(got.WallHalfExtents.Z, want.WallHalfExtents[2]) ||
			!nearly(got.WallForwardM, want.WallForwardM) {
			t.Errorf("ability %s drift:\n go     %+v\n golden %+v", name, *got, want)
		}
		for i := range want.DashSpeeds {
			if !nearly(got.DashSpeeds[i], want.DashSpeeds[i]) {
				t.Errorf("ability %s dash speed[%d] = %.9f want %.9f", name, i, got.DashSpeeds[i], want.DashSpeeds[i])
			}
		}
		// Synthesized hit: original CombatSource id 0x4000 | ability id. It
		// always exists; a bow ability has an empty shape (the projectile
		// carries the hit) but keeps base_damage/damage_type/on_hit_status.
		h := got.Hit
		if h == nil {
			t.Errorf("ability %s missing synthesized hit", name)
			continue
		}
		if int(h.ID) != 16384+want.ID || h.WindupTicks != want.Hit.WindupTicks ||
			h.ActiveTicks != want.Hit.ActiveTicks || h.RecoveryTicks != want.Hit.RecoveryTicks ||
			h.BaseDamage != want.Hit.BaseDamage || h.DamageType != want.Hit.DamageType ||
			h.StaggerTicks != want.Hit.StaggerTicks || !nearly(h.KnockbackSpeed, want.Hit.KnockbackSpeed) ||
			h.Unblockable != want.Hit.Unblockable || h.HyperArmor != want.Hit.HyperArmor ||
			h.OnHitStatusID != want.Hit.OnHitStatusID || h.ProjectileID != want.Hit.ProjectileID ||
			h.Shape != want.Hit.Shape.hitShape() {
			t.Errorf("ability %s hit drift: go=%+v golden=%+v", name, *h, want.Hit)
		}
	}

	// Statuses and projectile.
	for name, want := range g.Statuses {
		got := StatusByID(uint8(want.ID))
		if got == nil || got.Name != name || int(g.StatusIDs[name]) != int(want.ID) {
			t.Fatalf("status %s missing/mismatched", name)
		}
		if int(got.ID) != int(want.ID) || got.Kind != want.Kind ||
			!nearly(got.MoveSpeedScale, want.MoveSpeedScale) || got.DurationTicks != want.DurationTicks ||
			got.Stacking != want.Stacking || got.MaxStacks != want.MaxStacks ||
			got.PulseTicks != want.PulseTicks || got.PulseAmount != want.PulseAmount ||
			got.DamageType != want.DamageType || !nearly(got.Magnitude, want.Magnitude) {
			t.Errorf("status %s drift: go=%+v golden=%+v", name, *got, want)
		}
	}
	arrow := g.Projectiles["arrow"]
	if got := ProjectileByID(ProjectileIDArrow); got == nil || int(got.ID) != int(arrow.ID) ||
		!nearly(got.Gravity, arrow.Gravity) || !nearly(got.RadiusM, arrow.RadiusM) ||
		got.LifetimeTicks != arrow.LifetimeTicks {
		t.Errorf("arrow projectile drift: go=%+v golden=%+v", got, arrow)
	}
	if r.ConsumableIDs[0] != int(AbilityIDPotionHealth) || r.ConsumableIDs[1] != int(AbilityIDPotionStamina) {
		t.Errorf("consumable ids = %v, want [4 5]", r.ConsumableIDs)
	}
}
