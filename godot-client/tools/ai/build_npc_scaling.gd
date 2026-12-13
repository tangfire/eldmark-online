extends SceneTree
## Writes [code]data/ai/npc_scaling.tres[/code] (MUN-49): the 60 values of O(L), D(L) and the base XP interpolated
## linearly between the anchors of docs/advancement.md section 11 and docs/npcs.md section 1.3, plus the rank tables.
## Replaced by a read of [code]data/progression/pve_scale.tres[/code] when the progression lane generates it.
## Run: [code]godot --headless --path . -s res://tools/ai/build_npc_scaling.gd[/code].

# O(L) anchors: the health of a normal NPC of the table over 1000 (302, 345, 402, 522, 653, 867, 1103).
const OFFENSE_ANCHORS: Dictionary = {1: 0.302, 5: 0.345, 10: 0.402, 20: 0.522, 30: 0.653, 45: 0.867, 60: 1.103}
const DEFENSE_ANCHORS: Dictionary = {1: 0.51, 5: 0.54, 10: 0.58, 20: 0.66, 30: 0.74, 45: 0.87, 60: 1.01}
const XP_ANCHORS: Dictionary = {1: 36.0, 10: 68.0, 30: 140.0, 60: 248.0}
const OUTPUT_PATH: String = "res://data/ai/npc_scaling.tres"


func _init() -> void:
	var rules := NpcScalingRules.new()
	rules.offense = _series(OFFENSE_ANCHORS)
	rules.defense = _series(DEFENSE_ANCHORS)
	var xp := PackedInt32Array()
	for value: float in _series(XP_ANCHORS):
		xp.append(roundi(value))
	rules.base_xp = xp
	rules.rank_health = PackedFloat32Array([0.4, 1.0, 2.0, 6.0, 10.0, 25.0, 45.0, 120.0])
	rules.rank_damage = PackedFloat32Array([0.6, 1.0, 1.2, 1.5, 1.6, 1.8, 2.0, 2.2])
	rules.rank_xp = PackedFloat32Array([0.25, 1.0, 2.0, 6.0, 12.0, 25.0, 40.0, 60.0])
	rules.rank_gold = PackedFloat32Array([0.25, 1.0, 2.0, 3.0, 10.0, 25.0, 40.0, 60.0])
	var errors: PackedStringArray = rules.validate()
	if not errors.is_empty():
		push_error("Invalid table: %s" % ", ".join(errors))
		quit(1)
		return
	var status: Error = ResourceSaver.save(rules, OUTPUT_PATH)
	print("Wrote %s (%s)" % [OUTPUT_PATH, error_string(status)])
	quit(0 if status == OK else 1)


func _series(anchors: Dictionary) -> PackedFloat32Array:
	var levels: Array = anchors.keys()
	levels.sort()
	var values := PackedFloat32Array()
	for level: int in range(1, 61):
		var low: int = levels[0]
		var high: int = levels[levels.size() - 1]
		for index: int in range(levels.size() - 1):
			if level >= levels[index] and level <= levels[index + 1]:
				low = levels[index]
				high = levels[index + 1]
				break
		var t: float = 0.0 if high == low else float(level - low) / float(high - low)
		values.append(snappedf(lerpf(float(anchors[low]), float(anchors[high]), t), 0.0001))
	return values
