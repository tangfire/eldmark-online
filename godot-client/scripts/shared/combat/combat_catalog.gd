class_name CombatCatalog
extends RefCounted
## Combat catalog (docs/combat.md, section 2; docs/abilities.md, section 2.2): reads the
## resources in [code]data/combat/[/code] only once (lazy loading), assigns stable IDs,
## converts durations to ticks and bakes the dodge and advance curves.
## [br][br]
## [b]IDs.[/b] Attacks, weapons, abilities (and consumables), effects, projectiles and templates have
## separate ID spaces: 1..n in alphabetical order of their [code]id[/code] and 0 = none. A repeated
## [code]id[/code] is an error. Effects and templates fit in u8. Nobody writes an ID by hand:
## they are requested by name ([method attack_id], [method ability_id]...), because data from other packages
## (the [code]npc_*[/code] weapons of NPCs) shift the numbers.
## [br][br]
## [b]Ticks.[/b] Durations in the [code].tres[/code] files are in seconds and are converted with
## [code]roundi(s * 60)[/code] ([method seconds_to_ticks]). Each window is a
## [code][from, to)[/code] interval of ticks counted from the [code]action_tick[/code].
## [br][br]
## [b]Curves.[/b] The dodge's and an ability advance's are baked into a table of
## per-tick speeds (f32, like the other simulation quantities) normalized so
## that the total distance is that of the data.
## [br][br]
## [b]Abilities.[/b] Each [AbilityTicks] knows which weapon and slot it is in (or which consumable it is) and
## carries a synthesized [AttackTicks] with its windows and its server-only fields
## ([member AbilityTicks.hit]).
## [br][br]
## [b]Fingerprint.[/b] [method prediction_hash] summarizes everything that changes what client and
## server simulate: every field marked as predicted in docs/abilities.md, section 2.1 (phases, movement,
## costs, baked curves, cancels, block, abilities, the id, the type and the speed scale of
## effects, projectiles and the predicted fields of [CombatRules]); it goes into
## [method NetProtocol.compute_sim_hash]. Damage, mitigation, crits, controls, shapes, pulses, health,
## knocked down, interaction, walls, respawn and templates are not included.

## Simulation ticks per second in which the data is expressed.
const TICK_RATE: int = 60
## Folder of the combat data.
const DATA_DIR: String = "res://data/combat"
## Weapon a character spawns with.
const DEFAULT_WEAPON: StringName = &"sword_shield"
## Prefix of NPC weapons (an eligible template cannot carry them).
const NPC_PREFIX: String = "npc_"
## Version of the fingerprint format (bumped if what goes into it changes).
const _HASH_FORMAT: int = 2
const _MAX_STAMINA: int = 0xFFFF
const _MAX_BUFFER_TICKS: int = 15
const _MAX_CHARGE_TICKS: int = 255
const _MAX_DAMAGE_TYPE: int = DamageFormula.MAX_DAMAGE_TYPE
## 8-bit IDs (effects and templates).
const _MAX_U8_IDS: int = 255
## 16-bit IDs (weapons and projectiles).
const _MAX_U16_IDS: int = 0xFFFF
## Maximum abilities per weapon and hits in the light combo.
const _MAX_ABILITIES: int = 3
## Maximum entries in a weapon's ability pool (its index travels in 4 bits).
const _MAX_POOL: int = 15
const _MAX_LIGHT_COMBO: int = 3
## Maximum projectiles in a shot.
const _MAX_PROJECTILE_COUNT: int = 5
## Maximum speed (m/s) of a projectile: its speed travels as s16 in cm/s.
const _MAX_PROJECTILE_SPEED: float = 327.67
## Owner of an ability that no weapon carries and that is not a consumable.
const _NO_OWNER: Vector2i = Vector2i(0, -100)

# Loaded tables (null until first use).
static var _tables: CombatTables = null
# 4-byte buffer to round to f32 without allocating memory on every call.
static var _f32_scratch: PackedByteArray = PackedByteArray([0, 0, 0, 0])


## The catalog tables from [constant DATA_DIR], loaded the first time they are requested. Any
## problems found are logged with [code]push_error[/code] only once.
static func tables() -> CombatTables:
	if _tables == null:
		_tables = build_from_directory(DATA_DIR)
		for message: String in _tables.errors:
			push_error("[Eldmark] Catálogo de combate: %s" % message)
	return _tables


## Discards the loaded tables; the next query reads them again.
static func reload() -> void:
	_tables = null


## The attack with ID [param id], or null.
static func attack(id: int) -> AttackTicks:
	return tables().attack(id)


## The weapon with ID [param id], or null.
static func weapon(id: int) -> WeaponTicks:
	return tables().weapon(id)


## The ability (or consumable) with ID [param id], or null.
static func ability(id: int) -> AbilityTicks:
	return tables().ability(id)


## The status effect with ID [param id], or null.
static func status(id: int) -> StatusTicks:
	return tables().status(id)


## The projectile with ID [param id], or null.
static func projectile(id: int) -> ProjectileTicks:
	return tables().projectile(id)


## The equipment template with ID [param id], or null.
static func template(id: int) -> EquipmentTemplate:
	return tables().template(id)


## The role bands of docs/weapons.md, section 3.1 (null if the data has none).
static func bands() -> WeaponBalanceBands:
	return tables().bands


## The general combat rules.
static func rules() -> CombatRules:
	return tables().rules


## ID of the attack named [param name], or 0 if it does not exist.
static func attack_id(name: StringName) -> int:
	return tables().attack_ids.get(name, 0)


## ID of the weapon named [param name], or 0 if it does not exist.
static func weapon_id(name: StringName) -> int:
	return tables().weapon_ids.get(name, 0)


## IDs of the abilities in the pool of weapon [param weapon_id], in pool order (empty if it has none).
static func ability_pool(weapon_id: int) -> PackedInt32Array:
	var weapon_ticks: WeaponTicks = tables().weapon(weapon_id)
	return weapon_ticks.ability_pool_ids if weapon_ticks != null else PackedInt32Array()


## Pool indices of the default bar of weapon [param weapon_id] (empty if it has none).
static func default_picks(weapon_id: int) -> PackedInt32Array:
	var weapon_ticks: WeaponTicks = tables().weapon(weapon_id)
	return weapon_ticks.default_picks if weapon_ticks != null else PackedInt32Array()


## ID of the ability (or consumable) named [param name], or 0 if it does not exist.
static func ability_id(name: StringName) -> int:
	return tables().ability_ids.get(name, 0)


## ID of the status effect named [param name], or 0 if it does not exist.
static func status_id(name: StringName) -> int:
	return tables().status_ids.get(name, 0)


## ID of the projectile named [param name], or 0 if it does not exist.
static func projectile_id(name: StringName) -> int:
	return tables().projectile_ids.get(name, 0)


## ID of the template named [param name], or 0 if it does not exist.
static func template_id(name: StringName) -> int:
	return tables().template_ids.get(name, 0)


## Number of templates (IDs go from 1 to this number).
static func template_count() -> int:
	return tables().templates.size()


## IDs of the weapons of template [param id] in slot order (empty if it does not exist).
static func template_weapons(id: int) -> PackedInt32Array:
	return tables().template_weapons(id)


## Charges of template [param id] packed as [member CombatState.consumable_charges].
static func template_charges(id: int) -> int:
	return tables().template_charges_of(id)


## ID of the template a player who has not chosen spawns with ([member CombatRules.default_template]).
static func default_template_id() -> int:
	return tables().default_template_id


## IDs of the two consumables in button order (CONSUMABLE_1 and CONSUMABLE_2; 0 if there is none).
static func consumable_ids() -> PackedInt32Array:
	return tables().consumable_ids


## ID of the weapon a character spawns with ([constant DEFAULT_WEAPON]).
static func default_weapon_id() -> int:
	return weapon_id(DEFAULT_WEAPON)


## Fingerprint (u32) of everything predicted. It goes into [method NetProtocol.compute_sim_hash].
static func prediction_hash() -> int:
	return tables().prediction_hash


## Converts seconds to simulation ticks with the catalog's fixed rounding.
static func seconds_to_ticks(seconds: float) -> int:
	return roundi(seconds * TICK_RATE)


## Reads all the [code].tres[/code] files in [param dir_path] and its subfolders (CMB-43: the weapons
## live in one folder per family) and builds the tables. A resource that cannot be loaded counts as an error.
static func build_from_directory(dir_path: String) -> CombatTables:
	var load_errors := PackedStringArray()
	var resources: Array[Resource] = []
	var seen: Dictionary[String, bool] = {}
	for path: String in _list_resources(dir_path):
		if seen.has(path):
			continue
		seen[path] = true
		var resource: Resource = ResourceLoader.load(path)
		if resource == null:
			load_errors.append("no se pudo cargar %s" % path)
		else:
			resources.append(resource)
	var result: CombatTables = build_from_resources(resources)
	if not load_errors.is_empty():
		var all_errors := PackedStringArray(load_errors)
		all_errors.append_array(result.errors)
		result.errors = all_errors
	return result


# Paths of every .tres/.res under [param dir_path], subfolders included, in sorted order (folder by
# folder). In exported projects the resources appear as .tres.remap.
static func _list_resources(dir_path: String) -> PackedStringArray:
	var found := PackedStringArray()
	var files: PackedStringArray = DirAccess.get_files_at(dir_path)
	files.sort()
	for file_name: String in files:
		var plain: String = file_name.trim_suffix(".remap")
		if (plain.ends_with(".tres") or plain.ends_with(".res")) and not found.has(dir_path.path_join(plain)):
			found.append(dir_path.path_join(plain))
	var folders: PackedStringArray = DirAccess.get_directories_at(dir_path)
	folders.sort()
	for folder: String in folders:
		found.append_array(_list_resources(dir_path.path_join(folder)))
	return found


## Builds the tables from already loaded resources: the [CombatRules], the
## [WeaponDefinition]s, the [AttackDefinition]s, the [AbilityDefinition]s, the
## [StatusEffectDefinition]s, the [ProjectileDefinition]s and the [EquipmentTemplate]s (standalone or
## linked from another resource; the same object never counts twice). Other resources are
## ignored. It does not log errors in the engine: it leaves them in [member CombatTables.errors].
static func build_from_resources(resources: Array[Resource]) -> CombatTables:
	var tables_out := CombatTables.new()
	var errors := PackedStringArray()
	var rules_list: Array[Resource] = []
	var attack_defs: Array[Resource] = []
	var weapon_defs: Array[Resource] = []
	var ability_defs: Array[Resource] = []
	var status_defs: Array[Resource] = []
	var projectile_defs: Array[Resource] = []
	var template_defs: Array[Resource] = []
	for resource: Resource in resources:
		if resource is CombatRules:
			_add_unique(rules_list, resource)
		elif resource is AttackDefinition:
			_add_unique(attack_defs, resource)
		elif resource is WeaponDefinition:
			_add_unique(weapon_defs, resource)
		elif resource is AbilityDefinition:
			_add_unique(ability_defs, resource)
		elif resource is StatusEffectDefinition:
			_add_unique(status_defs, resource)
		elif resource is ProjectileDefinition:
			_add_unique(projectile_defs, resource)
		elif resource is EquipmentTemplate:
			_add_unique(template_defs, resource)
		elif resource is WeaponBalanceBands:
			if tables_out.bands != null and tables_out.bands != resource:
				errors.append("hay más de un recurso WeaponBalanceBands y solo puede haber uno")
			else:
				tables_out.bands = resource as WeaponBalanceBands

	# Rules.
	if rules_list.is_empty():
		errors.append("falta un recurso CombatRules en %s" % DATA_DIR)
		tables_out.rules = CombatRules.new()
	else:
		if rules_list.size() > 1:
			errors.append("hay %d recursos CombatRules y solo puede haber uno" % rules_list.size())
		tables_out.rules = rules_list[0] as CombatRules
	var rules_value: CombatRules = tables_out.rules
	tables_out.regen_delay_ticks = seconds_to_ticks(rules_value.stamina_regen_delay_s)
	tables_out.swap_ticks = seconds_to_ticks(rules_value.swap_s)
	tables_out.revive_ticks = seconds_to_ticks(rules_value.revive_s)
	tables_out.execute_ticks = seconds_to_ticks(rules_value.execute_s)
	tables_out.consumable_cooldown_ticks = seconds_to_ticks(rules_value.consumable_cooldown_s)
	tables_out.downed_ticks = seconds_to_ticks(rules_value.downed_s)
	_validate_rules(rules_value, errors)

	# Linked resources: templates -> weapons -> attacks and abilities -> effects and projectiles.
	for consumable: AbilityDefinition in rules_value.consumables:
		if consumable != null:
			_add_unique(ability_defs, consumable)
	if rules_value.default_template != null:
		_add_unique(template_defs, rules_value.default_template)
	for template_res: Resource in template_defs:
		for weapon_def: WeaponDefinition in (template_res as EquipmentTemplate).weapons:
			if weapon_def != null:
				_add_unique(weapon_defs, weapon_def)
	for weapon_res: Resource in weapon_defs:
		var weapon_def: WeaponDefinition = weapon_res as WeaponDefinition
		for attack_def: AttackDefinition in weapon_def.light_combo:
			if attack_def != null:
				_add_unique(attack_defs, attack_def)
		if weapon_def.heavy_attack != null:
			_add_unique(attack_defs, weapon_def.heavy_attack)
		for ability_def: AbilityDefinition in weapon_def.abilities:
			if ability_def != null:
				_add_unique(ability_defs, ability_def)
		for pool_def: AbilityDefinition in weapon_def.ability_pool:
			if pool_def != null:
				_add_unique(ability_defs, pool_def)
	for status_def: StatusEffectDefinition in rules_value.statuses:
		_add_if_set(status_defs, status_def)
	for ability_res: Resource in ability_defs:
		var ability_def: AbilityDefinition = ability_res as AbilityDefinition
		_add_if_set(projectile_defs, ability_def.projectile)
		_add_if_set(status_defs, ability_def.target_status)
		_add_if_set(status_defs, ability_def.self_status)
		_add_applications(status_defs, ability_def.target_statuses)
		_add_applications(status_defs, ability_def.self_statuses)
	for attack_res: Resource in attack_defs:
		var attack_def: AttackDefinition = attack_res as AttackDefinition
		_add_if_set(projectile_defs, attack_def.projectile)
		_add_if_set(status_defs, attack_def.on_hit_status)
		_add_applications(status_defs, attack_def.on_hit_statuses)

	# IDs: 1..n in alphabetical order in each space; a repeated id is an error and the duplicate is
	# discarded.
	var named_statuses: Array[Resource] = _sorted_unique(status_defs, "efecto", "un efecto", errors)
	var named_projectiles: Array[Resource] = _sorted_unique(projectile_defs, "proyectil",
			"un proyectil", errors)
	var named_attacks: Array[Resource] = _sorted_unique(attack_defs, "ataque", "un ataque", errors)
	var named_abilities: Array[Resource] = _sorted_unique(ability_defs, "habilidad",
			"una habilidad", errors)
	var named_weapons: Array[Resource] = _sorted_unique(weapon_defs, "arma", "un arma", errors)
	var named_templates: Array[Resource] = _sorted_unique(template_defs, "plantilla",
			"una plantilla", errors)
	_check_count(named_statuses.size(), _MAX_U8_IDS, "efectos", errors)
	_check_count(named_templates.size(), _MAX_U8_IDS, "plantillas", errors)
	_check_count(named_attacks.size(), CombatSource.MAX_ID, "ataques", errors)
	_check_count(named_abilities.size(), CombatSource.MAX_ID, "habilidades", errors)
	_check_count(named_weapons.size(), _MAX_U16_IDS, "armas", errors)
	_check_count(named_projectiles.size(), _MAX_U16_IDS, "proyectiles", errors)
	var status_by_def: Dictionary[Resource, int] = _ids_by_def(named_statuses,
			tables_out.status_ids)
	var projectile_by_def: Dictionary[Resource, int] = _ids_by_def(named_projectiles,
			tables_out.projectile_ids)
	var attack_by_def: Dictionary[Resource, int] = _ids_by_def(named_attacks, tables_out.attack_ids)
	var ability_by_def: Dictionary[Resource, int] = _ids_by_def(named_abilities,
			tables_out.ability_ids)
	var weapon_by_def: Dictionary[Resource, int] = _ids_by_def(named_weapons, tables_out.weapon_ids)
	var _template_by_def: Dictionary[Resource, int] = _ids_by_def(named_templates,
			tables_out.template_ids)

	# Conversion to ticks.
	for i: int in named_statuses.size():
		tables_out.statuses.append(_convert_status(named_statuses[i] as StatusEffectDefinition,
				i + 1, errors))
	for i: int in named_projectiles.size():
		tables_out.projectiles.append(_convert_projectile(
				named_projectiles[i] as ProjectileDefinition, i + 1, errors))
	for i: int in named_attacks.size():
		tables_out.attacks.append(_convert_attack(named_attacks[i] as AttackDefinition, i + 1,
				status_by_def, projectile_by_def, errors))

	# Owners of abilities: a weapon and a slot, or a consumable; never two.
	var owners: Dictionary[Resource, Vector2i] = {}
	for weapon_index: int in named_weapons.size():
		var weapon_def: WeaponDefinition = named_weapons[weapon_index] as WeaponDefinition
		for slot: int in weapon_def.abilities.size():
			var ability_def: AbilityDefinition = weapon_def.abilities[slot]
			if ability_def == null or slot >= _MAX_ABILITIES:
				continue
			_claim_ability(owners, ability_def, Vector2i(weapon_index + 1, slot), errors)
	for index: int in rules_value.consumables.size():
		var consumable: AbilityDefinition = rules_value.consumables[index]
		if consumable == null:
			continue
		if ability_by_def.has(consumable) and index < CombatState.CONSUMABLE_SLOTS:
			tables_out.consumable_ids[index] = ability_by_def[consumable]
		_claim_ability(owners, consumable, Vector2i(0, -1 - index), errors)
	for i: int in named_abilities.size():
		var ability_def: AbilityDefinition = named_abilities[i] as AbilityDefinition
		# No owner (loose in the folder): neither slot nor consumable.
		tables_out.abilities.append(_convert_ability(ability_def, i + 1,
				owners.get(ability_def, _NO_OWNER), tables_out, status_by_def,
				projectile_by_def, errors))

	for i: int in named_weapons.size():
		tables_out.weapons.append(_convert_weapon(named_weapons[i] as WeaponDefinition, i + 1,
				attack_by_def, ability_by_def, rules_value, errors))

	for i: int in named_templates.size():
		var template_def: EquipmentTemplate = named_templates[i] as EquipmentTemplate
		tables_out.templates.append(template_def)
		var weapons: PackedInt32Array = _convert_template(template_def, weapon_by_def, errors)
		tables_out.template_weapon_ids.append(weapons)
		tables_out.template_charges.append(_template_charges(template_def, errors))
	if rules_value.default_template != null:
		tables_out.default_template_id = tables_out.template_ids.get(
				rules_value.default_template.id, 0)

	if tables_out.bands != null:
		for weapon_ticks: WeaponTicks in tables_out.weapons:
			if weapon_ticks.balance_band != &"" \
					and tables_out.bands.band(weapon_ticks.balance_band) == null:
				errors.append("arma %s: la banda %s no existe en WeaponBalanceBands" % [
					weapon_ticks.name, weapon_ticks.balance_band,
				])
	tables_out.errors = errors
	tables_out.prediction_hash = _compute_hash(tables_out)
	return tables_out


# --- Rules and validation ---------------------------------------------------------------------

static func _validate_rules(rules_value: CombatRules, errors: PackedStringArray) -> void:
	if rules_value.stamina_max < 1 or rules_value.stamina_max > _MAX_STAMINA:
		errors.append("stamina_max fuera de rango (1-%d): %d" % [
			_MAX_STAMINA, rules_value.stamina_max,
		])
	if rules_value.stamina_regen_per_tick < 0 or rules_value.exhausted_regen_per_tick < 0:
		errors.append("la regeneración de resistencia no puede ser negativa")
	if rules_value.stamina_regen_delay_s < 0.0:
		errors.append("stamina_regen_delay_s negativo")
	if rules_value.exhausted_exit_threshold < 0 \
			or rules_value.exhausted_exit_threshold >= rules_value.stamina_max:
		errors.append("exhausted_exit_threshold debe estar entre 0 y stamina_max")
	if rules_value.hold_to_heavy_ticks < 1 or rules_value.hold_to_heavy_ticks > 255:
		errors.append("hold_to_heavy_ticks fuera de rango (1-255)")
	if rules_value.input_buffer_ticks < 1 or rules_value.input_buffer_ticks > _MAX_BUFFER_TICKS:
		errors.append("input_buffer_ticks fuera de rango (1-%d)" % _MAX_BUFFER_TICKS)
	if rules_value.parry_window_ticks < 0 \
			or rules_value.parry_cooldown_ticks < rules_value.parry_window_ticks:
		errors.append("la ventana de parada no puede ser mayor que su enfriamiento")
	if rules_value.health_max < 1:
		errors.append("health_max debe ser positivo")
	if rules_value.structure_slash_multiplier < 0.0 or rules_value.structure_pierce_multiplier < 0.0 \
			or rules_value.structure_blunt_multiplier < 0.0 \
			or rules_value.structure_elemental_multiplier < 0.0 \
					or rules_value.structure_frost_multiplier < 0.0 or rules_value.structure_radiant_multiplier < 0.0:
		errors.append("los multiplicadores contra estructuras no pueden ser negativos")
	if rules_value.armor_reference < 0 or rules_value.armor_reference_elemental < 0:
		errors.append("la armadura de referencia no puede ser negativa")
	# Phase 4 (docs/abilities.md, section 2.1).
	if seconds_to_ticks(rules_value.swap_s) < 1:
		errors.append("swap_s debe durar al menos un tick")
	if seconds_to_ticks(rules_value.revive_s) < 1 or seconds_to_ticks(rules_value.execute_s) < 1:
		errors.append("revive_s y execute_s deben durar al menos un tick")
	if rules_value.swap_move_scale < 0.0 or rules_value.downed_move_scale < 0.0 \
			or rules_value.downed_turn_rate < 0.0:
		errors.append("movimiento o giro del cambio de arma o del derribado negativos")
	if rules_value.consumables.size() != 0 \
			and rules_value.consumables.size() != CombatState.CONSUMABLE_SLOTS:
		errors.append("consumables debe tener exactamente %d habilidades (tiene %d)" % [
			CombatState.CONSUMABLE_SLOTS, rules_value.consumables.size(),
		])
	for consumable: AbilityDefinition in rules_value.consumables:
		if consumable == null:
			errors.append("consumables tiene una habilidad vacía")
	if rules_value.consumable_cooldown_s < 0.0:
		errors.append("consumable_cooldown_s negativo")
	if rules_value.aim_pivot_height < 0.0 or rules_value.muzzle_height < 0.0 \
			or rules_value.aim_range_m <= 0.0 or rules_value.aim_converge_deg < 0.0 \
			or rules_value.aim_converge_deg > 90.0:
		errors.append("parámetros de puntería fuera de rango")
	if rules_value.downed_health < 1 or rules_value.revived_health < 1 \
			or rules_value.downed_s < 0.0:
		errors.append("vida o tiempo de derribado fuera de rango")
	if rules_value.interact_range_m < 0.0 \
			or rules_value.interact_keep_range_m < rules_value.interact_range_m:
		errors.append("interact_keep_range_m debe ser al menos interact_range_m")
	if rules_value.ability_block_angle_deg < 0.0 or rules_value.ability_block_angle_deg > 360.0 \
			or rules_value.ability_block_stamina_per_damage < 0.0:
		errors.append("bloqueo de las habilidades fuera de rango")
	if rules_value.max_projectiles_per_shooter < 1 \
			or rules_value.max_projectiles_per_zone < rules_value.max_projectiles_per_shooter:
		errors.append("topes de proyectiles fuera de rango (1 <= por tirador <= por zona)")


# Adds [param item] to [param list] if it was not already there (the same object).
static func _add_unique(list: Array[Resource], item: Resource) -> void:
	if not list.has(item):
		list.append(item)


# The conversion of a list of [StatusApplication] (a null one or one with no status is an error).
static func _application_ticks(applications: Array[StatusApplication], status_by_def: Dictionary[Resource, int],
		label: String, errors: PackedStringArray) -> Array[StatusApplicationTicks]:
	var converted: Array[StatusApplicationTicks] = []
	for application: StatusApplication in applications:
		if application == null or application.status == null:
			errors.append("%s: una aplicación de efecto no tiene efecto" % label)
			continue
		if application.magnitude < 0.0 or application.magnitude > 1.0 or application.duration_s < 0.0 \
				or application.stacks < 1 or application.stacks > 10:
			errors.append("%s: aplicación de %s fuera de rango (magnitud 0-1, duración >= 0, 1-10 acumulaciones)"
					% [label, application.status.id])
		var ticks := StatusApplicationTicks.new()
		ticks.status_id = _id_of(status_by_def, application.status)
		ticks.magnitude = application.magnitude
		ticks.duration_ticks = seconds_to_ticks(application.duration_s)
		ticks.stacks = clampi(application.stacks, 1, 10)
		converted.append(ticks)
	return converted


static func _add_applications(list: Array[Resource], applications: Array[StatusApplication]) -> void:
	for application: StatusApplication in applications:
		if application != null:
			_add_if_set(list, application.status)


static func _add_if_set(list: Array[Resource], item: Resource) -> void:
	if item != null:
		_add_unique(list, item)


# Resources with an id (a StringName in the "id" property), sorted by id; if two different objects
# share an id, a warning is issued and the first one is kept. [param kind] and [param article] name
# the errors ("repeated attack id", "an attack has no id").
static func _sorted_unique(definitions: Array[Resource], kind: String, article: String,
		errors: PackedStringArray) -> Array[Resource]:
	var sorted: Array[Resource] = []
	for definition: Resource in definitions:
		if StringName(definition.get("id")) == &"":
			errors.append("%s no tiene id" % article)
		else:
			sorted.append(definition)
	sorted.sort_custom(func(a: Resource, b: Resource) -> bool:
		return String(a.get("id")) < String(b.get("id")))
	var unique: Array[Resource] = []
	for definition: Resource in sorted:
		if not unique.is_empty() \
				and StringName(unique[unique.size() - 1].get("id")) == StringName(definition.get("id")):
			errors.append("id de %s repetido: %s" % [kind, definition.get("id")])
			continue
		unique.append(definition)
	return unique


# Assigns the IDs (1..n) of [param named] in [param ids_by_name] and returns each object's ID.
static func _ids_by_def(named: Array[Resource],
		ids_by_name: Dictionary[StringName, int]) -> Dictionary[Resource, int]:
	var by_def: Dictionary[Resource, int] = {}
	for i: int in named.size():
		by_def[named[i]] = i + 1
		ids_by_name[StringName(named[i].get("id"))] = i + 1
	return by_def


# ID of [param resource] in [param by_def], or 0 if it is null or not there.
static func _id_of(by_def: Dictionary[Resource, int], resource: Resource) -> int:
	if resource == null:
		return 0
	return by_def.get(resource, 0)


static func _check_count(count: int, maximum: int, what: String, errors: PackedStringArray) -> void:
	if count > maximum:
		errors.append("hay %d %s y caben %d" % [count, what, maximum])


# Records the owner of an ability: (weapon ID, slot) or (0, -1 - consumable index). An
# ability can only be in one weapon and one slot, or in the consumables.
static func _claim_ability(owners: Dictionary[Resource, Vector2i], ability_def: AbilityDefinition,
		owner: Vector2i, errors: PackedStringArray) -> void:
	if owners.has(ability_def):
		errors.append("la habilidad %s está en más de un arma o ranura o en los consumibles"
				% ability_def.id)
		return
	owners[ability_def] = owner


# --- Conversion to ticks ----------------------------------------------------------------------

static func _convert_attack(definition: AttackDefinition, id: int,
		status_by_def: Dictionary[Resource, int], projectile_by_def: Dictionary[Resource, int],
		errors: PackedStringArray) -> AttackTicks:
	var ticks := AttackTicks.new()
	var label: String = "ataque %s" % definition.id
	ticks.id = id
	ticks.name = definition.id
	ticks.heavy = definition.heavy
	ticks.windup_ticks = seconds_to_ticks(definition.windup_s)
	ticks.active_ticks = seconds_to_ticks(definition.active_s)
	ticks.recovery_ticks = seconds_to_ticks(definition.recovery_s)
	ticks.total_ticks = ticks.windup_ticks + ticks.active_ticks + ticks.recovery_ticks
	ticks.combo_window_ticks = seconds_to_ticks(definition.combo_window_s)
	ticks.cancel_to_dodge_from_ticks = seconds_to_ticks(definition.cancel_to_dodge_from_s)
	ticks.stamina_cost = definition.stamina_cost
	ticks.lunge_speed = definition.lunge_speed
	ticks.turn_rate = definition.turn_rate
	ticks.move_speed_scale = definition.move_speed_scale
	ticks.charge_min_ticks = seconds_to_ticks(definition.charge_min_s)
	ticks.charge_max_ticks = seconds_to_ticks(definition.charge_max_s)
	ticks.charge_move_scale = definition.charge_move_scale
	ticks.charge_turn_rate = definition.charge_turn_rate
	ticks.projectile_id = _id_of(projectile_by_def, definition.projectile)
	ticks.projectile_speed_mps = definition.projectile_speed_mps
	ticks.charge_speed_scale = definition.charge_speed_scale
	ticks.shape = definition.shape
	ticks.base_damage = definition.base_damage
	ticks.damage_type = definition.damage_type
	ticks.hyper_armor = definition.hyper_armor
	ticks.unblockable = definition.unblockable
	ticks.stagger_ticks = seconds_to_ticks(definition.stagger_s)
	ticks.knockback_speed = definition.knockback_speed
	ticks.charge_damage_scale = definition.charge_damage_scale
	ticks.stun_ticks = seconds_to_ticks(definition.stun_s)
	ticks.on_hit_status_id = _id_of(status_by_def, definition.on_hit_status)
	ticks.on_hit_status_applications = definition.on_hit_status_applications
	ticks.on_hit_statuses = _application_ticks(definition.on_hit_statuses, status_by_def, label, errors)

	if definition.windup_s < 0.0 or definition.active_s < 0.0 or definition.recovery_s < 0.0:
		errors.append("%s: las duraciones no pueden ser negativas" % label)
	if ticks.total_ticks < 1:
		errors.append("%s: dura 0 ticks" % label)
	if ticks.combo_window_ticks < 0 or ticks.combo_window_ticks > ticks.recovery_ticks:
		errors.append("%s: la ventana de combo debe caber en la recuperación" % label)
	if ticks.cancel_to_dodge_from_ticks < 0 or ticks.cancel_to_dodge_from_ticks > ticks.total_ticks:
		errors.append("%s: cancel_to_dodge_from_s fuera de la duración" % label)
	if definition.stamina_cost < 0 or definition.stamina_cost > 1000:
		errors.append("%s: stamina_cost fuera de rango (0-1000)" % label)
	if definition.move_speed_scale < 0.0 or definition.turn_rate < 0.0 \
			or definition.lunge_speed < 0.0:
		errors.append("%s: velocidad, giro o avance negativos" % label)
	if definition.shape == null and definition.projectile == null:
		errors.append("%s: falta la forma del golpe (o un proyectil)" % label)
	if definition.base_damage < 0:
		errors.append("%s: daño base negativo" % label)
	if definition.damage_type < 0 or definition.damage_type > _MAX_DAMAGE_TYPE:
		errors.append("%s: damage_type fuera de rango (0-%d)" % [label, _MAX_DAMAGE_TYPE])
	if definition.stagger_s < 0.0 or definition.knockback_speed < 0.0 \
			or definition.knockback_speed > 300.0:
		errors.append("%s: tambaleo o empuje fuera de rango" % label)
	if definition.stun_s < 0.0:
		errors.append("%s: aturdimiento negativo" % label)
	if definition.projectile != null:
		var top_speed: float = definition.projectile_speed_mps \
				* maxf(definition.charge_speed_scale, 1.0)
		if definition.projectile_speed_mps <= 0.0 or top_speed > _MAX_PROJECTILE_SPEED:
			errors.append("%s: velocidad del proyectil fuera de rango (0-%.2f m/s)" % [
				label, _MAX_PROJECTILE_SPEED,
			])
	if definition.on_hit_status_applications < 1 or definition.on_hit_status_applications > 10:
		errors.append("%s: on_hit_status_applications debe estar entre 1 y 10" % label)
	if definition.heavy:
		if ticks.charge_min_ticks < 1 or ticks.charge_max_ticks < ticks.charge_min_ticks \
				or ticks.charge_max_ticks > _MAX_CHARGE_TICKS:
			errors.append("%s: la carga debe cumplir 0 < mínima <= máxima <= %d ticks" % [
				label, _MAX_CHARGE_TICKS,
			])
		if definition.charge_move_scale < 0.0 or definition.charge_turn_rate < 0.0:
			errors.append("%s: movimiento o giro de la carga negativos" % label)
		if definition.charge_damage_scale < 1.0:
			errors.append("%s: charge_damage_scale no puede ser menor que 1" % label)
		if definition.charge_speed_scale < 1.0:
			errors.append("%s: charge_speed_scale no puede ser menor que 1" % label)
	return ticks


static func _convert_weapon(definition: WeaponDefinition, id: int,
		attack_by_def: Dictionary[Resource, int], ability_by_def: Dictionary[Resource, int],
		rules_value: CombatRules, errors: PackedStringArray) -> WeaponTicks:
	var ticks := WeaponTicks.new()
	var label: String = "arma %s" % definition.id
	ticks.id = id
	ticks.name = definition.id
	ticks.block_move_scale = definition.block_move_scale
	ticks.block_turn_rate = definition.block_turn_rate
	ticks.block_angle_deg = definition.block_angle_deg
	ticks.block_mitigation = definition.block_mitigation
	ticks.block_stamina_per_damage = definition.block_stamina_per_damage
	ticks.can_block = definition.can_block
	_convert_weapon_v2(definition, ticks, ability_by_def, label, errors)

	if definition.light_combo.size() < 1 or definition.light_combo.size() > _MAX_LIGHT_COMBO:
		errors.append("%s: el combo ligero debe tener de 1 a %d golpes (tiene %d)" % [
			label, _MAX_LIGHT_COMBO, definition.light_combo.size(),
		])
	for attack_def: AttackDefinition in definition.light_combo:
		if attack_def == null or not attack_by_def.has(attack_def):
			errors.append("%s: un golpe del combo no está en el catálogo" % label)
			ticks.light_ids.append(0)
			continue
		if attack_def.heavy:
			errors.append("%s: %s está en el combo ligero pero es un ataque fuerte" % [
				label, attack_def.id,
			])
		ticks.light_ids.append(attack_by_def[attack_def])
	if definition.heavy_attack == null or not attack_by_def.has(definition.heavy_attack):
		errors.append("%s: falta el ataque fuerte" % label)
	else:
		if not definition.heavy_attack.heavy:
			errors.append("%s: el ataque fuerte %s no tiene heavy = true" % [
				label, definition.heavy_attack.id,
			])
		ticks.heavy_id = attack_by_def[definition.heavy_attack]
		if definition.heavy_attack.stamina_cost > rules_value.stamina_max:
			errors.append("%s: el ataque fuerte cuesta más que la resistencia máxima" % label)

	ticks.ability_ids = PackedInt32Array([0, 0, 0])
	if definition.abilities.size() > _MAX_ABILITIES:
		errors.append("%s: tiene %d habilidades y caben %d" % [
			label, definition.abilities.size(), _MAX_ABILITIES,
		])
	for slot: int in mini(definition.abilities.size(), _MAX_ABILITIES):
		var ability_def: AbilityDefinition = definition.abilities[slot]
		if ability_def == null:
			continue
		if not ability_by_def.has(ability_def):
			errors.append("%s: la habilidad de la ranura %d no está en el catálogo" % [
				label, slot + 1,
			])
			continue
		ticks.ability_ids[slot] = ability_by_def[ability_def]

	if definition.block_mitigation < 0.0 or definition.block_mitigation > 1.0:
		errors.append("%s: block_mitigation fuera de rango (0-1)" % label)
	if definition.block_angle_deg < 0.0 or definition.block_angle_deg > 360.0:
		errors.append("%s: block_angle_deg fuera de rango (0-360)" % label)
	if definition.block_move_scale < 0.0 or definition.block_turn_rate < 0.0 \
			or definition.block_stamina_per_damage < 0.0:
		errors.append("%s: parámetros de bloqueo negativos" % label)

	if definition.dodge == null:
		errors.append("%s: falta la esquiva" % label)
		ticks.dodge = DodgeTicks.new()
	else:
		ticks.dodge = _bake_dodge(definition.dodge, label, rules_value, errors)
	return ticks


# Converts the dodge to ticks and bakes its curve: each tick's speed comes from the curve
# sampled at the center of the tick and is scaled so that the sum of v / 60 is distance_m.
static func _bake_dodge(definition: DodgeDefinition, label: String, rules_value: CombatRules,
		errors: PackedStringArray) -> DodgeTicks:
	var ticks := DodgeTicks.new()
	ticks.duration_ticks = seconds_to_ticks(definition.duration_s)
	ticks.invulnerable_from_ticks = seconds_to_ticks(definition.invulnerable_from_s)
	ticks.invulnerable_to_ticks = seconds_to_ticks(definition.invulnerable_to_s)
	ticks.distance_m = definition.distance_m
	ticks.stamina_cost = definition.stamina_cost
	ticks.cancel_to_attack_from_ticks = seconds_to_ticks(definition.cancel_to_attack_from_s)

	if ticks.duration_ticks < 1:
		errors.append("%s: la esquiva dura 0 ticks" % label)
	if ticks.invulnerable_from_ticks < 0 \
			or ticks.invulnerable_to_ticks < ticks.invulnerable_from_ticks \
			or ticks.invulnerable_to_ticks > ticks.duration_ticks:
		errors.append("%s: la invulnerabilidad debe cumplir 0 <= desde <= hasta <= duración"
				% label)
	if ticks.cancel_to_attack_from_ticks < 0 \
			or ticks.cancel_to_attack_from_ticks > ticks.duration_ticks:
		errors.append("%s: cancel_to_attack_from_s fuera de la duración" % label)
	if definition.distance_m < 0.0:
		errors.append("%s: distancia de esquiva negativa" % label)
	if definition.stamina_cost < 0 or definition.stamina_cost > 1000 \
			or definition.stamina_cost > rules_value.stamina_max:
		errors.append("%s: coste de la esquiva fuera de rango" % label)
	if definition.speed_curve == null:
		errors.append("%s: falta la curva de velocidad de la esquiva" % label)
	elif definition.distance_m > 0.0 and maxi(ticks.duration_ticks, 0) > 0 \
			and _curve_total(definition.speed_curve, ticks.duration_ticks) <= 0.0:
		errors.append("%s: la curva de la esquiva no tiene velocidad" % label)
	ticks.speeds = _bake_curve(definition.speed_curve, maxi(ticks.duration_ticks, 0),
			definition.distance_m)
	return ticks


# Bakes [param curve] (null = flat) into [param count] speeds (f32) whose sum of v / 60 is
# [param distance]: each tick samples the curve at its center.
static func _bake_curve(curve: Curve, count: int, distance: float) -> PackedFloat32Array:
	var speeds := PackedFloat32Array()
	speeds.resize(count)
	var total: float = _curve_total(curve, count)
	var scale: float = 0.0
	if total > 0.0:
		scale = distance * TICK_RATE / total
	for i: int in count:
		speeds[i] = _to_f32(_curve_sample(curve, i, count) * scale)
	return speeds


static func _curve_total(curve: Curve, count: int) -> float:
	var total: float = 0.0
	for i: int in count:
		total += _curve_sample(curve, i, count)
	return total


static func _curve_sample(curve: Curve, index: int, count: int) -> float:
	if curve == null:
		return 1.0
	return maxf(curve.sample((index + 0.5) / float(count)), 0.0)


static func _convert_ability(definition: AbilityDefinition, id: int, owner: Vector2i,
		tables_in: CombatTables, status_by_def: Dictionary[Resource, int],
		projectile_by_def: Dictionary[Resource, int], errors: PackedStringArray) -> AbilityTicks:
	var ticks := AbilityTicks.new()
	var rules_value: CombatRules = tables_in.rules
	var label: String = "habilidad %s" % definition.id
	ticks.id = id
	ticks.name = definition.id
	if owner.y >= 0:
		ticks.weapon_id = owner.x
		ticks.slot = owner.y
	elif owner.y >= -CombatState.CONSUMABLE_SLOTS:
		ticks.consumable_index = -1 - owner.y
	ticks.cast_ticks = seconds_to_ticks(definition.cast_s)
	ticks.active_ticks = seconds_to_ticks(definition.active_s)
	ticks.recovery_ticks = seconds_to_ticks(definition.recovery_s)
	ticks.total_ticks = ticks.cast_ticks + ticks.active_ticks + ticks.recovery_ticks
	ticks.cooldown_ticks = seconds_to_ticks(definition.cooldown_s)
	ticks.channel = definition.channel
	ticks.channel_hold = definition.channel_hold
	ticks.channel_breaks_on_move = definition.channel_breaks_on_move
	var recovery_from: int = ticks.cast_ticks + ticks.active_ticks
	ticks.cancel_to_dodge_from_ticks = recovery_from
	if definition.cancel_to_dodge_from_s >= 0.0:
		ticks.cancel_to_dodge_from_ticks = seconds_to_ticks(definition.cancel_to_dodge_from_s)
	ticks.cancel_to_attack_from_ticks = recovery_from
	if definition.cancel_to_attack_from_s >= 0.0:
		ticks.cancel_to_attack_from_ticks = seconds_to_ticks(definition.cancel_to_attack_from_s)
	ticks.move_speed_scale = definition.move_speed_scale
	ticks.turn_rate = definition.turn_rate
	ticks.lunge_speed = definition.lunge_speed
	ticks.dash_distance_m = definition.dash_distance_m
	ticks.dash_direction = definition.dash_direction
	ticks.usable_in_air = definition.usable_in_air
	ticks.stamina_restore = definition.stamina_restore
	ticks.blocks = definition.blocks
	ticks.projectile_id = _id_of(projectile_by_def, definition.projectile)
	ticks.projectile_count = definition.projectile_count
	ticks.projectile_spread_deg = definition.projectile_spread_deg
	ticks.projectile_speed_mps = definition.projectile_speed_mps
	ticks.self_status_id = _id_of(status_by_def, definition.self_status)
	ticks.self_status_applications = definition.self_status_applications
	ticks.self_statuses = _application_ticks(definition.self_statuses, status_by_def, label, errors)
	ticks.self_heal = definition.self_heal
	ticks.interrupt_on_damage = definition.interrupt_on_damage
	ticks.wall_half_extents = definition.wall_half_extents
	ticks.wall_forward_m = definition.wall_forward_m
	if definition.dash_distance_m > 0.0:
		ticks.dash_from_ticks = seconds_to_ticks(definition.dash_from_s)
		ticks.dash_to_ticks = seconds_to_ticks(definition.dash_to_s)
		ticks.dash_speeds = _bake_curve(definition.dash_curve,
				maxi(ticks.dash_to_ticks - ticks.dash_from_ticks, 0), definition.dash_distance_m)

	# Synthesized hit: the ability's windows (windup = cast) and its server-only fields; its id is the
	# ability's source.
	var hit := AttackTicks.new()
	hit.id = CombatSource.make(CombatSource.Kind.ABILITY, id)
	hit.name = definition.id
	hit.windup_ticks = ticks.cast_ticks
	hit.active_ticks = ticks.active_ticks
	hit.recovery_ticks = ticks.recovery_ticks
	hit.total_ticks = ticks.total_ticks
	hit.cancel_to_dodge_from_ticks = ticks.cancel_to_dodge_from_ticks
	hit.move_speed_scale = ticks.move_speed_scale
	hit.turn_rate = ticks.turn_rate
	hit.lunge_speed = ticks.lunge_speed
	hit.projectile_id = ticks.projectile_id
	hit.projectile_speed_mps = ticks.projectile_speed_mps
	hit.shape = definition.shape
	hit.base_damage = definition.base_damage
	hit.damage_type = definition.damage_type
	hit.hyper_armor = definition.hyper_armor
	hit.unblockable = definition.unblockable
	hit.stagger_ticks = seconds_to_ticks(definition.stagger_s)
	hit.stun_ticks = seconds_to_ticks(definition.stun_s)
	hit.knockback_speed = definition.knockback_speed
	hit.on_hit_status_id = _id_of(status_by_def, definition.target_status)
	hit.on_hit_status_applications = definition.target_status_applications
	hit.on_hit_statuses = _application_ticks(definition.target_statuses, status_by_def, label, errors)
	ticks.hit = hit

	# Validation (docs/abilities.md, section 2.2).
	if definition.cast_s < 0.0 or definition.active_s < 0.0 or definition.recovery_s < 0.0 \
			or definition.cooldown_s < 0.0:
		errors.append("%s: las duraciones no pueden ser negativas" % label)
	if ticks.active_ticks < 1:
		errors.append("%s: el activo debe durar al menos un tick (el del compromiso)" % label)
	if definition.target_status_applications < 1 or definition.target_status_applications > 10 \
			or definition.self_status_applications < 1 or definition.self_status_applications > 10:
		errors.append("%s: las aplicaciones de efecto deben estar entre 1 y 10" % label)
	if ticks.channel and ticks.recovery_ticks != 0:
		errors.append("%s: una canalización no lleva recuperación" % label)
	if ticks.is_consumable():
		if ticks.cooldown_ticks != 0:
			errors.append("%s: un consumible no lleva reutilización propia (cooldown_s 0)" % label)
		if tables_in.consumable_cooldown_ticks < ticks.total_ticks + AbilityTicks.REARM_TICKS:
			errors.append("%s: la reutilización compartida debe ser al menos su duración + %d ticks"
					% [label, AbilityTicks.REARM_TICKS])
		if not definition.interrupt_on_damage:
			errors.append("%s: un consumible lleva interrupt_on_damage" % label)
	elif ticks.cooldown_ticks < ticks.total_ticks + AbilityTicks.REARM_TICKS:
		# This way two consecutive uses of the same slot (or two consumables) leave REARM_TICKS in NONE in between.
		errors.append("%s: la reutilización debe ser al menos la duración + %d ticks"
				% [label, AbilityTicks.REARM_TICKS])
	if ticks.cancel_to_dodge_from_ticks < 0 or ticks.cancel_to_dodge_from_ticks > ticks.total_ticks \
			or ticks.cancel_to_attack_from_ticks < 0 \
			or ticks.cancel_to_attack_from_ticks > ticks.total_ticks:
		errors.append("%s: cancelaciones fuera de la duración" % label)
	if definition.move_speed_scale < 0.0 or definition.turn_rate < 0.0 \
			or definition.lunge_speed < 0.0:
		errors.append("%s: velocidad, giro o avance negativos" % label)
	if definition.dash_distance_m < 0.0:
		errors.append("%s: distancia del avance negativa" % label)
	elif definition.dash_distance_m > 0.0 and (ticks.dash_from_ticks < 0 \
			or ticks.dash_to_ticks <= ticks.dash_from_ticks \
			or ticks.dash_to_ticks > ticks.total_ticks):
		errors.append("%s: la ventana del avance debe caber en la habilidad" % label)
	elif definition.dash_distance_m > 0.0 and _curve_total(definition.dash_curve,
			ticks.dash_to_ticks - ticks.dash_from_ticks) <= 0.0:
		errors.append("%s: la curva del avance no tiene velocidad" % label)
	if definition.dash_direction < 0 or definition.dash_direction > 2:
		errors.append("%s: dash_direction fuera de rango (0-2)" % label)
	if definition.stamina_restore < 0 or definition.stamina_restore > rules_value.stamina_max:
		errors.append("%s: stamina_restore fuera de rango" % label)
	if definition.projectile_count < 1 or definition.projectile_count > _MAX_PROJECTILE_COUNT:
		errors.append("%s: projectile_count fuera de rango (1-%d)" % [label, _MAX_PROJECTILE_COUNT])
	if definition.projectile_spread_deg < 0.0:
		errors.append("%s: projectile_spread_deg negativo" % label)
	if definition.projectile != null and (definition.projectile_speed_mps <= 0.0 \
			or definition.projectile_speed_mps > _MAX_PROJECTILE_SPEED):
		errors.append("%s: velocidad del proyectil fuera de rango (0-%.2f m/s)" % [
			label, _MAX_PROJECTILE_SPEED,
		])
	if definition.base_damage < 0 or definition.self_heal < 0:
		errors.append("%s: daño o curación negativos" % label)
	if definition.damage_type < 0 or definition.damage_type > _MAX_DAMAGE_TYPE:
		errors.append("%s: damage_type fuera de rango (0-%d)" % [label, _MAX_DAMAGE_TYPE])
	if definition.stagger_s < 0.0 or definition.knockback_speed < 0.0 \
			or definition.knockback_speed > 300.0:
		errors.append("%s: tambaleo o empuje fuera de rango" % label)
	if definition.stun_s < 0.0:
		errors.append("%s: aturdimiento negativo" % label)
	if definition.wall_half_extents.x < 0.0 or definition.wall_half_extents.y < 0.0 \
			or definition.wall_half_extents.z < 0.0:
		errors.append("%s: wall_half_extents negativo" % label)
	return ticks


static func _convert_status(definition: StatusEffectDefinition, id: int,
		errors: PackedStringArray) -> StatusTicks:
	var ticks := StatusTicks.new()
	var label: String = "efecto %s" % definition.id
	ticks.id = id
	ticks.name = definition.id
	ticks.kind = definition.kind
	ticks.move_speed_scale = definition.move_speed_scale
	ticks.duration_ticks = seconds_to_ticks(definition.duration_s)
	ticks.stacking = definition.stacking
	ticks.max_stacks = definition.max_stacks
	ticks.pulse_ticks = seconds_to_ticks(definition.pulse_every_s)
	ticks.pulse_amount = definition.pulse_amount
	ticks.damage_type = definition.damage_type
	ticks.magnitude = definition.magnitude

	if definition.kind < 0 or definition.kind >= StatusEffectDefinition.Kind.size():
		errors.append("%s: kind fuera de rango" % label)
	if definition.stacking < 0 or definition.stacking >= StatusEffectDefinition.Stacking.size():
		errors.append("%s: stacking fuera de rango" % label)
	if definition.max_stacks < 1 or definition.max_stacks > 255:
		errors.append("%s: max_stacks fuera de rango (1-255)" % label)
	if ticks.duration_ticks < 1:
		errors.append("%s: dura 0 ticks" % label)
	if definition.kind == StatusEffectDefinition.Kind.ROOT and definition.move_speed_scale != 0.0:
		errors.append("%s: ROOT lleva move_speed_scale 0" % label)
	if definition.kind == StatusEffectDefinition.Kind.SLOW and definition.move_speed_scale <= 0.0:
		errors.append("%s: SLOW lleva move_speed_scale > 0" % label)
	if definition.pulse_amount < 0:
		errors.append("%s: pulse_amount negativo" % label)
	if _is_fraction_kind(definition.kind) and (definition.magnitude <= 0.0 or definition.magnitude > 1.0):
		errors.append("%s: magnitude debe estar en (0, 1]" % label)
	if (definition.kind == StatusEffectDefinition.Kind.UNSTOPPABLE or _is_fraction_kind(definition.kind)) \
			and definition.pulse_amount != 0:
		errors.append("%s: este tipo de efecto no lleva pulsos" % label)
	if ticks.has_pulses():
		if ticks.pulse_ticks < 1:
			errors.append("%s: los pulsos deben separarse al menos un tick" % label)
		elif ticks.duration_ticks % ticks.pulse_ticks != 0:
			errors.append("%s: la duración debe ser múltiplo exacto de los pulsos (%d y %d ticks)"
					% [label, ticks.duration_ticks, ticks.pulse_ticks])
	if definition.damage_type < 0 or definition.damage_type > _MAX_DAMAGE_TYPE:
		errors.append("%s: damage_type fuera de rango (0-%d)" % [label, _MAX_DAMAGE_TYPE])
	return ticks


# The CMB-46 kinds whose magnitude is a positive fraction per stack.
static func _is_fraction_kind(kind: int) -> bool:
	return kind == StatusEffectDefinition.Kind.FORTIFY or kind == StatusEffectDefinition.Kind.VULNERABLE \
			or kind == StatusEffectDefinition.Kind.WEAKEN or kind == StatusEffectDefinition.Kind.HEALING_DOWN \
			or kind == StatusEffectDefinition.Kind.LIFESTEAL


static func _convert_projectile(definition: ProjectileDefinition, id: int,
		errors: PackedStringArray) -> ProjectileTicks:
	var ticks := ProjectileTicks.new()
	var label: String = "proyectil %s" % definition.id
	ticks.id = id
	ticks.name = definition.id
	ticks.gravity = definition.gravity
	ticks.radius_m = definition.radius_m
	ticks.lifetime_ticks = seconds_to_ticks(definition.lifetime_s)
	if ticks.lifetime_ticks < 1:
		errors.append("%s: lifetime_ticks debe ser al menos 1" % label)
	if definition.gravity < 0.0 or definition.radius_m < 0.0:
		errors.append("%s: gravedad o radio negativos" % label)
	return ticks


# IDs of a template's weapons, in slot order.
static func _convert_template(definition: EquipmentTemplate,
		weapon_by_def: Dictionary[Resource, int], errors: PackedStringArray) -> PackedInt32Array:
	var label: String = "plantilla %s" % definition.id
	var weapons := PackedInt32Array()
	if definition.weapons.size() < 1 or definition.weapons.size() > 2:
		errors.append("%s: debe llevar una o dos armas (lleva %d)" % [
			label, definition.weapons.size(),
		])
	for weapon_def: WeaponDefinition in definition.weapons:
		if weapon_def == null or not weapon_by_def.has(weapon_def):
			errors.append("%s: un arma no está en el catálogo" % label)
			continue
		if definition.selectable and String(weapon_def.id).begins_with(NPC_PREFIX):
			errors.append("%s: es elegible y lleva el arma de PNJ %s" % [label, weapon_def.id])
		weapons.append(weapon_by_def[weapon_def])
	return weapons


# Charges of a template packed as CombatState.consumable_charges.
static func _template_charges(definition: EquipmentTemplate, errors: PackedStringArray) -> int:
	var charges: PackedInt32Array = definition.consumable_charges
	if charges.size() != CombatState.CONSUMABLE_SLOTS:
		errors.append("plantilla %s: consumable_charges debe tener %d valores" % [
			definition.id, CombatState.CONSUMABLE_SLOTS,
		])
	for value: int in charges:
		if value < 0 or value > CombatState.MAX_CHARGES:
			errors.append("plantilla %s: cargas fuera de rango (0-%d)" % [
				definition.id, CombatState.MAX_CHARGES,
			])
	var first: int = charges[0] if charges.size() > 0 else 0
	var second: int = charges[1] if charges.size() > 1 else 0
	return CombatState.pack_charges(first, second)


# Rounds to a 32-bit float, the precision with which simulation quantities travel
# (same as PlayerState.to_f32, without depending on it).
static func _to_f32(value: float) -> float:
	_f32_scratch.encode_float(0, value)
	return _f32_scratch.decode_float(0)


# Catalog v2 fields (CMB-43): copied as they are and checked.
static func _convert_weapon_v2(definition: WeaponDefinition, ticks: WeaponTicks,
		ability_by_def: Dictionary[Resource, int], label: String, errors: PackedStringArray) -> void:
	ticks.uses_mana = definition.uses_mana
	ticks.roles = definition.roles
	ticks.tags = definition.tags
	ticks.balance_band = definition.balance_band
	ticks.primary_attribute = definition.primary_attribute
	ticks.secondary_attribute = definition.secondary_attribute
	ticks.secondary_weight = definition.secondary_weight
	ticks.block_magic_mitigation = definition.block_magic_mitigation
	ticks.backstab_multiplier = definition.backstab_multiplier
	for attribute: int in [definition.primary_attribute, definition.secondary_attribute]:
		if attribute < WeaponDefinition.Attribute.NONE or attribute > WeaponDefinition.Attribute.FOC:
			errors.append("%s: atributo %d no válido (CON nunca es atributo de arma)" % [label, attribute])
	if definition.secondary_weight < 0.0 or definition.secondary_weight > 1.0:
		errors.append("%s: secondary_weight fuera de rango (0-1)" % label)
	if definition.block_magic_mitigation < 0.0 or definition.block_magic_mitigation > 1.0:
		errors.append("%s: block_magic_mitigation fuera de rango (0-1)" % label)
	if definition.backstab_multiplier < 1.0:
		errors.append("%s: backstab_multiplier no puede ser menor que 1" % label)
	if definition.ability_pool.size() > _MAX_POOL:
		errors.append("%s: la reserva de habilidades tiene %d y caben %d" % [
			label, definition.ability_pool.size(), _MAX_POOL,
		])
	for ability_def: AbilityDefinition in definition.ability_pool:
		if ability_def == null or not ability_by_def.has(ability_def):
			errors.append("%s: una habilidad de la reserva no está en el catálogo" % label)
			ticks.ability_pool_ids.append(0)
		else:
			ticks.ability_pool_ids.append(ability_by_def[ability_def])
	ticks.default_picks = definition.default_picks
	if not definition.default_picks.is_empty() \
			and definition.default_picks.size() != _MAX_ABILITIES:
		errors.append("%s: default_picks debe tener %d índices o ninguno" % [label, _MAX_ABILITIES])
	for pick: int in definition.default_picks:
		if pick < 0 or pick >= definition.ability_pool.size():
			errors.append("%s: default_picks apunta fuera de la reserva (%d)" % [label, pick])


# --- Fingerprint ------------------------------------------------------------------------------

# SHA-256 of everything that changes the client and server simulation, in a fixed order: the first 4
# bytes as a u32 (like NetProtocol.compute_sim_hash). Server-only values
# (damage, shapes, mitigation, controls, pulses, knocked down, walls...) and templates are not included.
static func _compute_hash(tables_in: CombatTables) -> int:
	var rules_value: CombatRules = tables_in.rules
	var parts: Array = [
		_HASH_FORMAT, TICK_RATE,
		[
			rules_value.stamina_max, rules_value.stamina_regen_per_tick,
			tables_in.regen_delay_ticks, rules_value.exhausted_regen_per_tick,
			rules_value.exhausted_exit_threshold, rules_value.hold_to_heavy_ticks,
			rules_value.input_buffer_ticks, rules_value.parry_window_ticks,
			rules_value.parry_cooldown_ticks,
			tables_in.swap_ticks, rules_value.swap_move_scale, rules_value.downed_move_scale,
			rules_value.downed_turn_rate, tables_in.revive_ticks, tables_in.execute_ticks,
			tables_in.consumable_ids, tables_in.consumable_cooldown_ticks,
			rules_value.aim_pivot_height, rules_value.aim_shoulder_offset,
			rules_value.aim_camera_v_offset, rules_value.aim_range_m,
			rules_value.aim_converge_deg, rules_value.muzzle_height,
		],
	]
	var attacks_part: Array = []
	for attack_ticks: AttackTicks in tables_in.attacks:
		attacks_part.append([
			attack_ticks.id, String(attack_ticks.name), attack_ticks.heavy,
			attack_ticks.windup_ticks, attack_ticks.active_ticks, attack_ticks.recovery_ticks,
			attack_ticks.combo_window_ticks, attack_ticks.cancel_to_dodge_from_ticks,
			attack_ticks.stamina_cost, attack_ticks.lunge_speed, attack_ticks.turn_rate,
			attack_ticks.move_speed_scale, attack_ticks.charge_min_ticks,
			attack_ticks.charge_max_ticks, attack_ticks.charge_move_scale,
			attack_ticks.charge_turn_rate, attack_ticks.projectile_id,
			attack_ticks.projectile_speed_mps, attack_ticks.charge_speed_scale,
		])
	parts.append(attacks_part)
	var weapons_part: Array = []
	for weapon_ticks: WeaponTicks in tables_in.weapons:
		var dodge_ticks: DodgeTicks = weapon_ticks.dodge
		var weapon_entry: Array = [
			weapon_ticks.id, String(weapon_ticks.name), weapon_ticks.light_ids,
			weapon_ticks.heavy_id, weapon_ticks.block_move_scale, weapon_ticks.block_turn_rate,
			[
				dodge_ticks.duration_ticks, dodge_ticks.invulnerable_from_ticks,
				dodge_ticks.invulnerable_to_ticks, dodge_ticks.stamina_cost,
				dodge_ticks.cancel_to_attack_from_ticks, dodge_ticks.speeds,
			],
			weapon_ticks.ability_ids, weapon_ticks.can_block,
		]
		# Catalog v2 predicted fields (CMB-43) enter only on the weapons that use them, so the
		# fingerprint of a weapon that sets none stays what it was.
		if weapon_ticks.uses_mana or not weapon_ticks.ability_pool_ids.is_empty() \
				or not weapon_ticks.default_picks.is_empty():
			weapon_entry.append([
				weapon_ticks.uses_mana, weapon_ticks.ability_pool_ids, weapon_ticks.default_picks,
			])
		weapons_part.append(weapon_entry)
	parts.append(weapons_part)
	var abilities_part: Array = []
	for ability_ticks: AbilityTicks in tables_in.abilities:
		abilities_part.append([
			ability_ticks.id, String(ability_ticks.name), ability_ticks.slot,
			ability_ticks.weapon_id, ability_ticks.consumable_index, ability_ticks.cast_ticks,
			ability_ticks.active_ticks, ability_ticks.recovery_ticks, ability_ticks.cooldown_ticks,
			ability_ticks.channel, ability_ticks.channel_hold, ability_ticks.channel_breaks_on_move,
			ability_ticks.cancel_to_dodge_from_ticks, ability_ticks.cancel_to_attack_from_ticks,
			ability_ticks.move_speed_scale, ability_ticks.turn_rate, ability_ticks.lunge_speed,
			ability_ticks.dash_distance_m, ability_ticks.dash_from_ticks,
			ability_ticks.dash_to_ticks, ability_ticks.dash_direction, ability_ticks.dash_speeds,
			ability_ticks.usable_in_air, ability_ticks.stamina_restore, ability_ticks.blocks,
			ability_ticks.projectile_id, ability_ticks.projectile_count,
			ability_ticks.projectile_spread_deg, ability_ticks.projectile_speed_mps,
		])
	parts.append(abilities_part)
	var statuses_part: Array = []
	for status_ticks: StatusTicks in tables_in.statuses:
		statuses_part.append([
			status_ticks.id, String(status_ticks.name), status_ticks.kind,
			status_ticks.move_speed_scale,
		])
	parts.append(statuses_part)
	var projectiles_part: Array = []
	for projectile_ticks: ProjectileTicks in tables_in.projectiles:
		projectiles_part.append([
			projectile_ticks.id, String(projectile_ticks.name), projectile_ticks.gravity,
			projectile_ticks.radius_m, projectile_ticks.lifetime_ticks,
		])
	parts.append(projectiles_part)
	var context := HashingContext.new()
	context.start(HashingContext.HASH_SHA256)
	context.update(var_to_bytes(parts))
	return context.finish().decode_u32(0)
