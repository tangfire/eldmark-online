extends TestCase
## CMB-46: the six server-side status kinds (FORTIFY, VULNERABLE, WEAKEN, HEALING_DOWN, LIFESTEAL and UNSTOPPABLE):
## each one's stacking and effect, several applications per hit and cleansing (docs/advancement.md, section 7.3).
## [br][br]
## Same harness as test_status_effects: fighters set up by hand and the director advanced tick by tick.

const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const SOLMARCH: int = NetProtocol.Realm.SOLMARCH
const ZONE_ID: StringName = &"test_world"
const S: int = 400
const HIT: int = NetMessages.EntityEvent.Kind.HIT
const STATUS: int = NetMessages.EntityEvent.Kind.STATUS
const HEAL: int = NetMessages.EntityEvent.Kind.HEAL
const DEATH: int = NetMessages.EntityEvent.Kind.DEATH
const KILL: int = NetMessages.EntityEvent.Kind.KILL
const APPLIED: int = NetMessages.EntityEvent.StatusOp.APPLIED
const REMOVED: int = NetMessages.EntityEvent.StatusOp.REMOVED

var _viewport: SubViewport
var _world: Node3D
var _history: StateHistory
var _director: CombatDirector
var _events: Array[NetMessages.EntityEvent] = []
var _involved: Array[PackedInt32Array] = []
# Test effects added to the catalog's tables (removed in after_each).
var _injected: int = 0


func before_each() -> void:
	_viewport = CombatFixture.make_world(tree.root)
	_world = NetHarness.get_world(_viewport)
	_history = StateHistory.new()
	_director = CombatDirector.new(_history, ZONE_ID, _world, SafeAreas.new(),
			CombatFixture.place, _pick_spawn)
	_events.clear()
	_involved.clear()
	_director.event_emitted.connect(func(event: NetMessages.EntityEvent,
			involved: PackedInt32Array) -> void:
		_events.append(event)
		_involved.append(involved))
	await wait_physics_frames(3)


func after_each() -> void:
	var statuses: Array[StatusTicks] = CombatCatalog.tables().statuses
	while _injected > 0:
		statuses.pop_back()
		_injected -= 1
	_director = null
	if is_instance_valid(_viewport):
		_viewport.get_parent().remove_child(_viewport)
		_viewport.free()
	_viewport = null
	_world = null
	await wait_process_frames()


# --- Helpers ----------------------------------------------------------------------------------

func _pick_spawn(realm: int) -> Transform3D:
	return Transform3D(Basis.IDENTITY, Vector3(100.0 + float(realm), 0.0, 100.0))


## A fighter "in combat" from S (until S + 600): without natural health regeneration, which would
## muddy the pulse counts.
func _body(net_id: int, realm: int, position: Vector3, yaw: float = 0.0) -> Combatant:
	var entity: NetEntity = CombatFixture.make_entity(_world, net_id, realm, position, yaw)
	_history.add_entity(net_id)
	var combatant: Combatant = _director.add(entity, CombatFixture.make_queue(yaw), null)
	combatant.mark_combat(S)
	return combatant


func _status_id(status_name: StringName) -> int:
	var id: int = CombatCatalog.status_id(status_name)
	assert_true(id > 0, "effect %s exists" % status_name)
	return id


## Advances the director from [param from_tick] to [param to_tick], both included.
func _run(from_tick: int, to_tick: int) -> void:
	var space: PhysicsDirectSpaceState3D = _world.get_world_3d().direct_space_state
	for tick: int in range(from_tick, to_tick + 1):
		_director.process_tick(tick, space)


func _events_of(kind: int, net_id: int = -1) -> Array[NetMessages.EntityEvent]:
	var found: Array[NetMessages.EntityEvent] = []
	for event: NetMessages.EntityEvent in _events:
		if event.event == kind and (net_id < 0 or event.net_id == net_id):
			found.append(event)
	return found


func _ticks_of(events: Array[NetMessages.EntityEvent]) -> Array[int]:
	var ticks: Array[int] = []
	for event: NetMessages.EntityEvent in events:
		ticks.append(event.tick)
	return ticks


func _combat_of(combatant: Combatant) -> CombatState:
	return combatant.get_character().combat


## Adds to the catalog's tables a test effect of [param kind] with [param magnitude] and returns its
## id (after_each removes it).
func _inject_status(kind: int, magnitude: float, stacking: int = StatusEffectDefinition.Stacking.REFRESH,
		max_stacks: int = 1, duration_ticks: int = 600) -> int:
	var statuses: Array[StatusTicks] = CombatCatalog.tables().statuses
	var custom := StatusTicks.new()
	custom.id = statuses.size() + 1
	custom.name = &"prueba_%d" % custom.id
	custom.kind = kind
	custom.duration_ticks = duration_ticks
	custom.stacking = stacking
	custom.max_stacks = max_stacks
	custom.pulse_ticks = 60
	custom.magnitude = magnitude
	statuses.append(custom)
	_injected += 1
	return custom.id


# --- Catalog -----------------------------------------------------------------------------------

func test_the_six_new_kinds_are_in_the_catalog_with_their_data() -> void:
	var expected: Dictionary[StringName, int] = {
		&"fortified": StatusEffectDefinition.Kind.FORTIFY,
		&"vulnerable": StatusEffectDefinition.Kind.VULNERABLE,
		&"weakened": StatusEffectDefinition.Kind.WEAKEN,
		&"wounded": StatusEffectDefinition.Kind.HEALING_DOWN,
		&"lifesteal": StatusEffectDefinition.Kind.LIFESTEAL,
		&"unstoppable": StatusEffectDefinition.Kind.UNSTOPPABLE,
	}
	for status_name: StringName in expected:
		var status: StatusTicks = CombatCatalog.status(_status_id(status_name))
		assert_eq(status.kind, expected[status_name], "%s has its kind" % status_name)
		assert_false(status.has_pulses(), "%s does not pulse" % status_name)
	assert_false(CombatCatalog.status(_status_id(&"fortified")).is_harmful(), "fortified helps whoever has it")
	assert_false(CombatCatalog.status(_status_id(&"lifesteal")).is_harmful())
	assert_false(CombatCatalog.status(_status_id(&"unstoppable")).is_harmful())
	assert_true(CombatCatalog.status(_status_id(&"vulnerable")).is_harmful())
	assert_true(CombatCatalog.status(_status_id(&"weakened")).is_harmful())
	assert_true(CombatCatalog.status(_status_id(&"wounded")).is_harmful())


func test_the_six_statuses_have_the_figures_of_the_weapons_design_table() -> void:
	# docs/weapons.md, section 3.7: id, figure, duration and stacking.
	var table: Dictionary[StringName, Array] = {
		&"fortified": [0.15, 360, StatusEffectDefinition.Stacking.STRONGEST],
		&"vulnerable": [0.10, 300, StatusEffectDefinition.Stacking.STRONGEST],
		&"weakened": [0.15, 300, StatusEffectDefinition.Stacking.STRONGEST],
		&"wounded": [0.30, 360, StatusEffectDefinition.Stacking.REFRESH],
		&"lifesteal": [0.25, 360, StatusEffectDefinition.Stacking.REFRESH],
		&"unstoppable": [0.0, 240, StatusEffectDefinition.Stacking.REFRESH],
	}
	for status_name: StringName in table:
		var status: StatusTicks = CombatCatalog.status(_status_id(status_name))
		assert_near(status.magnitude, float(table[status_name][0]), 0.0001, "%s figure" % status_name)
		assert_eq(status.duration_ticks, int(table[status_name][1]), "%s duration" % status_name)
		assert_eq(status.stacking, int(table[status_name][2]), "%s stacking" % status_name)


func test_the_catalog_rejects_a_new_kind_without_a_valid_magnitude() -> void:
	var effect := StatusEffectDefinition.new()
	effect.id = &"prueba"
	effect.kind = StatusEffectDefinition.Kind.FORTIFY
	effect.duration_s = 4.0
	effect.magnitude = 0.0
	var rules := CombatRules.new()
	rules.statuses = [effect]
	var resources: Array[Resource] = [rules]
	assert_true(_has_error(CombatCatalog.build_from_resources(resources).errors, "magnitude"),
			"a FORTIFY with magnitude 0 is rejected")
	effect.magnitude = 1.5
	assert_true(_has_error(CombatCatalog.build_from_resources(resources).errors, "magnitude"), "and one above 1")
	effect.magnitude = 0.2
	assert_eq(CombatCatalog.build_from_resources(resources).errors, PackedStringArray(), "a valid one passes")
	effect.kind = StatusEffectDefinition.Kind.UNSTOPPABLE
	effect.pulse_amount = 5
	assert_true(_has_error(CombatCatalog.build_from_resources(resources).errors, "pulsos"), "no pulses on these")


func _has_error(errors: PackedStringArray, fragment: String) -> bool:
	for error: String in errors:
		if error.contains(fragment):
			return true
	return false


# --- Stacking and effect of each kind ----------------------------------------------------------

func _light_hit_health(attacker: Combatant, victim: Combatant, at: int) -> int:
	victim.heal_full()
	CombatFixture.start_light_active(attacker, at)
	attacker.forget_swing()
	_run(at, at)
	return victim.health


func test_fortified_keeps_one_effect_and_cuts_the_damage_taken() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var fortified: int = _status_id(&"fortified")
	_director.status.apply(victim, fortified, victim.get_id(), S - 10)
	_director.status.apply(victim, fortified, victim.get_id(), S - 5, 0, 3)
	var effect: StatusSystem.ActiveEffect = _director.status.find(victim, fortified)
	assert_eq(effect.stacks, 1, "STRONGEST: three more applications still make one stack")
	assert_eq(effect.until_tick, S - 5 + 360, "and the end is the latest one (6 s)")
	assert_near(_director.status.damage_taken_scale(victim), 0.85, 0.0001)
	assert_eq(_light_hit_health(attacker, victim, S), 1000 - 77, "the 90 light attack does 76.5, rounded to 77")


func test_fortified_and_vulnerable_add_inside_their_caps() -> void:
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var big_fortify: int = _inject_status(StatusEffectDefinition.Kind.FORTIFY, 0.9)
	var big_vulnerable: int = _inject_status(StatusEffectDefinition.Kind.VULNERABLE, 0.9)
	_director.status.apply(victim, big_fortify, 0, S)
	assert_near(_director.status.damage_taken_scale(victim), 1.0 - StatusSystem.MAX_FORTIFY, 0.0001,
			"the sum is capped at 60 %")
	_director.status.apply(victim, big_vulnerable, 0, S)
	assert_near(_director.status.damage_taken_scale(victim),
			(1.0 + StatusSystem.MAX_VULNERABLE) * (1.0 - StatusSystem.MAX_FORTIFY), 0.0001,
			"vulnerable and fortified multiply; each one capped")


func test_a_stack_status_adds_one_stack_per_application_up_to_its_maximum() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var vulnerable: int = _inject_status(StatusEffectDefinition.Kind.VULNERABLE, 0.05,
			StatusEffectDefinition.Stacking.STACK, 4)
	_director.status.apply(victim, vulnerable, attacker.get_id(), S - 10)
	assert_eq(_director.status.find(victim, vulnerable).stacks, 1)
	_director.status.apply(victim, vulnerable, attacker.get_id(), S - 9, 0, 2)
	assert_eq(_director.status.find(victim, vulnerable).stacks, 3, "two applications at once add two stacks")
	assert_near(_director.status.damage_taken_scale(victim), 1.15, 0.0001)
	_director.status.apply(victim, vulnerable, attacker.get_id(), S - 8, 0, 9)
	assert_eq(_director.status.find(victim, vulnerable).stacks, 4, "up to the maximum of 4")
	assert_eq(_light_hit_health(attacker, victim, S), 1000 - 108, "4 stacks of 5 %: the 90 becomes 108")


func test_weakened_cuts_the_damage_dealt_and_several_sources_stay_inside_the_cap() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var weaken: int = _status_id(&"weakened")
	_director.status.apply(attacker, weaken, victim.get_id(), S - 10, 0, 3)
	assert_eq(_director.status.find(attacker, weaken).stacks, 1, "STRONGEST: one effect")
	assert_near(_director.status.damage_scale(attacker), 0.85, 0.0001, "15 %")
	assert_eq(_light_hit_health(attacker, victim, S), 1000 - 77, "the 90 does 76.5, rounded to 77")
	var big: int = _inject_status(StatusEffectDefinition.Kind.WEAKEN, 0.9)
	_director.status.apply(attacker, big, 0, S)
	assert_near(_director.status.damage_scale(attacker), 1.0 - StatusSystem.MAX_WEAKEN, 0.0001, "capped at 60 %")


func test_weakened_and_damage_up_multiply() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var up: int = _inject_status(StatusEffectDefinition.Kind.DAMAGE_UP, 0.5)
	_director.status.apply(attacker, up, 0, S)
	_director.status.apply(attacker, _status_id(&"weakened"), 0, S)
	assert_near(_director.status.damage_scale(attacker), 1.5 * 0.85, 0.0001)


func test_wounded_refreshes_and_cuts_every_kind_of_healing() -> void:
	var drinker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var down: int = _status_id(&"wounded")
	_director.status.apply(drinker, down, 0, S)
	_director.status.apply(drinker, down, 0, S + 5, 0, 4)
	assert_eq(_director.status.find(drinker, down).stacks, 1, "REFRESH: one effect, one magnitude")
	assert_eq(_director.status.find(drinker, down).until_tick, S + 5 + 360, "renewed")
	assert_near(_director.status.healing_scale(drinker), 0.7, 0.0001)
	drinker.health = 500
	assert_eq(_director.status.heal(drinker, 7, 100, CombatSource.make(CombatSource.Kind.ABILITY, 1), S), 70,
			"100 healing arrives as 70")
	assert_eq(drinker.health, 570)
	_director.status.apply(drinker, _status_id(&"potion_regen"), drinker.get_id(), S)
	_events.clear()
	_run(S + 1, S + 30)
	var heals: Array[NetMessages.EntityEvent] = _events_of(HEAL, 1)
	if assert_eq(heals.size(), 1, "the first pulse of the regeneration"):
		assert_eq(heals[0].amount, 35, "50 per pulse arrives as 35")


func test_healing_down_of_the_whole_amount_heals_nothing() -> void:
	var target: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var total: int = _inject_status(StatusEffectDefinition.Kind.HEALING_DOWN, 1.0)
	_director.status.apply(target, total, 0, S)
	target.health = 500
	assert_eq(_director.status.heal(target, 0, 100, 0, S), 0)
	assert_eq(target.health, 500)


func test_lifesteal_refreshes_and_heals_a_fraction_of_the_damage_that_landed() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var lifesteal: int = _status_id(&"lifesteal")
	_director.status.apply(attacker, lifesteal, attacker.get_id(), S - 10, 0, 2)
	_director.status.apply(attacker, lifesteal, attacker.get_id(), S - 9)
	assert_eq(_director.status.find(attacker, lifesteal).stacks, 1)
	attacker.health = 500
	_events.clear()
	CombatFixture.start_light_active(attacker, S)
	_run(S, S)
	assert_eq(victim.health, 910)
	# 25 % of the 90 that landed is 22.5, rounded to 23.
	assert_eq(attacker.health, 523, "the attacker heals 23")
	var heals: Array[NetMessages.EntityEvent] = _events_of(HEAL, 1)
	if assert_eq(heals.size(), 1, "with a HEAL event"):
		assert_eq(heals[0].amount, 23)
		assert_eq(heals[0].attack_id, CombatSource.make(CombatSource.Kind.STATUS, lifesteal), "from its effect")
	var big: int = _inject_status(StatusEffectDefinition.Kind.LIFESTEAL, 0.9)
	_director.status.apply(attacker, big, 0, S)
	assert_near(_director.status.lifesteal_fraction(attacker), StatusSystem.MAX_LIFESTEAL, 0.0001, "capped at 50 %")


func test_lifesteal_does_not_steal_from_a_hit_that_did_no_damage() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	_director.status.apply(attacker, _status_id(&"lifesteal"), 0, S)
	attacker.health = 500
	assert_eq(_director.status.steal_life(attacker, 0, S), 0)
	assert_eq(attacker.health, 500)


func test_unstoppable_refuses_the_stagger_of_a_heavy_hit_and_a_normal_target_staggers() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	CombatFixture.start_heavy_active(attacker, S)
	_run(S, S)
	assert_eq(_combat_of(victim).action, CombatState.Action.STAGGER, "without the effect the heavy hit staggers")
	assert_true(victim.health < 1000)
	var other: Combatant = _body(3, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	victim.get_character().global_position = Vector3(40.0, 0.0, 40.0)
	_director.status.apply(other, _status_id(&"unstoppable"), other.get_id(), S + 90)
	assert_true(_director.status.is_unstoppable(other))
	attacker.forget_swing()
	CombatFixture.start_heavy_active(attacker, S + 100)
	_run(S + 91, S + 100)
	assert_true(other.health < 1000, "it still takes the damage")
	assert_true(_combat_of(other).action != CombatState.Action.STAGGER, "but is not staggered")
	assert_eq(other.cc_chain.size(), 0, "and the refusal does not spend the control chain")


func test_a_hit_applies_its_status_several_times() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var weapon: WeaponTicks = CombatCatalog.weapon(_combat_of(attacker).weapon_id)
	var light: AttackTicks = CombatCatalog.attack(weapon.light_ids[0])
	var vulnerable: int = _inject_status(StatusEffectDefinition.Kind.VULNERABLE, 0.05,
			StatusEffectDefinition.Stacking.STACK, 4)
	light.on_hit_status_id = vulnerable
	light.on_hit_status_applications = 3
	CombatFixture.start_light_active(attacker, S)
	_run(S, S)
	light.on_hit_status_id = 0
	light.on_hit_status_applications = 1
	assert_eq(_director.status.find(victim, vulnerable).stacks, 3, "one hit, three applications, three stacks")
	var events: Array[NetMessages.EntityEvent] = _events_of(STATUS, 2)
	if assert_eq(events.size(), 1, "announced once"):
		assert_eq(events[0].stacks, 3)


func _application(status_name: StringName, magnitude: float, duration_ticks: int = 0) -> StatusApplicationTicks:
	var application := StatusApplicationTicks.new()
	application.status_id = _status_id(status_name)
	application.magnitude = magnitude
	application.duration_ticks = duration_ticks
	return application


func test_a_hit_applies_several_different_statuses_each_with_its_own_magnitude_and_duration() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var weapon: WeaponTicks = CombatCatalog.weapon(_combat_of(attacker).weapon_id)
	var light: AttackTicks = CombatCatalog.attack(weapon.light_ids[0])
	light.on_hit_statuses = [_application(&"vulnerable", 0.25, 120), _application(&"weakened", 0.0)]
	CombatFixture.start_light_active(attacker, S)
	_run(S, S)
	light.on_hit_statuses = []
	var vulnerable: StatusSystem.ActiveEffect = _director.status.find(victim, _status_id(&"vulnerable"))
	var weakened: StatusSystem.ActiveEffect = _director.status.find(victim, _status_id(&"weakened"))
	if assert_not_null(vulnerable, "the first status landed") and assert_not_null(weakened, "and the second"):
		assert_near(vulnerable.magnitude, 0.25, 0.0001, "with the magnitude of its application")
		assert_eq(vulnerable.until_tick, S + 120, "and its duration")
		assert_near(weakened.magnitude, 0.15, 0.0001, "0 = the status's own figure")
		assert_eq(weakened.until_tick, S + 300)
	assert_near(_director.status.damage_taken_scale(victim), 1.25, 0.0001)
	assert_eq(_events_of(STATUS, 2).size(), 2, "one STATUS event per status")


func test_the_same_status_at_two_magnitudes_keeps_the_higher_one() -> void:
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var vulnerable: int = _status_id(&"vulnerable")
	_director.status.apply(victim, vulnerable, 1, S, 0, 1, 0.05)
	_director.status.apply(victim, vulnerable, 1, S + 10, 0, 1, 0.25)
	assert_near(_director.status.find(victim, vulnerable).magnitude, 0.25, 0.0001, "the stronger one wins")
	_director.status.apply(victim, vulnerable, 1, S + 20, 0, 1, 0.10)
	assert_near(_director.status.find(victim, vulnerable).magnitude, 0.25, 0.0001, "and a weaker one does not lower it")
	assert_eq(_director.status.find(victim, vulnerable).until_tick, S + 20 + 300, "but it renews the end")
	# A REFRESH status takes the latest magnitude instead.
	var wounded: int = _status_id(&"wounded")
	_director.status.apply(victim, wounded, 1, S, 0, 1, 0.5)
	_director.status.apply(victim, wounded, 1, S + 10, 0, 1, 0.2)
	assert_near(_director.status.find(victim, wounded).magnitude, 0.2, 0.0001, "REFRESH: the new application")


func test_a_stack_effect_applied_new_with_several_applications_starts_with_that_many() -> void:
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	var weaken: int = _inject_status(StatusEffectDefinition.Kind.WEAKEN, 0.1,
			StatusEffectDefinition.Stacking.STACK, 3)
	_director.status.apply(victim, weaken, 0, S, 0, 7)
	assert_eq(_director.status.find(victim, weaken).stacks, 3, "capped by max_stacks")


func test_vulnerable_makes_the_damage_over_time_hurt_more() -> void:
	var author: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	_director.status.apply(victim, _status_id(&"vulnerable"), author.get_id(), S)
	_director.status.apply(victim, _status_id(&"bleed"), author.get_id(), S)
	_run(S + 1, S + 60)
	assert_eq(victim.health, 1000 - 17, "a 15 pulse takes +10 % (16.5, rounded to 17)")


# --- Cleansing ---------------------------------------------------------------------------------

func _loaded_victim() -> Combatant:
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	for status_name: StringName in [&"bleed", &"slowed", &"rooted", &"weakened", &"fortified", &"lifesteal"]:
		_director.status.apply(victim, _status_id(status_name), 0, S)
	return victim


func test_cleanse_removes_every_harmful_effect_and_keeps_the_good_ones() -> void:
	var victim: Combatant = _loaded_victim()
	_events.clear()
	assert_eq(_director.cleanse_status(victim, S + 5), 4, "bleed, slow, root and weakened")
	assert_eq(victim.effects.size(), 2)
	assert_not_null(_director.status.find(victim, _status_id(&"fortified")))
	assert_not_null(_director.status.find(victim, _status_id(&"lifesteal")))
	var removed: Array[NetMessages.EntityEvent] = _events_of(STATUS, 2)
	assert_eq(removed.size(), 4, "STATUS 2 for each")
	for event: NetMessages.EntityEvent in removed:
		assert_eq(event.op, REMOVED)
	assert_eq(_combat_of(victim).move_effect_ids, PackedInt32Array([0, 0]), "and the movement slots are emptied")
	assert_eq(_director.cleanse_status(victim, S + 5), 0, "nothing left to cleanse")


func test_cleanse_can_be_limited_to_movement_or_to_beneficial_effects() -> void:
	var victim: Combatant = _loaded_victim()
	assert_eq(_director.cleanse_status(victim, S + 5, StatusSystem.CleanseKind.MOVEMENT), 2, "slow and root")
	assert_not_null(_director.status.find(victim, _status_id(&"bleed")), "the bleed stays")
	assert_eq(_director.cleanse_status(victim, S + 5, StatusSystem.CleanseKind.BENEFICIAL), 2, "fortified, lifesteal")
	assert_eq(victim.effects.size(), 2, "bleed and weakened are left")


func test_cleanse_with_a_limit_takes_the_ones_that_last_longest_and_pulses_keep_their_schedule() -> void:
	var victim: Combatant = _loaded_victim()
	# Bleed 6 s, slow 3 s, root 1.5 s, weakened 5 s: the longest two are the bleed and the weakened.
	assert_eq(_director.cleanse_status(victim, S + 5, StatusSystem.CleanseKind.HARMFUL, 2), 2)
	assert_eq(victim.effects.size(), 4)
	assert_null(_director.status.find(victim, _status_id(&"bleed")), "the 6 s bleed went")
	assert_null(_director.status.find(victim, _status_id(&"weakened")), "and the 5 s weakened")
	assert_not_null(_director.status.find(victim, _status_id(&"slowed")), "the slow stays")
	assert_not_null(_director.status.find(victim, _status_id(&"rooted")), "and the root")
	# What remains keeps expiring on time.
	_run(S + 6, S + 1000)
	assert_true(victim.effects.is_empty(), "the rest expire on their own and nothing is left behind")
	assert_eq(_events_of(STATUS, 2).filter(func(event: NetMessages.EntityEvent) -> bool:
		return event.op == REMOVED).size(), 6, "six removals in all: two cleansed and four expired")


# --- UNSTOPPABLE against the other controls -----------------------------------------------------

func test_unstoppable_still_takes_a_stun() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	_director.status.apply(victim, _status_id(&"unstoppable"), victim.get_id(), S - 5)
	var weapon: WeaponTicks = CombatCatalog.weapon(_combat_of(attacker).weapon_id)
	var light: AttackTicks = CombatCatalog.attack(weapon.light_ids[0])
	light.stun_ticks = 48
	CombatFixture.start_light_active(attacker, S)
	_run(S, S)
	light.stun_ticks = 0
	assert_eq(_combat_of(victim).action, CombatState.Action.STUN, "a stun is not stagger: it lands")


func test_unstoppable_refuses_a_knockback() -> void:
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	_director.status.apply(victim, _status_id(&"unstoppable"), victim.get_id(), S - 5)
	var weapon: WeaponTicks = CombatCatalog.weapon(_combat_of(attacker).weapon_id)
	var heavy: AttackTicks = CombatCatalog.attack(weapon.heavy_id)
	var speed_before: float = heavy.knockback_speed
	heavy.knockback_speed = 12.0
	CombatFixture.start_heavy_active(attacker, S)
	_run(S, S)
	heavy.knockback_speed = speed_before
	assert_true(victim.health < 1000, "the hit lands")
	assert_true(_combat_of(victim).action != CombatState.Action.STAGGER, "without stagger")
	assert_eq(_combat_of(victim).knockback, Vector2.ZERO, "and without the push")


func test_a_parry_staggers_an_unstoppable_attacker() -> void:
	# docs/combat.md section 4.4: parry and guard break always apply.
	var attacker: Combatant = _body(1, VARDHEIM, Vector3.ZERO)
	var victim: Combatant = _body(2, SOLMARCH, Vector3(0.0, 0.0, -1.5), PI)
	_director.status.apply(attacker, _status_id(&"unstoppable"), attacker.get_id(), S - 5)
	CombatFixture.start_light_active(attacker, S)
	CombatFixture.start_block(victim, S - 2, true)
	_run(S, S)
	assert_eq(victim.health, 1000, "no damage")
	assert_eq(_combat_of(attacker).action, CombatState.Action.STAGGER, "the parry still staggers it")
