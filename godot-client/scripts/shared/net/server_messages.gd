class_name ServerMessages
extends RefCounted
## Catalog of the messages the server sends to show text (docs/localization.md, section 7).
## [br][br]
## It holds no text: every message has a u16 id that is never reused, a stable key (for logs and tests) and
## typed parameters. The client owns the English templates and renders them; the server only says which message and
## with which values. [method wire_hash] covers the ids, keys and parameter kinds and enters
## [method NetProtocol.compute_sim_hash], so a client with another catalog is rejected with [code]SIM_HASH[/code].
## [br][br]
## Ranges (a removed id becomes reserved, never reused). Lanes that add messages take them from their range:
## [br]- 1-99 server operation and session, 100-199 authentication details, 200-299 party,
## 300-399 chat and moderation, 400-499 progression and inventory, 500-599 world commands ([code]/unstuck[/code]),
## [br]- 600-699 quests and world events, 700-749 build and specialization, 750-799 loot and economy services,
## 800-849 interaction and dialogue, 900-998 staff,
## [br]- 999 [constant LEGACY_TEXT]: transitional, removed in L4d (TEC-60); its id stays reserved.

## Kind of a parameter; each one travels with its kind, so a decoder needs no catalog.
enum Param {
	INT = 1,
	NAME = 2,
	TEXT = 3,
	TIME = 4,
	SECONDS = 5,
	REALM = 6,
	ITEM = 7,
	QUEST = 8,
	EVENT = 9,
	SPEC = 10,
	NPC = 11,
	PLACE = 12,
}

const MIN_ID: int = 1
const MAX_ID: int = 0xFFFF
const MAX_PARAMS: int = 4

## Transitional message: [code]{text: TEXT}[/code]. Every current sender uses it with its present text.
const LEGACY_TEXT: int = 999

## The id ranges and their area (for documentation and the range test).
const RANGES: Array[Dictionary] = [
	{"from": 1, "to": 99, "area": "operation"},
	{"from": 100, "to": 199, "area": "auth"},
	{"from": 200, "to": 299, "area": "party"},
	{"from": 300, "to": 399, "area": "chat"},
	{"from": 400, "to": 499, "area": "progress"},
	{"from": 500, "to": 599, "area": "world"},
	{"from": 600, "to": 699, "area": "quests"},
	{"from": 700, "to": 749, "area": "build"},
	{"from": 750, "to": 799, "area": "economy"},
	{"from": 800, "to": 849, "area": "interaction"},
	{"from": 900, "to": 998, "area": "staff"},
	{"from": 999, "to": 999, "area": "legacy"},
]

# id -> [key, [[param name, Param kind], ...]]
const _DEFS: Dictionary = {
	LEGACY_TEXT: [&"legacy.text", [["text", Param.TEXT]]],
	# Interaction and dialogue (docs/npcs.md section 6.2): 800-805 stay reserved for the interaction refusals.
	806: [&"dialogue.too_far", []],
	807: [&"dialogue.option_unavailable", []],
	808: [&"service.in_combat", []],
	809: [&"service.unavailable", []],
}


## true if [param id] is in the catalog.
static func is_known(id: int) -> bool:
	return _DEFS.has(id)


## Stable key of [param id] ("party.declined"), or an empty name if it is unknown.
static func key_of(id: int) -> StringName:
	return _DEFS[id][0] if _DEFS.has(id) else &""


## Id of [param key], or 0 if there is none.
static func id_of(key: StringName) -> int:
	for id: int in _DEFS:
		if _DEFS[id][0] == key:
			return id
	return 0


## Parameter names of [param id], in order.
static func param_names(id: int) -> PackedStringArray:
	var names := PackedStringArray()
	if _DEFS.has(id):
		for entry: Array in _DEFS[id][1]:
			names.append(String(entry[0]))
	return names


## Parameter kinds ([enum Param]) of [param id], in order.
static func param_kinds(id: int) -> PackedInt32Array:
	var kinds := PackedInt32Array()
	if _DEFS.has(id):
		for entry: Array in _DEFS[id][1]:
			kinds.append(int(entry[1]))
	return kinds


## All ids of the catalog, sorted.
static func ids() -> PackedInt32Array:
	var found := PackedInt32Array()
	for id: int in _DEFS:
		found.append(id)
	found.sort()
	return found


## true if [param block] is a catalogued message whose parameter kinds are exactly the ones its definition lists.
static func matches_catalog(block: NetMessages.MessageBlock) -> bool:
	if block == null or not _DEFS.has(block.message_id):
		return false
	return block.kinds == param_kinds(block.message_id)


## Builds the block of message [param id] with [param values] (in the order of its definition). Returns null if the
## id is unknown or the number of values does not match.
static func make(id: int, values: Array = []) -> NetMessages.MessageBlock:
	if not _DEFS.has(id) or values.size() != param_kinds(id).size():
		return null
	return NetMessages.MessageBlock.of(id, param_kinds(id), values)


## The [constant LEGACY_TEXT] block carrying [param text].
static func legacy(text: String) -> NetMessages.MessageBlock:
	return make(LEGACY_TEXT, [text])


## Values of [param block] by parameter name; empty if the id is unknown.
static func named_values(block: NetMessages.MessageBlock) -> Dictionary:
	var result: Dictionary = {}
	if block == null or not _DEFS.has(block.message_id):
		return result
	var names: PackedStringArray = param_names(block.message_id)
	for i: int in mini(names.size(), block.values.size()):
		result[names[i]] = block.values[i]
	return result


## English description for logs: [code]party.declined(name=Bruno)[/code]. An unknown id prints as [code]#id[/code].
static func describe(block: NetMessages.MessageBlock) -> String:
	if block == null:
		return "(none)"
	var key: String = String(key_of(block.message_id))
	if key.is_empty():
		key = "#%d" % block.message_id
	var names: PackedStringArray = param_names(block.message_id)
	var parts := PackedStringArray()
	for i: int in block.values.size():
		var label: String = names[i] if i < names.size() else "p%d" % i
		parts.append("%s=%s" % [label, str(block.values[i])])
	return "%s(%s)" % [key, ", ".join(parts)]


## u32 fingerprint of ids, keys, parameter names and kinds (not of the templates).
static func wire_hash() -> int:
	return _hash_of(_DEFS)


## Fingerprint of a catalog laid out like [constant _DEFS] (separate so the tests can feed it other catalogs).
static func _hash_of(defs: Dictionary) -> int:
	var sorted_ids: Array = defs.keys()
	sorted_ids.sort()
	var summary: Array = []
	for id: int in sorted_ids:
		summary.append([id, String(defs[id][0]), defs[id][1]])
	var context := HashingContext.new()
	context.start(HashingContext.HASH_SHA256)
	context.update(var_to_bytes(summary))
	return context.finish().decode_u32(0)
