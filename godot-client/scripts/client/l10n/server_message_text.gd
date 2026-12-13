class_name ServerMessageText
extends RefCounted
## Turns a server message block into the sentence for the player (docs/localization.md section 7.6).
## [br][br]
## The server sends a [ServerMessages] id and typed parameters ([NetMessages.MessageBlock]); the English templates live
## here, in context [constant CONTEXT], and [L10n] translates them. The templates of the catalog grow with each increment
## (L4b-L4d and the content lanes); [constant ServerMessages.LEGACY_TEXT] is the transition: its text is shown as it came.

const CONTEXT: StringName = &"server"

## Templates by catalog key: the placeholders are exactly the parameter names of the message
## (a test checks every catalog key against this table, except the transitional [code]legacy.text[/code]).
const TEMPLATES: Dictionary = {  # l10n ctx=server
	&"dialogue.too_far": "You walked away from the conversation.",
	&"dialogue.option_unavailable": "That is no longer an option.",
	&"service.in_combat": "You cannot do that in combat.",
	&"service.unavailable": "That service is not available yet.",
}

## Ids already reported by [method push_warning], so an unknown message warns once.
static var _warned: Dictionary = {}


## The text of [param block]; never empty and never throws, whatever the server sent.
static func render(block: NetMessages.MessageBlock) -> String:
	if block == null:
		return ""
	if block.message_id == ServerMessages.LEGACY_TEXT and ServerMessages.matches_catalog(block):
		return block.first_text()
	var key: StringName = ServerMessages.key_of(block.message_id)
	if TEMPLATES.has(key) and ServerMessages.matches_catalog(block):
		var values: Dictionary = {}
		var names: PackedStringArray = ServerMessages.param_names(block.message_id)
		for i: int in names.size():
			values[names[i]] = _format(block.kinds[i], block.values[i])
		return L10n.tf(String(TEMPLATES[key]), values, CONTEXT)
	return _unknown(block)


## Text of one parameter by its kind.
static func _format(kind: int, value: Variant) -> String:
	match kind:
		ServerMessages.Param.INT:
			return L10n.format_int(int(value))
		ServerMessages.Param.SECONDS:
			return L10n.format_duration(float(value))
		ServerMessages.Param.TIME:
			return format_time(int(value))
		ServerMessages.Param.REALM:
			return RealmText.name_of_code(int(value))
		ServerMessages.Param.NAME, ServerMessages.Param.TEXT:
			return String(value)
	# Item, quest, event, specialization, NPC and place names come with their content lanes; until then the id.
	return "#%d" % int(value)


## A Unix time in the local time zone of this machine: "2026-12-05 18:00".
static func format_time(unix: int) -> String:
	var bias_minutes: int = int(Time.get_time_zone_from_system().get("bias", 0))
	var local: Dictionary = Time.get_datetime_dict_from_unix_time(unix + bias_minutes * 60)
	return "%04d-%02d-%02d %02d:%02d" % [local["year"], local["month"], local["day"], local["hour"],
			local["minute"]]


# An id the client does not know or parameters that do not match: a generic sentence plus any free text, and a warning once.
static func _unknown(block: NetMessages.MessageBlock) -> String:
	if not _warned.has(block.message_id):
		_warned[block.message_id] = true
		push_warning("Server message %s is not in this client's catalog" % ServerMessages.describe(block))
	var text: String = L10n.t("Message from the server.", CONTEXT)
	for i: int in block.kinds.size():
		if block.kinds[i] == ServerMessages.Param.TEXT:
			text += " " + String(block.values[i])
	return text
