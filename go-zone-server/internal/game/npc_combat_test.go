package game

import (
	_ "embed"
	"encoding/json"
	"testing"
)

// M6-3C §B: the original Eldmark combat resources
// (data/combat/npc/*.tres, data/combat/sword_shield/*.tres,
// data/combat/combat_rules.tres, data/npcs/hollow|realm|bandits/*.tres) are
// parsed by tools/export_npc_combat.go into testdata/npc_combat_v1.json. This
// test compares the Go tables field by field with that golden file, so a
// change to either the original resource (regenerated golden) or the Go
// table (drift) fails. Fields where the Go slice deliberately keeps its
// existing balance (health, some perception/leash values) are asserted
// separately in TestNpcCombatSliceDeviations with the original figure
// recorded next to them.

//go:embed testdata/npc_combat_v1.json
var npcCombatGoldenJSON []byte

type goldenAttack struct {
	ID                     string  `json:"id"`
	Heavy                  bool    `json:"heavy"`
	WindupS                float64 `json:"windup_s"`
	ActiveS                float64 `json:"active_s"`
	RecoveryS              float64 `json:"recovery_s"`
	ComboWindowS           float64 `json:"combo_window_s"`
	CancelToDodgeFromS     float64 `json:"cancel_to_dodge_from_s"`
	StaminaCost            int     `json:"stamina_cost"`
	LungeSpeed             float64 `json:"lunge_speed"`
	TurnRate               float64 `json:"turn_rate"`
	MoveSpeedScale         float64 `json:"move_speed_scale"`
	Shape                  string  `json:"shape"`
	BaseDamage             int     `json:"base_damage"`
	DamageType             int     `json:"damage_type"`
	HyperArmor             bool    `json:"hyper_armor"`
	Unblockable            bool    `json:"unblockable"`
	StaggerS               float64 `json:"stagger_s"`
	KnockbackSpeed         float64 `json:"knockback_speed"`
	ChargeMinS             float64 `json:"charge_min_s"`
	ChargeMaxS             float64 `json:"charge_max_s"`
	ChargeDamageScale      float64 `json:"charge_damage_scale"`
	ChargeMoveScale        float64 `json:"charge_move_scale"`
	ChargeTurnRate         float64 `json:"charge_turn_rate"`
	WindupTicks            int     `json:"windup_ticks"`
	ActiveTicks            int     `json:"active_ticks"`
	RecoveryTicks          int     `json:"recovery_ticks"`
	ChargeMinTicks         int     `json:"charge_min_ticks"`
	ChargeMaxTicks         int     `json:"charge_max_ticks"`
	StaggerTicks           int     `json:"stagger_ticks"`
	TotalTicks             int     `json:"total_ticks"`
	CancelToDodgeFromTicks int     `json:"cancel_to_dodge_from_ticks"`
	ComboWindowTicks       int     `json:"combo_window_ticks"`
}

type goldenShape struct {
	RangeM    float64 `json:"range_m"`
	InnerM    float64 `json:"inner_m"`
	AngleDeg  float64 `json:"angle_deg"`
	HeightMin float64 `json:"height_min"`
	HeightMax float64 `json:"height_max"`
}

type goldenWeapon struct {
	ID                    string   `json:"id"`
	LightCombo            []string `json:"light_combo"`
	HeavyAttack           string   `json:"heavy_attack"`
	BlockAngleDeg         float64  `json:"block_angle_deg"`
	BlockMitigation       float64  `json:"block_mitigation"`
	BlockMoveScale        float64  `json:"block_move_scale"`
	BlockTurnRate         float64  `json:"block_turn_rate"`
	BlockStaminaPerDamage float64  `json:"block_stamina_per_damage"`
	CanBlock              bool     `json:"can_block"`
}

type goldenNPC struct {
	ID                          string  `json:"id"`
	MaxHealth                   int     `json:"max_health"`
	WeaponID                    string  `json:"weapon_id"`
	IsBoss                      bool    `json:"is_boss"`
	PatrolSpeedScale            float64 `json:"patrol_speed_scale"`
	ChaseSpeedScale             float64 `json:"chase_speed_scale"`
	PerceptionRadius            float64 `json:"perception_radius"`
	PerceptionConeDeg           float64 `json:"perception_cone_deg"`
	AwarenessRadius             float64 `json:"awareness_radius"`
	LoseRadius                  float64 `json:"lose_radius"`
	AlertRadius                 float64 `json:"alert_radius"`
	ReactionMinS                float64 `json:"reaction_min_s"`
	ReactionMaxS                float64 `json:"reaction_max_s"`
	LeashRadius                 float64 `json:"leash_radius"`
	HeavyChance                 float64 `json:"heavy_chance"`
	BlockChance                 float64 `json:"block_chance"`
	BlockMinS                   float64 `json:"block_min_s"`
	BlockMaxS                   float64 `json:"block_max_s"`
	AttackGapMinS               float64 `json:"attack_gap_min_s"`
	AttackGapMaxS               float64 `json:"attack_gap_max_s"`
	SpecialEvery                int     `json:"special_every"`
	CircleDistance              float64 `json:"circle_distance"`
	Shouts                      bool    `json:"shouts"`
	ReinforcementID             string  `json:"reinforcement_id"`
	ReinforcementCount          int     `json:"reinforcement_count"`
	ReinforcementHealthFraction float64 `json:"reinforcement_health_fraction"`
	GarrisonID                  string  `json:"garrison_id"`
	Family                      string  `json:"family"`
}

type goldenRules struct {
	StaminaMax             int     `json:"stamina_max"`
	StaminaRegenPerTick    int     `json:"stamina_regen_per_tick"`
	StaminaRegenDelayS     float64 `json:"stamina_regen_delay_s"`
	ExhaustedRegenPerTick  int     `json:"exhausted_regen_per_tick"`
	ExhaustedExitThreshold int     `json:"exhausted_exit_threshold"`
	HoldToHeavyTicks       int     `json:"hold_to_heavy_ticks"`
	InputBufferTicks       int     `json:"input_buffer_ticks"`
	ParryWindowTicks       int     `json:"parry_window_ticks"`
	ParryCooldownTicks     int     `json:"parry_cooldown_ticks"`
	ParryStaggerS          float64 `json:"parry_stagger_s"`
	GuardBreakStunS        float64 `json:"guard_break_stun_s"`
	BackstabAngleDeg       float64 `json:"backstab_angle_deg"`
	CritMultiplier         float64 `json:"crit_multiplier"`
}

type goldenFile struct {
	Format      string                  `json:"format"`
	Version     int                     `json:"version"`
	Rules       goldenRules             `json:"rules"`
	Shapes      map[string]goldenShape  `json:"shapes"`
	Attacks     map[string]goldenAttack `json:"attacks"`
	Weapons     map[string]goldenWeapon `json:"weapons"`
	NPCs        map[string]goldenNPC    `json:"npcs"`
	AttackOrder []string                `json:"attack_order"`
}

func loadNpcCombatGolden(t *testing.T) goldenFile {
	t.Helper()
	var g goldenFile
	if err := json.Unmarshal(npcCombatGoldenJSON, &g); err != nil {
		t.Fatalf("golden JSON: %v", err)
	}
	if g.Format != "eldmark-npc-combat" || g.Version != 1 {
		t.Fatalf("golden format/version = %q/%d", g.Format, g.Version)
	}
	return g
}

func nearly(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-6
}

func TestNpcCombatGoldenVectors(t *testing.T) {
	g := loadNpcCombatGolden(t)

	// Combat rules subset.
	r := g.Rules
	if CombatStaminaMax != r.StaminaMax || CombatStaminaRegenPerTick != r.StaminaRegenPerTick ||
		CombatStaminaRegenDelayTicks != ticksOf(r.StaminaRegenDelayS) ||
		CombatExhaustedRegenPerTick != r.ExhaustedRegenPerTick ||
		CombatExhaustedExitThreshold != r.ExhaustedExitThreshold ||
		CombatHoldToHeavyTicks != r.HoldToHeavyTicks || CombatInputBufferTicks != r.InputBufferTicks ||
		CombatParryWindowTicks != r.ParryWindowTicks || CombatParryCooldownTicks != r.ParryCooldownTicks ||
		CombatParryStaggerTicks != ticksOf(r.ParryStaggerS) ||
		CombatGuardBreakStunTicks != ticksOf(r.GuardBreakStunS) ||
		!nearly(CombatBackstabAngleDeg, r.BackstabAngleDeg) || !nearly(CombatCritMultiplier, r.CritMultiplier) {
		t.Fatalf("combat rules drift: go=%d/%d/%d/%d/%d/%d/%d/%d/%d/%d/%d/%.1f/%.1f golden=%+v",
			CombatStaminaMax, CombatStaminaRegenPerTick, CombatStaminaRegenDelayTicks,
			CombatExhaustedRegenPerTick, CombatExhaustedExitThreshold, CombatHoldToHeavyTicks,
			CombatInputBufferTicks, CombatParryWindowTicks, CombatParryCooldownTicks,
			CombatParryStaggerTicks, CombatGuardBreakStunTicks, CombatBackstabAngleDeg, CombatCritMultiplier, r)
	}

	// Shapes.
	shapeOf := map[string]HitShape{
		"npc_shape_guard":         npcShapeGuard,
		"npc_shape_hollow":        npcShapeHollow,
		"npc_shape_captain_sweep": npcShapeCaptainSweep,
		"npc_shape_captain_crush": npcShapeCaptainCrush,
		"sword_hit_shape":         swordLightShape,
	}
	if len(shapeOf) != len(g.Shapes) {
		t.Fatalf("shape count = %d, golden %d", len(shapeOf), len(g.Shapes))
	}
	for name, want := range g.Shapes {
		got, ok := shapeOf[name]
		if !ok {
			t.Errorf("shape %s missing in Go", name)
			continue
		}
		if !nearly(got.RangeM, want.RangeM) || !nearly(got.InnerM, want.InnerM) ||
			!nearly(got.AngleDeg, want.AngleDeg) || !nearly(got.HeightMin, want.HeightMin) ||
			!nearly(got.HeightMax, want.HeightMax) {
			t.Errorf("shape %s: go %+v golden %+v", name, got, want)
		}
	}

	// Attacks (including the catalog IDs: alphabetical order 1..n).
	if len(allAttacks) != len(g.Attacks) || len(g.AttackOrder) != len(g.Attacks) {
		t.Fatalf("attack count: go %d golden %d order %d", len(allAttacks), len(g.Attacks), len(g.AttackOrder))
	}
	catalog := map[string]uint16{}
	for i, name := range g.AttackOrder {
		catalog[name] = uint16(i + 1)
	}
	for name, want := range g.Attacks {
		got := allAttacks[name]
		if got == nil {
			t.Errorf("attack %s missing in Go", name)
			continue
		}
		if got.ID != catalog[name] {
			t.Errorf("attack %s catalog id = %d, want %d", name, got.ID, catalog[name])
		}
		if got.Name != want.ID || got.Heavy != want.Heavy ||
			got.WindupTicks != want.WindupTicks || got.WindupTicks != ticksOf(want.WindupS) ||
			got.ActiveTicks != want.ActiveTicks || got.ActiveTicks != ticksOf(want.ActiveS) ||
			got.RecoveryTicks != want.RecoveryTicks || got.RecoveryTicks != ticksOf(want.RecoveryS) ||
			got.TotalTicks() != want.TotalTicks ||
			got.ComboWindowTicks != want.ComboWindowTicks ||
			got.CancelToDodgeFromTicks != want.CancelToDodgeFromTicks ||
			got.StaminaCost != want.StaminaCost ||
			!nearly(got.LungeSpeed, want.LungeSpeed) || !nearly(got.TurnRate, want.TurnRate) ||
			!nearly(got.MoveSpeedScale, want.MoveSpeedScale) ||
			got.BaseDamage != want.BaseDamage || int(got.DamageType) != want.DamageType ||
			got.HyperArmor != want.HyperArmor || got.Unblockable != want.Unblockable ||
			got.StaggerTicks != want.StaggerTicks || got.StaggerTicks != ticksOf(want.StaggerS) ||
			!nearly(got.KnockbackSpeed, want.KnockbackSpeed) ||
			got.ChargeMinTicks != want.ChargeMinTicks || got.ChargeMaxTicks != want.ChargeMaxTicks ||
			!nearly(got.ChargeDamageScale, want.ChargeDamageScale) ||
			!nearly(got.ChargeMoveScale, want.ChargeMoveScale) || !nearly(got.ChargeTurnRate, want.ChargeTurnRate) {
			t.Errorf("attack %s drift:\n go     %+v\n golden %+v", name, *got, want)
		}
		wantShape, ok := shapeOf[want.Shape]
		if !ok {
			t.Errorf("attack %s references unknown golden shape %q", name, want.Shape)
		} else if got.Shape != wantShape {
			t.Errorf("attack %s shape = %+v, want %s %+v", name, got.Shape, want.Shape, wantShape)
		}
	}

	// Weapons.
	weaponsOf := map[string]*WeaponDef{
		"npc_guard": weaponNpcGuard, "npc_hollow": weaponNpcHollow,
		"npc_captain": weaponNpcCaptain, "sword_shield": swordShieldWeapon,
	}
	if len(weaponsOf) != len(g.Weapons) {
		t.Fatalf("weapon count = %d, golden %d", len(weaponsOf), len(g.Weapons))
	}
	for id, want := range g.Weapons {
		got := weaponsOf[id]
		if got == nil {
			t.Errorf("weapon %s missing in Go", id)
			continue
		}
		if got.ID != want.ID || len(got.LightCombo) != len(want.LightCombo) {
			t.Errorf("weapon %s id/light count drift", id)
			continue
		}
		for i, wantName := range want.LightCombo {
			if got.LightCombo[i].Name != wantName {
				t.Errorf("weapon %s light[%d] = %q, want %q", id, i, got.LightCombo[i].Name, wantName)
			}
		}
		heavyName := ""
		if got.Heavy != nil {
			heavyName = got.Heavy.Name
		}
		if heavyName != want.HeavyAttack {
			t.Errorf("weapon %s heavy = %q, want %q", id, heavyName, want.HeavyAttack)
		}
		if !nearly(got.BlockAngleDeg, want.BlockAngleDeg) || !nearly(got.BlockMitigation, want.BlockMitigation) ||
			!nearly(got.BlockMoveScale, want.BlockMoveScale) || !nearly(got.BlockTurnRate, want.BlockTurnRate) ||
			!nearly(got.BlockStaminaPerDamage, want.BlockStaminaPerDamage) || got.CanBlock != want.CanBlock {
			t.Errorf("weapon %s block drift: go %+v golden %+v", id, *got, want)
		}
	}
}

// TestNpcCombatSliceDeviations: the Go slice keeps its existing balance for
// the fields below (the original figure is recorded in the comment); a
// change to these values must be deliberate.
func TestNpcCombatSliceDeviations(t *testing.T) {
	g := loadNpcCombatGolden(t)
	defs := map[string]NpcDefinition{
		"bandit_swordsman": BanditSwordsman(),
		"hollow":           HollowGuard(),
		"ford_captain":     FordCaptain(),
		"realm_guard":      GarrisonGuard(),
		"realm_captain":    GarrisonCaptain(),
	}
	if len(defs) != len(g.NPCs) {
		t.Fatalf("npc definitions = %d, golden %d", len(defs), len(g.NPCs))
	}
	// original values of the deviating fields (data/npcs/*.tres)
	type deviation struct {
		health, perception, awareness, lose, leash float64
	}
	orig := map[string]deviation{
		"bandit_swordsman": {1000, 16, 4, 28, 32},
		"hollow":           {2500, 16, 4, 28, 32},
		"ford_captain":     {30000, 22, 6, 34, 36},
		"realm_guard":      {2500, 20, 5, 30, 30},
		"realm_captain":    {7500, 22, 6, 34, 36},
	}
	sliceOverrides := map[string]deviation{
		"bandit_swordsman": {1000, 16, 4, 28, 32}, // unchanged
		"hollow":           {300, 16, 4, 24, 12},  // slice balance (M6-3A/3B)
		"ford_captain":     {500, 18, 4, 26, 14},  // slice balance (M5/fortress)
		"realm_guard":      {300, 20, 5, 30, 30},  // shared slice Hollow health
		"realm_captain":    {500, 18, 4, 26, 14},  // shared slice captain figures
	}
	for id, want := range g.NPCs {
		d, ok := defs[id]
		if !ok {
			t.Errorf("npc %s missing in Go", id)
			continue
		}
		o := orig[id]
		if float64(want.MaxHealth) != o.health || !nearly(want.PerceptionRadius, o.perception) ||
			!nearly(want.AwarenessRadius, o.awareness) || !nearly(want.LoseRadius, o.lose) ||
			!nearly(want.LeashRadius, o.leash) {
			t.Errorf("golden %s changed vs the recorded original values (update the table)", id)
		}
		so := sliceOverrides[id]
		if d.MaxHealth != int(so.health) || !nearly(d.PerceptionRadius, so.perception) ||
			!nearly(d.AwarenessRadius, so.awareness) || !nearly(d.LoseRadius, so.lose) ||
			!nearly(d.LeashRadius, so.leash) {
			t.Errorf("npc %s slice overrides drifted: health=%d perception=%.1f awareness=%.1f lose=%.1f leash=%.1f",
				id, d.MaxHealth, d.PerceptionRadius, d.AwarenessRadius, d.LoseRadius, d.LeashRadius)
		}
		// Aligned fields: weapon, AI combat probabilities, cadences, boss
		// extras, garrison rotation and family.
		weaponID := ""
		if d.Weapon != nil {
			weaponID = d.Weapon.ID
		}
		if weaponID != want.WeaponID || d.WeaponID != want.WeaponID {
			t.Errorf("npc %s weapon = %q/%q, want %q", id, d.WeaponID, weaponID, want.WeaponID)
		}
		if d.HeavyChance != want.HeavyChance || d.BlockChance != want.BlockChance ||
			d.BlockTicksMin != ticksOf(want.BlockMinS) || d.BlockTicksMax != ticksOf(want.BlockMaxS) ||
			d.AttackGapMinTicks != ticksOf(want.AttackGapMinS) || d.AttackGapMaxTicks != ticksOf(want.AttackGapMaxS) ||
			d.SpecialEvery != want.SpecialEvery || !nearly(d.CircleDistance, want.CircleDistance) ||
			d.Shouts != want.Shouts || d.ReinforcementID != want.ReinforcementID ||
			d.ReinforcementCount != want.ReinforcementCount ||
			!nearly(d.ReinforcementHealthFraction, want.ReinforcementHealthFraction) ||
			d.GarrisonID != want.GarrisonID || d.IsBoss != want.IsBoss ||
			d.Family != want.Family ||
			!nearly(d.PatrolSpeedScale, want.PatrolSpeedScale) ||
			!nearly(d.ChaseSpeedScale, want.ChaseSpeedScale) ||
			d.ReactionMinTicks != ticksOf(want.ReactionMinS) || d.ReactionMaxTicks != ticksOf(want.ReactionMaxS) ||
			!nearly(d.PerceptionConeDeg, want.PerceptionConeDeg) || !nearly(d.AlertRadius, want.AlertRadius) {
			t.Errorf("npc %s combat fields drift: go %+v golden %+v", id, d, want)
		}
	}
	// The two captains: special_every 3, no heavy/block rolls, realm
	// captain has no reinforcement configuration.
	for _, d := range []NpcDefinition{FordCaptain(), GarrisonCaptain()} {
		if d.SpecialEvery != 3 || d.HeavyChance != 0 || d.BlockChance != 0 {
			t.Errorf("%s: special=%d heavy=%.2f block=%.2f, want 3/0/0", d.ID, d.SpecialEvery, d.HeavyChance, d.BlockChance)
		}
	}
	if fc := FordCaptain(); fc.ReinforcementID != "hollow" || fc.ReinforcementCount != 2 || fc.ReinforcementHealthFraction != 0.5 {
		t.Errorf("Ford Captain reinforcements = %q x%d @%.2f, want hollow x2 @0.5",
			fc.ReinforcementID, fc.ReinforcementCount, fc.ReinforcementHealthFraction)
	}
	if rc := GarrisonCaptain(); rc.ReinforcementID != "" || rc.ReinforcementCount != 0 {
		t.Errorf("Realm Captain must not call reinforcements: %q x%d", rc.ReinforcementID, rc.ReinforcementCount)
	}
}
