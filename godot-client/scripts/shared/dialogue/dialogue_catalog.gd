class_name DialogueCatalog
extends RefCounted
## The dialogues of the game: every [DialogueDefinition] in [code]data/dialogues/[/code] (docs/npcs.md section 6, MUN-18).
## Client and server load the same files, so a dialogue key and a node index mean the same on both sides.
## [br][br]
## Shared; no clock, no randomness.

const DATA_DIR: String = "res://data/dialogues"

static var _loaded: bool = false
static var _by_key: Dictionary[int, DialogueDefinition] = {}
static var _by_id: Dictionary[StringName, DialogueDefinition] = {}


## The dialogue with [param id], or null.
static func by_id(id: StringName) -> DialogueDefinition:
	_ensure_loaded()
	return _by_id.get(id)


## The dialogue with the wire [param key], or null.
static func by_key(key: int) -> DialogueDefinition:
	_ensure_loaded()
	return _by_key.get(key)


## Every dialogue, in id order.
static func all() -> Array[DialogueDefinition]:
	_ensure_loaded()
	var ids: Array = _by_id.keys()
	ids.sort()
	var result: Array[DialogueDefinition] = []
	for id: StringName in ids:
		result.append(_by_id[id])
	return result


## Forgets what was loaded (a test that writes dialogues of its own).
static func reset() -> void:
	_loaded = false
	_by_key.clear()
	_by_id.clear()


## Adds [param definition] to the catalog (tests; the files are loaded on first use). false if its id or key is taken.
static func register(definition: DialogueDefinition) -> bool:
	_ensure_loaded()
	if definition == null or _by_id.has(definition.id) or _by_key.has(definition.get_key()):
		return false
	_by_id[definition.id] = definition
	_by_key[definition.get_key()] = definition
	return true


static func _ensure_loaded() -> void:
	if _loaded:
		return
	_loaded = true
	if not DirAccess.dir_exists_absolute(DATA_DIR):
		return
	for file_name: String in DirAccess.get_files_at(DATA_DIR):
		var plain: String = file_name.trim_suffix(".remap")
		if not plain.ends_with(".tres"):
			continue
		var definition: DialogueDefinition = ResourceLoader.load(DATA_DIR.path_join(plain)) as DialogueDefinition
		if definition == null:
			push_error("[Eldmark] %s no es un DialogueDefinition" % plain)
			continue
		if not register(definition):
			push_error("[Eldmark] Diálogo repetido: %s" % definition.id)
