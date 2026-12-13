extends TestCase
## Damage types and physical and elemental armor (CMB-57, docs/combat.md section 4.4 and docs/weapons.md section
## 3.5). Table of hand-computed cases of the relative formula
## [code]final = raw × (1000 + armor_ref) / (1000 + armor) × (1 − resistance/1000)[/code], the six types, the
## reference armor in the rules and the live path through the [CombatDirector]: a combatant with no equipment data
## takes exactly today's damage, one with armor takes the ratio to the reference.
##
## Reference: 393 physical and 347 elemental. Light kit 183 physical, heavy kit 612 physical (advancement.md §3.2).

const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const SOLMARCH: int = NetProtocol.Realm.SOLMARCH
const ZONE_ID: StringName = &"test_world"
const S: int = 400
const REF_PHYSICAL: int = 393
const REF_ELEMENTAL: int = 347

var _viewport: SubViewport
var _world: Node3D
var _history: StateHistory
var _director: CombatDirector


func before_each() -> void:
	_viewport = CombatFixture.make_world(tree.root)
	_world = NetHarness.get_world(_viewport)
	_history = StateHistory.new()
	_director = CombatDirector.new(_history, ZONE_ID, _world, SafeAreas.new(),
			CombatFixture.place, func(_realm: int) -> Transform3D: return Transform3D.IDENTITY)
	await wait_physics_frames(3)


func after_each() -> void:
	_director = null
	if is_instance_valid(_viewport):
		_viewport.get_parent().remove_child(_viewport)
		_viewport.free()
	_viewport = null
	_world = null
	await wait_process_frames()


# --- Types ------------------------------------------------------------------------------------

func test_the_six_types_have_their_values_and_classes() -> void:
	var T: Dictionary = {
		"SLASH": DamageFormula.DamageType.SLASH, "PIERCE": DamageFormula.DamageType.PIERCE,
		"BLUNT": DamageFormula.DamageType.BLUNT, "FIRE": DamageFormula.DamageType.FIRE,
		"FROST": DamageFormula.DamageType.FROST, "LIGHT": DamageFormula.DamageType.LIGHT,
	}
	assert_eq(T["SLASH"], 0)
	assert_eq(T["PIERCE"], 1)
	assert_eq(T["BLUNT"], 2)
	assert_eq(T["FIRE"], 3)
	assert_eq(T["FROST"], 4)
	assert_eq(T["LIGHT"], 5)
	assert_eq(DamageFormula.DamageType.ELEMENTAL, DamageFormula.DamageType.FIRE, "the old name is fire")
	for physical: int in [0, 1, 2]:
		assert_true(DamageFormula.is_physical(physical) and not DamageFormula.is_elemental(physical),
				"%d is physical" % physical)
	for elemental: int in [3, 4, 5]:
		assert_true(DamageFormula.is_elemental(elemental) and not DamageFormula.is_physical(elemental),
				"%d is elemental" % elemental)
	assert_false(DamageFormula.is_elemental(6), "an unknown type is not elemental")
	assert_eq(DamageFormula.armor_class_of(1, 111, 222), 111, "piercing uses the physical armor")
	assert_eq(DamageFormula.armor_class_of(4, 111, 222), 222, "frost uses the elemental armor")


func test_the_rules_hold_the_references_and_the_structure_multipliers() -> void:
	var rules: CombatRules = CombatCatalog.rules()
	assert_eq(rules.armor_reference, REF_PHYSICAL)
	assert_eq(rules.armor_reference_elemental, REF_ELEMENTAL)
	assert_eq(rules.armor_ref_for(DamageFormula.DamageType.BLUNT), REF_PHYSICAL)
	assert_eq(rules.armor_ref_for(DamageFormula.DamageType.LIGHT), REF_ELEMENTAL)
	assert_near(rules.structure_multiplier(DamageFormula.DamageType.FIRE), 0.6, 1e-9)
	assert_near(rules.structure_multiplier(DamageFormula.DamageType.FROST), 0.3, 1e-9)
	assert_near(rules.structure_multiplier(DamageFormula.DamageType.LIGHT), 0.2, 1e-9)
	assert_true(CombatCatalog.tables().errors.is_empty(), "the catalog still validates")


func test_the_catalog_accepts_the_six_types() -> void:
	assert_eq(DamageFormula.MAX_DAMAGE_TYPE, 5)


# --- Formula table ----------------------------------------------------------------------------

func test_reference_armor_changes_nothing() -> void:
	# armor = armor_ref: (1000 + ref) / (1000 + ref) = 1.
	assert_eq(_hit(1000, REF_PHYSICAL, REF_PHYSICAL, 0), 1000, "medium physical")
	assert_eq(_hit(1000, REF_ELEMENTAL, REF_ELEMENTAL, 0), 1000, "medium elemental")
	assert_eq(_hit(90, REF_PHYSICAL, REF_PHYSICAL, 0), 90, "a light sword hit")


func test_light_and_heavy_kits_against_the_reference() -> void:
	# Light 183: 1393 / 1183 = 1.17752 -> 1178. Heavy 612: 1393 / 1612 = 0.86414 -> 864.
	assert_eq(_hit(1000, 183, REF_PHYSICAL, 0), 1178, "light armor takes about x1.18")
	assert_eq(_hit(1000, 612, REF_PHYSICAL, 0), 864, "heavy armor takes about x0.86")
	assert_eq(_hit(1000, 0, REF_PHYSICAL, 0), 1393, "no armor takes x1.393")


func test_elemental_armor_has_its_own_reference() -> void:
	# Armor 100 against the elemental reference 347: 1347 / 1100 = 1.22455 -> 1225.
	assert_eq(_hit(1000, 100, REF_ELEMENTAL, 0), 1225)
	# The same armor value against the physical reference 393: 1393 / 1100 = 1.26636 -> 1266.
	assert_eq(_hit(1000, 100, REF_PHYSICAL, 0), 1266)


func test_resistance_applies_on_top_of_the_armor() -> void:
	assert_eq(_hit(1000, REF_PHYSICAL, REF_PHYSICAL, 50), 950, "5 % resistance")
	assert_eq(_hit(1000, REF_PHYSICAL, REF_PHYSICAL, 250), 750, "25 % resistance")
	# Light kit and 5 %: 1000 × 1.17752 × 0.95 = 1118.6 -> 1119.
	assert_eq(_hit(1000, 183, REF_PHYSICAL, 50), 1119, "armor and resistance together")
	assert_eq(_hit(1000, REF_PHYSICAL, REF_PHYSICAL, 1000), 1, "immunity leaves the minimum of 1")
	assert_eq(_hit(1000, REF_PHYSICAL, REF_PHYSICAL, 5000), 1, "a resistance beyond the cap is the cap")
	assert_eq(_hit(1000, REF_PHYSICAL, REF_PHYSICAL, -300), 1000, "a negative one is ignored")
	assert_near(DamageFormula.resistance_factor(125), 0.875, 1e-9)


func test_block_is_applied_before_the_armor() -> void:
	# 1000 raw, block 0.5 absorbs 500 (costs 500 of 1000 stamina), 500 × 1393 / 1183 = 588.8 -> 589.
	var result: DamageFormula.Result = DamageFormula.compute(1000, 0, 0, 0, 1.0, false, true, 0.5, 1.0,
			1000, 183, DamageFormula.CRIT_MULTIPLIER, 1.0, 0.0, REF_PHYSICAL, 0)
	assert_eq(result.damage, 589)
	assert_eq(result.absorbed, 500)
	assert_eq(result.stamina_cost, 500)


func test_without_a_reference_the_old_formula_holds() -> void:
	# armor_ref 0 is the original 1000 / (1000 + armor): 1000 / 1100 = 0.90909.
	assert_eq(DamageFormula.compute(1000, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 100).damage, 909)
	assert_near(DamageFormula.armor_scale(0, 0), 1.0, 1e-12)
	assert_near(DamageFormula.armor_scale(1000, 0), 0.5, 1e-12)
	assert_near(DamageFormula.armor_scale(0, 1000), 2.0, 1e-12)


# --- Live path --------------------------------------------------------------------------------

func test_a_combatant_without_equipment_data_takes_today_damage_of_every_type() -> void:
	var rules: CombatRules = CombatCatalog.rules()
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	for damage_type: int in range(DamageFormula.MAX_DAMAGE_TYPE + 1):
		assert_eq(victim.armor_for(damage_type, rules), rules.armor_ref_for(damage_type), "type %d" % damage_type)
		assert_eq(victim.resistance_for(damage_type), 0)
	assert_eq(victim.resistance_for(99), 0, "an unknown type")
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO, 0.0)
	CombatFixture.start_light_active(attacker, S)
	_director.process_tick(S, _world.get_world_3d().direct_space_state)
	assert_eq(victim.health, 1000 - 90, "a sword light hit still does 90")


func test_equipment_armor_and_resistance_change_the_damage_by_type() -> void:
	var rules: CombatRules = CombatCatalog.rules()
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	victim.armor_physical = 183
	victim.armor_elemental = 100
	victim.resistances[DamageFormula.DamageType.SLASH] = 100
	assert_eq(victim.armor_for(DamageFormula.DamageType.SLASH, rules), 183)
	assert_eq(victim.armor_for(DamageFormula.DamageType.FROST, rules), 100)
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO, 0.0)
	CombatFixture.start_light_active(attacker, S)
	_director.process_tick(S, _world.get_world_3d().direct_space_state)
	# 90 × 1393 / 1183 × 0.9 = 95.38 -> 95.
	assert_eq(victim.health, 1000 - 95, "light armor and 10 % slashing resistance")


# --- Helpers ----------------------------------------------------------------------------------

func _hit(base: int, armor: int, armor_ref: int, resistance: int) -> int:
	return DamageFormula.compute(base, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, armor,
			DamageFormula.CRIT_MULTIPLIER, 1.0, 0.0, armor_ref, resistance).damage


func _body(net_id: int, realm: int, position: Vector3, yaw: float) -> Combatant:
	var entity: NetEntity = CombatFixture.make_entity(_world, net_id, realm, position, yaw)
	_history.add_entity(net_id)
	return _director.add(entity, CombatFixture.make_queue(yaw), null)
