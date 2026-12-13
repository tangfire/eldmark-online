class_name NpcCatalog
extends RefCounted
## NPC catalog (docs/fortress.md, section 4.2; recursive since MUN-49): reads the [NpcDefinition] files from
## [code]data/npcs/[/code] and its family subfolders only once (lazy loading) and gives them a number from 1 to n in
## alphabetical order of the file name (the id, unique in the whole tree, whatever the folder): the
## [code]npc_def_id[/code] that travels in the ENTITY_SPAWN of an NPC. The client resolves it with the same order
## ([code]BossInfo[/code] sorts the folder's names), so adding a new file changes the
## numbers of those that follow it alphabetically: nothing may depend on a fixed number.
## [br][br]
## 0 means "no definition". A file whose [member NpcDefinition.id] is not its name, a weapon that does not exist
## in the combat catalog or an unknown garrison substitution are errors
## ([method get_errors]), which the catalog logs once. A definition inside a family folder must name that family, and
## a scaling one is checked against the rank envelope of docs/npcs.md section 1.3.

## Folder of the definitions.
const DATA_DIR: String = "res://data/npcs"
## Health of a variant (rank multiplier times its factor) may stray this much from its rank's (docs/npcs.md section 9).
const RANK_ENVELOPE: float = 0.30

# Definitions loaded in order (index 0 is number 1), id -> number and errors; empty until first use.
static var _loaded: bool = false
static var _definitions: Array[NpcDefinition] = []
static var _numbers: Dictionary[StringName, int] = {}
static var _errors: PackedStringArray = PackedStringArray()
# id -> resource path, and id -> folder (relative to DATA_DIR, empty at the root).
static var _paths: Dictionary[StringName, String] = {}


## How many definitions there are.
static func count() -> int:
	_ensure_loaded()
	return _definitions.size()


## Ids of the definitions in catalog order: the first is number 1.
static func ids() -> Array[StringName]:
	_ensure_loaded()
	var result: Array[StringName] = []
	for definition: NpcDefinition in _definitions:
		result.append(definition.id)
	return result


## Definition [param id] (the file name without extension), or null if it does not exist.
static func get_definition(id: StringName) -> NpcDefinition:
	_ensure_loaded()
	var number: int = _numbers.get(id, 0)
	return _definitions[number - 1] if number > 0 else null


## Definition number [param number] (1..n), or null.
static func get_by_number(number: int) -> NpcDefinition:
	_ensure_loaded()
	return _definitions[number - 1] if number >= 1 and number <= _definitions.size() else null


## Number (1..n) of definition [param id]; 0 if it does not exist.
static func number_of(id: StringName) -> int:
	_ensure_loaded()
	return _numbers.get(id, 0)


## Resource path of definition [param id], or an empty string.
static func path_of(id: StringName) -> String:
	_ensure_loaded()
	return _paths.get(id, "")


## Errors found while loading the folder (empty if all is well).
static func get_errors() -> PackedStringArray:
	_ensure_loaded()
	return _errors


## Discards what was loaded; the next query reads the folder again.
static func reload() -> void:
	_loaded = false
	_definitions = []
	_numbers = {}
	_paths = {}
	_errors = PackedStringArray()


## Resource paths of every [code].tres[/code] under [param directory] (recursive), id -> path. A repeated id keeps the
## first one found and is reported in [param errors].
static func collect_paths(directory: String, errors: PackedStringArray = PackedStringArray()) 		-> Dictionary[StringName, String]:
	var found: Dictionary[StringName, String] = {}
	_collect(directory, found, errors)
	return found


## File names ([param file_names] of a folder) without extension, sorted: the catalog order.
## It is the same computation that [code]BossInfo[/code] does on the client.
static func ids_in_order(file_names: PackedStringArray) -> PackedStringArray:
	var result := PackedStringArray()
	for file_name: String in file_names:
		var clean: String = file_name.trim_suffix(".remap")
		if clean.ends_with(".tres"):
			result.append(clean.get_basename())
	result.sort()
	return result


static func _ensure_loaded() -> void:
	if _loaded:
		return
	_loaded = true
	_definitions = []
	_numbers = {}
	_paths = {}
	_errors = PackedStringArray()
	if not DirAccess.dir_exists_absolute(DATA_DIR):
		return
	_paths = collect_paths(DATA_DIR, _errors)
	var sorted_ids := PackedStringArray()
	for key: StringName in _paths:
		sorted_ids.append(String(key))
	sorted_ids.sort()
	for file_id: String in sorted_ids:
		var path: String = _paths[StringName(file_id)]
		var definition: NpcDefinition = ResourceLoader.load(path) as NpcDefinition
		if definition == null:
			_errors.append("%s no es una NpcDefinition" % path)
			# A gap is left with an empty definition so that the numbers follow alphabetical order.
			definition = NpcDefinition.new()
			definition.id = StringName(file_id)
		elif String(definition.id) != file_id:
			_errors.append("%s: el id '%s' no es el nombre del archivo" % [path, definition.id])
		else:
			_check_folder(definition, path)
		_definitions.append(definition)
		_numbers[StringName(file_id)] = _definitions.size()
	for definition: NpcDefinition in _definitions:
		_validate(definition)
	for message: String in _errors:
		push_error("[Eldmark] Catálogo de PNJ: %s" % message)


static func _collect(directory: String, found: Dictionary[StringName, String], errors: PackedStringArray) -> void:
	if not DirAccess.dir_exists_absolute(directory):
		return
	for file_id: String in ids_in_order(DirAccess.get_files_at(directory)):
		var key := StringName(file_id)
		var path: String = "%s/%s.tres" % [directory, file_id]
		if found.has(key):
			errors.append("%s: the id repeats %s" % [path, found[key]])
		else:
			found[key] = path
	var folders: PackedStringArray = DirAccess.get_directories_at(directory)
	folders.sort()
	for folder: String in folders:
		_collect("%s/%s" % [directory, folder], found, errors)


# A definition under data/npcs/<family>/ must carry that family.
static func _check_folder(definition: NpcDefinition, path: String) -> void:
	var relative: String = path.trim_prefix(DATA_DIR + "/")
	if not relative.contains("/"):
		return
	var folder: String = relative.get_slice("/", 0)
	if String(definition.family) != folder:
		_errors.append("%s: the family '%s' is not its folder '%s'" % [definition.id, definition.family, folder])


static func _validate(definition: NpcDefinition) -> void:
	if definition.scales_with_level:
		_validate_variant(definition)
	if CombatCatalog.weapon_id(definition.weapon_id) == 0:
		_errors.append("%s: el arma '%s' no está en el catálogo de combate" % [definition.id, definition.weapon_id])
	if definition.garrison_id != &"" and not _numbers.has(definition.garrison_id):
		_errors.append("%s: la guarnición '%s' no existe" % [definition.id, definition.garrison_id])
	if definition.reinforcement_id != &"" and not _numbers.has(definition.reinforcement_id):
		_errors.append("%s: los refuerzos '%s' no existen" % [definition.id, definition.reinforcement_id])
	if definition.xp_reward < 0 or definition.gold_reward < 0:
		_errors.append("%s: recompensa negativa (XP %d, oro %d)" % [definition.id, definition.xp_reward,
				definition.gold_reward])


# Version 2 variants (docs/npcs.md sections 1.3 and 9): levels, rank envelope, factors and respawn.
static func _validate_variant(definition: NpcDefinition) -> void:
	var id: StringName = definition.id
	if definition.family == &"":
		_errors.append("%s: a scaling variant needs a family" % id)
	if definition.level_min < 1 or definition.level_max > NpcScalingRules.LEVEL_CAP 			or definition.level_min > definition.level_max:
		_errors.append("%s: invalid level range %d-%d" % [id, definition.level_min, definition.level_max])
	if definition.health_factor < 1.0 - RANK_ENVELOPE or definition.health_factor > 1.0 + RANK_ENVELOPE:
		_errors.append("%s: health factor %.2f is outside the rank envelope (+-%d %%)" % [id,
				definition.health_factor, roundi(RANK_ENVELOPE * 100.0)])
	for factor: float in [definition.health_factor, definition.damage_factor, definition.xp_factor]:
		if factor <= 0.0:
			_errors.append("%s: the factors must be positive" % id)
	if definition.gold_factor < 0.0:
		_errors.append("%s: negative gold factor" % id)
	for type: StringName in definition.resistances:
		if absf(definition.resistances[type]) > 0.3:
			_errors.append("%s: resistance %s out of -0.3..0.3" % [id, type])
	if definition.group_size.x < 1 or definition.group_size.y < definition.group_size.x:
		_errors.append("%s: invalid group size" % id)
	if definition.respawn_min_s > definition.respawn_base_s:
		_errors.append("%s: the minimum respawn exceeds the base" % id)
