class_name ChatLink
extends Node
## M6-2B — the realtime chat connection: one Nakama WebSocket per login
## session that carries chat_bind / chat_send and receives directed
## pushes (CHAT_MIGRATION §4/§8).
## [br][br]
## Owner: OnlineMain creates it per session (a child of the session, NOT
## of NakamaFlow's transient SDK node — join replaces that node and the
## link outlives it). Every async callback captures [member generation]:
## close()/reset() bump it, so a stale socket's late response can never
## touch the new session (M6-2B §0.1).

signal message_received(message: NetMessages.ChatMessage)
## A party/share JSON message arrived on THIS socket (Go mode): the
## NetClient routes it into PartyLink.dispatch (M6-2C-NIGHT-02 O).
signal party_message_received(data: Dictionary)
## The server refused an ASYNC send (rate/limit/not-bound/zone retry) —
## the HUD renders it as a system line.
signal send_rejected(text: String)
## A party/share refusal or offer to render as a chat system line — the
## same channel the original used to answer party commands (T).
signal party_system_line(message: String)

## Bumped on every (re)open; callbacks carrying an older value are dropped.
var generation: int = 0

## The Go-mode party link sharing THIS socket (created on open, armed on
## bind, invalidated on reset — one socket, one login, M6-2C-NIGHT-02 O).
var party_link: PartyLink = null

## The PartyState the link dispatches into (set once by the NetClient
## when it attaches this chat link).
var party_state: PartyState = null

var _socket: NakamaSocket = null
var _nakama_node: Node = null
var _session: NakamaSession = null
var _client: NakamaClient = null
var _bound: bool = false
var _zone_id: String = ""
var _actor_ref: String = ""
var _reconnect_attempt: int = 0
var _closing: bool = false
## Set when the single-device kick notice arrives; a close inside
## [constant KICK_NOTICE_WINDOW_MS] after it is an EXPLICIT revocation.
var _kick_notice_ms: int = -1000000000
## Bounded set of the message ids this CONNECTION already delivered
## (cleared on every (re)open — the bound is per session, §2.1).
var _seen_ids: Dictionary = {}
## KICK_NOTICE_WINDOW_MS: a close within this window after the
## single-device notice is an EXPLICIT revocation (the template now
## delays the disconnect so the notice lands first).
const KICK_NOTICE_WINDOW_MS: int = 3000
const KICK_NOTIFICATION_CODE: int = 101 # template notificationCodeSingleDevice
const RECONNECT_MAX: int = 5
## The stream's channel topic (server: subject:subcontext:label with the
## chat stream's constants); receive filters on it.
const TOPIC_PREFIX: String = "eldmark"
## The stream's join target: a ChannelJoin_ROOM join sets the stream's
## LABEL to the target verbatim (core_channel.go BuildChannelId), and
## our server stream is (mode2, empty subject, empty subcontext, label
## "eldmark") — so the target is the bare word, no colons.
const TOPIC_JOIN_TARGET: String = "eldmark"


func is_bound() -> bool:
	return _bound and _socket != null


func is_open() -> bool:
	return _socket != null


## The character this socket is bound to ("" until chat_bind confirms
## it): the cross-zone identity of the local player — what the party
## roster keys members by (M6-2C-03 §3).
func get_bound_ref() -> String:
	return _actor_ref


## The zone the bind confirmed ("" until then): the comparison key
## against the zones the party status samples come from.
func get_bound_zone() -> String:
	return _zone_id


## (Re)creates the socket for this session. The previous socket is closed
## FIRST and its generation invalidated — old callbacks die with it.
## [param nakama_node] is deliberately UNTYPED: the retained SDK node
## can arrive already FREED (the launcher scene swaps after joining) and
## a typed parameter would reject the call at the CALL SITE — before this
## function could rebuild it.
func open(session: NakamaSession, client: NakamaClient, nakama_node) -> void:
	reset()
	if session == null or client == null:
		return
	if nakama_node == null or not is_instance_valid(nakama_node):
		# The retained node can die with the scene that hosted the join
		# (the launcher swaps scenes after joining) — rebuild it the same
		# way NakamaFlow.rpc does, under THIS session's node.
		if NakamaFlow.rebuild_client(get_parent()) == null:
			return
		nakama_node = NakamaFlow.last_nakama
	_session = session
	_client = client
	_nakama_node = nakama_node
	_closing = false
	_seen_ids = {}
	generation += 1
	var my_generation: int = generation
	var socket: NakamaSocket = nakama_node.create_socket_from(client)
	_socket = socket
	# The server's directed chat push arrives as StreamData (the
	# minimal probe proved the shape: received_stream_state, NOT
	# received_channel_message — StreamSend does not emit channel
	# messages), filtered by our stream's label.
	socket.received_stream_state.connect(
			_on_stream_data.bind(my_generation))
	socket.received_error.connect(_on_socket_error.bind(my_generation))
	socket.closed.connect(_on_socket_closed.bind(my_generation))
	socket.received_notification.connect(
			_on_socket_notification.bind(my_generation))
	var res = await socket.connect_async(session, false, 3)
	if my_generation != generation:
		# Superseded while connecting: this socket is already dead weight.
		socket.close()
		return
	if res == null or (res is NakamaAsyncResult and res.is_exception()):
		push_warning("[ChatLink] connect failed: %s" %
				(str(res.get_exception()) if res != null else "null"))
		_socket = null
		_schedule_reconnect()
		return
	print("[ChatLink] connected gen=%d" % generation)
	if party_link == null:
		party_link = PartyLink.new()
		if not party_link.command_failed.is_connected(_on_party_command_failed):
			party_link.command_failed.connect(_on_party_command_failed)
		if not party_link.share_offer_received.is_connected(_on_share_offer):
			party_link.share_offer_received.connect(_on_share_offer)
	# no actor yet: chat_bind() arms the commands with the confirmed ref
	party_link.bind(_socket, generation, "", party_state)
	# Subscribe to the chat stream's topic: server-side presence alone
	# does not route the pushes to this socket (proven by phase0).
	var join = await socket.join_chat_async(TOPIC_JOIN_TARGET,
			NakamaRTMessage.ChannelJoin.ChannelType.Room, false, false)
	if my_generation != generation:
		socket.close()
		return
	if join == null or join.is_exception():
		push_warning("[ChatLink] join_chat failed: %s" %
				(str(join.get_exception()) if join != null else "null"))
		_schedule_reconnect()
		return
	_reconnect_attempt = 0
	print("[ChatLink] open ok gen=%d link=%d sid=%s" % [generation, get_instance_id(), session.user_id])
	# The bind follows once the zone confirms the character in-world
	# (OnlineMain calls bind after the spawn / after a zone switch).


## Renders a party/share refusal as a system line. The automatic
## snapshot restore stays silent: a server with the party feature off
## answers not-found on every login, which is not a user action.
func _on_party_command_failed(rpc: String, _code: int, message: String) -> void:
	if rpc == "party_snapshot":
		return
	if str(message).strip_edges().is_empty():
		return
	party_system_line.emit(message)


## A quest share offer arrived: surface it (the accept prompt UI is
## pending — PARTY_MIGRATION §17 — so the offer must at least be seen).
func _on_share_offer(offer: Dictionary) -> void:
	var from_name := str(offer.get("from_name", offer.get("from", "")))
	# the title when the server sends one (a player reads a title, not
	# an id); the raw id is the fallback for older servers
	var quest := str(offer.get("title", ""))
	if quest.is_empty():
		quest = str(offer.get("quest_id", ""))
	if from_name.is_empty() or quest.is_empty():
		return
	party_system_line.emit("%s te ofrece la misión %s" % [from_name, quest])


## Closes the socket and invalidates every pending callback.
func reset() -> void:
	_closing = true
	generation += 1
	_bound = false
	if party_link != null:
		party_link.reset()
	if _socket != null and is_instance_valid(_socket):
		_socket.close()
	_socket = null
	_session = null
	_client = null


## Binds this connection to [param actor_ref] inside [param zone_id]
## (re-called after every zone switch: the zone presence must confirm
## the CURRENT zone before routing may use this socket).
func bind(actor_ref: String, zone_id: String, attempt: int = 0) -> void:
	print("[ChatLink] bind enter link=%d ref=%s zone=%s socket=%s bound=%s gen=%d attempt=%d" % [
			get_instance_id(), actor_ref, zone_id,
			str(_socket != null and is_instance_valid(_socket)),
			str(_bound), generation, attempt])
	if _socket == null or not is_instance_valid(_socket) or actor_ref.is_empty():
		return
	_actor_ref = actor_ref
	_zone_id = zone_id
	var my_generation: int = generation
	var payload: String = JSON.stringify({"char_ref": actor_ref, "zone_id": zone_id})
	var res = await _socket.rpc_async("chat_bind", payload)
	if my_generation != generation:
		return # stale connection: the new one re-binds on its own
	if res == null:
		return
	if res.is_exception():
		_bound = false
		var reason: String = str(res.get_exception().message)
		print("[ChatLink] bind FAILED attempt=%d: %s" % [attempt, reason])
		# The zone's presence roster can land a beat AFTER our READY, and
		# a switch refuses until the new zone confirms — retry with a
		# delay instead of staying dead (the system line only shows on
		# the LAST attempt).
		if attempt < 4 and not _closing:
			await get_tree().create_timer(1.0).timeout
			if my_generation == generation:
				bind(actor_ref, zone_id, attempt + 1)
			return
		send_rejected.emit(reason)
		return
	_bound = true
	print("[ChatLink] bound zone=%s" % zone_id)
	# chat_bind CONFIRMED the character on THIS socket: only now arm the
	# party link with the confirmed ref — commands stay inactive until
	# this point (the same activation choke point the server uses for
	# the session generation, M6-2C-03 §3), and a DIFFERENT ref is a
	# character switch that drops the old one's view first
	if party_link != null:
		party_link.bind(_socket, generation, actor_ref, party_state)
	# reconnect restore: the server never pushes the party state on bind,
	# so pull the authoritative snapshot (roster + pending invitations —
	# M6-2C §7.3; without this every reconnect kept stale/lost state).
	if party_link != null and party_link.active:
		party_link.request_snapshot()


## Sends one already-sanitized line through [param channel] (whisper target
## in [param target]) — SYNCHRONOUS validation so ChatBox's send path
## keeps its bool contract; the RPC itself is fire-and-forget (a
## coroutine invoked through .call(), which the compiler does not
## require awaiting) and its ASYNC refusals arrive via
## [signal send_rejected].
func send(channel: int, target: String, text: String, actor_ref: String) -> bool:
	if _socket == null or not is_instance_valid(_socket) or not _bound:
		return false
	var request_id: String = "%d-%d" % [Time.get_ticks_usec(), randi() & 0xffffff]
	var payload: String = JSON.stringify({
		"request_id": request_id,
		"actor_ref": actor_ref if not actor_ref.is_empty() else _actor_ref,
		"channel": channel,
		"text": text,
		"target": target,
	})
	_send_rpc.call(payload, generation)
	return true


## The awaited half of [method send] (invoked via .call, never awaited
## by the caller).
func _send_rpc(payload: String, my_generation: int) -> void:
	var res = await _socket.rpc_async("chat_send", payload)
	if my_generation != generation:
		return # superseded: the new connection owns all feedback
	if res == null:
		send_rejected.emit("chat_send sin respuesta")
		return
	if res.is_exception():
		send_rejected.emit(str(res.get_exception().message))


# --- receive ---------------------------------------------------------------------

func _on_stream_data(msg, my_generation: int) -> void:
	if my_generation != generation or msg == null:
		return
	# Only OUR chat stream's data (label), never other streams'.
	if msg.stream == null or str(msg.stream.label) != TOPIC_PREFIX:
		return
	var parsed: Variant = JSON.parse_string(str(msg.state))
	if typeof(parsed) != TYPE_DICTIONARY:
		return
	var data: Dictionary = parsed
	# Go-mode party/share messages carry "type" and no message_id: route
	# them before the chat filter (M6-2C-NIGHT-02 O).
	var ptype := str(data.get("type", ""))
	if ptype.begins_with("party_") or ptype.begins_with("quest_share_"):
		party_message_received.emit(data)
		return
	if not data.has("message_id") or not data.has("sender"):
		return # not ours (or a malformed one): never crash the socket
	var mid := str(data.get("message_id", ""))
	if not mid.is_empty():
		# M6-2B.1 §2.1: bounded per-session dedup — a duplicated push
		# (redelivery after a reconnect race) never reaches the UI twice.
		if _seen_ids.has(mid):
			return
		_seen_ids[mid] = true
		if _seen_ids.size() > 256:
			var oldest: String = ""
			for k in _seen_ids:
				oldest = k
				break
			_seen_ids.erase(oldest)
	var message := NetMessages.ChatMessage.new()
	message.message_id = mid
	message.channel = int(data.get("channel", ChatChannel.Id.SAY))
	var sender: Dictionary = data.get("sender", {})
	message.sender_realm = int(sender.get("realm", NetProtocol.Realm.NONE))
	message.sender = str(sender.get("name", ""))
	message.sender_charref = str(sender.get("char_ref", ""))
	var target: Dictionary = data.get("target", {})
	message.recipient = str(target.get("name", ""))
	message.recipient_charref = str(target.get("char_ref", ""))
	message.text = str(data.get("text", ""))
	# The chat log orders locally; the field carries the server's epoch-ms
	# timestamp (the zone's tick is not visible to Nakama).
	message.tick = int(data.get("ts", 0))
	message_received.emit(message)


# --- lifecycle -------------------------------------------------------------------

func _on_socket_error(err, my_generation: int) -> void:
	if my_generation != generation or _closing:
		return
	push_warning("[ChatLink] socket error: %s" % str(err))
	_schedule_reconnect()


## True when a close must be treated as an explicit single-device
## revocation (the notice arrived moments ago) rather than a
## transient fault. M6-2B.1 §2.2: a plain network drop — even
## WITHIN seconds of connecting — must recover; only the notice
## marks another device as the new owner.
static func is_revocation(kick_notice_ms: int, now_ms: int) -> bool:
	return now_ms - kick_notice_ms < KICK_NOTICE_WINDOW_MS

## The socket went away (server kick, network drop): tell the player and
## recover — unless the single-device kick notice just named another
## connection as the account's owner.
func _on_socket_closed(my_generation: int) -> void:
	if my_generation != generation or _closing:
		return
	_bound = false
	if is_revocation(_kick_notice_ms, Time.get_ticks_msec()):
		# EXPLICIT single-device revocation (the template delays the
		# disconnect so this notice lands first): another connection
		# owns the account — reconnecting would evict IT (M6-2B.1 §2.2).
		send_rejected.emit("Conectado desde otro dispositivo.")
		return
	push_warning("[ChatLink] socket closed unexpectedly")
	send_rejected.emit("Conexión de chat perdida.")
	_schedule_reconnect()


## The template's single-device kick arrives as notification code101
## shortly BEFORE the close it causes.
func _on_socket_notification(msg, my_generation: int) -> void:
	if my_generation != generation:
		return
	if int(msg.code) == KICK_NOTIFICATION_CODE:
		_kick_notice_ms = Time.get_ticks_msec()


func _schedule_reconnect() -> void:
	if _closing or _socket == null:
		return
	if _reconnect_attempt >= RECONNECT_MAX:
		# Endless retrying would fight whatever owns the account/network
		# path now; say so once and stop.
		_bound = false
		send_rejected.emit("Chat desconectado.")
		return
	_bound = false
	_reconnect_attempt += 1
	var delay: float = minf(0.5 * pow(2, _reconnect_attempt), 8.0)
	# Reconnect through the SAME session (it may still be valid); a dead
	# session fails here and OnlineMain rebuilds the link on relogin.
	var my_generation: int = generation
	await get_tree().create_timer(delay).timeout
	if my_generation != generation or _closing or _session == null:
		return
	# Invalidate every callback of the socket being replaced — its own
	# close event must not be mistaken for a fresh disconnect.
	generation += 1
	my_generation = generation
	var socket: NakamaSocket = _socket
	_socket = null
	if socket != null and is_instance_valid(socket):
		socket.close()
	var nakama_node: Node = _nakama_node
	var client: NakamaClient = _client
	if nakama_node == null or not is_instance_valid(nakama_node) or client == null:
		return
	var fresh: NakamaSocket = nakama_node.create_socket_from(client)
	_socket = fresh
	fresh.received_stream_state.connect(_on_stream_data.bind(my_generation))
	fresh.received_error.connect(_on_socket_error.bind(my_generation))
	fresh.closed.connect(_on_socket_closed.bind(my_generation))
	fresh.received_notification.connect(
			_on_socket_notification.bind(my_generation))
	var res = await fresh.connect_async(_session, false, 3)
	if my_generation != generation:
		fresh.close()
		return
	if res == null or (res is NakamaAsyncResult and res.is_exception()):
		_schedule_reconnect()
		return
	_reconnect_attempt = 0
	# Rebind the CURRENT character on the new connection.
	if not _actor_ref.is_empty():
		bind(_actor_ref, _zone_id)
