extends TestCase
## Weapon catalog v2 (CMB-43, docs/weapons.md sections 2, 3.1 and 5): subfolders per family, the new
## fields (roles, tags, band, attributes, ability pool, picks), the role bands as data, the shared
## standard dodge, and the fingerprint rule (only the new predicted fields change it, and only on the
## weapons that set them).


func after_each() -> void:
	CombatCatalog.reload()


func test_data_lives_in_subfolders_and_the_catalog_walks_them() -> void:
	var flat: PackedStringArray = DirAccess.get_files_at("res://data/combat")
	assert_eq(flat, PackedStringArray(["combat_rules.tres"]), "only the rules stay at the top")
	for folder: String in ["sword_shield", "bow", "npc", "shared", "templates", "balance"]:
		assert_true(DirAccess.dir_exists_absolute("res://data/combat/" + folder), "folder %s" % folder)
	var tables: CombatTables = CombatCatalog.tables()
	assert_eq(tables.errors, PackedStringArray(), "the catalog loads without errors")
	for weapon: StringName in [&"sword_shield", &"bow", &"npc_guard", &"npc_captain"]:
		assert_true(CombatCatalog.weapon_id(weapon) > 0, "%s is found by name" % weapon)


func test_every_weapon_shares_the_standard_dodge() -> void:
	var standard: DodgeDefinition = load("res://data/combat/shared/standard_dodge.tres") as DodgeDefinition
	assert_not_null(standard, "standard_dodge.tres exists")
	for path: String in ["sword_shield/sword_shield", "bow/bow", "npc/npc_guard", "npc/npc_captain",
			"npc/npc_guardian", "npc/npc_hollow"]:
		var weapon: WeaponDefinition = load("res://data/combat/%s.tres" % path) as WeaponDefinition
		assert_true(weapon.dodge == standard, "%s uses the standard dodge" % path)


func test_player_weapons_declare_roles_tags_band_and_attributes() -> void:
	var sword: WeaponTicks = CombatCatalog.weapon(CombatCatalog.weapon_id(&"sword_shield"))
	var bow: WeaponTicks = CombatCatalog.weapon(CombatCatalog.weapon_id(&"bow"))
	assert_eq(sword.balance_band, &"shield")
	assert_eq(bow.balance_band, &"ranged")
	assert_eq(sword.primary_attribute, WeaponDefinition.Attribute.STR)
	assert_eq(sword.secondary_attribute, WeaponDefinition.Attribute.DEX)
	assert_eq(bow.primary_attribute, WeaponDefinition.Attribute.DEX)
	assert_eq(bow.secondary_attribute, WeaponDefinition.Attribute.STR)
	var shield_tags: int = WeaponDefinition.Tag.MELEE | WeaponDefinition.Tag.SHIELD \
			| WeaponDefinition.Tag.ONE_HANDED
	assert_eq(sword.tags, shield_tags, "sword and shield: melee, one_handed, shield")
	assert_eq(bow.tags, WeaponDefinition.Tag.RANGED, "bow: ranged")
	assert_true(sword.roles & WeaponDefinition.Role.TANK != 0, "the shield tanks")
	assert_true(bow.roles & WeaponDefinition.Role.RANGED != 0, "the bow is ranged")
	assert_near(sword.block_magic_mitigation, 0.5, 0.0001, "the shield stops half of magic")
	assert_false(sword.uses_mana or bow.uses_mana, "neither uses mana")
	assert_eq(CombatCatalog.ability_pool(CombatCatalog.weapon_id(&"bow")).size(), 0, "no pool yet")


func test_bands_are_data_and_every_weapon_band_exists() -> void:
	var bands: WeaponBalanceBands = CombatCatalog.bands()
	assert_not_null(bands, "weapon_bands.tres loads")
	assert_eq(bands.bands.size(), 8, "the eight bands of weapons.md 3.1")
	var shield: WeaponBand = bands.band(&"shield")
	assert_near(shield.light_dps_min, 145.0, 0.001)
	assert_near(shield.light_dps_max, 160.0, 0.001)
	assert_near(shield.heavy_dps_max, 140.0, 0.001)
	assert_near(bands.band(&"magic").abilities_share_max, 0.6, 0.001)
	assert_null(bands.band(&"nope"), "an unknown band is null")
	assert_near(bands.control_budget_s, 2.5, 0.001)
	assert_near(bands.burst_cap_3s, 500.0, 0.001)
	assert_near(bands.healing_hps_cap, 117.0, 0.001)
	for weapon: WeaponTicks in CombatCatalog.tables().weapons:
		if weapon.balance_band != &"":
			assert_not_null(bands.band(weapon.balance_band), "%s: its band exists" % weapon.name)


func test_server_only_v2_fields_do_not_change_the_fingerprint() -> void:
	var base_hash: int = _hash_with(func(_w: WeaponDefinition) -> void: pass)
	var changers: Array[Callable] = [
		func(w: WeaponDefinition) -> void: w.roles = 0,
		func(w: WeaponDefinition) -> void: w.tags = 0,
		func(w: WeaponDefinition) -> void: w.balance_band = &"magic",
		func(w: WeaponDefinition) -> void: w.primary_attribute = WeaponDefinition.Attribute.INT,
		func(w: WeaponDefinition) -> void: w.secondary_weight = 0.4,
		func(w: WeaponDefinition) -> void: w.block_magic_mitigation = 0.1,
		func(w: WeaponDefinition) -> void: w.backstab_multiplier = 1.8,
	]
	for changer: Callable in changers:
		assert_eq(_hash_with(changer), base_hash, "a server-only field leaves the fingerprint alone")


func test_predicted_v2_fields_change_the_fingerprint() -> void:
	var base_hash: int = _hash_with(func(_w: WeaponDefinition) -> void: pass)
	assert_true(_hash_with(func(w: WeaponDefinition) -> void: w.uses_mana = true) != base_hash,
			"uses_mana is predicted")
	var with_pool: int = _hash_with(func(w: WeaponDefinition) -> void:
		w.ability_pool = w.abilities.duplicate())
	assert_true(with_pool != base_hash, "the ability pool is predicted")
	var with_picks: int = _hash_with(func(w: WeaponDefinition) -> void:
		w.ability_pool = w.abilities.duplicate()
		w.default_picks = PackedInt32Array([2, 1, 0]))
	assert_true(with_picks != with_pool, "the default picks are predicted")


func test_v2_validation_errors() -> void:
	var errors: PackedStringArray = _errors_with(func(w: WeaponDefinition) -> void:
		w.primary_attribute = WeaponDefinition.Attribute.CON)
	assert_true(_has(errors, "atributo"), "CON is never a weapon attribute")
	errors = _errors_with(func(w: WeaponDefinition) -> void: w.secondary_weight = 1.5)
	assert_true(_has(errors, "secondary_weight"))
	errors = _errors_with(func(w: WeaponDefinition) -> void: w.backstab_multiplier = 0.5)
	assert_true(_has(errors, "backstab_multiplier"))
	errors = _errors_with(func(w: WeaponDefinition) -> void: w.default_picks = PackedInt32Array([0, 1, 2]))
	assert_true(_has(errors, "fuera de la reserva"), "picks must point inside the pool")
	errors = _errors_with(func(w: WeaponDefinition) -> void: w.default_picks = PackedInt32Array([0]))
	assert_true(_has(errors, "default_picks debe tener"), "three picks or none")
	errors = _errors_with(func(w: WeaponDefinition) -> void:
		var pool: Array[AbilityDefinition] = []
		for i: int in 16:
			pool.append(w.abilities[0])
		w.ability_pool = pool)
	assert_true(_has(errors, "reserva de habilidades"), "at most 15 in the pool")
	errors = _errors_with(func(w: WeaponDefinition) -> void: w.balance_band = &"nope", true)
	assert_true(_has(errors, "banda"), "a band missing from the table is an error")


func test_the_weapon_sheet_lists_the_shipped_weapons() -> void:
	var sheet: String = WeaponSheet.build()
	assert_true(sheet.contains("sword_shield"), "sword and shield is in the sheet")
	assert_true(sheet.contains("| bow "), "the bow is in the sheet")
	assert_true(sheet.contains("shield"), "its band")
	assert_true(sheet.contains("Light combo"), "the DPS table")
	assert_eq(sheet, WeaponSheet.build(), "the sheet is deterministic")
	assert_true(sheet.contains("## Status effects"), "the status effects table")
	assert_true(sheet.contains("| vulnerable | vulnerable | 5.0 s | strongest | 1 | 10 % |"), "a CMB-46 row")
	assert_true(sheet.contains("| unstoppable | unstoppable | 4.0 s | refresh | 1 | - |"), "an effect with no magnitude")


# --- Validator V1-V12 (CMB-44) --------------------------------------------------------------

func test_the_shipped_weapons_pass_the_validator() -> void:
	var by_weapon: Dictionary = WeaponValidator.validate_all()
	assert_true(by_weapon.has(&"sword_shield") and by_weapon.has(&"bow"), "both weapons are validated")
	assert_false(by_weapon.has(&"npc_guard"), "NPC weapons are not balanced by band")
	assert_eq(WeaponValidator.all_errors(), PackedStringArray(), "the sword and the bow pass every rule")
	assert_true(WeaponValidator.report().contains("OK"), "the report says so")


func test_the_validator_computes_the_reference_figures() -> void:
	var tables: CombatTables = CombatCatalog.tables()
	var sword: Dictionary = WeaponValidator.metrics(_weapon(tables, &"sword_shield"), tables)
	assert_near(sword["light_dps"], 156.3, 0.05, "the sword combo is the reference 156.3 DPS")
	assert_near(sword["heavy_dps"], 135.0, 0.05)
	# Bash 60 / 12 s + rush 50 / 16 s; the wall does no damage.
	assert_near(sword["abilities_dps"], 60.0 / 12.0 + 50.0 / 16.0, 0.001)
	assert_true(sword["abilities_share"] < 0.25, "abilities under 25 % of the light")
	# Bash stuns 0.8 s on a 12 s cooldown: two uses in 20 s.
	assert_near(sword["control_s"], 1.6, 0.05, "control in 20 s")
	assert_true(sword["burst_3s"] <= 500.0 and sword["burst_3s"] > 400.0, "burst of the lights alone")
	assert_eq(sword["healing_hps"], 0.0)
	var bow: Dictionary = WeaponValidator.metrics(_weapon(tables, &"bow"), tables)
	assert_near(bow["light_dps"], 97.3, 0.05)
	assert_true(bow["heavy_dps"] <= 135.0)


func test_seeded_violations_fail_the_rule_they_break() -> void:
	# Each case mutates a fresh catalog and expects its own rule among the errors, and only a sword that did
	# not break it passes.
	var cases: Array[Dictionary] = [
		{"rule": "V4", "what": "a light combo above the shield band", "mutate":
			func(t: CombatTables) -> void: t.attack(_weapon(t, &"sword_shield").light_ids[0]).base_damage = 400},
		{"rule": "V4", "what": "a light combo below the band", "mutate":
			func(t: CombatTables) -> void: t.attack(_weapon(t, &"sword_shield").light_ids[0]).base_damage = 10},
		{"rule": "V4", "what": "a heavy above the band", "mutate":
			func(t: CombatTables) -> void: t.attack(_weapon(t, &"bow").heavy_id).base_damage = 400},
		{"rule": "V4", "what": "an unknown band", "mutate":
			func(t: CombatTables) -> void: _weapon(t, &"bow").balance_band = &"nope"},
		{"rule": "V3", "what": "a cooldown of 3 s", "mutate":
			func(t: CombatTables) -> void: t.ability(_weapon(t, &"bow").ability_ids[0]).cooldown_ticks = 180},
		{"rule": "V5", "what": "abilities that add more than 25 % of the light", "mutate":
			func(t: CombatTables) -> void: t.ability(_weapon(t, &"sword_shield").ability_ids[0]).hit.base_damage = 900},
		{"rule": "V6", "what": "a stun of 4 s", "mutate":
			func(t: CombatTables) -> void: t.ability(_weapon(t, &"sword_shield").ability_ids[0]).hit.stun_ticks = 240},
		{"rule": "V7", "what": "a burst above 500", "mutate":
			func(t: CombatTables) -> void: t.ability(_weapon(t, &"sword_shield").ability_ids[0]).hit.base_damage = 900},
		{"rule": "V8", "what": "healing above 117 HPS", "mutate":
			func(t: CombatTables) -> void: t.ability(_weapon(t, &"sword_shield").ability_ids[2]).self_heal = 5000},
		{"rule": "V9", "what": "a reach of 9 m", "mutate":
			func(t: CombatTables) -> void: t.ability(_weapon(t, &"sword_shield").ability_ids[0]).hit.shape.range_m = 9.0},
		{"rule": "V9", "what": "a hit of 200 with no warning", "mutate":
			func(t: CombatTables) -> void:
				var bash: AbilityTicks = t.ability(_weapon(t, &"sword_shield").ability_ids[0])
				bash.hit.base_damage = 200
				bash.cast_ticks = 5},
		{"rule": "V2", "what": "uses_mana with no mana costs", "mutate":
			func(t: CombatTables) -> void: _weapon(t, &"bow").uses_mana = true},
		{"rule": "V1", "what": "no heavy attack", "mutate":
			func(t: CombatTables) -> void: _weapon(t, &"bow").heavy_id = 0},
		{"rule": "V1", "what": "five lights", "mutate":
			func(t: CombatTables) -> void:
				var sword: WeaponTicks = _weapon(t, &"sword_shield")
				sword.light_ids = PackedInt32Array([sword.light_ids[0], sword.light_ids[0], sword.light_ids[0],
						sword.light_ids[0], sword.light_ids[0]])},
		{"rule": "V1", "what": "a pool of two", "mutate":
			func(t: CombatTables) -> void:
				var bow: WeaponTicks = _weapon(t, &"bow")
				bow.ability_pool_ids = PackedInt32Array([bow.ability_ids[0], bow.ability_ids[1]])
				bow.default_picks = PackedInt32Array([0, 1, 0])},
		{"rule": "V1", "what": "a pick outside the pool", "mutate":
			func(t: CombatTables) -> void:
				var bow: WeaponTicks = _weapon(t, &"bow")
				bow.ability_pool_ids = PackedInt32Array([1, 2, 3, 4, 5])
				bow.default_picks = PackedInt32Array([0, 1, 9])},
	]
	for entry: Dictionary in cases:
		var tables: CombatTables = CombatCatalog.build_from_directory("res://data/combat")
		(entry["mutate"] as Callable).call(tables)
		var errors: PackedStringArray = WeaponValidator.all_errors(tables)
		var found: bool = false
		for error: String in errors:
			if error.contains(": %s:" % entry["rule"]):
				found = true
		assert_true(found, "%s fails %s (errors: %s)" % [entry["what"], entry["rule"], errors])


func test_a_weapon_that_is_fine_after_a_harmless_change_still_passes() -> void:
	var tables: CombatTables = CombatCatalog.build_from_directory("res://data/combat")
	# 80 -> a few more points on the bash stay inside every budget.
	tables.ability(_weapon(tables, &"sword_shield").ability_ids[0]).hit.base_damage = 70
	assert_eq(WeaponValidator.all_errors(tables), PackedStringArray())


func test_a_pool_of_five_with_three_picks_passes_the_structure_rules() -> void:
	var tables: CombatTables = CombatCatalog.build_from_directory("res://data/combat")
	var bow: WeaponTicks = _weapon(tables, &"bow")
	# The three slot abilities plus two more of the catalog stand in for the pool until CMB-45 writes the real one.
	bow.ability_pool_ids = PackedInt32Array([bow.ability_ids[0], bow.ability_ids[1], bow.ability_ids[2],
			_weapon(tables, &"sword_shield").ability_ids[0], _weapon(tables, &"sword_shield").ability_ids[1]])
	bow.default_picks = PackedInt32Array([0, 1, 2])
	var by_weapon: Dictionary = WeaponValidator.validate_all(tables)
	var structure := PackedStringArray()
	for error: String in by_weapon[&"bow"]:
		if error.begins_with("V1:"):
			structure.append(error)
	assert_eq(structure, PackedStringArray(), "pool and picks are well formed")
	# Two weapons may not share a pool ability.
	var sword: WeaponTicks = _weapon(tables, &"sword_shield")
	sword.ability_pool_ids = PackedInt32Array(bow.ability_pool_ids)
	sword.default_picks = PackedInt32Array([0, 1, 2])
	var shared: bool = false
	for error: String in WeaponValidator.all_errors(tables):
		if error.contains("is in the pool of"):
			shared = true
	assert_true(shared, "an ability in two pools is reported")


func test_the_pending_rules_name_the_package_that_brings_their_data() -> void:
	for rule: String in WeaponValidator.PENDING:
		assert_false(String(WeaponValidator.PENDING[rule]).is_empty(), rule)
	assert_true(WeaponValidator.PENDING.has("V12"))


# --- Helpers --------------------------------------------------------------------------------

func _weapon(tables: CombatTables, weapon_name: StringName) -> WeaponTicks:
	return tables.weapon(tables.weapon_ids[weapon_name])


# Builds a catalog around a copy of the sword weapon after [param mutate] touches it.
func _tables_with(mutate: Callable, with_bands: bool = false) -> CombatTables:
	var weapon: WeaponDefinition = (load("res://data/combat/sword_shield/sword_shield.tres") \
			as WeaponDefinition).duplicate() as WeaponDefinition
	mutate.call(weapon)
	var resources: Array[Resource] = [load("res://data/combat/combat_rules.tres"), weapon]
	if with_bands:
		resources.append(load("res://data/combat/balance/weapon_bands.tres"))
	return CombatCatalog.build_from_resources(resources)


func _hash_with(mutate: Callable) -> int:
	return _tables_with(mutate).prediction_hash


func _errors_with(mutate: Callable, with_bands: bool = false) -> PackedStringArray:
	return _tables_with(mutate, with_bands).errors


func _has(errors: PackedStringArray, fragment: String) -> bool:
	for message: String in errors:
		if message.contains(fragment):
			return true
	return false
