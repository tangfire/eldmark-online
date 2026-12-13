extends TestCase
## Interaction with world objects (MUN-16, docs/npcs.md section 5): the shared rules ([InteractionRules],
## [Interactable], [InteractableRegistry]), the wire messages and the server ([ZoneInteractions]) in
## scenes/tests/interaction_test.tscn: an open door changes the collision for everyone, a chest gives its content once per
## player, an inscription is read, the server refuses beyond 3.75 m and damage cuts a channel.

const SCENE: String = "res://scenes/tests/interaction_test.tscn"
const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const DOOR_KEY_ID: StringName = &"test_door"
const CHEST_KEY_ID: StringName = &"test_chest"
const INSCRIPTION_KEY_ID: StringName = &"test_inscription"

var _viewport: SubViewport
var _server: ZoneServer
var _world: Node3D
var _results: Array[Array] = []


class IdleBrain:
	extends BotBrain

	func next_input(tick: int, _position: Vector3, yaw: float) -> PlayerInput:
		var input := PlayerInput.new()
		input.tick = tick
		input.look_yaw = yaw
		return input


func after_each() -> void:
	if is_instance_valid(_server):
		_server.free()
	if is_instance_valid(_viewport):
		_viewport.get_parent().remove_child(_viewport)
		_viewport.free()
	_server = null
	_world = null
	_viewport = null
	_results.clear()
	await wait_process_frames()


# --- Helpers ----------------------------------------------------------------------------------

func _item(object_id: StringName, at: Vector3, type: int = Interactable.Type.CHEST) -> Interactable:
	var item := Interactable.new()
	item.id = object_id
	item.type = type
	item.position = at
	item.radius = Interactable.default_radius(type)
	return item


# The scene of the test in a server with one fake player standing at [param feet]. Returns its net_id.
func _start(feet: Vector3 = Vector3(0.0, 0.0, 0.0)) -> int:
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
	_server._zone_interactions.resolved.connect(
			func(net_id: int, key: int, code: int) -> void: _results.append([net_id, key, code]))
	return id


func _entity(id: int) -> NetEntity:
	return _server.get_registry().get_entity(id)


func _ask(id: int, object_id: StringName, verb: int = 0) -> int:
	return _server._zone_interactions.request(_entity(id), Interactable.key_of(object_id), verb, _server.get_tick() + 1)


func _last_code() -> int:
	return _results.back()[2] if not _results.is_empty() else -99


# A ray along the line between two points on the world layer: true if something solid is in the way.
func _blocked(from: Vector3, to: Vector3) -> bool:
	var query := PhysicsRayQueryParameters3D.create(from, to, PlayerCharacter.WORLD_COLLISION_LAYER)
	return not _world.get_world_3d().direct_space_state.intersect_ray(query).is_empty()


# --- The shared rules -----------------------------------------------------------------------------------------

func test_pick_takes_the_object_in_front_inside_the_radius() -> void:
	var near: Interactable = _item(&"near", Vector3(0.0, 1.2, -2.0))
	var side: Interactable = _item(&"side", Vector3(2.0, 1.2, 0.0))
	var far: Interactable = _item(&"far", Vector3(0.0, 1.2, -5.0))
	var list: Array[Interactable] = [near, side, far]
	var chest := Vector3(0.0, 1.2, 0.0)
	assert_eq(InteractionRules.pick(chest, Vector3(0.0, 0.0, -1.0), list), near, "the one ahead")
	assert_eq(InteractionRules.pick(chest, Vector3(1.0, 0.0, 0.0), list), side, "turning, the one on the side")
	assert_null(InteractionRules.pick(chest, Vector3(0.0, 0.0, 1.0), list), "behind, none: outside the cone")
	var only_far: Array[Interactable] = [far]
	assert_null(InteractionRules.pick(chest, Vector3(0.0, 0.0, -1.0), only_far), "5 m is beyond the 3 m of an object")


func test_pick_scores_angle_plus_ten_per_metre() -> void:
	var chest := Vector3.ZERO
	var close_off_axis: Interactable = _item(&"a", Vector3(1.0, 0.0, -2.0))
	var farther_on_axis: Interactable = _item(&"b", Vector3(0.0, 0.0, -2.9))
	var dir := Vector3(0.0, 0.0, -1.0)
	var angle: float = rad_to_deg(dir.angle_to(close_off_axis.position))
	assert_near(InteractionRules.score_of(chest, dir, close_off_axis), angle + 10.0 * close_off_axis.position.length(), 0.001)
	assert_near(InteractionRules.score_of(chest, dir, farther_on_axis), 29.0, 0.001, "on the axis only the distance counts")
	assert_eq(InteractionRules.pick(chest, dir, [close_off_axis, farther_on_axis] as Array[Interactable]), farther_on_axis,
			"48.9 for the nearer but off-axis loses to 29 for the farther one dead ahead")


func test_pick_cone_is_35_degrees() -> void:
	var chest := Vector3.ZERO
	var inside: Interactable = _item(&"in", Vector3(sin(deg_to_rad(34.0)) * 2.0, 0.0, -cos(deg_to_rad(34.0)) * 2.0))
	var outside: Interactable = _item(&"out", Vector3(sin(deg_to_rad(36.0)) * 2.0, 0.0, -cos(deg_to_rad(36.0)) * 2.0))
	var dir := Vector3(0.0, 0.0, -1.0)
	assert_true(InteractionRules.score_of(chest, dir, inside) >= 0.0, "34 degrees is inside")
	assert_true(InteractionRules.score_of(chest, dir, outside) < 0.0, "36 degrees is outside")


func test_pick_needs_sight_and_gives_way_to_a_knocked_down_ally() -> void:
	var chest := Vector3.ZERO
	var ahead: Interactable = _item(&"ahead", Vector3(0.0, 0.0, -2.0))
	var list: Array[Interactable] = [ahead]
	var dir := Vector3(0.0, 0.0, -1.0)
	assert_eq(InteractionRules.pick(chest, dir, list, func(_a: Vector3, _b: Vector3) -> bool: return true), ahead)
	assert_null(InteractionRules.pick(chest, dir, list, func(_a: Vector3, _b: Vector3) -> bool: return false),
			"a wall in between")
	assert_null(InteractionRules.pick(chest, dir, list, Callable(), true), "the downed ally has priority: the bit is theirs")


func test_registry_indexes_by_key_and_by_position() -> void:
	var registry := InteractableRegistry.new()
	assert_true(registry.add(_item(&"a", Vector3(0.0, 0.0, 0.0))))
	assert_true(registry.add(_item(&"b", Vector3(30.0, 0.0, 0.0))))
	assert_true(registry.add(_item(&"c", Vector3(-9.0, 0.0, -9.0))))
	assert_false(registry.add(_item(&"a", Vector3(1.0, 0.0, 1.0))), "the same id twice is refused")
	assert_eq(registry.size(), 3)
	assert_eq(registry.by_key(Interactable.key_of(&"b")).index, 2)
	assert_eq(registry.by_index(3).id, &"c")
	assert_null(registry.by_index(4))
	var found: Array[Interactable] = registry.near(Vector3(0.0, 0.0, 0.0), 5.0)
	assert_eq(found.size(), 1, "only the one within 5 m")
	assert_eq(registry.near(Vector3(0.0, 0.0, 0.0), 40.0).size(), 3, "all of them across cells")


func test_the_keys_are_stable_and_never_zero() -> void:
	assert_eq(Interactable.key_of(&"test_door"), Interactable.key_of(&"test_door"))
	assert_true(Interactable.key_of(&"test_door") != Interactable.key_of(&"test_chest"))
	assert_true(Interactable.key_of(&"") != 0)


# --- Wire -------------------------------------------------------------------------------------------------------

func test_the_messages_round_trip_and_reject_garbage() -> void:
	var request := NetMessages.InteractRequest.new()
	request.key = 0xDEADBEEF
	request.verb = 1
	var bytes: PackedByteArray = request.encode()
	assert_eq(bytes.size(), 6)
	assert_eq(bytes[0], 0x24)
	var decoded: NetMessages.InteractRequest = NetMessages.InteractRequest.decode(bytes)
	assert_eq(decoded.key, 0xDEADBEEF)
	assert_eq(decoded.verb, 1)
	assert_null(NetMessages.InteractRequest.decode(bytes.slice(0, 5)), "short")
	var bad_verb: PackedByteArray = bytes.duplicate()
	bad_verb[5] = 2
	assert_null(NetMessages.InteractRequest.decode(bad_verb), "an unknown verb")
	var result: NetMessages.InteractResult = NetMessages.InteractResult.make(77, InteractionRules.Result.STARTED, 90)
	var result_bytes: PackedByteArray = result.encode()
	assert_eq(result_bytes.size(), 8)
	assert_eq(result_bytes[0], 0x25)
	var back: NetMessages.InteractResult = NetMessages.InteractResult.decode(result_bytes)
	assert_eq([back.key, back.code, back.channel_ticks], [77, InteractionRules.Result.STARTED, 90])
	var bad_code: PackedByteArray = result_bytes.duplicate()
	bad_code[5] = 200
	assert_null(NetMessages.InteractResult.decode(bad_code), "a code that does not exist")


# --- The server in the test scene ----------------------------------------------------------------------------------

func test_the_scene_registers_its_four_objects_on_both_sides() -> void:
	await _start()
	var registry: InteractableRegistry = _server._zone_interactions.get_registry()
	assert_eq(registry.size(), 4)
	assert_eq(registry.by_index(1).id, &"test_door", "scene order is the index")
	assert_eq(registry.by_key(Interactable.key_of(CHEST_KEY_ID)).type, Interactable.Type.CHEST)
	assert_eq(registry.by_key(Interactable.key_of(CHEST_KEY_ID)).channel_ticks, 90, "1.5 s at 60 Hz")
	var other: InteractableRegistry = InteractableRegistry.from_world(_world)
	assert_eq(other.by_key(Interactable.key_of(DOOR_KEY_ID)).index, 1, "a second build gives the same indexes")


func test_the_index_follows_the_scene_and_not_the_order_of_the_group() -> void:
	await _start()
	var before: InteractableRegistry = InteractableRegistry.from_world(_world)
	var last_id: StringName = before.by_index(4).id
	# The engine returns the group in the order of add_to_group(): a node that rejoins goes last.
	var door: Node = _world.get_node("Interactables/Door")
	door.remove_from_group(InteractableRegistry.GROUP)
	door.add_to_group(InteractableRegistry.GROUP)
	var registry: InteractableRegistry = InteractableRegistry.from_world(_world)
	assert_eq(registry.size(), 4)
	assert_eq(registry.by_key(Interactable.key_of(DOOR_KEY_ID)).index, 1, "the door is still the first of the scene")
	assert_eq(registry.by_index(4).id, last_id, "and the last one is still the last")


func test_an_open_door_changes_the_collision_for_everyone() -> void:
	var id: int = await _start(Vector3(0.0, 0.0, 0.0))
	var door: InteractableNode = _world.get_node("Interactables/Door") as InteractableNode
	var behind := Vector3(0.0, 1.0, -6.0)
	var before := Vector3(0.0, 1.0, 0.0)
	# The leaf is a solid body across the doorway while closed.
	assert_true(_blocked(before, behind), "closed: the way is blocked")
	assert_eq(_ask(id, DOOR_KEY_ID), InteractionRules.Result.OK)
	assert_eq(_server._zone_interactions.get_registry().by_index(1).state, Interactable.STATE_OPEN)
	assert_eq(door.get_leaf().collision_layer, 0, "open: the leaf no longer collides")
	await wait_physics_frames(1)
	assert_false(_blocked(Vector3(0.0, 1.0, -1.0), Vector3(0.0, 1.0, -6.0)), "open: the way is free")
	await wait_physics_frames(15)
	assert_eq(_ask(id, DOOR_KEY_ID), InteractionRules.Result.OK, "the same verb closes it again")
	assert_eq(door.get_leaf().collision_layer, PlayerCharacter.WORLD_COLLISION_LAYER)


func test_the_state_of_a_door_travels_in_an_object_state() -> void:
	var id: int = await _start(Vector3(0.0, 0.0, 0.0))
	var message: PackedByteArray = _server._zone_interactions._state_message(
			_server._zone_interactions.get_registry().by_index(1), 5)
	var state: NetMessages.ObjectState = NetMessages.ObjectState.decode(message)
	assert_not_null(state)
	assert_eq(state.net_id, 1)
	assert_true(state.has_field(Interactable.STATE_FIELD_ID))
	assert_ne_id(id)


func assert_ne_id(id: int) -> void:
	assert_true(id > 0)


func test_a_chest_gives_its_content_once_per_player() -> void:
	var id: int = await _start(Vector3(5.0, 0.0, 3.0))
	var granted: Array[int] = []
	_server._zone_interactions.content_granter = func(net_id: int, item: StringName, count: int) -> int:
		granted.append(count)
		assert_eq([net_id, item], [id, &"potion_health"])
		return InteractionRules.Result.OK
	# 1.5 s channel.
	assert_eq(_ask(id, CHEST_KEY_ID), InteractionRules.Result.STARTED)
	assert_true(_server._zone_interactions.is_channeling(id))
	await wait_physics_frames(100)
	assert_eq(_last_code(), InteractionRules.Result.OK, "the channel completed")
	assert_eq(granted, [2], "the content, once")
	assert_true(_server._zone_interactions.has_used(id, Interactable.key_of(CHEST_KEY_ID)))
	assert_eq(_ask(id, CHEST_KEY_ID), InteractionRules.Result.ALREADY_OPENED, "a second time, nothing")
	assert_eq(granted.size(), 1)


func test_a_full_bag_does_not_spend_the_chest() -> void:
	var id: int = await _start(Vector3(5.0, 0.0, 3.0))
	_server._zone_interactions.content_granter = func(_n: int, _i: StringName, _c: int) -> int:
		return InteractionRules.Result.NO_ROOM
	assert_eq(_ask(id, CHEST_KEY_ID), InteractionRules.Result.STARTED)
	await wait_physics_frames(100)
	assert_eq(_last_code(), InteractionRules.Result.NO_ROOM)
	assert_false(_server._zone_interactions.has_used(id, Interactable.key_of(CHEST_KEY_ID)), "it can be tried again")


func test_an_inscription_is_read_and_changes_nothing() -> void:
	var id: int = await _start(Vector3(-5.0, 0.0, 3.0))
	assert_eq(_ask(id, INSCRIPTION_KEY_ID), InteractionRules.Result.OK)
	assert_eq(_ask(id, INSCRIPTION_KEY_ID), InteractionRules.Result.OK, "it can be read again")
	assert_false(_server._zone_interactions.is_channeling(id))


func test_the_server_refuses_beyond_the_radius_plus_75_centimetres() -> void:
	# The chest's focus is at 0.4 m; the player's chest at 1.2 m: stay on the ground plane to measure.
	var id: int = await _start(Vector3(-5.0, 0.0, 1.0 + 3.0))
	var far: int = _ask(id, INSCRIPTION_KEY_ID)
	# 3 m in z and 0.1 m in height: inside 3.75.
	assert_eq(far, InteractionRules.Result.OK, "3.0 m is in reach")
	_server.teleport(id, Vector3(-5.0, 0.0, 1.0 + 3.7))
	await wait_physics_frames(15)
	assert_eq(_ask(id, INSCRIPTION_KEY_ID), InteractionRules.Result.OK, "3.7 m is within the 0.75 m tolerance")
	_server.teleport(id, Vector3(-5.0, 0.0, 1.0 + 3.9))
	await wait_physics_frames(15)
	assert_eq(_ask(id, INSCRIPTION_KEY_ID), InteractionRules.Result.OUT_OF_RANGE, "3.9 m is out")


func test_damage_cuts_a_channel() -> void:
	var id: int = await _start(Vector3(5.0, 0.0, 3.0))
	var calls: Array[int] = []
	_server._zone_interactions.content_granter = func(_n: int, _i: StringName, _c: int) -> int:
		calls.append(1)
		return InteractionRules.Result.OK
	assert_eq(_ask(id, CHEST_KEY_ID), InteractionRules.Result.STARTED)
	await wait_physics_frames(20)
	_server.get_combat().get_combatant(id).take_damage(5, _server.get_tick())
	await wait_physics_frames(3)
	assert_eq(_last_code(), InteractionRules.Result.CANCELED)
	assert_false(_server._zone_interactions.is_channeling(id))
	await wait_physics_frames(100)
	assert_true(calls.is_empty(), "a cut channel gives nothing")
	assert_false(_server._zone_interactions.has_used(id, Interactable.key_of(CHEST_KEY_ID)), "and spends nothing")


func test_moving_more_than_half_a_metre_cuts_a_channel() -> void:
	var id: int = await _start(Vector3(5.0, 0.0, 3.0))
	assert_eq(_ask(id, CHEST_KEY_ID), InteractionRules.Result.STARTED)
	await wait_physics_frames(5)
	_server.teleport(id, Vector3(5.0, 0.0, 2.3))
	await wait_physics_frames(5)
	assert_eq(_last_code(), InteractionRules.Result.CANCELED)


func test_requests_over_five_a_second_are_dropped() -> void:
	var id: int = await _start(Vector3(-5.0, 0.0, 3.0))
	var accepted: int = 0
	var dropped: int = 0
	for i: int in 12:
		if _ask(id, INSCRIPTION_KEY_ID) == -1:
			dropped += 1
		else:
			accepted += 1
	assert_eq(accepted, 5, "a burst of five")
	assert_eq(dropped, 7)


func test_a_dead_player_cannot_interact() -> void:
	var id: int = await _start(Vector3(-5.0, 0.0, 3.0))
	_server.get_combat().get_combatant(id).health = 0
	assert_eq(_ask(id, INSCRIPTION_KEY_ID), InteractionRules.Result.NOT_ALLOWED)
