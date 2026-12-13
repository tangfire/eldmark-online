class_name ServiceNpcValidator
extends RefCounted
## Checks the service NPCs of a zone (docs/npcs.md section 7.1 and 8, MUN-55): every NPC has a unique tag and a proper name that
## obeys [NameRules] and is reserved so that no player can take it, its dialogue exists, a role with a service has a dialogue
## option that opens exactly that service (and no dialogue opens a service its role does not provide), and each capital has
## the roles it requires (one Master of the Orders and one mentor per specialization).
## [br][br]
## Input are the records of [method ServiceNpcMarker.to_record]. It returns the problems as lines; empty means sound.
## [br][br]
## Shared; no clock, no randomness.

## Mentors per capital in the first slice (Vanguard, Linebreaker, Hunter and Healer).
const FIRST_SLICE_MENTORS: int = 4


## The problems of [param records]. With [param require_reserved] a name must be in [constant NameRules.RESERVED].
static func validate(records: Array[Dictionary], require_reserved: bool = true, mentors: int = FIRST_SLICE_MENTORS) \
		-> PackedStringArray:
	var problems := PackedStringArray()
	var tags: Dictionary = {}
	var names: Dictionary = {}
	var per_capital: Dictionary = {}
	for record: Dictionary in records:
		var tag: StringName = record.get("tag", &"")
		var where: String = String(tag) if tag != &"" else String(record.get("node", "?"))
		if tag == &"":
			problems.append("%s: no npc_tag" % where)
		elif tags.has(tag):
			problems.append("%s: npc_tag repeated (also on %s)" % [where, tags[tag]])
		tags[tag] = record.get("node", "?")
		_check_name(record, where, require_reserved, names, problems)
		var role: int = record.get("role", NpcRole.Role.CIVILIAN)
		_check_dialogue(record, role, where, problems)
		var capital: StringName = record.get("capital", &"")
		if capital != &"":
			if not per_capital.has(capital):
				per_capital[capital] = {}
			per_capital[capital][role] = int(per_capital[capital].get(role, 0)) + 1
	for capital: StringName in per_capital:
		for role: int in [NpcRole.Role.MASTER_OF_ORDERS, NpcRole.Role.MENTOR]:
			var needed: int = ServiceNpcRole.required_in_capital(role, mentors)
			var found: int = int(per_capital[capital].get(role, 0))
			if found != needed:
				problems.append("capital %s: %d of the role %s, %d required" % [capital, found, ServiceNpcRole.id_of(role), needed])
	return problems


static func _check_name(record: Dictionary, where: String, require_reserved: bool, names: Dictionary,
		problems: PackedStringArray) -> void:
	var npc_name: String = record.get("name", "")
	if npc_name.is_empty():
		problems.append("%s: no proper name" % where)
		return
	var reason: int = NameRules.validate(npc_name)
	if reason != NameRules.Reason.OK and reason != NameRules.Reason.RESERVED:
		problems.append("%s: the name '%s' breaks the name rules (%s)" % [where, npc_name, NameRules.reason_code(reason)])
	if require_reserved and not NameRules.is_reserved(npc_name):
		problems.append("%s: the name '%s' is not reserved in NameRules.RESERVED" % [where, npc_name])
	var key: String = NameRules.normalize_key(npc_name)
	if names.has(key):
		problems.append("%s: the name '%s' is already taken by %s" % [where, npc_name, names[key]])
	names[key] = where


static func _check_dialogue(record: Dictionary, role: int, where: String, problems: PackedStringArray) -> void:
	var dialogue_id: StringName = record.get("dialogue_id", &"")
	var services: Array = ServiceNpcRole.services_of(role)
	if dialogue_id == &"":
		if not services.is_empty():
			problems.append("%s: the role %s has no dialogue to open its service" % [where, ServiceNpcRole.id_of(role)])
		return
	var definition: DialogueDefinition = DialogueCatalog.by_id(dialogue_id)
	if definition == null:
		problems.append("%s: the dialogue '%s' does not exist" % [where, dialogue_id])
		return
	var offered: Dictionary = {}
	for node: DialogueNode in definition.nodes:
		for option: DialogueOption in node.options:
			for action: DialogueAction in option.actions:
				if action.is_service():
					offered[action.kind] = true
					if not ServiceNpcRole.allows(role, action.kind):
						problems.append("%s: the dialogue opens a service the role %s does not provide" \
								% [where, ServiceNpcRole.id_of(role)])
	for kind: int in services:
		if not offered.has(kind):
			problems.append("%s: the role %s provides a service its dialogue never opens" % [where, ServiceNpcRole.id_of(role)])
