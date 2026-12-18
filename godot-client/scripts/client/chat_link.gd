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
## The server refused an ASYNC send (rate/limit/not-bound/zone retry) —
## the HUD renders it as a system line.
signal send_rejected(text: String)

## Bumped on every (re)open; callbacks carrying an older value are dropped.
var generation: int = 0

var _socket: NakamaSocket = null
var _nakama_node: Node = null
var _session: NakamaSession = null
var _client: NakamaClient = null
var _bound: bool = false
var _zone_id: String = ""
var _actor_ref: String = ""
var _reconnect_attempt: int = 0
var _closing: bool = false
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


## (Re)creates the socket for this session. The previous socket is closed
## FIRST and its generation invalidated — old callbacks die with it.
func open(session: NakamaSession, client: NakamaClient, nakama_node: Node) -> void:
	reset()
	if session == null or client == null or nakama_node == null:
		return
	_session = session
	_client = client
	_nakama_node = nakama_node
	_closing = false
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
	# The bind follows once the zone confirms the character in-world
	# (OnlineMain calls bind after the spawn / after a zone switch).


## Closes the socket and invalidates every pending callback.
func reset() -> void:
	_closing = true
	generation += 1
	_bound = false
	if _socket != null and is_instance_valid(_socket):
		_socket.close()
	_socket = null
	_session = null
	_client = null


## Binds this connection to [param actor_ref] inside [param zone_id]
## (re-called after every zone switch: the zone presence must confirm
## the CURRENT zone before routing may use this socket).
func bind(actor_ref: String, zone_id: String) -> void:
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
		send_rejected.emit(str(res.get_exception().message))
		return
	_bound = true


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
	if not data.has("message_id") or not data.has("sender"):
		return # not ours (or a malformed one): never crash the socket
	var message := NetMessages.ChatMessage.new()
	message.channel = int(data.get("channel", ChatChannel.Id.SAY))
	var sender: Dictionary = data.get("sender", {})
	message.sender_realm = int(sender.get("realm", NetProtocol.Realm.NONE))
	message.sender = str(sender.get("name", ""))
	var target: Dictionary = data.get("target", {})
	message.recipient = str(target.get("name", ""))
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


func _schedule_reconnect() -> void:
	if _closing or _socket == null:
		return
	_bound = false
	_reconnect_attempt = mini(_reconnect_attempt + 1, 5)
	var delay: float = minf(0.5 * pow(2, _reconnect_attempt), 8.0)
	# Reconnect through the SAME session (it may still be valid); a dead
	# session fails here and OnlineMain rebuilds the link on relogin.
	var my_generation: int = generation
	await get_tree().create_timer(delay).timeout
	if my_generation != generation or _closing or _session == null:
		return
	var socket: NakamaSocket = _socket
	if socket == null or not is_instance_valid(socket):
		return
	socket.close()
	_socket = null
	var nakama_node: Node = _nakama_node
	var client: NakamaClient = _client
	if nakama_node == null or not is_instance_valid(nakama_node) or client == null:
		return
	var fresh: NakamaSocket = nakama_node.create_socket_from(client)
	_socket = fresh
	fresh.received_stream_state.connect(_on_stream_data.bind(my_generation))
	fresh.received_error.connect(_on_socket_error.bind(my_generation))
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
