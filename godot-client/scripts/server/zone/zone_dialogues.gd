class_name ZoneDialogues
extends RefCounted
## Dialogue with NPCs on the server (docs/npcs.md section 6, MUN-18): it opens a dialogue when the interaction subsystem
## accepts a talk request, sends DIALOGUE_SHOW (a node by index and the mask of the options this player may see), validates
## DIALOGUE_CHOOSE (session, visible option, conditions again, distance) before it executes anything, runs the actions of the
## option through the services that own them and moves to the next node or closes.
## [br][br]
## [b]What lives here[/b]: the open sessions (one per player), the per-character flags ([code]SET_FLAG[/code] and
## [code]FLAG[/code]) and the [DialogueContext] of a player. The quests, the vendor, the bank, the specialization and the
## travel services plug in through [member quest_handler] and [member service_opener]: while one is missing, an option that
## needs it is refused with the message "service unavailable" instead of doing nothing.
## [br][br]
## [b]Tick step[/b]: [method step] closes a session whose player walked more than [constant CLOSE_DISTANCE_M] away, died or
## was knocked down. It runs next to the interaction step.
## [br][br]
## It is a plain [RefCounted] owned by the [ZoneServer], which builds it in [code]_init[/code] and passes itself in.

## Metres from the NPC a player may be to choose an option, and beyond which the session closes.
const CHOOSE_DISTANCE_M: float = 5.0
const CLOSE_DISTANCE_M: float = 6.0
## Choose or close messages per second a player may send, and the burst.
const RATE_PER_SECOND: float = 8.0
const RATE_BURST: float = 8.0

## A session ended: [param net_id] stopped talking to [param dialogue_id]. Tests and metrics listen to it.
signal closed(net_id: int, dialogue_id: StringName)
## An option was executed: [param net_id] chose option [param option] of node [param node_id] of [param dialogue_id].
signal chosen(net_id: int, dialogue_id: StringName, node_id: StringName, option: int)

## [code]call(net_id, kind: DialogueAction.Kind, ref: StringName, amount: int) -> bool[/code] for ACCEPT_QUEST and
## TURN_IN_QUEST; false refuses the option. The quest service (MUN-17) sets it.
var quest_handler: Callable = Callable()
## [code]call(net_id, kind: DialogueAction.Kind, ref: StringName) -> bool[/code] for the OPEN_* actions; false refuses the
## option. The services (vendor, bank, repair, specialization, travel) set it as they arrive.
var service_opener: Callable = Callable()
## [code]call(net_id, quest_id: StringName) -> int[/code], a [enum DialogueCondition.QuestState]. The quest service sets it.
var quest_state_provider: Callable = Callable()
## Sessions opened and options executed since the start (the report).
var opened_count: int = 0
var executed_count: int = 0
var refused_count: int = 0

var _z: ZoneServer
# net_id -> its session.
var _sessions: Dictionary[int, Session] = {}
# net_id -> its limiter.
var _limiters: Dictionary[int, RateLimiter] = {}
# Character key -> {flag -> true}.
var _flags: Dictionary[String, Dictionary] = {}
var _next_session: int = 1


## One open conversation.
class Session:
	extends RefCounted
	var id: int = 0
	var definition: DialogueDefinition = null
	var node: int = 0
	var npc: Interactable = null


func _init(zone: ZoneServer) -> void:
	_z = zone


## true while [param net_id] is in a conversation.
func is_talking(net_id: int) -> bool:
	return _sessions.has(net_id)


## The id of the session of [param net_id], or 0.
func session_of(net_id: int) -> int:
	return _sessions[net_id].id if _sessions.has(net_id) else 0


## The NPC [param net_id] is talking to, or null.
func npc_of(net_id: int) -> Interactable:
	return _sessions[net_id].npc if _sessions.has(net_id) else null


## The distance in metres on the ground between [param entity] and the NPC it talks to, or INF if it talks to nobody.
func distance_to_npc(entity: NetEntity) -> float:
	var session: Session = _sessions.get(entity.net_id)
	if session == null:
		return INF
	var feet: Vector3 = entity.get_position()
	return Vector2(feet.x - session.npc.position.x, feet.z - session.npc.position.z).length()


## The node index [param net_id] is on, or -1.
func node_of(net_id: int) -> int:
	return _sessions[net_id].node if _sessions.has(net_id) else -1


## true if the character of [param net_id] has the flag [param flag].
func has_flag(net_id: int, flag: StringName) -> bool:
	var entity: NetEntity = _z._registry.get_entity(net_id)
	return entity != null and _flags.get(_key_of(entity), {}).has(flag)


## Sets a flag of the character of [param net_id] (what a SET_FLAG action does; the quest service will persist it).
func set_flag(net_id: int, flag: StringName) -> void:
	var entity: NetEntity = _z._registry.get_entity(net_id)
	if entity == null:
		return
	var key: String = _key_of(entity)
	if not _flags.has(key):
		_flags[key] = {}
	_flags[key][flag] = true


## Starts the dialogue of [param npc] with [param entity] and shows its entry node. false if the NPC has no dialogue or none of
## its entries applies (nothing is shown). A player already talking has the old session closed first.
func open(entity: NetEntity, npc: Interactable) -> bool:
	return open_definition(entity, npc, DialogueCatalog.by_id(npc.dialogue_id))


## Like [method open] but with [param definition] instead of the NPC's own dialogue: a service that has no window of its own
## yet shows a provisional dialogue of the same NPC this way ([ZoneServices]).
func open_definition(entity: NetEntity, npc: Interactable, definition: DialogueDefinition) -> bool:
	if definition == null:
		return false
	var context: DialogueContext = context_of(entity)
	var index: int = DialogueRules.entry_index(definition, context)
	if index < 0:
		return false
	if _sessions.has(entity.net_id):
		_end(entity.net_id, true)
	var session := Session.new()
	session.id = _next_session
	_next_session = _next_session % 0xFFFF + 1
	session.definition = definition
	session.node = index
	session.npc = npc
	_sessions[entity.net_id] = session
	opened_count += 1
	_show(entity, session, context)
	return true


## DIALOGUE_CHOOSE or DIALOGUE_CLOSE of [param peer]; what does not decode is a strike.
func handle_packet(peer: ServerPeer, msg_type: int, bytes: PackedByteArray) -> void:
	if peer.state != ServerPeer.State.IN_WORLD or peer.entity == null:
		_z._zone_sessions._add_strike(peer, "DIALOGUE fuera del mundo")
		return
	var entity: NetEntity = peer.entity
	var limiter: RateLimiter = _limiters.get(entity.net_id)
	if limiter == null:
		limiter = RateLimiter.new(RATE_PER_SECOND / float(Engine.physics_ticks_per_second), RATE_BURST)
		_limiters[entity.net_id] = limiter
	if not limiter.try_consume(_z._tick + 1):
		_z._zone_sessions._add_strike(peer, "exceso de mensajes de diálogo")
		return
	if msg_type == NetProtocol.MSG_DIALOGUE_CLOSE:
		var close: NetMessages.DialogueClose = NetMessages.DialogueClose.decode(bytes)
		if close == null:
			_z._zone_sessions._add_strike(peer, "DIALOGUE_CLOSE mal formado")
		elif _sessions.has(entity.net_id) and _sessions[entity.net_id].id == close.session:
			_end(entity.net_id, false)
		return
	var choose: NetMessages.DialogueChoose = NetMessages.DialogueChoose.decode(bytes)
	if choose == null:
		_z._zone_sessions._add_strike(peer, "DIALOGUE_CHOOSE mal formado")
		return
	choose_option(entity, choose.session, choose.option)


## The whole validation and the effect of [param entity] choosing [param option] in [param session_id]. Returns true if the
## option was executed. A choice outside a live session is dropped silently (it may have crossed a close on the wire); every
## other refusal is answered with a message and closes nothing, except a player who walked too far.
func choose_option(entity: NetEntity, session_id: int, option_index: int) -> bool:
	var session: Session = _sessions.get(entity.net_id)
	if session == null or session.id != session_id:
		return false
	if not _in_reach(entity, session, CHOOSE_DISTANCE_M):
		_notice(entity, 806)
		_end(entity.net_id, true)
		refused_count += 1
		return false
	var node: DialogueNode = session.definition.node_at(session.node)
	var context: DialogueContext = context_of(entity)
	if node == null or option_index >= node.options.size() \
			or (DialogueRules.visible_mask(node, context) & (1 << option_index)) == 0:
		_notice(entity, 807)
		refused_count += 1
		return false
	var option: DialogueOption = node.options[option_index]
	var combatant: Combatant = _z._combat.get_combatant(entity.net_id)
	for action: DialogueAction in option.actions:
		if action.is_service() and combatant != null and combatant.is_in_combat(_z._tick):
			_notice(entity, 808)
			refused_count += 1
			return false
	# Every action is attempted before any effect that cannot be undone is kept: a refused one cancels the option.
	for action: DialogueAction in option.actions:
		if not _run(entity, action):
			_notice(entity, 809)
			refused_count += 1
			return false
	executed_count += 1
	chosen.emit(entity.net_id, session.definition.id, node.node_id, option_index)
	if _sessions.get(entity.net_id) != session:
		return true  # A service took the conversation over with a window of its own.
	var ends: bool = option.next_node == &""
	for action: DialogueAction in option.actions:
		ends = ends or action.kind == DialogueAction.Kind.END
	var next: int = session.definition.index_of(option.next_node)
	if ends or next < 0:
		_end(entity.net_id, true)
		return true
	session.node = next
	_show(entity, session, context_of(entity))
	return true


## Closes the sessions of players who walked away, died or were knocked down.
func step(_s: int) -> void:
	if _sessions.is_empty():
		return
	for net_id: int in _sessions.keys():
		var entity: NetEntity = _z._registry.get_entity(net_id)
		var combatant: Combatant = _z._combat.get_combatant(net_id) if entity != null else null
		if entity == null or combatant == null:
			_sessions.erase(net_id)
			continue
		if not combatant.is_alive() or combatant.is_downed() \
				or not _in_reach(entity, _sessions[net_id], CLOSE_DISTANCE_M):
			_end(net_id, true)


## Forgets everything about a player who left.
func on_departure(net_id: int) -> void:
	_sessions.erase(net_id)
	_limiters.erase(net_id)


## The facts a condition is checked against for [param entity].
func context_of(entity: NetEntity) -> DialogueContext:
	var context := DialogueContext.new()
	context.level = maxi(_z._progress.level_of(entity.net_id), 1) if _z._progress != null else 1
	context.realm = RealmCatalog.id_of_code(entity.realm)
	context.flags = _flags.get(_key_of(entity), {})
	var net_id: int = entity.net_id
	context.quest_state = func(quest: StringName) -> int:
		return int(quest_state_provider.call(net_id, quest)) if quest_state_provider.is_valid() \
				else DialogueCondition.QuestState.NOT_STARTED
	var progress: PlayerProgress = _z._progress.get_player(net_id) if _z._progress != null else null
	if progress != null:
		context.item_count = func(item: StringName) -> int:
			return progress.record.inventory.count_of(item)
		context.currency = func(kind: StringName) -> int:
			var code: int = Currency.code_of(String(kind))
			return int(progress.record.wallets[code]) if code > 0 and code < progress.record.wallets.size() else 0
	return context


# --- Internals ---------------------------------------------------------------------------------------------------

func _run(entity: NetEntity, action: DialogueAction) -> bool:
	match action.kind:
		DialogueAction.Kind.SET_FLAG:
			set_flag(entity.net_id, action.ref)
		DialogueAction.Kind.ACCEPT_QUEST, DialogueAction.Kind.TURN_IN_QUEST:
			return quest_handler.is_valid() \
					and bool(quest_handler.call(entity.net_id, action.kind, action.ref, action.amount))
		DialogueAction.Kind.OPEN_VENDOR, DialogueAction.Kind.OPEN_BANK, DialogueAction.Kind.OPEN_REPAIR, \
				DialogueAction.Kind.OPEN_SPECIALIZATION, DialogueAction.Kind.OPEN_TRAVEL:
			return service_opener.is_valid() and bool(service_opener.call(entity.net_id, action.kind, action.ref))
	return true


func _show(entity: NetEntity, session: Session, context: DialogueContext) -> void:
	var node: DialogueNode = session.definition.node_at(session.node)
	var message := NetMessages.DialogueShow.new()
	message.session = session.id
	message.key = session.definition.get_key()
	message.node = session.node
	message.mask = DialogueRules.visible_mask(node, context)
	message.npc = session.npc.index
	_send(entity, message.encode())


# Ends the conversation of [param net_id]; with [param tell] the client is told to close its window.
func _end(net_id: int, tell: bool) -> void:
	var session: Session = _sessions.get(net_id)
	if session == null:
		return
	_sessions.erase(net_id)
	if tell:
		var entity: NetEntity = _z._registry.get_entity(net_id)
		if entity != null:
			var close := NetMessages.DialogueClose.new()
			close.session = session.id
			_send(entity, close.encode())
	closed.emit(net_id, session.definition.id)


func _in_reach(entity: NetEntity, session: Session, limit: float) -> bool:
	var feet: Vector3 = entity.get_position()
	var npc: Vector3 = session.npc.position
	return Vector2(feet.x - npc.x, feet.z - npc.z).length() <= limit


func _send(entity: NetEntity, bytes: PackedByteArray) -> void:
	var peer: ServerPeer = _z._peers.get(entity.owner_peer)
	if peer != null:
		_z._send(peer, NetProtocol.CH_RELIABLE, bytes)


# A system line of the chat with catalog message [param id].
func _notice(entity: NetEntity, id: int) -> void:
	var notice := NetMessages.Notice.new()
	notice.code = NetProtocol.NoticeCode.CHAT
	notice.block = ServerMessages.make(id)
	_send(entity, notice.encode())


func _key_of(entity: NetEntity) -> String:
	return _z._zone_lingering.unstuck_key_of(entity)
