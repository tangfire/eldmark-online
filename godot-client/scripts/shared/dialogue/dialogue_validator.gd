class_name DialogueValidator
extends RefCounted
## Checks the dialogues of [code]data/dialogues/[/code] (docs/npcs.md section 8, MUN-18): every entry and [code]next_node[/code]
## exists, every node can be reached from an entry, no node is a dead end, no node has more than six options or more than 600
## characters, every text has a translator note and, if a [member translated] callback is given, a translation.
## [br][br]
## Used by a test and by the content tools. It returns the problems as lines; an empty list means the dialogue is sound.
## [br][br]
## Shared; no clock, no randomness.

## [code]call(msgid: String, context: StringName) -> bool[/code]: true if the text has a translation. Optional.
var translated: Callable = Callable()
## [code]call(kind: DialogueAction.Kind, ref: StringName) -> bool[/code]: true if the thing the action names exists. Optional.
var reference_exists: Callable = Callable()


## The problems of every dialogue of [param definitions] (and the clashes between them).
func validate_all(definitions: Array[DialogueDefinition]) -> PackedStringArray:
	var problems := PackedStringArray()
	var keys: Dictionary = {}
	for definition: DialogueDefinition in definitions:
		problems.append_array(validate(definition))
		if keys.has(definition.get_key()):
			problems.append("%s: its key collides with %s" % [definition.id, keys[definition.get_key()]])
		keys[definition.get_key()] = definition.id
	return problems


## The problems of one dialogue.
func validate(definition: DialogueDefinition) -> PackedStringArray:
	var problems := PackedStringArray()
	var label: String = String(definition.id)
	if definition.id == &"":
		problems.append("a dialogue has no id")
	if definition.speaker_tag == &"":
		problems.append("%s: no speaker_tag" % label)
	if definition.entries.is_empty():
		problems.append("%s: no entry node" % label)
	if definition.nodes.size() > 0xFFFF:
		problems.append("%s: too many nodes" % label)
	var seen: Dictionary = {}
	for node: DialogueNode in definition.nodes:
		if node.node_id == &"":
			problems.append("%s: a node has no node_id" % label)
		elif seen.has(node.node_id):
			problems.append("%s: node '%s' is repeated" % [label, node.node_id])
		seen[node.node_id] = true
	for entry: StringName in definition.entries:
		if not seen.has(entry):
			problems.append("%s: broken reference, the entry '%s' is not a node" % [label, entry])
	var reached: Dictionary = _reachable(definition)
	for node: DialogueNode in definition.nodes:
		var where: String = "%s/%s" % [label, node.node_id]
		if not reached.has(node.node_id):
			problems.append("%s: orphan node, no entry or option leads to it" % where)
		_check_node(node, where, seen, problems)
	return problems


func _check_node(node: DialogueNode, where: String, node_ids: Dictionary, problems: PackedStringArray) -> void:
	if node.text.strip_edges().is_empty():
		problems.append("%s: empty text" % where)
	if node.text.length() > DialogueNode.MAX_TEXT_CHARS:
		problems.append("%s: text over %d characters" % [where, DialogueNode.MAX_TEXT_CHARS])
	if node.translator_note.strip_edges().is_empty():
		problems.append("%s: no translator note" % where)
	if node.options.is_empty():
		problems.append("%s: dead end, the node has no options (add one that closes it)" % where)
	if node.options.size() > DialogueNode.MAX_OPTIONS:
		problems.append("%s: %d options (at most %d)" % [where, node.options.size(), DialogueNode.MAX_OPTIONS])
	_check_translation(node.text, &"dialogue", where, problems)
	for i: int in node.options.size():
		var option: DialogueOption = node.options[i]
		var option_where: String = "%s#%d" % [where, i]
		if option.text.strip_edges().is_empty():
			problems.append("%s: empty option text" % option_where)
		_check_translation(option.text, &"dialogue_option", option_where, problems)
		if option.next_node != &"" and not node_ids.has(option.next_node):
			problems.append("%s: broken reference, next_node '%s' does not exist" % [option_where, option.next_node])
		for action: DialogueAction in option.actions:
			if reference_exists.is_valid() and action.ref != &"" \
					and not bool(reference_exists.call(action.kind, action.ref)):
				problems.append("%s: broken reference, the action names '%s'" % [option_where, action.ref])


func _check_translation(msgid: String, context: StringName, where: String, problems: PackedStringArray) -> void:
	if translated.is_valid() and not msgid.is_empty() and not bool(translated.call(msgid, context)):
		problems.append("%s: no translation of \"%s\"" % [where, msgid.left(40)])


# The node ids that an entry or an option can reach.
func _reachable(definition: DialogueDefinition) -> Dictionary:
	var reached: Dictionary = {}
	var pending: Array[StringName] = []
	for entry: StringName in definition.entries:
		pending.append(entry)
	while not pending.is_empty():
		var id: StringName = pending.pop_back()
		if reached.has(id):
			continue
		var index: int = definition.index_of(id)
		if index < 0:
			continue
		reached[id] = true
		for option: DialogueOption in definition.nodes[index].options:
			if option.next_node != &"":
				pending.append(option.next_node)
	return reached
