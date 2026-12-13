class_name NpcScalingRules
extends Resource
## Level scaling tables of the NPCs (docs/npcs.md section 1, docs/advancement.md section 11; MUN-49), in
## [code]data/ai/npc_scaling.tres[/code]. Written by [code]tools/ai/build_npc_scaling.gd[/code].
## [br][br]
## [member offense] is O(L) and [member defense] is D(L): the offense and the effective health of a player "at their
## level" relative to the reference character (level 60, 1000 health). The 60 values are interpolated from the anchors
## of advancement.md section 11 until the progression lane generates [code]data/progression/pve_scale.tres[/code]
## from the leveling sheet; then this file only reads it. Index = level - 1. Shared: server, tools and tests read it.

## Levels covered.
const LEVEL_CAP: int = 60
## Number of ranks ([enum NpcDefinition.Rank]).
const RANK_COUNT: int = 8
## Path of the shipped table.
const DEFAULT_PATH: String = "res://data/ai/npc_scaling.tres"

## Health of the reference character: the unit of NPC health at O = 1.
@export var reference_health: int = 1000
## DPS of the combat bots against the reference character (docs/npcs.md 1.2): the TTK report uses it.
@export var reference_dps: float = 93.0
## O(L), 60 values.
@export var offense: PackedFloat32Array = PackedFloat32Array()
## D(L), 60 values.
@export var defense: PackedFloat32Array = PackedFloat32Array()
## XP of a normal NPC at each level, 60 values (0.006 of the leveling pace).
@export var base_xp: PackedInt32Array = PackedInt32Array()
## Per rank: health, damage, XP and gold multipliers (8 values each, in [enum NpcDefinition.Rank] order).
@export var rank_health: PackedFloat32Array = PackedFloat32Array()
@export var rank_damage: PackedFloat32Array = PackedFloat32Array()
@export var rank_xp: PackedFloat32Array = PackedFloat32Array()
@export var rank_gold: PackedFloat32Array = PackedFloat32Array()

static var _default: NpcScalingRules = null


## The shipped table, loaded once.
static func default_rules() -> NpcScalingRules:
	if _default == null:
		_default = ResourceLoader.load(DEFAULT_PATH) as NpcScalingRules
		if _default == null:
			push_error("[Eldmark] Missing NPC scaling table %s" % DEFAULT_PATH)
			_default = NpcScalingRules.new()
	return _default


## O(L) for [param level] (clamped to 1..60); 1.0 if the table is empty.
func offense_at(level: int) -> float:
	return _at(offense, level)


## D(L) for [param level] (clamped to 1..60); 1.0 if the table is empty.
func defense_at(level: int) -> float:
	return _at(defense, level)


## XP of a normal NPC of [param level] (clamped to 1..60).
func base_xp_at(level: int) -> int:
	if base_xp.is_empty():
		return 0
	return base_xp[clampi(level, 1, mini(LEVEL_CAP, base_xp.size())) - 1]


## Problems of the table (empty if it is sound): lengths, monotonic curves and positive multipliers.
func validate() -> PackedStringArray:
	var errors := PackedStringArray()
	for pair: Array in [["offense", offense], ["defense", defense]]:
		var values: PackedFloat32Array = pair[1]
		if values.size() != LEVEL_CAP:
			errors.append("%s has %d values, not %d" % [pair[0], values.size(), LEVEL_CAP])
			continue
		for index: int in values.size():
			if values[index] <= 0.0:
				errors.append("%s[%d] is not positive" % [pair[0], index + 1])
			if index > 0 and values[index] < values[index - 1]:
				errors.append("%s is not monotonic at level %d" % [pair[0], index + 1])
	if base_xp.size() != LEVEL_CAP:
		errors.append("base_xp has %d values, not %d" % [base_xp.size(), LEVEL_CAP])
	for index: int in range(1, base_xp.size()):
		if base_xp[index] < base_xp[index - 1]:
			errors.append("base_xp is not monotonic at level %d" % (index + 1))
	for pair: Array in [["rank_health", rank_health], ["rank_damage", rank_damage], ["rank_xp", rank_xp],
			["rank_gold", rank_gold]]:
		var values: PackedFloat32Array = pair[1]
		if values.size() != RANK_COUNT:
			errors.append("%s has %d values, not %d" % [pair[0], values.size(), RANK_COUNT])
			continue
		for index: int in values.size():
			if values[index] <= 0.0:
				errors.append("%s[%d] is not positive" % [pair[0], index])
	if reference_health <= 0 or reference_dps <= 0.0:
		errors.append("the reference health and DPS must be positive")
	return errors


func _at(values: PackedFloat32Array, level: int) -> float:
	if values.is_empty():
		return 1.0
	return values[clampi(level, 1, mini(LEVEL_CAP, values.size())) - 1]
