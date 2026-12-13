extends TestCase
## Tests for [StatBlock] (docs/advancement.md §4, PRG-01): the reference character, the health by level, the
## normalization and the normalized zones.


func test_reference_for_both_weapons() -> void:
	for weapon: StringName in [&"squire", &"marksman"]:
		var block: StatBlock = StatBlock.reference_for(weapon)
		assert_eq(block.max_health(), 1000, "%s: health 1000" % weapon)
		assert_eq(block.damage_factor_milli(), 1000, "%s: factor 1.0" % weapon)
		assert_eq(block.damage_factor(), 1.0, "%s: factor is exactly 1.0" % weapon)
		assert_eq(block.physical_taken_milli(), 1000, "%s: physical mitigation of the reference" % weapon)
		assert_eq(block.elemental_taken_milli(), 1000, "%s: elemental mitigation of the reference" % weapon)
		var total: int = 0
		for v: int in block.attributes:
			total += v
		assert_eq(total, 143, "%s: 143 attribute points" % weapon)
	assert_eq(StatBlock.reference_for(&"marksman").primary, StatBlock.DEX, "the bow is DEX first")


func test_stamina_matches_the_combat_rules() -> void:
	var rules: CombatRules = load("res://data/combat/combat_rules.tres") as CombatRules
	assert_eq(StatBlock.reference_for(&"squire").max_stamina(), rules.stamina_max, "stamina 1000 as today")


func test_the_armor_reference_comes_from_the_combat_rules() -> void:
	# The sheet has no reference armor of its own: it takes the one of the CombatRules, which is also the one
	# the damage formula uses, so retuning the rules cannot leave the sheet disagreeing with it.
	var rules: CombatRules = CombatCatalog.rules()
	var reference: StatBlock = StatBlock.reference_for(&"squire")
	assert_eq(reference.armor, rules.armor_reference, "the reference wears the rules' physical armor")
	assert_eq(reference.armor_elemental, rules.armor_reference_elemental, "and its elemental armor")
	assert_eq(reference.physical_taken_milli(), 1000, "so it takes the raw figure")
	assert_eq(reference.elemental_taken_milli(), 1000, "elemental too")
	var bare := StatBlock.new()
	bare.armor = rules.armor_reference / 2
	assert_true(bare.physical_taken_milli() > 1000, "half the reference armor takes more than the raw figure")
	assert_eq(StatBlock.new().physical_taken_milli(),
			(2 * (1000 + rules.armor_reference) * 1000 + 1000) / (2 * 1000),
			"without equipment the multiplier is (1000 + reference) / 1000")


func test_base_health_table() -> void:
	var expected: Dictionary[int, int] = {1: 600, 10: 646, 20: 697, 25: 722, 30: 748, 40: 799, 50: 850, 60: 901}
	for lvl: int in expected:
		assert_eq(StatBlock.base_health(lvl), expected[lvl], "base health at level %d" % lvl)
	assert_eq(StatBlock.base_health(0), 600, "below 1 clamps")
	assert_eq(StatBlock.base_health(99), 901, "above 60 clamps")


func test_level_one_character() -> void:
	var block := StatBlock.new()
	assert_eq(block.max_health(), 615, "615 at level 1 with CON 5")
	assert_eq(block.damage_factor_milli(), 763, "factor 0.763 at 5/5")
	block.attributes[StatBlock.STR] = 123
	block.attributes[StatBlock.DEX] = 5
	assert_eq(block.damage_factor_milli(), 1113, "everything in the primary: 1.113")
	block.equipment_health = 50
	assert_eq(block.max_health(), 665, "equipment health adds")


func test_mitigation_relative_to_the_reference() -> void:
	var block: StatBlock = StatBlock.reference_for(&"squire")
	block.armor = 183
	assert_eq(block.physical_taken_milli(), 1178, "light takes x1.18 (1393/1183)")
	block.armor = 612
	assert_eq(block.physical_taken_milli(), 864, "heavy takes x0.86")
	block.armor = 0
	assert_eq(block.physical_taken_milli(), 1393, "no armor")


## The weapon decides the attributes (PRG-17): those of its WeaponDefinition, or the table of the phase 5 templates.
func test_the_weapon_decides_the_attributes() -> void:
	assert_eq(StatBlock.weapon_attributes(&"sword_shield"), Vector2i(StatBlock.STR, StatBlock.DEX),
			"sword and shield: STR/DEX")
	assert_eq(StatBlock.weapon_attributes(&"bow"), Vector2i(StatBlock.DEX, StatBlock.STR), "bow: DEX/STR")
	assert_eq(StatBlock.weapon_attributes(&"squire"), Vector2i(StatBlock.STR, StatBlock.DEX), "the squire template")
	assert_eq(StatBlock.weapon_attributes(&"marksman"), Vector2i(StatBlock.DEX, StatBlock.STR),
			"the marksman template")
	assert_eq(StatBlock.weapon_attributes(&"unknown"), Vector2i(StatBlock.STR, StatBlock.DEX),
			"an unknown one: the default")
	assert_near(StatBlock.weapon_secondary_weight(&"sword_shield"), 0.5, 0.0001, "weight 0.5")
	assert_near(StatBlock.reference_for(&"bow").secondary_weight, 0.5, 0.0001, "the reference carries it")


## The distribution of the spent points changes damage and health through the sheet (the criterion of PRG-17).
func test_the_distribution_changes_damage_and_health() -> void:
	var block: StatBlock = StatBlock.reference_for(&"sword_shield")
	block.set_spent(PackedInt32Array([118, 0, 0, 0, 0]))
	assert_eq(block.spent(), PackedInt32Array([118, 0, 0, 0, 0]), "the points spent")
	assert_eq(block.damage_factor_milli(), 1113, "everything in the primary: 1.113")
	assert_eq(block.max_health(), 901 + 3 * 5, "and CON at its base")
	block.set_spent(PackedInt32Array([0, 0, 0, 0, 118]))
	assert_eq(block.damage_factor_milli(), 763, "everything in CON: the factor of 5/5")
	assert_eq(block.max_health(), 901 + 3 * 123, "and the health of 123 CON")
	block.set_spent(PackedInt32Array([70, 20, 0, 0, 28]))
	assert_eq(block.damage_factor_milli(), 1000, "the reference split: factor 1.0")
	assert_eq(block.max_health(), 1000, "and health 1000")
	assert_true(AttributeRules.is_valid(block.spent(), 60), "which is a split the server accepts")


## No complete split gains more than 6 % over the reference build (the criterion of PRG-17, docs/advancement.md §5):
## the damage × health product of every split of the 118 points of level 60, with each weapon of the catalog. Only
## the weapon's two attributes and CON move the product, so the sweep covers those three (a point elsewhere only
## lowers it).
func test_no_complete_split_gains_more_than_6_percent_over_the_reference() -> void:
	var points: int = AttributeRules.points_at(StatBlock.REFERENCE_LEVEL)
	for weapon: StringName in [&"sword_shield", &"bow"]:
		var reference: StatBlock = StatBlock.reference_for(weapon)
		var base: float = float(reference.damage_factor_milli()) * float(reference.max_health())
		var block := StatBlock.new()
		block.level = StatBlock.REFERENCE_LEVEL
		block.primary = reference.primary
		block.secondary = reference.secondary
		block.secondary_weight = reference.secondary_weight
		var best: float = 0.0
		var best_split := PackedInt32Array()
		for primary: int in points + 1:
			for secondary: int in points - primary + 1:
				for constitution: int in points - primary - secondary + 1:
					var spent := PackedInt32Array([0, 0, 0, 0, 0])
					spent[reference.primary] = primary
					spent[reference.secondary] = secondary
					spent[StatBlock.CON] = constitution
					block.set_spent(spent)
					var product: float = float(block.damage_factor_milli()) * float(block.max_health())
					if product > best:
						best = product
						best_split = spent
		assert_true(best >= base, "%s: the best split (%s) is not worse than the reference" % [weapon, best_split])
		assert_true(best <= base * 1.06, "%s: the best split %s (%.1f) is at most 6 %% above the reference (%.1f)" % [
				weapon, best_split, best, base])


func test_normalized_zone_uses_level_60_and_143_points() -> void:
	var block := StatBlock.new()
	block.level = 10
	block.attributes = PackedInt32Array([60, 20, 5, 5, 28])
	block.normalized = true
	assert_eq(block.effective_level(), 60, "effective level 60")
	var attrs: PackedInt32Array = block.effective_attributes()
	var total: int = 0
	for v: int in attrs:
		total += v
	assert_eq(total, 143, "rescaled to 143")
	assert_eq(attrs, block.effective_attributes(), "deterministic")
	assert_eq(StatBlock.rescale(PackedInt32Array([1, 1, 1]), 4), PackedInt32Array([2, 1, 1]), "ties go to the lowest index")
	assert_eq(StatBlock.rescale(PackedInt32Array([0, 0]), 5), PackedInt32Array([0, 0]), "all zero stays")
	block.normalized = false
	assert_eq(block.effective_level(), 10, "real level elsewhere")


func test_normalized_zones() -> void:
	assert_true(Zones.is_normalized(&"vado_gris"), "Vado Gris is normalized")
	assert_true(Zones.is_normalized(&"test_world"), "test_world is normalized")
	assert_false(Zones.is_normalized(&"hondal"), "a PvE zone is not")
	# The flag lives in the world data (Eldrun is normalized too, but it cannot run yet): among the zones
	# that can run, the normalized ones are the two war zones.
	var normalized: Array[StringName] = []
	for zone: StringName in Zones.get_zone_ids():
		if Zones.is_normalized(zone):
			normalized.append(zone)
	assert_eq(normalized, [&"test_world", &"vado_gris"], "the zones that can run and are normalized")
