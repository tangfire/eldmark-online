extends TestCase
## The roles of the service NPCs (MUN-55, docs/npcs.md section 7): the shared role table, the validator (a repeated tag, an
## unreserved name, a capital without its Master, a dialogue that opens a service its role does not provide), the camp NPCs of
## the Vado Gris scene, and the server ([ZoneServices]) in scenes/tests/service_npc_test.tscn: every role opens its window, a
## service is refused beyond 5 m, in combat and for a role that does not provide it, and the provisional window of a service
## gives way to the real one when its owner registers a provider.

const SCENE: String = "res://scenes/tests/service_npc_test.tscn"
const CAMP_SCENE: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const Kind = DialogueAction.Kind
const Role = NpcRole.Role

var _viewport: SubViewport
var _server: ZoneServer
var _world: Node3D
var _opened: Array = []


class IdleBrain:
	extends BotBrain

	func next_input(tick: int, _position: Vector3, yaw: float) -> PlayerInput:
		var input := PlayerInput.new()
		input.tick = tick
		input.look_yaw = yaw
		return input


func before_each() -> void:
	DialogueCatalog.reset()
	_opened.clear()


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

# A dialogue whose first option holds one action of each of [param kinds] per option, and a last option that closes it.
func _dialogue(id: StringName, kinds: Array[int]) -> DialogueDefinition:
	var options: Array[DialogueOption] = []
	for kind: int in kinds:
		var option := DialogueOption.new()
		option.text = "Open %d." % kind
		var action := DialogueAction.new()
		action.kind = kind as Kind
		action.ref = &"thing"
		option.actions = [action] as Array[DialogueAction]
		options.append(option)
	var bye := DialogueOption.new()
	bye.text = "Goodbye."
	options.append(bye)
	var node := DialogueNode.new()
	node.node_id = &"root"
	node.text = "Hello."
	node.translator_note = "Test."
	node.options = options
	var definition := DialogueDefinition.new()
	definition.id = id
	definition.speaker_tag = id
	definition.entries = [&"root"] as Array[StringName]
	definition.nodes = [node] as Array[DialogueNode]
	return definition


# The dialogues of the test capital: each NPC offers the services of its role.
func _register_capital_dialogues() -> void:
	var services: Dictionary = {
		&"test_merchant": [Kind.OPEN_VENDOR], &"test_armorer": [Kind.OPEN_VENDOR, Kind.OPEN_REPAIR],
		&"test_banker": [Kind.OPEN_BANK], &"test_master": [Kind.OPEN_SPECIALIZATION], &"test_caravan": [Kind.OPEN_TRAVEL],
		&"test_mentor_vanguard": [], &"test_mentor_linebreaker": [], &"test_mentor_hunter": [], &"test_mentor_healer": [],
	}
	for id: StringName in services:
		var kinds: Array[int] = []
		kinds.assign(services[id])
		assert_true(DialogueCatalog.register(_dialogue(id, kinds)), "registers %s" % id)


func _record(tag: StringName, npc_name: String, role: int, dialogue: StringName = &"", capital: StringName = &"") -> Dictionary:
	return {"tag": tag, "name": npc_name, "role": role, "dialogue_id": dialogue, "capital": capital, "node": String(tag)}


func _text(problems: PackedStringArray) -> String:
	return "\n".join(problems)


# The records of the markers of the packed scene [param path], read from the scene file without instantiating it.
func _records_of(path: String) -> Array[Dictionary]:
	var state: SceneState = (load(path) as PackedScene).get_state()
	var records: Array[Dictionary] = []
	for i: int in state.get_node_count():
		var values: Dictionary = {}
		for p: int in state.get_node_property_count(i):
			values[state.get_node_property_name(i, p)] = state.get_node_property_value(i, p)
		if values.has(&"npc_tag"):
			records.append({"tag": values[&"npc_tag"], "name": values.get(&"npc_name", ""),
					"role": values.get(&"role", Role.CIVILIAN), "dialogue_id": values.get(&"dialogue_id", &""),
					"capital": values.get(&"capital", &""), "node": String(state.get_node_name(i))})
	return records


func _start() -> int:
	_register_capital_dialogues()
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
	config.zone_id = "service_npc_test"
	assert_eq(_server.start(config, _world, null, DevAuthProvider.new()), OK, "the server starts")
	var id: int = _server.add_fake_player(IdleBrain.new(1, BotBrain.Pattern.CIRCLE, Vector3.ZERO, 1.0), VARDHEIM)
	await wait_physics_frames(2)
	_server._zone_services.opened.connect(func(net_id: int, kind: int, tag: StringName) -> void:
		_opened.append([net_id, kind, tag]))
	return id


func _entity(id: int) -> NetEntity:
	return _server.get_registry().get_entity(id)


# Stands in front of the NPC [param tag] at [param distance] metres and starts the conversation. Returns the session.
func _talk_to(id: int, tag: StringName, distance: float = 2.0) -> int:
	var npc: Interactable = _server._zone_interactions.get_registry().by_key(Interactable.key_of(tag))
	assert_not_null(npc, "the NPC %s is in the scene" % tag)
	_server.teleport(id, Vector3(npc.position.x, 0.0, npc.position.z + distance))
	await wait_physics_frames(14)  # The interaction rate limit (5 per second) refills.
	assert_eq(_server._zone_interactions.request(_entity(id), Interactable.key_of(tag), 0, _server.get_tick() + 1),
			InteractionRules.Result.OK, "talk to %s" % tag)
	return _server._zone_dialogues.session_of(id)


# --- Roles and validator ----------------------------------------------------------------------------------------

func test_each_role_provides_the_services_of_the_design_table() -> void:
	assert_true(ServiceNpcRole.allows(Role.PROVISIONS_MERCHANT, Kind.OPEN_VENDOR))
	assert_false(ServiceNpcRole.allows(Role.PROVISIONS_MERCHANT, Kind.OPEN_REPAIR))
	assert_true(ServiceNpcRole.allows(Role.ARMORER, Kind.OPEN_REPAIR))
	assert_true(ServiceNpcRole.allows(Role.BANKER, Kind.OPEN_BANK))
	assert_true(ServiceNpcRole.allows(Role.MASTER_OF_ORDERS, Kind.OPEN_SPECIALIZATION))
	assert_true(ServiceNpcRole.allows(Role.CARAVAN_MASTER, Kind.OPEN_TRAVEL))
	assert_false(ServiceNpcRole.allows(Role.MENTOR, Kind.OPEN_SPECIALIZATION), "the mentors give identity, the Master is the service")
	assert_false(ServiceNpcRole.allows(Role.CIVILIAN, Kind.OPEN_VENDOR))
	for role: int in ServiceNpcRole.all():
		assert_eq(ServiceNpcRole.from_id(ServiceNpcRole.id_of(role)), role, "the id of role %d round-trips" % role)
	assert_eq(ServiceNpcRole.from_id(&"nobody"), -1)


func test_the_validator_finds_a_repeated_tag_an_unreserved_name_and_a_bad_name() -> void:
	var records: Array[Dictionary] = [
		_record(&"a", "Torvald", Role.CIVILIAN), _record(&"a", "Sigrun", Role.CIVILIAN),
		_record(&"b", "Zzyzx", Role.CIVILIAN), _record(&"c", "torvald", Role.CIVILIAN), _record(&"d", "", Role.CIVILIAN),
		_record(&"e", "Bad Name", Role.CIVILIAN),
	]
	var text: String = _text(ServiceNpcValidator.validate(records))
	for expected: String in ["npc_tag repeated", "'Zzyzx' is not reserved", "already taken", "no proper name", "'Bad Name' breaks"]:
		assert_true(text.contains(expected), "expected '%s' in:\n%s" % [expected, text])
	assert_false(_text(ServiceNpcValidator.validate([_record(&"z", "Zzyzx", Role.CIVILIAN)], false)).contains("reserved"),
			"the reservation can be waived")


func test_the_validator_checks_the_dialogue_against_the_role() -> void:
	DialogueCatalog.register(_dialogue(&"opens_vendor", [Kind.OPEN_VENDOR]))
	DialogueCatalog.register(_dialogue(&"opens_nothing", []))
	var records: Array[Dictionary] = [
		_record(&"m1", "Torvald", Role.MENTOR, &"opens_vendor"),
		_record(&"m2", "Sigrun", Role.PROVISIONS_MERCHANT, &"opens_nothing"),
		_record(&"m3", "Hedda", Role.BANKER),
		_record(&"m4", "Rurik", Role.CIVILIAN, &"missing_dialogue"),
	]
	var text: String = _text(ServiceNpcValidator.validate(records))
	for expected: String in ["opens a service the role mentor does not provide", "never opens", "no dialogue to open", "does not exist"]:
		assert_true(text.contains(expected), "expected '%s' in:\n%s" % [expected, text])


func test_the_validator_requires_one_master_and_the_mentors_in_each_capital() -> void:
	var records: Array[Dictionary] = [_record(&"x", "Hedda", Role.MASTER_OF_ORDERS, &"", &"cap"),
			_record(&"y", "Rurik", Role.MENTOR, &"", &"cap")]
	var text: String = _text(ServiceNpcValidator.validate(records))
	assert_true(text.contains("capital cap: 1 of the role mentor, 4 required"), text)
	assert_false(text.contains("of the role master_of_orders"), "one Master is right")
	records.append(_record(&"z", "Ragna", Role.MASTER_OF_ORDERS, &"", &"cap"))
	assert_true(_text(ServiceNpcValidator.validate(records)).contains("2 of the role master_of_orders"))


func test_the_test_capital_and_the_vado_gris_camp_pass_the_validator() -> void:
	_register_capital_dialogues()
	var capital: Array[Dictionary] = _records_of(SCENE)
	assert_eq(capital.size(), 9, "a merchant, an armorer, a banker, the Master, a caravan master and four mentors")
	assert_eq(_text(ServiceNpcValidator.validate(capital)), "")
	var camp: Array[Dictionary] = _records_of(CAMP_SCENE)
	assert_eq(camp.size(), 3, "Eira, Torvald and Sigrun")
	assert_eq(_text(ServiceNpcValidator.validate(camp)), "")


func test_the_provisional_dialogues_of_every_service_exist_and_are_sound() -> void:
	for kind: int in ZoneServices.PROVISIONAL:
		var definition: DialogueDefinition = DialogueCatalog.by_id(ZoneServices.PROVISIONAL[kind])
		assert_not_null(definition, "the provisional window of service %d" % kind)
		if definition != null:
			assert_eq(definition.speaker_tag, DialogueDefinition.SPEAKER_NPC)
			assert_eq(DialogueValidator.new().validate(definition), PackedStringArray())


# --- The server -------------------------------------------------------------------------------------------------

func test_every_role_opens_its_window() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	var cases: Array = [
		[&"test_merchant", 0, Kind.OPEN_VENDOR], [&"test_armorer", 0, Kind.OPEN_VENDOR], [&"test_armorer", 1, Kind.OPEN_REPAIR],
		[&"test_banker", 0, Kind.OPEN_BANK], [&"test_master", 0, Kind.OPEN_SPECIALIZATION],
		[&"test_caravan", 0, Kind.OPEN_TRAVEL],
	]
	for case: Array in cases:
		var session: int = await _talk_to(id, case[0])
		_opened.clear()
		assert_true(dialogues.choose_option(_entity(id), session, case[1]), "%s option %d" % [case[0], case[1]])
		assert_eq(_opened, [[id, case[2], case[0]]], "the window of %s opened" % case[0])
		var shown: DialogueDefinition = DialogueCatalog.by_id(ZoneServices.PROVISIONAL[case[2]])
		assert_eq(dialogues.session_of(id) != session, true, "a new conversation holds the provisional window")
		assert_true(dialogues.is_talking(id))
		assert_eq(shown.id, ZoneServices.PROVISIONAL[case[2]])
		dialogues.choose_option(_entity(id), dialogues.session_of(id), 0)
		assert_false(dialogues.is_talking(id), "'Understood' closes the provisional window")
	assert_eq(_server._zone_services.opened_count, cases.size())


func test_a_mentor_talks_but_opens_no_window() -> void:
	var id: int = await _start()
	var session: int = await _talk_to(id, &"test_mentor_vanguard")
	assert_true(session > 0)
	assert_eq(_server._zone_dialogues.node_of(id), 0)
	assert_false(_server._zone_services.open_service(id, Kind.OPEN_SPECIALIZATION, &"x"), "a mentor is not the Master")
	assert_true(_opened.is_empty())


func test_a_role_cannot_open_a_service_it_does_not_provide() -> void:
	var id: int = await _start()
	# The dialogue of the merchant is changed to also offer the bank: the role still refuses it.
	DialogueCatalog.reset()
	var cheating: Array[int] = [Kind.OPEN_BANK]
	DialogueCatalog.register(_dialogue(&"test_merchant", cheating))
	var session: int = await _talk_to(id, &"test_merchant")
	assert_false(_server._zone_dialogues.choose_option(_entity(id), session, 0))
	assert_true(_opened.is_empty())
	assert_eq(_server._zone_services.refused_count, 1)


func test_a_service_is_refused_beyond_five_metres_and_in_combat() -> void:
	var id: int = await _start()
	var dialogues: ZoneDialogues = _server._zone_dialogues
	var session: int = await _talk_to(id, &"test_merchant")
	var npc: Interactable = dialogues.npc_of(id)
	# Beyond 5 m the choice is refused by the dialogue and the conversation closes; the service never opens.
	_server.teleport(id, Vector3(npc.position.x, 0.0, npc.position.z + 5.6))
	await wait_physics_frames(2)
	assert_false(dialogues.choose_option(_entity(id), session, 0), "6 m away")
	assert_true(_opened.is_empty())
	assert_false(_server._zone_services.open_service(id, Kind.OPEN_VENDOR, &"x"), "no conversation left, no service")
	# The service itself also checks the distance: stand talking at 4 m, then move to 5.5 m without the step closing it.
	session = await _talk_to(id, &"test_merchant", 4.0)
	_server.teleport(id, Vector3(npc.position.x, 0.0, npc.position.z + 5.5))
	await wait_physics_frames(1)
	assert_false(_server._zone_services.open_service(id, Kind.OPEN_VENDOR, &"x"), "5.5 m is beyond the reach of a service")
	# In combat.
	session = await _talk_to(id, &"test_merchant")
	var combatant: Combatant = _server._combat.get_combatant(id)
	combatant.in_combat_until = _server.get_tick() + 600
	assert_false(dialogues.choose_option(_entity(id), session, 0), "in combat")
	assert_false(_server._zone_services.open_service(id, Kind.OPEN_VENDOR, &"x"), "the service checks combat on its own")
	assert_true(_opened.is_empty())
	combatant.in_combat_until = 0
	assert_true(dialogues.choose_option(_entity(id), session, 0), "out of combat it opens")
	assert_eq(_opened.size(), 1)


func test_a_real_provider_replaces_the_provisional_window() -> void:
	var id: int = await _start()
	var served: Array = []
	_server._zone_services.set_provider(Kind.OPEN_BANK, func(net_id: int, npc: Interactable, ref: StringName) -> bool:
		served.append([net_id, npc.id, ref])
		return true)
	var session: int = await _talk_to(id, &"test_banker")
	assert_true(_server._zone_dialogues.choose_option(_entity(id), session, 0))
	assert_eq(served, [[id, &"test_banker", &"thing"]])
	assert_eq(_opened, [[id, Kind.OPEN_BANK, &"test_banker"]])
	_server._zone_services.set_provider(Kind.OPEN_BANK, Callable())
