extends TestCase
## The dialogue system (MUN-18, docs/npcs.md section 6): the shared rules and conditions, the validator (with an orphan node
## and a broken reference seeded on purpose), the wire messages and the server ([ZoneDialogues]) in
## scenes/tests/interaction_test.tscn: a quest is offered and turned in through dialogue, options whose conditions are unmet are
## refused, a choice beyond 5 m is refused and closes the conversation, and the real dialogues of data/dialogues are sound.

const SCENE: String = "res://scenes/tests/interaction_test.tscn"
const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const NPC_ID: StringName = &"test_sergeant"
const QUEST: StringName = &"m_test"

var _viewport: SubViewport
var _server: ZoneServer
var _world: Node3D
var _accepted: Array[StringName] = []
var _turned_in: Array[StringName] = []
var _quest_state: int = DialogueCondition.QuestState.NOT_STARTED


class IdleBrain:
	extends BotBrain

	func next_input(tick: int, _position: Vector3, yaw: float) -> PlayerInput:
		var input := PlayerInput.new()
		input.tick = tick
		input.look_yaw = yaw
		return input


func before_each() -> void:
	DialogueCatalog.reset()
	_accepted.clear()
	_turned_in.clear()
	_quest_state = DialogueCondition.QuestState.NOT_STARTED


func after_each() -> void:
	DialogueCatalog.reset()
	if is_instance_valid(_server):
		_server.free()
	if is_instance_valid(_viewport):
		_viewport.get_parent().remove_child(_viewport)
		_viewport.free()
	_server = null
	_world = null
	_viewport = null
	await wait_process_frames()


# --- Builders ---------------------------------------------------------------------------------------------------

func _cond(kind: int, ref: StringName = &"", amount: int = 0, negate: bool = false) -> DialogueCondition:
	var condition := DialogueCondition.new()
	condition.kind = kind as DialogueCondition.Kind
	condition.ref = ref
	condition.amount = amount
	condition.negate = negate
	return condition


func _act(kind: int, ref: StringName = &"") -> DialogueAction:
	var action := DialogueAction.new()
	action.kind = kind as DialogueAction.Kind
	action.ref = ref
	return action


func _opt(text: String, next: StringName = &"", conditions: Array[DialogueCondition] = [],
		actions: Array[DialogueAction] = []) -> DialogueOption:
	var option := DialogueOption.new()
	option.text = text
	option.next_node = next
	option.conditions = conditions
	option.actions = actions
	return option


func _node(node_id: StringName, options: Array[DialogueOption], conditions: Array[DialogueCondition] = []) -> DialogueNode:
	var node := DialogueNode.new()
	node.node_id = node_id
	node.text = "Text of %s." % node_id
	node.translator_note = "Test line."
	node.options = options
	node.conditions = conditions
	return node


func _definition(id: StringName, entries: Array[StringName], nodes: Array[DialogueNode]) -> DialogueDefinition:
	var definition := DialogueDefinition.new()
	definition.id = id
	definition.speaker_tag = &"speaker"
	definition.entries = entries
	definition.nodes = nodes
	return definition


# The sergeant: gives and receives a quest and has options for level 5 and for a flag.
func _sergeant() -> DialogueDefinition:
	var offer_conditions: Array[DialogueCondition] = [_cond(DialogueCondition.Kind.QUEST_STATE, QUEST, 0)]
	var offer_actions: Array[DialogueAction] = [_act(DialogueAction.Kind.ACCEPT_QUEST, QUEST)]
	var turn_conditions: Array[DialogueCondition] = [_cond(DialogueCondition.Kind.QUEST_STATE, QUEST, 2)]
	var turn_actions: Array[DialogueAction] = [_act(DialogueAction.Kind.TURN_IN_QUEST, QUEST)]
	var veteran: Array[DialogueCondition] = [_cond(DialogueCondition.Kind.LEVEL_AT_LEAST, &"", 5)]
	var flag_actions: Array[DialogueAction] = [_act(DialogueAction.Kind.SET_FLAG, &"met")]
	var shop_actions: Array[DialogueAction] = [_act(DialogueAction.Kind.OPEN_VENDOR, &"vendor_test")]
	var root_options: Array[DialogueOption] = [
		_opt("Any work?", &"", offer_conditions, offer_actions),
		_opt("The wolves are dead.", &"", turn_conditions, turn_actions),
		_opt("I am a veteran.", &"more", veteran),
		_opt("Remember me.", &"more", [], flag_actions),
		_opt("Show me your wares.", &"", [], shop_actions),
		_opt("Goodbye."),
	]
	var more_options: Array[DialogueOption] = [_opt("Back.", &"root")]
	var nodes: Array[DialogueNode] = [_node(&"root", root_options), _node(&"more", more_options)]
	return _definition(NPC_ID, [&"root"] as Array[StringName], nodes)


# The scene in a server with one fake player standing at [param feet]; the sergeant's dialogue is registered and the quest
# service is faked. Returns the player's net_id.
func _start(feet: Vector3 = Vector3(-3.0, 0.0, -2.0)) -> int:
	assert_true(DialogueCatalog.register(_sergeant()))
	_viewport = SubViewport.new()
	_viewport.own_world_3d = true
	_viewport.size = Vector2i(64, 64)
	tree.root.add_child(_viewport)
	_world = (load(SCENE) as PackedScene).instantiate() as Node3D
	_viewport.add_child(_world)
	_server = ZoneServer.new()
	_server.name = "ZoneServer"
	_server.log_enabled = false
	_viewport.add_child(_server)
	await wait_physics_frames(3)
	var config := ServerConfig.new()
	config.zone_id = "test_world"
	assert_eq(_server.start(config, _world, null, DevAuthProvider.new()), OK, "the server starts")
	var id: int = _server.add_fake_player(IdleBrain.new(1, BotBrain.Pattern.CIRCLE, Vector3.ZERO, 1.0), VARDHEIM)
	await wait_physics_frames(2)
	_server.teleport(id, feet)
	await wait_physics_frames(2)
	var dialogues: ZoneDialogues = _server._zone_dialogues
	dialogues.quest_state_provider = func(_net_id: int, _quest: StringName) -> int: return _quest_state
	dialogues.quest_handler = func(_net_id: int, kind: int, quest: StringName, _choice: int) -> bool:
		if kind == DialogueAction.Kind.ACCEPT_QUEST and _quest_state == DialogueCondition.QuestState.NOT_STARTED:
			_accepted.append(quest)
			_quest_state = DialogueCondition.QuestState.ACTIVE
			return true
		if kind == DialogueAction.Kind.TURN_IN_QUEST and _quest_state == DialogueCondition.QuestState.READY_TO_TURN_IN:
			_turned_in.append(quest)
			_quest_state = DialogueCondition.QuestState.COMPLETED
			return true
		return false
	return id


func _entity(id: int) -> NetEntity:
	return _server.get_registry().get_entity(id)


func _talk(id: int) -> int:
	return _server._zone_interactions.request(_entity(id), Interactable.key_of(NPC_ID), 0, _server.get_tick() + 1)


# --- Shared rules -----------------------------------------------------------------------------------------------

func test_every_kind_of_condition_is_checked_and_negation_flips_it() -> void:
	var context := DialogueContext.new()
	context.level = 7
	context.realm = &"vardheim"
	context.specialization = &"hunter"
	context.flags = {&"met": true}
	context.quest_state = func(_quest: StringName) -> int: return DialogueCondition.QuestState.ACTIVE
	context.item_count = func(item: StringName) -> int: return 3 if item == &"ash" else 0
	context.currency = func(kind: StringName) -> int: return 50 if kind == &"gold" else 0
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.QUEST_STATE, QUEST, 1), context))
	assert_false(DialogueRules.check(_cond(DialogueCondition.Kind.QUEST_STATE, QUEST, 0), context))
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.LEVEL_AT_LEAST, &"", 7), context))
	assert_false(DialogueRules.check(_cond(DialogueCondition.Kind.LEVEL_AT_LEAST, &"", 8), context))
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.SPECIALIZATION, &"hunter"), context))
	assert_false(DialogueRules.check(_cond(DialogueCondition.Kind.SPECIALIZATION, &"healer"), context))
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.HAS_ITEM, &"ash", 3), context))
	assert_false(DialogueRules.check(_cond(DialogueCondition.Kind.HAS_ITEM, &"ash", 4), context))
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.HAS_CURRENCY, &"gold", 50), context))
	assert_false(DialogueRules.check(_cond(DialogueCondition.Kind.HAS_CURRENCY, &"gold", 51), context))
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.FLAG, &"met", 1), context))
	assert_false(DialogueRules.check(_cond(DialogueCondition.Kind.FLAG, &"met", 0), context))
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.REALM, &"vardheim"), context))
	assert_false(DialogueRules.check(_cond(DialogueCondition.Kind.REALM, &"vardheim", 0, true), context), "negated")
	assert_true(DialogueRules.check(_cond(DialogueCondition.Kind.REALM, &"solmarch", 0, true), context), "negated")


func test_the_first_entry_that_passes_opens_and_the_mask_hides_unmet_options() -> void:
	var first_time: Array[DialogueCondition] = [_cond(DialogueCondition.Kind.FLAG, &"met", 0)]
	var second_time: Array[DialogueCondition] = []
	var definition: DialogueDefinition = _definition(&"entries", [&"first", &"again"] as Array[StringName], [
			_node(&"first", [_opt("Hi.")] as Array[DialogueOption], first_time),
			_node(&"again", [_opt("Hello.")] as Array[DialogueOption], second_time)] as Array[DialogueNode])
	var context := DialogueContext.new()
	assert_eq(DialogueRules.entry_index(definition, context), 0, "not met yet: the first entry")
	context.flags = {&"met": true}
	assert_eq(DialogueRules.entry_index(definition, context), 1, "met: the second entry")
	var sergeant: DialogueDefinition = _sergeant()
	var fresh := DialogueContext.new()
	var mask: int = DialogueRules.visible_mask(sergeant.nodes[0], fresh)
	assert_eq(mask, 0b111001, "level 1, quest not started: offer, remember me, wares and goodbye; no turn-in, no veteran")
	fresh.level = 5
	assert_eq(DialogueRules.visible_mask(sergeant.nodes[0], fresh), 0b111101, "level 5 shows the veteran option")


# --- Validator --------------------------------------------------------------------------------------------------

func test_the_validator_accepts_a_sound_dialogue() -> void:
	assert_eq(DialogueValidator.new().validate(_sergeant()), PackedStringArray())


func test_the_validator_finds_the_orphan_node_and_the_broken_reference_seeded_on_purpose() -> void:
	var definition: DialogueDefinition = _sergeant()
	definition.nodes.append(_node(&"nobody_comes_here", [_opt("Bye.")] as Array[DialogueOption]))
	definition.nodes[1].options.append(_opt("Where?", &"missing_node"))
	var problems: PackedStringArray = DialogueValidator.new().validate(definition)
	var text: String = "\n".join(problems)
	assert_true(text.contains("orphan node") and text.contains("nobody_comes_here"), text)
	assert_true(text.contains("broken reference") and text.contains("missing_node"), text)
	assert_eq(problems.size(), 2, "and nothing else: %s" % text)


func test_the_validator_finds_dead_ends_limits_notes_entries_and_translations() -> void:
	var many: Array[DialogueOption] = []
	for i: int in 7:
		many.append(_opt("Option %d." % i))
	var no_note: DialogueNode = _node(&"quiet", many)
	no_note.translator_note = ""
	no_note.text = "x".repeat(DialogueNode.MAX_TEXT_CHARS + 1)
	var definition: DialogueDefinition = _definition(&"broken", [&"quiet", &"gone"] as Array[StringName],
			[no_note, _node(&"dead_end", [] as Array[DialogueOption])] as Array[DialogueNode])
	var validator := DialogueValidator.new()
	validator.translated = func(_msgid: String, _context: StringName) -> bool: return false
	var text: String = "\n".join(validator.validate(definition))
	for expected: String in ["7 options", "no translator note", "text over 600", "dead end", "the entry 'gone'",
			"orphan node", "no translation"]:
		assert_true(text.contains(expected), "expected '%s' in:\n%s" % [expected, text])


func test_the_validator_checks_the_references_of_actions_when_asked() -> void:
	var validator := DialogueValidator.new()
	validator.reference_exists = func(_kind: int, ref: StringName) -> bool: return ref != QUEST
	var text: String = "\n".join(validator.validate(_sergeant()))
	assert_true(text.contains("names 'm_test'"), text)


func test_the_dialogues_of_the_game_are_sound_and_translated_to_spanish() -> void:
	var definitions: Array[DialogueDefinition] = DialogueCatalog.all()
	assert_true(definitions.size() >= 1, "the camp quartermaster is there")
	with_locale("es")
	var validator := DialogueValidator.new()
	validator.translated = func(msgid: String, context: StringName) -> bool:
		return L10n.t(msgid, context) != msgid
	var problems: PackedStringArray = validator.validate_all(definitions)
	assert_eq(problems, PackedStringArray(), "\n".join(problems))


# --- Wire -------------------------------------------------------------------------------------------------------

func test_the_dialogue_messages_round_trip_and_reject_garbage() -> void:
	var show := NetMessages.DialogueShow.new()
	show.session = 513
	show.key = 0xCAFEBABE
	show.node = 3
	show.mask = 0b101
	show.npc = 9
	var bytes: PackedByteArray = show.encode()
	assert_eq(bytes.size(), 13)
	assert_eq(bytes[0], 0x26)
	var back: NetMessages.DialogueShow = NetMessages.DialogueShow.decode(bytes)
	assert_eq([back.session, back.key, back.node, back.mask, back.npc], [513, 0xCAFEBABE, 3, 0b101, 9])
	assert_null(NetMessages.DialogueShow.decode(bytes.slice(0, 12)))
	var choose := NetMessages.DialogueChoose.new()
	choose.session = 513
	choose.option = 5
	var choose_bytes: PackedByteArray = choose.encode()
	assert_eq([choose_bytes.size(), choose_bytes[0]], [4, 0x27])
	assert_eq(NetMessages.DialogueChoose.decode(choose_bytes).option, 5)
	choose_bytes[3] = 6
	assert_null(NetMessages.DialogueChoose.decode(choose_bytes), "there are at most six options")
	var close := NetMessages.DialogueClose.new()
	close.session = 70
	var close_bytes: PackedByteArray = close.encode()
	assert_eq([close_bytes.size(), close_bytes[0]], [3, 0x28])
	assert_eq(NetMessages.DialogueClose.decode(close_bytes).session, 70)
	assert_null(NetMessages.DialogueClose.decode(PackedByteArray([0x28])))


func test_the_dialogue_messages_exist_in_the_catalog_with_their_templates() -> void:
	for key: StringName in [&"dialogue.too_far", &"dialogue.option_unavailable", &"service.in_combat",
			&"service.unavailable"]:
		var id: int = ServerMessages.id_of(key)
		assert_true(id >= 800 and id <= 849, "%s is in the interaction range" % key)
		assert_false(ServerMessageText.render(ServerMessages.make(id)).is_empty())


# --- The server -------------------------------------------------------------------------------------------------

func test_talking_to_an_npc_opens_a_session_on_its_entry_node() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	assert_eq(_talk(id), InteractionRules.Result.OK)
	assert_true(dialogues.is_talking(id))
	assert_eq(dialogues.node_of(id), 0)
	assert_eq(dialogues.opened_count, 1)


func test_an_npc_offers_and_receives_a_quest_through_dialogue() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	_talk(id)
	var session: int = dialogues.session_of(id)
	assert_false(dialogues.choose_option(_entity(id), session, 1), "turning in what is not ready is not offered")
	assert_true(dialogues.choose_option(_entity(id), session, 0), "the offer")
	assert_eq(_accepted, [QUEST] as Array[StringName])
	assert_false(dialogues.is_talking(id), "the option closes the conversation")
	_quest_state = DialogueCondition.QuestState.READY_TO_TURN_IN
	_talk(id)
	session = dialogues.session_of(id)
	assert_false(dialogues.choose_option(_entity(id), session, 0), "the offer is gone: the quest is no longer new")
	assert_true(dialogues.choose_option(_entity(id), session, 1), "the turn-in")
	assert_eq(_turned_in, [QUEST] as Array[StringName])


func test_options_with_unmet_conditions_are_rejected() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	_talk(id)
	var session: int = dialogues.session_of(id)
	var refused_before: int = dialogues.refused_count
	assert_false(dialogues.choose_option(_entity(id), session, 2), "the veteran option needs level 5")
	assert_false(dialogues.choose_option(_entity(id), session, 1), "the turn-in needs the quest ready")
	assert_false(dialogues.choose_option(_entity(id), session, 5 + 1), "an option that does not exist")
	assert_eq(dialogues.refused_count, refused_before + 3)
	assert_true(dialogues.is_talking(id), "a refusal does not end the conversation")
	assert_eq(dialogues.node_of(id), 0)


func test_a_choice_moves_to_the_next_node_and_sets_flags() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	_talk(id)
	var session: int = dialogues.session_of(id)
	assert_true(dialogues.choose_option(_entity(id), session, 3), "Remember me")
	assert_true(dialogues.has_flag(id, &"met"))
	assert_eq(dialogues.node_of(id), 1, "on to the node 'more'")
	assert_true(dialogues.choose_option(_entity(id), session, 0), "Back")
	assert_eq(dialogues.node_of(id), 0)


func test_a_stale_session_or_a_session_of_another_conversation_is_dropped() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	assert_false(dialogues.choose_option(_entity(id), 1, 0), "no conversation")
	_talk(id)
	var session: int = dialogues.session_of(id)
	assert_false(dialogues.choose_option(_entity(id), session + 1, 5), "another session id")
	assert_true(dialogues.is_talking(id))


func test_a_choice_beyond_five_metres_is_refused_and_walking_away_closes() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	_talk(id)
	var session: int = dialogues.session_of(id)
	_server.teleport(id, Vector3(-3.0, 0.0, 3.0))
	await wait_physics_frames(2)
	assert_false(dialogues.choose_option(_entity(id), session, 5), "7 m from the NPC")
	assert_false(dialogues.is_talking(id), "too far: the conversation ends")
	_server.teleport(id, Vector3(-3.0, 0.0, -2.0))
	await wait_physics_frames(2)
	_talk(id)
	assert_true(dialogues.is_talking(id))
	_server.teleport(id, Vector3(-3.0, 0.0, 6.0))
	await wait_physics_frames(3)
	assert_false(dialogues.is_talking(id), "beyond 6 m the tick step closes it")


func test_a_service_option_is_refused_in_combat_and_without_the_service() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	_talk(id)
	var session: int = dialogues.session_of(id)
	assert_false(dialogues.choose_option(_entity(id), session, 4), "no vendor service is wired yet")
	var opened: Array[StringName] = []
	dialogues.service_opener = func(_net_id: int, _kind: int, ref: StringName) -> bool:
		opened.append(ref)
		return true
	var combatant: Combatant = _server._combat.get_combatant(id)
	combatant.in_combat_until = _server.get_tick() + 600
	assert_false(dialogues.choose_option(_entity(id), session, 4), "in combat")
	assert_true(opened.is_empty())
	combatant.in_combat_until = 0
	assert_true(dialogues.choose_option(_entity(id), session, 4), "out of combat the wares open")
	assert_eq(opened, [&"vendor_test"] as Array[StringName])
