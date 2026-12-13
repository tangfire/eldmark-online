class_name InteractionDetector
extends Node
## The client side of interaction with world objects (UI-27, MUN-16, docs/npcs.md section 5): every frame it picks the
## object the player means with [method InteractionRules.pick] (the same rule the server's reach checks use), shows the
## prompt, sends INTERACT_REQUEST on E and acts on the answer: an inscription opens its window, a door swings, a chest lid
## lifts, a refusal is explained and a channel gets its bar.
## [br][br]
## The server decides everything; this node only names what the prompt showed. A door's state arrives in an OBJECT_STATE
## ([signal NetClient.interactable_state]) for everyone, the requester included, so nothing is applied before the answer.
## [br][br]
## The knocked-down ally has priority: with one in reach the prompt stays hidden and E keeps its old job (the INTERACT
## input bit that [DownedSystem] reads).
## [br][br]
## Client only.

## Metres around the player the registry is asked for (the largest reach plus a margin).
const QUERY_RADIUS_M: float = 5.0
## Height (m) of the player's chest above their feet, where the reach is measured from.
const CHEST_HEIGHT: float = 1.2

var _registry: InteractableRegistry = InteractableRegistry.new()
var _prompt: InteractionPrompt = null
var _window: InscriptionWindow = null
var _client: NetClient = null
var _character: PlayerCharacter = null
var _rig: CameraRig = null
var _ui_root: UIRoot = null
var _target: Interactable = null
var _used: Dictionary[int, bool] = {}
var _channel_key: int = 0
var _channel_total: float = 0.0
var _channel_elapsed: float = 0.0
var _requests_sent: int = 0
var _last_code: int = -1
var _was_down: bool = false


## Links the detector to the session: the zone [param world] (for the objects), the player's [param character] and
## [param rig], the [param client] and the [param prompt] and [param window] it drives. [param ui_root] may be null.
func bind(world: Node, character: PlayerCharacter, rig: CameraRig, client: NetClient, prompt: InteractionPrompt,
		window: InscriptionWindow, ui_root: UIRoot = null) -> void:
	_registry = InteractableRegistry.from_world(world)
	_character = character
	_rig = rig
	_prompt = prompt
	_window = window
	_ui_root = ui_root
	if is_instance_valid(_client):
		_disconnect_client()
	_client = client
	if is_instance_valid(_client):
		_client.interact_result.connect(on_result)
		_client.interactable_state.connect(on_state)
	_target = null


func _exit_tree() -> void:
	_disconnect_client()


func get_registry() -> InteractableRegistry:
	return _registry


## The object the prompt points at, or null.
func get_target() -> Interactable:
	return _target


## Requests sent since the session began.
func get_requests_sent() -> int:
	return _requests_sent


## The last code the server answered with (-1 before any).
func get_last_code() -> int:
	return _last_code


func _process(delta: float) -> void:
	if _prompt == null or not is_instance_valid(_character) or not _character.is_inside_tree():
		return
	var chest: Vector3 = _character.global_position + Vector3(0.0, CHEST_HEIGHT, 0.0)
	var dir: Vector3 = Vector3.FORWARD
	if is_instance_valid(_rig):
		dir = _rig.get_aim_ray().get("direction", Vector3.FORWARD)
	var blocked: bool = _ui_root != null and _ui_root.has_open_window()
	update_target(chest, dir, _downed_ally_near(), blocked or _channel_key != 0 or _is_dead())
	if _channel_key != 0:
		_channel_elapsed += delta
		_prompt.set_channel_progress(_channel_elapsed / maxf(_channel_total, 0.001))
	# The edge is tracked here rather than asked of the engine, which only reports a press seen in the same frame.
	var down: bool = Input.is_action_pressed(&"interact")
	if down and not _was_down and _target != null and not blocked and _channel_key == 0:
		press()
	_was_down = down


## Picks the object for a player whose chest is at [param chest] looking along [param dir] and updates the prompt. With
## [param hidden] (a window open, a channel running, dead) there is no target. Public so a test or a capture can drive it.
func update_target(chest: Vector3, dir: Vector3, downed_ally_in_reach: bool, hidden: bool) -> void:
	_target = null
	if not hidden:
		var near: Array[Interactable] = []
		for item: Interactable in _registry.near(chest, QUERY_RADIUS_M):
			if not _used.has(item.get_key()):
				near.append(item)
		_target = InteractionRules.pick(chest, dir, near, _has_sight, downed_ally_in_reach)
	if _prompt == null:
		return
	if _target == null:
		_prompt.hide_target()
	else:
		_prompt.show_target(_target.get_verb(), _target.id)


## E was pressed with a target: asks the server. false if there is nothing to ask.
func press() -> bool:
	if _target == null or not is_instance_valid(_client):
		return false
	if _client.send_interact(_target.get_key(), NetMessages.InteractRequest.VERB_PRIMARY):
		_requests_sent += 1
		return true
	return false


## The server answered an INTERACT_REQUEST.
func on_result(key: int, code: int, channel_ticks: int) -> void:
	_last_code = code
	var item: Interactable = _registry.by_key(key)
	if item == null:
		return
	match code:
		InteractionRules.Result.STARTED:
			_channel_key = key
			_channel_total = float(channel_ticks) / float(Engine.physics_ticks_per_second)
			_channel_elapsed = 0.0
			if _prompt != null:
				_prompt.hide_target()
				_prompt.begin_channel(item.id)
		InteractionRules.Result.OK:
			_end_channel(key)
			_on_done(item)
		_:
			_end_channel(key)
			if _prompt != null:
				_prompt.show_notice(InteractionTexts.result(code))
			if code == InteractionRules.Result.ALREADY_OPENED:
				_used[key] = true


## A door or lever changed state for everybody.
func on_state(index: int, state: int) -> void:
	var item: Interactable = _registry.by_index(index)
	if item == null:
		return
	item.state = state
	if item.source != null and item.source.has_method(&"apply_state"):
		item.source.call(&"apply_state", state, true)


func _on_done(item: Interactable) -> void:
	match item.type:
		Interactable.Type.INSCRIPTION:
			if _window != null:
				_window.show_object(item.id)
		Interactable.Type.CHEST:
			_used[item.get_key()] = true
			if item.source != null and item.source.has_method(&"show_opened"):
				item.source.call(&"show_opened", true)


func _end_channel(key: int) -> void:
	if _channel_key == key and _prompt != null:
		_prompt.end_channel()
	if _channel_key == key:
		_channel_key = 0


func _is_dead() -> bool:
	return is_instance_valid(_client) and (_client.is_dead() or _client.is_downed())


func _downed_ally_near() -> bool:
	if not is_instance_valid(_client) or _client.get_config() == null:
		return false
	return DownedNotice.find_downed_ally(_client.get_remote_world(), _character.global_position,
			_client.get_config().realm) != 0


# Nothing solid between the player's chest and the object other than the object itself.
func _has_sight(from: Vector3, to: Vector3) -> bool:
	if not is_instance_valid(_character) or not _character.is_inside_tree():
		return true
	var item: Interactable = null
	for candidate: Interactable in _registry.near(to, 0.5):
		if candidate.position.is_equal_approx(to):
			item = candidate
			break
	var query: PhysicsRayQueryParameters3D = PhysicsRayQueryParameters3D.create(from, to,
			PlayerCharacter.WORLD_COLLISION_LAYER)
	var own: Array[RID] = []
	if item != null and item.source != null and item.source.has_method(&"get_body_rids"):
		own = item.source.call(&"get_body_rids")
	query.exclude = own
	return _character.get_world_3d().direct_space_state.intersect_ray(query).is_empty()


func _disconnect_client() -> void:
	if not is_instance_valid(_client):
		return
	if _client.interact_result.is_connected(on_result):
		_client.interact_result.disconnect(on_result)
	if _client.interactable_state.is_connected(on_state):
		_client.interactable_state.disconnect(on_state)
