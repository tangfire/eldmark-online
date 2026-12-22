package game

import (
	_ "embed"
	"encoding/json"
	"math"
	"testing"
)

// M6-4 §D: the full DamageFormula.compute port against golden vectors of the
// original (godot-client/tools/dump_damage_vectors.gd ->
// testdata/damage_formula_vectors.json).

//go:embed testdata/damage_formula_vectors.json
var damageVectorsJSON []byte

type damageVector struct {
	Base                  int     `json:"base"`
	Charge                int     `json:"charge"`
	ChargeMin             int     `json:"charge_min"`
	ChargeMax             int     `json:"charge_max"`
	ChargeScale           float64 `json:"charge_scale"`
	Critical              bool    `json:"critical"`
	Blocked               bool    `json:"blocked"`
	BlockMitigation       float64 `json:"block_mitigation"`
	BlockStaminaPerDamage float64 `json:"block_stamina_per_damage"`
	DefenderStamina       int     `json:"defender_stamina"`
	Armor                 int     `json:"armor"`
	CritMultiplier        float64 `json:"crit_multiplier"`
	DamageScale           float64 `json:"damage_scale"`
	MitigationPenalty     float64 `json:"mitigation_penalty"`
	ArmorRef              int     `json:"armor_ref"`
	Resistance            int     `json:"resistance"`
	Damage                int     `json:"damage"`
	Absorbed              int     `json:"absorbed"`
	StaminaCost           int     `json:"stamina_cost"`
	ResultCritical        bool    `json:"result_critical"`
	GuardBreak            bool    `json:"guard_break"`
}

func TestDamageFormulaGoldenVectors(t *testing.T) {
	var doc struct {
		Vectors []damageVector `json:"vectors"`
	}
	if err := json.Unmarshal(damageVectorsJSON, &doc); err != nil {
		t.Fatalf("vectors: %v", err)
	}
	if len(doc.Vectors) < 20 {
		t.Fatalf("vectors = %d, want the full set", len(doc.Vectors))
	}
	for i, v := range doc.Vectors {
		got := ComputeDamageFull(DamageInput{
			BaseDamage: v.Base, ChargeTicks: v.Charge, ChargeMinTicks: v.ChargeMin,
			ChargeMaxTicks: v.ChargeMax, ChargeDamageScale: v.ChargeScale,
			Critical: v.Critical, Blocked: v.Blocked, BlockMitigation: v.BlockMitigation,
			BlockStaminaPerDamage: v.BlockStaminaPerDamage, DefenderStamina: v.DefenderStamina,
			Armor: v.Armor, CritMultiplier: v.CritMultiplier, DamageScale: v.DamageScale,
			MitigationPenalty: v.MitigationPenalty, ArmorRef: v.ArmorRef, Resistance: v.Resistance,
		})
		if got.Damage != v.Damage || got.Absorbed != v.Absorbed || got.StaminaCost != v.StaminaCost ||
			got.Critical != v.ResultCritical || got.GuardBreak != v.GuardBreak {
			t.Errorf("vector %d mismatch:\n input  %+v\n go     %+v\n golden %+v", i, v, got, v)
		}
	}
	// Helpers: armor scale / resistance factor / classes.
	if f := ArmorScale(393, 393); !nearly(f, 1.0) {
		t.Fatalf("reference armor scale = %v, want 1", f)
	}
	if f := ArmorScale(-50, 0); !nearly(f, 1.0) {
		t.Fatalf("negative armor must clamp to 0 (scale 1): %v", f)
	}
	if f := ResistanceFactor(-100); !nearly(f, 1.0) {
		t.Fatalf("negative resistance must clamp to 0: %v", f)
	}
	if f := ResistanceFactor(1500); !nearly(f, 0.0) {
		t.Fatalf("resistance >1000 must clamp to 1000: %v", f)
	}
	if !IsElementalDamage(3) || !IsElementalDamage(5) || IsElementalDamage(2) || IsElementalDamage(6) {
		t.Fatal("IsElementalDamage range wrong")
	}
	if ArmorClassOf(1, 500, 200) != 500 || ArmorClassOf(3, 500, 200) != 200 {
		t.Fatal("ArmorClassOf wrong")
	}
}

func TestBackstabCritArmorAndResistanceInHits(t *testing.T) {
	light := LightCombo[0] // 90 slash
	newPair := func() (*World, *Entity, *Entity) {
		w := NewWorld(DefaultArena())
		atk := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0) // faces -Z
		def := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
		def.MaxHealth, def.Health = 10_000, 10_000
		w.DrainEvents()
		return w, atk, def
	}
	apply := func(w *World, atk, def *Entity) (int, uint8, int) {
		def.Health = 10_000
		w.DrainEvents()
		w.applyHitAt(atk, def, light, 100, atk.Char.Pos, def.Char.Pos, def.Char.Yaw)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == 1 { // EventHit
				return int(ev.Amount), ev.HitFlags, def.Health
			}
		}
		t.Fatal("no HIT event")
		return 0, 0, 0
	}

	// Front hit (defender faces the attacker): 90, no crit.
	w, atk, def := newPair()
	if dmg, flags, hp := apply(w, atk, def); dmg != 90 || flags&HitFlagCritical != 0 || hp != 10_000-90 {
		t.Fatalf("front hit: dmg=%d flags=%d hp=%d, want 90 no crit", dmg, flags, hp)
	}
	// Back hit (attacker behind the defender): 90 * 1.5 = 135 + CRITICAL flag.
	def.Char.Yaw = 0 // faces -Z, attacker at +Z is behind
	if dmg, flags, hp := apply(w, atk, def); dmg != 135 || flags&HitFlagCritical == 0 || hp != 10_000-135 {
		t.Fatalf("back hit: dmg=%d flags=%d hp=%d, want 135 crit", dmg, flags, hp)
	}
	// Backstab angle boundary: the attacker is at +Z of the victim, so the
	// angle between the victim's forward (-sin yaw, -cos yaw) and the
	// attacker is acos(-cos yaw): yaw = 60 degrees gives exactly 120 (NOT a
	// backstab; is_backstab requires strictly more), just below 60 gives
	// more than 120 (backstab).
	edge := 60.0 * math.Pi / 180
	def.Char.Yaw = edge
	if dmg, flags, _ := apply(w, atk, def); dmg != 90 || flags&HitFlagCritical != 0 {
		t.Fatalf("boundary 120 deg: dmg=%d flags=%d, want 90 non-crit", dmg, flags)
	}
	def.Char.Yaw = edge - 0.01
	if dmg, flags, _ := apply(w, atk, def); dmg != 135 || flags&HitFlagCritical == 0 {
		t.Fatalf("just past 120 deg: dmg=%d flags=%d, want 135 crit", dmg, flags)
	}

	// A backstab against a raised shield: the attacker is outside the
	// frontal block cone, so the shield absorbs nothing and no block stamina
	// is spent; the 135 critical lands in full.
	w3 := NewWorld(DefaultArena())
	atk3 := w3.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	def3 := w3.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, 0, 0)
	def3.MaxHealth, def3.Health = 10_000, 10_000
	def3.Combat.Action, def3.Combat.ActionTick = ActionBlock, 50
	def3.Combat.Stamina = 1000
	w3.DrainEvents()
	w3.applyHitAt(atk3, def3, light, 100, atk3.Char.Pos, def3.Char.Pos, def3.Char.Yaw)
	for _, ev := range w3.DrainEvents() {
		if ev.Kind == 1 {
			if ev.Amount != 135 || ev.HitFlags != HitFlagCritical {
				t.Fatalf("backstab against shield event = %+v, want 135 CRITICAL only", ev)
			}
		}
	}
	if def3.Health != 10_000-135 || def3.Combat.Stamina != 1000 {
		t.Fatalf("backstab against shield: health=%d stamina=%d, want 9865 / 1000", def3.Health, def3.Combat.Stamina)
	}

	// Armor: victim with 500 physical armor (reference 393): 90 * 1393/1500 =
	// 83.58 -> 84. Elemental armor only affects elemental damage.
	w4, atk4, def4 := newPair()
	def4.Stats.PhysicalArmor = 500
	if dmg, _, _ := apply(w4, atk4, def4); dmg != 84 {
		t.Fatalf("armor 500: dmg=%d, want 84", dmg)
	}
	// Resistance: 300 permille slash resistance -> 90 * 0.7 = 63.
	w5, atk5, def5 := newPair()
	def5.Stats.Resistances[0] = 300
	if dmg, _, _ := apply(w5, atk5, def5); dmg != 63 {
		t.Fatalf("resistance 300: dmg=%d, want 63", dmg)
	}
	// Attribute damage scale: attacker scale 1.25 -> 90 * 1.25 = 112.5 -> 113.
	w6, atk6, def6 := newPair()
	atk6.Stats.DamageScale = 1.25
	if dmg, _, _ := apply(w6, atk6, def6); dmg != 113 {
		t.Fatalf("damage scale 1.25: dmg=%d, want 113", dmg)
	}
	// Crit + armor + resistance combined: 135 * 1393/1500 * 0.7 = 87.759 -> 88.
	w7, atk7, def7 := newPair()
	def7.Char.Yaw = 0
	def7.Stats.PhysicalArmor = 500
	def7.Stats.Resistances[0] = 300
	if dmg, flags, _ := apply(w7, atk7, def7); dmg != 88 || flags&HitFlagCritical == 0 {
		t.Fatalf("crit+armor+resistance: dmg=%d flags=%d, want 88 crit", dmg, flags)
	}
	// Elemental damage uses elemental armor: give a custom fire attack (type 3,
	// 100 base) against elemental armor 500 (ref 347): 100 * 1347/1500 = 89.8 -> 90.
	w8, atk8, def8 := newPair()
	def8.Stats.ElementalArmor = 500
	def8.Stats.PhysicalArmor = 900 // must be ignored for elemental
	fire := &AttackDef{ID: 99, Name: "fire_test", WindupTicks: 1, ActiveTicks: 1, RecoveryTicks: 1,
		BaseDamage: 100, DamageType: 3, Shape: light.Shape}
	atk8.Combat.Action, atk8.Combat.Attack, atk8.Combat.ActionTick = ActionLight, fire, 99
	w8.DrainEvents()
	w8.applyHitAt(atk8, def8, fire, 100, atk8.Char.Pos, def8.Char.Pos, def8.Char.Yaw)
	gotDmg := 0
	for _, ev := range w8.DrainEvents() {
		if ev.Kind == 1 {
			gotDmg = int(ev.Amount)
		}
	}
	if gotDmg != 90 {
		t.Fatalf("elemental armor: dmg=%d, want 90 (100*1347/1500)", gotDmg)
	}
}
