extends TestCase
## A real client ([NetClient] in bot mode) interacts with objects over ENet on 127.0.0.1 (MUN-16): INTERACT_REQUEST goes out,
## the server validates, answers with INTERACT_RESULT and tells everybody the new state of a door in an OBJECT_STATE, and a
## request from far away is refused. The rules themselves are in [code]test_interaction.gd[/code].

const SCENE: String = "res://scenes/tests/interaction_test.tscn"
const WAIT_FRAMES: int = 900

var _root: Node
var _server_viewport: SubViewport
var _client_viewport: SubViewport
var _server: ZoneServer
var _client: NetClient
var _port: int = 0
var _results: Array[Array] = []
var _states: Array[Array] = []


func before_each() -> void:
	_root = Node.new()
	_root.name = "InteractionLoopback"
	tree.root.add_child(_root)


func after_each() -> void:
	if is_instance_valid(_client_viewport):
		_client_viewport.free()
	if is_instance_valid(_server_viewport):
		_server_viewport.free()
	_client_viewport = null
	_server_viewport = null
	_server = null
	_client = null
	_results.clear()
	_states.clear()
	if is_instance_valid(_root):
		tree.root.remove_child(_root)
		_root.free()
	_root = null
	await wait_process_frames()


func _wait_until(condition: Callable, max_frames: int = WAIT_FRAMES) -> bool:
	for _i: int in max_frames:
		if condition.call():
			return true
		await tree.physics_frame
	return condition.call()


func _connect() -> bool:
	_port = NetHarness.free_udp_port()
	_server_viewport = NetHarness.make_world_viewport(_root, SCENE)
	var config := ServerConfig.new()
	config.port = _port
	config.zone_id = "test_world"
	config.max_players = 8
	config.no_dummies = true
	_server = NetHarness.start_server(_server_viewport, config)
	await wait_physics_frames(3)
	if not assert_not_null(_server, "the server starts"):
		return false
	_client_viewport = NetHarness.make_world_viewport(_root, SCENE)
	_client = NetHarness.start_bot(_client_viewport, _port, NetProtocol.Realm.VARDHEIM, 7)
	_client.interact_result.connect(func(key: int, code: int, ticks: int) -> void: _results.append([key, code, ticks]))
	_client.interactable_state.connect(func(index: int, state: int) -> void: _states.append([index, state]))
	return await _wait_until(func() -> bool: return _client.get_state() == NetClient.State.IN_WORLD)


func test_a_door_opens_for_everyone_and_a_far_request_is_refused() -> void:
	if not assert_true(await _connect(), "the bot enters the world"):
		return
	var net_id: int = _client.get_net_id()
	var door_key: int = Interactable.key_of(&"test_door")
	# A request from far away: the bot spawns about 12 m from the door.
	assert_true(_client.send_interact(door_key))
	var refused: bool = await _wait_until(func() -> bool: return not _results.is_empty())
	assert_true(refused, "the server answers")
	assert_eq(_results[0][1], InteractionRules.Result.OUT_OF_RANGE, "beyond 3.75 m")
	assert_true(_states.is_empty(), "and nothing changed")
	# Next to the door.
	_results.clear()
	_server.teleport(net_id, Vector3(0.0, 0.0, -1.0))
	await wait_physics_frames(15)
	assert_true(_client.send_interact(door_key))
	var answered: bool = await _wait_until(func() -> bool: return not _results.is_empty())
	assert_true(answered, "the server answers again")
	assert_eq(_results[0][1], InteractionRules.Result.OK, "in reach: it opens")
	var told: bool = await _wait_until(func() -> bool: return not _states.is_empty())
	assert_true(told, "the new state arrives as an OBJECT_STATE")
	assert_eq(_states[0], [1, Interactable.STATE_OPEN])
	var server_door: InteractableNode = NetHarness.get_world(_server_viewport).get_node("Interactables/Door") as InteractableNode
	assert_eq(server_door.get_leaf().collision_layer, 0, "the server's door no longer collides")
	assert_eq(int(_client.get_stats()["malformed_packets"]), 0, "not a single malformed packet")


func test_a_dialogue_travels_over_the_network_by_indices() -> void:
	DialogueCatalog.reset()
	var first := DialogueNode.new()
	first.node_id = &"first"
	first.text = "Hello."
	first.translator_note = "Test."
	var next_option := DialogueOption.new()
	next_option.text = "More."
	next_option.next_node = &"second"
	var hidden_option := DialogueOption.new()
	hidden_option.text = "Veterans only."
	var veteran := DialogueCondition.new()
	veteran.kind = DialogueCondition.Kind.LEVEL_AT_LEAST
	veteran.amount = 30
	hidden_option.conditions = [veteran] as Array[DialogueCondition]
	var leave_option := DialogueOption.new()
	leave_option.text = "Bye."
	first.options = [next_option, hidden_option, leave_option] as Array[DialogueOption]
	var second := DialogueNode.new()
	second.node_id = &"second"
	second.text = "Goodbye."
	second.translator_note = "Test."
	second.options = [leave_option] as Array[DialogueOption]
	var definition := DialogueDefinition.new()
	definition.id = &"test_sergeant"
	definition.speaker_tag = &"test_sergeant"
	definition.entries = [&"first"] as Array[StringName]
	definition.nodes = [first, second] as Array[DialogueNode]
	assert_true(DialogueCatalog.register(definition))
	var shown: Array[Array] = []
	var closed: Array[int] = []
	if not assert_true(await _connect(), "the bot enters the world"):
		DialogueCatalog.reset()
		return
	_client.dialogue_shown.connect(func(session: int, key: int, node: int, mask: int, npc: int) -> void:
		shown.append([session, key, node, mask, npc]))
	_client.dialogue_closed.connect(func(session: int) -> void: closed.append(session))
	_server.teleport(_client.get_net_id(), Vector3(-3.0, 0.0, -2.0))
	await wait_physics_frames(15)
	assert_true(_client.send_interact(Interactable.key_of(&"test_sergeant")))
	assert_true(await _wait_until(func() -> bool: return not shown.is_empty()), "DIALOGUE_SHOW arrives")
	assert_eq(shown[0][1], definition.get_key())
	assert_eq(shown[0][2], 0, "the entry node")
	assert_eq(shown[0][3], 0b101, "the veteran option is hidden from a level 1 player")
	assert_eq(shown[0][4], 4, "the sergeant is the fourth object of the scene")
	var session: int = shown[0][0]
	assert_true(_client.send_dialogue_choose(session, 1))
	await wait_physics_frames(20)
	assert_eq(shown.size(), 1, "a hidden option is refused: nothing new is shown")
	assert_true(_client.send_dialogue_choose(session, 0))
	assert_true(await _wait_until(func() -> bool: return shown.size() == 2), "the next node arrives")
	assert_eq(shown[1][2], 1)
	assert_true(_client.send_dialogue_choose(session, 0), "Bye closes it")
	assert_true(await _wait_until(func() -> bool: return not closed.is_empty()), "the server closes the dialogue")
	assert_eq(closed[0], session)
	assert_false(_server._zone_dialogues.is_talking(_client.get_net_id()))
	assert_eq(int(_client.get_stats()["malformed_packets"]), 0)
	DialogueCatalog.reset()
