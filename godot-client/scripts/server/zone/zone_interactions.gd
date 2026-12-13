class_name ZoneInteractions
extends RefCounted
## Interaction with world objects on the server (docs/npcs.md section 5, MUN-16): it receives INTERACT_REQUEST, checks
## distance, line of sight, state, requirements and rate, runs the channel of the interactions that have one, applies the
## effect (a door opens, a chest gives its content once per player, an inscription is read) and answers with
## INTERACT_RESULT. The shared state of a door or lever travels to everyone in an OBJECT_STATE whose net_id is the
## object's [member Interactable.index] and whose field is [constant Interactable.STATE_FIELD_ID].
## [br][br]
## [b]What lives here[/b]: the [InteractableRegistry] of the zone ([method setup]), [method request] (the whole
## validation, usable without a network for fake players), the channels ([method step]) and the per-player records
## (what each player already opened).
## [br][br]
## [b]Tick step[/b]: [method step] runs after the combat step, so that damage dealt this tick cuts the channel on this
## tick. INTERACT_REQUEST is handled on arrival, like every other intent, and takes effect at once.
## [br][br]
## [b]Touch this file[/b] to add an interaction type or change what the server checks. The INTERACT input bit is not
## here: it stays for reviving and finishing the knocked down ([DownedSystem]); a knocked-down player cannot interact with
## objects.
## [br][br]
## It is a plain [RefCounted] owned by the [ZoneServer], which builds it in [code]_init[/code] and passes
## itself in. The state it works on stays reachable through [code]_z[/code]; the state that only this
## subsystem uses lives here. It never runs a step of the tick on its own: [method ZoneServer._physics_process]
## calls it at the point the tick order (documented in its header) requires.

## Requests per second a player may send, and the burst (docs/npcs.md section 5.2).
const RATE_PER_SECOND: float = 5.0
const RATE_BURST: float = 5.0
## Height (m) above the feet of the chest, the point reach is measured from, and of the eye, where sight starts.
const CHEST_HEIGHT: float = 1.2
const EYE_HEIGHT: float = 1.6
## Metres a player may move during a channel before it is cut.
const CHANNEL_MOVE_LIMIT_M: float = 0.5
## Buttons that count as attacking and cut a channel.
const ATTACK_BUTTONS: int = PlayerInput.PRIMARY | PlayerInput.ABILITY_1 | PlayerInput.ABILITY_2 | PlayerInput.ABILITY_3

## An interaction was decided: [param net_id] asked for [param key] and the answer was [param code] (an
## [enum InteractionRules.Result]). Tests and metrics listen to it.
signal resolved(net_id: int, key: int, code: int)

## Gives a chest's content: [code]call(net_id, item_id, count) -> int[/code] returning an [enum InteractionRules.Result]
## (OK or NO_ROOM). The server wires it to the progress service; without one nothing is given.
var content_granter: Callable = Callable()
## Interactions decided and refused since the start (the report).
var completed_count: int = 0
var refused_count: int = 0

var _z: ZoneServer
var _registry: InteractableRegistry = InteractableRegistry.new()
# net_id -> its request limiter.
var _limiters: Dictionary[int, RateLimiter] = {}
# net_id -> its running channel.
var _channels: Dictionary[int, Channel] = {}
# Player key -> {object key -> true} of the personal objects they already used.
var _used: Dictionary[String, Dictionary] = {}


## A running channel of one player.
class Channel:
	extends RefCounted
	var key: int = 0
	var verb: int = 0
	var start_tick: int = 0
	var end_tick: int = 0
	var start_position: Vector3 = Vector3.ZERO


func _init(zone: ZoneServer) -> void:
	_z = zone


## Builds the registry from the zone scene [param world] and puts every door and lever in its starting state.
func setup(world: Node) -> void:
	_registry = InteractableRegistry.from_world(world)
	for item: Interactable in _registry.get_all():
		_apply_to_node(item)


func get_registry() -> InteractableRegistry:
	return _registry


## true while [param net_id] has a channel running.
func is_channeling(net_id: int) -> bool:
	return _channels.has(net_id)


## true if the player [param net_id] already used the personal object [param key].
func has_used(net_id: int, key: int) -> bool:
	var entity: NetEntity = _z._registry.get_entity(net_id)
	return entity != null and _used.get(_key_of(entity), {}).has(key)


## INTERACT_REQUEST of [param peer]: only an IN_WORLD peer sends it, and what does not decode is a strike.
func handle_packet(peer: ServerPeer, bytes: PackedByteArray) -> void:
	if peer.state != ServerPeer.State.IN_WORLD or peer.entity == null:
		_z._zone_sessions._add_strike(peer, "INTERACT_REQUEST fuera del mundo")
		return
	var message: NetMessages.InteractRequest = NetMessages.InteractRequest.decode(bytes)
	if message == null:
		_z._zone_sessions._add_strike(peer, "INTERACT_REQUEST mal formado")
		return
	if _registry.by_key(message.key) == null:
		_z._zone_sessions._add_strike(peer, "objeto interactuable inexistente")
		return
	request(peer.entity, message.key, message.verb, _z._tick + 1)


## The whole validation and the effect for [param entity] asking for the object [param key] at tick [param s]. Returns the
## [enum InteractionRules.Result] it decided and sends it to the player. A request over the rate is dropped without an
## answer (and counted as a strike by [method handle_packet]'s caller through the limiter).
func request(entity: NetEntity, key: int, verb: int, s: int) -> int:
	var limiter: RateLimiter = _limiters.get(entity.net_id)
	if limiter == null:
		limiter = RateLimiter.new(RATE_PER_SECOND / float(Engine.physics_ticks_per_second), RATE_BURST)
		_limiters[entity.net_id] = limiter
	if not limiter.try_consume(s):
		var peer: ServerPeer = _z._peers.get(entity.owner_peer)
		if peer != null:
			_z._zone_sessions._add_strike(peer, "exceso de interacciones")
		return -1
	var item: Interactable = _registry.by_key(key)
	var code: int = _validate(entity, item, s)
	if code != InteractionRules.Result.OK:
		return _answer(entity, key, code)
	# A second request while channeling this very object is ignored; another object replaces the channel.
	if _channels.has(entity.net_id):
		if _channels[entity.net_id].key == key:
			return _answer(entity, key, InteractionRules.Result.BUSY)
		_cut(entity.net_id, InteractionRules.Result.CANCELED)
	if item.channel_ticks > 0:
		var channel := Channel.new()
		channel.key = key
		channel.verb = verb
		channel.start_tick = s
		channel.end_tick = s + item.channel_ticks
		channel.start_position = entity.get_position()
		_channels[entity.net_id] = channel
		return _answer(entity, key, InteractionRules.Result.STARTED, item.channel_ticks)
	return _answer(entity, key, _apply(entity, item, verb, s))


## Runs the channels of tick [param s]: cut by damage taken since they began, by attacking or by moving more than
## [constant CHANNEL_MOVE_LIMIT_M]; completed when their time is up.
func step(s: int) -> void:
	if _channels.is_empty():
		return
	for net_id: int in _channels.keys():
		var channel: Channel = _channels[net_id]
		var entity: NetEntity = _z._registry.get_entity(net_id)
		var combatant: Combatant = _z._combat.get_combatant(net_id) if entity != null else null
		if entity == null or combatant == null:
			_channels.erase(net_id)
			continue
		var moved: float = Vector2(entity.get_position().x - channel.start_position.x,
				entity.get_position().z - channel.start_position.z).length()
		var attacked: bool = combatant.last_buttons_tick > channel.start_tick \
				and (combatant.last_buttons & ATTACK_BUTTONS) != 0
		if not combatant.is_alive() or combatant.last_damage_tick > channel.start_tick or attacked \
				or moved > CHANNEL_MOVE_LIMIT_M:
			_cut(net_id, InteractionRules.Result.CANCELED)
		elif s >= channel.end_tick:
			_channels.erase(net_id)
			var item: Interactable = _registry.by_key(channel.key)
			_answer(entity, channel.key, _apply(entity, item, channel.verb, s))


## Sends the current state of every door and lever that is not in its starting state to the newcomer [param peer].
func on_arrival(peer: ServerPeer) -> void:
	for item: Interactable in _registry.get_all():
		if item.state != Interactable.STATE_DEFAULT:
			_z._send(peer, NetProtocol.CH_RELIABLE, _state_message(item, _z._tick))


## Forgets the limiter and the channel of a player who left.
func on_departure(net_id: int) -> void:
	_limiters.erase(net_id)
	_channels.erase(net_id)


# --- Validation and effects -------------------------------------------------------------------------------------

func _validate(entity: NetEntity, item: Interactable, s: int) -> int:
	if item == null:
		return InteractionRules.Result.OUT_OF_RANGE
	var combatant: Combatant = _z._combat.get_combatant(entity.net_id)
	if combatant == null or not combatant.is_alive() or combatant.is_downed():
		return InteractionRules.Result.NOT_ALLOWED
	var chest: Vector3 = entity.get_position() + Vector3(0.0, CHEST_HEIGHT, 0.0)
	if not InteractionRules.in_server_reach(chest, item):
		return InteractionRules.Result.OUT_OF_RANGE
	if not _has_sight(entity.get_position() + Vector3(0.0, EYE_HEIGHT, 0.0), item):
		return InteractionRules.Result.NO_SIGHT
	if item.requires_out_of_combat and combatant.is_in_combat(s):
		return InteractionRules.Result.IN_COMBAT
	if item.required_level > 0 and _level_of(entity) < item.required_level:
		return InteractionRules.Result.REQUIREMENT
	if item.personal and _used.get(_key_of(entity), {}).has(item.get_key()):
		return InteractionRules.Result.ALREADY_OPENED
	return InteractionRules.Result.OK


# Nothing solid between the eye and the object other than the object itself.
func _has_sight(eye: Vector3, item: Interactable) -> bool:
	var space: PhysicsDirectSpaceState3D = _z._players_root.get_world_3d().direct_space_state
	var query: PhysicsRayQueryParameters3D = PhysicsRayQueryParameters3D.create(eye, item.position,
			PlayerCharacter.WORLD_COLLISION_LAYER)
	query.collide_with_areas = false
	var own: Array[RID] = []
	if item.source != null and item.source.has_method(&"get_body_rids"):
		own = item.source.call(&"get_body_rids")
	query.exclude = own
	return space.intersect_ray(query).is_empty()


# The effect of [param item] for [param entity]; the result code to answer with.
func _apply(entity: NetEntity, item: Interactable, verb: int, s: int) -> int:
	if item == null:
		return InteractionRules.Result.OUT_OF_RANGE
	match item.type:
		Interactable.Type.DOOR, Interactable.Type.LEVER:
			var target: int = Interactable.STATE_OPEN if item.state == Interactable.STATE_DEFAULT \
					else Interactable.STATE_DEFAULT
			if verb == NetMessages.InteractRequest.VERB_SECONDARY:
				target = Interactable.STATE_DEFAULT
			if target != item.state:
				item.state = target
				_apply_to_node(item)
				_broadcast_state(item, s)
		Interactable.Type.NPC, Interactable.Type.CIVILIAN:
			# Talking: the dialogue subsystem shows the first node. An NPC without a dialogue has nothing to say.
			if not _z._zone_dialogues.open(entity, item):
				return InteractionRules.Result.NOT_ALLOWED
		Interactable.Type.CHEST:
			var granted: int = _grant_content(entity, item)
			if granted != InteractionRules.Result.OK:
				return granted
	if item.personal:
		var key: String = _key_of(entity)
		if not _used.has(key):
			_used[key] = {}
		_used[key][item.get_key()] = true
	return InteractionRules.Result.OK


func _grant_content(entity: NetEntity, item: Interactable) -> int:
	var item_id: StringName = &""
	var count: int = 1
	if item.source != null:
		item_id = item.source.get(&"content_item")
		count = item.source.get(&"content_count")
	if item_id == &"" or not content_granter.is_valid():
		return InteractionRules.Result.OK
	return content_granter.call(entity.net_id, item_id, count)


# Makes the scene node follow the shared state (collision included, at once: it is the simulation's).
func _apply_to_node(item: Interactable) -> void:
	if item.source != null and item.source.has_method(&"apply_state"):
		item.source.call(&"apply_state", item.state, false)


func _state_message(item: Interactable, s: int) -> PackedByteArray:
	var message := NetMessages.ObjectState.new()
	message.net_id = item.index
	message.tick = s
	message.add_field(Interactable.STATE_FIELD_ID, NetMessages.ObjectField.ValueType.U8, item.state)
	return message.encode()


func _broadcast_state(item: Interactable, s: int) -> void:
	var bytes: PackedByteArray = _state_message(item, s)
	for peer: ServerPeer in _z._world_peers:
		_z._send(peer, NetProtocol.CH_RELIABLE, bytes)


func _cut(net_id: int, code: int) -> void:
	var channel: Channel = _channels.get(net_id)
	_channels.erase(net_id)
	var entity: NetEntity = _z._registry.get_entity(net_id)
	if channel != null and entity != null:
		_answer(entity, channel.key, code)


# Sends [param code] to the player and reports it.
func _answer(entity: NetEntity, key: int, code: int, ticks: int = 0) -> int:
	if code == InteractionRules.Result.OK:
		completed_count += 1
	elif code != InteractionRules.Result.STARTED:
		refused_count += 1
	var peer: ServerPeer = _z._peers.get(entity.owner_peer)
	if peer != null:
		_z._send(peer, NetProtocol.CH_RELIABLE, NetMessages.InteractResult.make(key, code, ticks).encode())
	resolved.emit(entity.net_id, key, code)
	return code


func _key_of(entity: NetEntity) -> String:
	return _z._zone_lingering.unstuck_key_of(entity)


func _level_of(entity: NetEntity) -> int:
	var level: int = _z._progress.level_of(entity.net_id) if _z._progress != null else 0
	return maxi(level, 1)
