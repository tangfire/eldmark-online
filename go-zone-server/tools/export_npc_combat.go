//go:build ignore

// export_npc_combat parses the ORIGINAL Eldmark resources (WeaponDefinition,
// AttackDefinition, HitShape, NpcDefinition) from a checkout of the upstream
// repository and writes the golden vector file consumed by
// TestNpcCombatGoldenVectors (M6-3C §B). Re-run after an upstream data change:
//
//	go run ./tools/export_npc_combat.go --orig ../../../eldmark-original \
//	    --out internal/game/testdata/npc_combat_v1.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	reExt    = regexp.MustCompile(`\[ext_resource type="[^"]*" path="res://([^"]+)" id="([^"]+)"\]`)
	reExtRes = regexp.MustCompile(`ExtResource\("([^"]+)"\)`)
)

func parseTres(path string) (fields map[string]string, exts map[string]string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	fields, exts = map[string]string{}, map[string]string{}
	inRes := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		if m := reExt.FindStringSubmatch(line); m != nil {
			exts[m[2]] = m[1]
			continue
		}
		if strings.HasPrefix(line, "[") {
			inRes = line == "[resource]"
			continue
		}
		if !inRes {
			continue
		}
		eq := strings.Index(line, "=")
		if eq < 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		fields[k] = v
	}
	return fields, exts, nil
}

func strVal(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "&")
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

func floatVal(v string, def float64) float64 {
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return def
	}
	return f
}

func intVal(v string, def int) int {
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func boolVal(v string, def bool) bool {
	switch strings.TrimSpace(v) {
	case "true":
		return true
	case "false":
		return false
	}
	return def
}

func extPath(exts map[string]string, ref string) string {
	m := reExtRes.FindStringSubmatch(ref)
	if m == nil {
		return ""
	}
	return exts[m[1]]
}

type shapeJSON struct {
	RangeM    float64 `json:"range_m"`
	InnerM    float64 `json:"inner_m"`
	AngleDeg  float64 `json:"angle_deg"`
	HeightMin float64 `json:"height_min"`
	HeightMax float64 `json:"height_max"`
}

type attackJSON struct {
	ID                 string  `json:"id"`
	Heavy              bool    `json:"heavy"`
	WindupS            float64 `json:"windup_s"`
	ActiveS            float64 `json:"active_s"`
	RecoveryS          float64 `json:"recovery_s"`
	ComboWindowS       float64 `json:"combo_window_s"`
	CancelToDodgeFromS float64 `json:"cancel_to_dodge_from_s"`
	StaminaCost        int     `json:"stamina_cost"`
	LungeSpeed         float64 `json:"lunge_speed"`
	TurnRate           float64 `json:"turn_rate"`
	MoveSpeedScale     float64 `json:"move_speed_scale"`
	Shape              string  `json:"shape"`
	BaseDamage         int     `json:"base_damage"`
	DamageType         int     `json:"damage_type"`
	HyperArmor         bool    `json:"hyper_armor"`
	Unblockable        bool    `json:"unblockable"`
	StaggerS           float64 `json:"stagger_s"`
	KnockbackSpeed     float64 `json:"knockback_speed"`
	ChargeMinS         float64 `json:"charge_min_s"`
	ChargeMaxS         float64 `json:"charge_max_s"`
	ChargeDamageScale  float64 `json:"charge_damage_scale"`
	ChargeMoveScale    float64 `json:"charge_move_scale"`
	ChargeTurnRate     float64 `json:"charge_turn_rate"`
	WindupTicks        int     `json:"windup_ticks"`
	ActiveTicks        int     `json:"active_ticks"`
	RecoveryTicks      int     `json:"recovery_ticks"`
	ChargeMinTicks     int     `json:"charge_min_ticks"`
	ChargeMaxTicks     int     `json:"charge_max_ticks"`
	StaggerTicks       int     `json:"stagger_ticks"`
	TotalTicks         int     `json:"total_ticks"`
	CancelToDodgeTicks int     `json:"cancel_to_dodge_from_ticks"`
	ComboWindowTicks   int     `json:"combo_window_ticks"`
}

type weaponJSON struct {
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

type npcJSON struct {
	ID                          string  `json:"id"`
	DisplayName                 string  `json:"display_name"`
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
	XPReward                    int     `json:"xp_reward"`
	GoldReward                  int     `json:"gold_reward"`
	Family                      string  `json:"family"`
	Rank                        int     `json:"rank"`
	ScalesWithLevel             bool    `json:"scales_with_level"`
}

type rulesJSON struct {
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
	ArmorReference         int     `json:"armor_reference"`
}

type outJSON struct {
	Format      string                `json:"format"`
	Version     int                   `json:"version"`
	Source      string                `json:"source"`
	Rules       rulesJSON             `json:"rules"`
	Shapes      map[string]shapeJSON  `json:"shapes"`
	Attacks     map[string]attackJSON `json:"attacks"`
	Weapons     map[string]weaponJSON `json:"weapons"`
	NPCs        map[string]npcJSON    `json:"npcs"`
	AttackOrder []string              `json:"attack_order"`
}

func main() {
	orig := flag.String("orig", "../../../eldmark-original", "path to the original Eldmark checkout")
	out := flag.String("out", "internal/game/testdata/npc_combat_v1.json", "golden output path")
	flag.Parse()

	res := &outJSON{
		Format: "eldmark-npc-combat", Version: 1,
		Source: "eldmark-original scripts/shared/ai/npc_definition.gd, scripts/shared/combat/{attack,weapon}_definition.gd, data/combat/npc/*.tres, data/combat/sword_shield/*.tres, data/npcs/{hollow,realm,bandits}/*.tres",
		Shapes: map[string]shapeJSON{}, Attacks: map[string]attackJSON{},
		Weapons: map[string]weaponJSON{}, NPCs: map[string]npcJSON{},
	}
	readRules := func() {
		f, _, err := parseTres(filepath.Join(*orig, "data/combat/combat_rules.tres"))
		if err != nil {
			panic(err)
		}
		res.Rules = rulesJSON{
			StaminaMax:             intVal(f["stamina_max"], 1000),
			StaminaRegenPerTick:    intVal(f["stamina_regen_per_tick"], 3),
			StaminaRegenDelayS:     floatVal(f["stamina_regen_delay_s"], 0.6),
			ExhaustedRegenPerTick:  intVal(f["exhausted_regen_per_tick"], 1),
			ExhaustedExitThreshold: intVal(f["exhausted_exit_threshold"], 300),
			HoldToHeavyTicks:       intVal(f["hold_to_heavy_ticks"], 8),
			InputBufferTicks:       intVal(f["input_buffer_ticks"], 8),
			ParryWindowTicks:       intVal(f["parry_window_ticks"], 6),
			ParryCooldownTicks:     intVal(f["parry_cooldown_ticks"], 30),
			ParryStaggerS:          floatVal(f["parry_stagger_s"], 0.6),
			GuardBreakStunS:        floatVal(f["guard_break_stun_s"], 1.0),
			BackstabAngleDeg:       floatVal(f["backstab_angle_deg"], 120),
			CritMultiplier:         floatVal(f["crit_multiplier"], 1.5),
			ArmorReference:         intVal(f["armor_reference"], 393),
		}
	}
	readRules()

	ticks := func(s float64) int { return int(s*60 + 0.5) } // roundi(s * 60)

	readAttack := func(rel string) attackJSON {
		f, exts, err := parseTres(filepath.Join(*orig, rel))
		if err != nil {
			panic(err)
		}
		a := attackJSON{
			ID:                 strVal(f["id"]),
			Heavy:              boolVal(f["heavy"], false),
			WindupS:            floatVal(f["windup_s"], 0.2),
			ActiveS:            floatVal(f["active_s"], 0.1),
			RecoveryS:          floatVal(f["recovery_s"], 0.3),
			ComboWindowS:       floatVal(f["combo_window_s"], 0.0),
			CancelToDodgeFromS: floatVal(f["cancel_to_dodge_from_s"], 0.4),
			StaminaCost:        intVal(f["stamina_cost"], 0),
			LungeSpeed:         floatVal(f["lunge_speed"], 0.0),
			TurnRate:           floatVal(f["turn_rate"], 6.0),
			MoveSpeedScale:     floatVal(f["move_speed_scale"], 0.3),
			BaseDamage:         intVal(f["base_damage"], 0),
			DamageType:         intVal(f["damage_type"], 0),
			HyperArmor:         boolVal(f["hyper_armor"], false),
			Unblockable:        boolVal(f["unblockable"], false),
			StaggerS:           floatVal(f["stagger_s"], 0.0),
			KnockbackSpeed:     floatVal(f["knockback_speed"], 0.0),
			ChargeMinS:         floatVal(f["charge_min_s"], 0.0),
			ChargeMaxS:         floatVal(f["charge_max_s"], 0.0),
			ChargeDamageScale:  floatVal(f["charge_damage_scale"], 1.0),
			ChargeMoveScale:    floatVal(f["charge_move_scale"], 0.4),
			ChargeTurnRate:     floatVal(f["charge_turn_rate"], 4.0),
		}
		if a.WindupS == 0 {
			a.WindupS = 0.2
		}
		a.WindupTicks = ticks(a.WindupS)
		a.ActiveTicks = ticks(a.ActiveS)
		a.RecoveryTicks = ticks(a.RecoveryS)
		a.ChargeMinTicks = ticks(a.ChargeMinS)
		a.ChargeMaxTicks = ticks(a.ChargeMaxS)
		a.StaggerTicks = ticks(a.StaggerS)
		a.TotalTicks = a.WindupTicks + a.ActiveTicks + a.RecoveryTicks
		a.CancelToDodgeTicks = ticks(a.CancelToDodgeFromS)
		a.ComboWindowTicks = ticks(a.ComboWindowS)
		if ref := f["shape"]; ref != "" {
			if p := extPath(exts, ref); p != "" {
				a.Shape = strings.TrimSuffix(filepath.Base(p), ".tres")
				sf, _, err := parseTres(filepath.Join(*orig, p))
				if err != nil {
					panic(err)
				}
				res.Shapes[a.Shape] = shapeJSON{
					RangeM:    floatVal(sf["range_m"], 2.6),
					InnerM:    floatVal(sf["inner_m"], 0.0),
					AngleDeg:  floatVal(sf["angle_deg"], 100.0),
					HeightMin: floatVal(sf["height_min"], 0.2),
					HeightMax: floatVal(sf["height_max"], 2.0),
				}
			}
		}
		res.Attacks[a.ID] = a
		return a
	}

	readWeapon := func(rel string) weaponJSON {
		f, exts, err := parseTres(filepath.Join(*orig, rel))
		if err != nil {
			panic(err)
		}
		w := weaponJSON{
			ID:                    strVal(f["id"]),
			BlockAngleDeg:         floatVal(f["block_angle_deg"], 120.0),
			BlockMitigation:       floatVal(f["block_mitigation"], 1.0),
			BlockMoveScale:        floatVal(f["block_move_scale"], 0.5),
			BlockTurnRate:         floatVal(f["block_turn_rate"], 8.0),
			BlockStaminaPerDamage: floatVal(f["block_stamina_per_damage"], 1.0),
			CanBlock:              boolVal(f["can_block"], true),
		}
		for _, m := range reExtRes.FindAllStringSubmatch(f["light_combo"], -1) {
			// The Array[ExtResource("2_attack")] type parameter is also an
			// ExtResource: only the resource list entries (.tres) are attacks.
			if p := exts[m[1]]; strings.HasSuffix(p, ".tres") {
				a := readAttack(p)
				w.LightCombo = append(w.LightCombo, a.ID)
			}
		}
		if ref := f["heavy_attack"]; ref != "" {
			if p := extPath(exts, ref); p != "" {
				a := readAttack(p)
				w.HeavyAttack = a.ID
			}
		}
		res.Weapons[w.ID] = w
		return w
	}

	readWeapon("data/combat/npc/npc_guard.tres")
	readWeapon("data/combat/npc/npc_hollow.tres")
	readWeapon("data/combat/npc/npc_captain.tres")
	readWeapon("data/combat/sword_shield/sword_shield.tres")

	readNPC := func(rel string) {
		f, _, err := parseTres(filepath.Join(*orig, rel))
		if err != nil {
			panic(err)
		}
		vec := func(key string, da, db float64) (float64, float64) {
			v := f[key]
			if v == "" {
				return da, db
			}
			i := strings.Index(v, "(")
			j := strings.LastIndex(v, ")")
			if i < 0 || j < i {
				return da, db
			}
			parts := strings.Split(v[i+1:j], ",")
			if len(parts) != 2 {
				return da, db
			}
			return floatVal(parts[0], da), floatVal(parts[1], db)
		}
		rmin, rmax := vec("reaction_s", 0.3, 0.7)
		bmin, bmax := vec("block_s", 0.6, 1.1)
		gmin, gmax := vec("attack_gap_s", 0.5, 1.2)
		n := npcJSON{
			ID:                          strVal(f["id"]),
			DisplayName:                 strVal(f["display_name"]),
			MaxHealth:                   intVal(f["max_health"], 1000),
			WeaponID:                    strVal(f["weapon_id"]),
			IsBoss:                      boolVal(f["is_boss"], false),
			PatrolSpeedScale:            floatVal(f["patrol_speed_scale"], 0.45),
			ChaseSpeedScale:             floatVal(f["chase_speed_scale"], 0.85),
			PerceptionRadius:            floatVal(f["perception_radius"], 16.0),
			PerceptionConeDeg:           floatVal(f["perception_cone_deg"], 140.0),
			AwarenessRadius:             floatVal(f["awareness_radius"], 4.0),
			LoseRadius:                  floatVal(f["lose_radius"], 28.0),
			AlertRadius:                 floatVal(f["alert_radius"], 25.0),
			ReactionMinS:                rmin,
			ReactionMaxS:                rmax,
			LeashRadius:                 floatVal(f["leash_radius"], 32.0),
			HeavyChance:                 floatVal(f["heavy_chance"], 0.2),
			BlockChance:                 floatVal(f["block_chance"], 0.12),
			BlockMinS:                   bmin,
			BlockMaxS:                   bmax,
			AttackGapMinS:               gmin,
			AttackGapMaxS:               gmax,
			SpecialEvery:                intVal(f["special_every"], 0),
			CircleDistance:              floatVal(f["circle_distance"], 3.5),
			Shouts:                      boolVal(f["shouts"], false),
			ReinforcementID:             strVal(f["reinforcement_id"]),
			ReinforcementCount:          intVal(f["reinforcement_count"], 0),
			ReinforcementHealthFraction: floatVal(f["reinforcement_health_fraction"], 0.5),
			GarrisonID:                  strVal(f["garrison_id"]),
			XPReward:                    intVal(f["xp_reward"], 0),
			GoldReward:                  intVal(f["gold_reward"], 0),
			Family:                      strVal(f["family"]),
			Rank:                        intVal(f["rank"], 1),
			ScalesWithLevel:             boolVal(f["scales_with_level"], true),
		}
		res.NPCs[n.ID] = n
	}
	for _, rel := range []string{
		"data/npcs/bandits/bandit_swordsman.tres",
		"data/npcs/hollow/hollow.tres",
		"data/npcs/hollow/ford_captain.tres",
		"data/npcs/realm/realm_guard.tres",
		"data/npcs/realm/realm_captain.tres",
	} {
		readNPC(rel)
	}
	for id := range res.Attacks {
		res.AttackOrder = append(res.AttackOrder, id)
	}
	sort.Strings(res.AttackOrder)
	raw, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		panic(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(*out, raw, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("wrote %s: %d attacks, %d weapons, %d shapes, %d npcs\n",
		*out, len(res.Attacks), len(res.Weapons), len(res.Shapes), len(res.NPCs))
}
