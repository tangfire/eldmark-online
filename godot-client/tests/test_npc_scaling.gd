extends TestCase
## Tests of the NPC data model v2 and its level scaling (MUN-49; docs/npcs.md sections 1 and 3, docs/advancement.md
## section 11): the [NpcScalingRules] table, the [NpcStats] formulas, the Hondal T1 sheets in the recursive catalog and
## that the five NPCs of Vado Gris keep their literal figures.

const T1_IDS: Array[StringName] = [
	&"wolf", &"wolf_alpha", &"old_fang", &"boar", &"fencebreaker", &"deer", &"bandit_swordsman", &"bandit_archer",
	&"bandit_brute", &"bandit_healer", &"bandit_lieutenant", &"gunnar_halfhand", &"bandit_chief", &"hollow_wanderer",
	&"hollow_soldier", &"hollow_archer", &"hollow_ashcaller", &"hollow_standard", &"hollow_ruin_captain",
	&"forsworn_zealot", &"forsworn_emberbinder", &"forsworn_warden", &"eldhald_guardian", &"hjalmar_forsworn",
]

var _rig: NpcRig = null


func after_each() -> void:
	if _rig != null:
		await _rig.stop()
	_rig = null


func _variant(rank: NpcDefinition.Rank, factor: float = 1.0) -> NpcDefinition:
	var definition := NpcDefinition.new()
	definition.id = &"probe"
	definition.rank = rank
	definition.health_factor = factor
	return definition


func test_the_shipped_scaling_table_is_sound() -> void:
	var rules: NpcScalingRules = NpcScalingRules.default_rules()
	assert_eq(rules.validate(), PackedStringArray(), "60 monotonic values and positive multipliers")
	assert_eq(rules.offense.size(), 60)
	assert_eq(rules.defense.size(), 60)


func test_the_table_matches_the_anchors_of_the_design() -> void:
	var rules: NpcScalingRules = NpcScalingRules.default_rules()
	var normal: NpcDefinition = _variant(NpcDefinition.Rank.NORMAL)
	var expected: Dictionary = {1: 302, 5: 345, 10: 402, 20: 522, 30: 653, 45: 867, 60: 1103}
	for level: int in expected:
		assert_eq(NpcStats.max_health(normal, level), expected[level], "a normal of level %d" % level)
	assert_near(rules.defense_at(1), 0.51, 1e-5)
	assert_near(rules.defense_at(10), 0.58, 1e-5)
	assert_near(rules.defense_at(60), 1.01, 1e-5)
	assert_eq(rules.base_xp_at(1), 36)
	assert_eq(rules.base_xp_at(10), 68)
	assert_eq(rules.base_xp_at(30), 140)
	assert_eq(rules.base_xp_at(60), 248)


func test_health_follows_rank_and_variant_factor() -> void:
	var multipliers: Array[float] = [0.4, 1.0, 2.0, 6.0, 10.0, 25.0, 45.0]
	for rank: int in multipliers.size():
		var definition: NpcDefinition = _variant(rank as NpcDefinition.Rank)
		assert_eq(NpcStats.max_health(definition, 10, true), roundi(1000.0 * multipliers[rank]),
				"rank %d at the reference" % rank)
	assert_eq(NpcStats.max_health(_variant(NpcDefinition.Rank.NORMAL, 0.8), 10), roundi(1000.0 * 0.402 * 0.8))
	assert_eq(NpcStats.max_health(_variant(NpcDefinition.Rank.WORLD_BOSS), 60), NpcStats.MAX_WIRE_HEALTH,
			"a world boss is clamped to what the snapshot carries")


func test_normalized_zones_use_the_reference() -> void:
	var normal: NpcDefinition = _variant(NpcDefinition.Rank.NORMAL)
	assert_eq(NpcStats.max_health(normal, 1, true), 1000, "O = 1 whatever the level")
	assert_eq(NpcStats.max_health(normal, 60, true), 1000)
	assert_near(NpcStats.output_scale(normal, 1, true), 1.0, 1e-9, "D = 1 too")
	assert_near(NpcStats.output_scale(normal, 1), 0.51, 1e-5, "outside, D(1) times a normal's 1.0")
	assert_near(NpcStats.output_scale(_variant(NpcDefinition.Rank.ELITE), 10), 0.58 * 1.5, 1e-5)


func test_a_non_scaling_definition_keeps_its_literal_figures() -> void:
	var fixed: NpcDefinition = _variant(NpcDefinition.Rank.BOSS)
	fixed.scales_with_level = false
	fixed.max_health = 2500
	fixed.xp_reward = 40
	assert_eq(NpcStats.max_health(fixed, 1), 2500)
	assert_eq(NpcStats.max_health(fixed, 60), 2500)
	assert_near(NpcStats.output_scale(fixed, 60), 1.0, 1e-9)
	assert_eq(NpcStats.xp_reward(fixed, 60), 40)


func test_level_difference_modifier() -> void:
	for difference: int in [-2, -1, 0, 1, 2]:
		assert_near(NpcStats.diff_mod(difference), 0.0, 1e-9, "inside +-2 there is none (%d)" % difference)
	assert_near(NpcStats.diff_mod(3), 0.04, 1e-9)
	assert_near(NpcStats.diff_mod(4), 0.08, 1e-9)
	assert_near(NpcStats.diff_mod(-3), -0.04, 1e-9)
	assert_near(NpcStats.diff_mod(12), 0.40, 1e-9, "capped at 40 %")
	assert_near(NpcStats.diff_mod(30), 0.40, 1e-9)
	assert_near(NpcStats.diff_mod(-30), -0.40, 1e-9)


func test_xp_by_rank_and_level() -> void:
	assert_eq(NpcStats.xp_reward(_variant(NpcDefinition.Rank.NORMAL), 1), 36)
	assert_eq(NpcStats.xp_reward(_variant(NpcDefinition.Rank.NORMAL), 60), 248)
	assert_eq(NpcStats.xp_reward(_variant(NpcDefinition.Rank.ELITE), 10), 6 * 68)
	var minion: NpcDefinition = _variant(NpcDefinition.Rank.MINION)
	assert_eq(NpcStats.xp_reward(minion, 10), 17, "a quarter of a normal")


## Gold of a kill (docs/items.md section 8.2): G(L) = max(1, round(0.5 + 0.035 · L^1.3)), times the rank and the
## variant's factor; a definition that does not scale keeps its literal reward.
func test_gold_by_rank_level_and_variant() -> void:
	var curve: Dictionary = {1: 1, 10: 1, 15: 2, 20: 2, 30: 3, 40: 5, 50: 6, 60: 8}
	for level: int in curve:
		assert_eq(NpcStats.base_gold(level), curve[level], "G(%d)" % level)
	assert_eq(NpcStats.base_gold(0), 1, "below the range: level 1")
	assert_eq(NpcStats.base_gold(120), 8, "above the range: level 60")
	assert_eq(NpcStats.gold_reward(_variant(NpcDefinition.Rank.NORMAL), 30), 3, "a normal at 30")
	assert_eq(NpcStats.gold_reward(_variant(NpcDefinition.Rank.ELITE), 30), 9, "an elite: 3 x G(L)")
	assert_eq(NpcStats.gold_reward(_variant(NpcDefinition.Rank.NAMED), 30), 30, "a named one: 10 x G(L)")
	assert_eq(NpcStats.gold_reward(_variant(NpcDefinition.Rank.BOSS), 30), 75, "a boss: 25 x G(L)")
	var half: NpcDefinition = _variant(NpcDefinition.Rank.NORMAL)
	half.gold_factor = 0.5
	assert_eq(NpcStats.gold_reward(half, 40), 3, "the variant's factor: round(5 x 0.5)")
	var none: NpcDefinition = _variant(NpcDefinition.Rank.NORMAL)
	none.gold_factor = 0.0
	assert_eq(NpcStats.gold_reward(none, 40), 0, "a variant that pays nothing")
	var fixed: NpcDefinition = _variant(NpcDefinition.Rank.BOSS)
	fixed.scales_with_level = false
	fixed.gold_reward = 50
	assert_eq(NpcStats.gold_reward(fixed, 1), 50, "one that does not scale keeps its literal gold")
	# The wolf of Hondal: normal rank, factor 0.5 and levels 1-6, so 1 gold per kill.
	assert_eq(NpcStats.gold_reward(NpcCatalog.get_definition(&"wolf"), 3), 1, "a wolf")


func test_the_spawn_level_stays_inside_the_range() -> void:
	var wolf: NpcDefinition = NpcCatalog.get_definition(&"wolf")
	assert_eq(NpcStats.level_for(wolf, 0), wolf.level_min, "no camp: the bottom of the range")
	assert_eq(NpcStats.level_for(wolf, 3), 3)
	assert_eq(NpcStats.level_for(wolf, 40), wolf.level_max, "clamped to the top")
	var offset: NpcDefinition = wolf.duplicate() as NpcDefinition
	offset.level_offset = 1
	assert_eq(NpcStats.level_for(offset, 3), 4, "the camp level plus the offset")


func test_the_time_to_kill_is_the_same_at_every_level() -> void:
	var normal: NpcDefinition = _variant(NpcDefinition.Rank.NORMAL)
	var first: float = NpcStats.ttk_s(normal, 1)
	for level: int in [5, 10, 20, 30, 45, 60]:
		assert_near(NpcStats.ttk_s(normal, level), first, 0.1, "level %d" % level)
	assert_true(first >= 8.0 and first <= 12.0, "a normal dies in 8-12 s (%.1f)" % first)


func test_the_hondal_t1_sheets_exist_in_their_family_folders() -> void:
	assert_eq(NpcCatalog.get_errors(), PackedStringArray())
	for id: StringName in T1_IDS:
		var definition: NpcDefinition = NpcCatalog.get_definition(id)
		if not assert_not_null(definition, "%s exists" % id):
			continue
		assert_true(definition.scales_with_level, "%s scales with its level" % id)
		assert_true(NpcCatalog.path_of(id).contains("/%s/" % definition.family), "%s lives in its family folder" % id)
		assert_true(definition.level_min >= 1 and definition.level_max <= 10, "%s is a T1 variant" % id)
		assert_false(definition.visual_id == &"", "%s names its provisional visual" % id)


func test_t1_times_to_kill_are_inside_the_envelope() -> void:
	for id: StringName in T1_IDS:
		var definition: NpcDefinition = NpcCatalog.get_definition(id)
		var ttk: float = NpcStats.ttk_s(definition, definition.level_min)
		match definition.rank:
			NpcDefinition.Rank.NORMAL:
				assert_true(ttk >= 5.6 and ttk <= 15.6, "%s: a normal dies in 8-12 s +-30 %% (%.1f)" % [id, ttk])
			NpcDefinition.Rank.STRONG:
				assert_true(ttk >= 12.6 and ttk <= 31.2, "%s: a strong in 18-24 s +-30 %% (%.1f)" % [id, ttk])
			NpcDefinition.Rank.MINION:
				assert_true(ttk <= 8.0, "%s: a minion falls fast (%.1f)" % [id, ttk])
			_:
				assert_true(ttk > 20.0, "%s: elites, named and bosses are fought in a group (%.1f)" % [id, ttk])


func test_t1_sheets_carry_the_documented_figures() -> void:
	var wolf: NpcDefinition = NpcCatalog.get_definition(&"wolf")
	assert_eq(wolf.rank, NpcDefinition.Rank.NORMAL)
	assert_eq(wolf.archetype, NpcDefinition.Archetype.PACK)
	assert_eq(NpcStats.max_health(wolf, 5), roundi(1000.0 * 0.345 * 0.8), "0.8 of a normal")
	assert_eq(wolf.group_size, Vector2i(3, 4))
	assert_near(wolf.respawn_base_s, 90.0, 1e-9)
	assert_near(wolf.respawn_min_s, 30.0, 1e-9)
	assert_near(wolf.resistances.get(&"fire", 0.0), 0.2, 1e-9, "beasts suffer fire")
	var alpha: NpcDefinition = NpcCatalog.get_definition(&"wolf_alpha")
	assert_near(float(NpcStats.max_health(alpha, 10, true)), 2200.0, 1.0, "2.2 times 1000 at the reference")
	var boar: NpcDefinition = NpcCatalog.get_definition(&"boar")
	assert_eq(boar.archetype, NpcDefinition.Archetype.CHARGER)
	assert_eq(boar.aggression, NpcDefinition.Aggression.DEFENSIVE)
	assert_eq(NpcStats.max_health(boar, 10, true), 1200)
	var deer: NpcDefinition = NpcCatalog.get_definition(&"deer")
	assert_eq(deer.rank, NpcDefinition.Rank.MINION)
	assert_eq(deer.aggression, NpcDefinition.Aggression.PASSIVE)
	assert_near(float(NpcStats.max_health(deer, 10, true)), 500.0, 1.0)
	var hollow_soldier: NpcDefinition = NpcCatalog.get_definition(&"hollow_soldier")
	assert_near(float(NpcStats.max_health(hollow_soldier, 10, true)), 2500.0, 1.0, "the current Hollow's figure")
	assert_near(hollow_soldier.resistances.get(&"piercing", 0.0), -0.25, 1e-9, "the Hollow resist piercing")
	assert_near(hollow_soldier.resistances.get(&"blunt", 0.0), 0.2, 1e-9, "and suffer blunt")
	var gunnar: NpcDefinition = NpcCatalog.get_definition(&"gunnar_halfhand")
	assert_eq(gunnar.rank, NpcDefinition.Rank.NAMED)
	assert_eq(NpcStats.max_health(gunnar, 10, true), 10000)
	for boss_id: StringName in [&"bandit_chief", &"hollow_ruin_captain", &"hjalmar_forsworn"]:
		var boss: NpcDefinition = NpcCatalog.get_definition(boss_id)
		assert_true(boss.is_boss, "%s has a boss bar" % boss_id)
		assert_eq(boss.rank, NpcDefinition.Rank.BOSS)
		assert_true(boss.special_every > 0, "%s throws its marked blow" % boss_id)
		assert_not_null(NpcCatalog.get_definition(boss.reinforcement_id), "%s calls existing reinforcements" % boss_id)
	assert_near(float(NpcStats.max_health(NpcCatalog.get_definition(&"bandit_chief"), 10, true)), 25000.0, 1.0)
	assert_near(float(NpcStats.max_health(NpcCatalog.get_definition(&"hollow_ruin_captain"), 10, true)), 20000.0, 1.0)


func test_vado_gris_definitions_are_unchanged_by_the_migration() -> void:
	var literal: Dictionary = {&"hollow": 2500, &"ford_captain": 30000, &"gate_guardian": 2500,
			&"realm_captain": 7500, &"realm_guard": 2500}
	for id: StringName in literal:
		var definition: NpcDefinition = NpcCatalog.get_definition(id)
		assert_false(definition.scales_with_level, "%s keeps literal figures" % id)
		assert_eq(definition.max_health, literal[id], "%s: its health" % id)
		assert_eq(NpcStats.max_health(definition, 1), literal[id], "%s: at any level" % id)
		assert_eq(NpcStats.max_health(definition, 60, true), literal[id], "%s: in a normalized zone" % id)
		assert_near(NpcStats.output_scale(definition, 60), 1.0, 1e-9, "%s: damage unscaled" % id)
	assert_eq(NpcCatalog.get_definition(&"ford_captain").xp_reward, 400)
	assert_eq(NpcCatalog.get_definition(&"hollow").xp_reward, 40)
	assert_eq(NpcCatalog.get_definition(&"hollow").garrison_id, &"realm_guard")


func test_the_catalog_finds_definitions_in_subfolders_with_unique_ids() -> void:
	var errors := PackedStringArray()
	var paths: Dictionary[StringName, String] = NpcCatalog.collect_paths(NpcCatalog.DATA_DIR, errors)
	assert_eq(errors, PackedStringArray(), "no id repeats in the tree")
	assert_eq(paths.size(), NpcCatalog.count())
	assert_eq(paths[&"ford_captain"], "res://data/npcs/hollow/ford_captain.tres")
	assert_eq(NpcCatalog.path_of(&"wolf"), "res://data/npcs/wolves/wolf.tres")
	assert_eq(NpcCatalog.path_of(&"missing"), "")


func test_a_scaling_variant_spawns_with_the_health_of_its_level() -> void:
	_rig = NpcRig.new()
	await _rig.start_flat(tree, func(world: Node3D) -> void:
		NpcRig.add_spawner(world, "Lobo", &"wolf", Vector3(0.0, 0.05, 0.0)))
	assert_true(await _rig.advance_until_populated(), "the wolf appears")
	var wolf: Array[int] = _rig.alive_of(&"wolf")
	if assert_eq(wolf.size(), 1):
		var definition: NpcDefinition = NpcCatalog.get_definition(&"wolf")
		var expected: int = NpcStats.max_health(definition, definition.level_min)
		assert_eq(_rig.combatant(wolf[0]).max_health, expected, "scaled by O of the bottom of its range")
		assert_true(expected != definition.max_health, "and not the literal figure")
