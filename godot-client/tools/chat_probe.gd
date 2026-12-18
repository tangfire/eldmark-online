extends SceneTree
## M6-2B §1.5 minimal integration probe (run by scripts/m6_chat_e2e.sh):
##
##   godot --headless --path godot-client -s res://tools/chat_probe.gd -- \
##     --host=127.0.0.1:8450 --report=/abs/path/probe.json
##
## Proves, against the REAL Nakama with the plugin loaded:
##   1. the realtime socket RPC context carries the account AND the
##      socket session id (chat_probe's has_user/has_session);
##   2. the server can join THIS session into the chat stream and
##      StreamSend a directed message back (echoed=true);
##   3. the client's socket actually RECEIVES that push (the content
##      arrives with a message_id — the delivery loop chat_bind and
##      chat_send depend on).
## The report records the channel topic too, so the production topic
## filter in ChatLink is validated against what the wire really uses.

var _got: Dictionary = {}
var _topic: String = ""
var _failures: PackedStringArray = []
var _events: PackedStringArray = []
var _joined: Dictionary = {}
var _probe: Dictionary = {}
var _report_path: String = ""


var _done: bool = false


func _init() -> void:
	call_deferred("_run")
	_watchdog()


## A hung await must not eat the whole budget: force a failed report
## after90 s (the SDK's rpc/join awaits have no timeout of their own).
func _watchdog() -> void:
	await create_timer(90.0).timeout
	if _done:
		return
	_fail("watchdog: probe timed out after90s")
	_write_report()
	quit(1)


func _run() -> void:
	var args: PackedStringArray = OS.get_cmdline_user_args()
	var host: String = "127.0.0.1:8450"
	for arg: String in args:
		if arg.begins_with("--host="):
			host = arg.trim_prefix("--host=")
		elif arg.begins_with("--report="):
			_report_path = arg.trim_prefix("--report=")
	var parts: PackedStringArray = host.split(":")
	var nakama_host: String = parts[0]
	var nakama_port: int = int(parts[1]) if parts.size() > 1 else 8450

	var node: Node = load("res://addons/com.heroiclabs.nakama/Nakama.gd").new()
	root.add_child(node)
	var client: NakamaClient = node.create_client("defaultkey", nakama_host,
			nakama_port, "http")

	var session = await client.authenticate_device_async("chat-probe-0001")
	if session == null or session.is_exception():
		_fail("device auth: %s" % (str(session.get_exception()) if session != null else "null"))
		return

	var socket: NakamaSocket = node.create_socket_from(client)
	socket.received_channel_message.connect(_on_channel_message)
	socket.received_stream_state.connect(_on_stream_state)
	socket.received_channel_presence.connect(
			func(p) -> void: _events.append("presence:" + str(p)))
	socket.received_stream_state.connect(
			func(p) -> void: _events.append("stream_state:" + str(p)))
	socket.received_error.connect(
			func(e) -> void: _events.append("error:" + str(e)))
	var conn = await socket.connect_async(session, false, 3)
	if conn == null or conn.is_exception():
		_fail("socket connect: %s" % (str(conn.get_exception()) if conn != null else "null"))
		return
	# The socket must SUBSCRIBE to the chat stream's topic to receive its
	# messages (server-side presence alone does not route them in).
	var join = await socket.join_chat_async("eldmark",
			NakamaRTMessage.ChannelJoin.ChannelType.Room, false, false)
	if join == null or join.is_exception():
		_fail("join_chat: %s" % (str(join.get_exception()) if join != null else "null"))
		return
	_joined = {"id": str(join.id), "room_name": str(join.room_name)}

	var rpc_res = await socket.rpc_async("chat_probe", JSON.stringify({"echo": true}))
	if rpc_res == null or rpc_res.is_exception():
		_fail("chat_probe rpc: %s" % (str(rpc_res.get_exception()) if rpc_res != null else "null"))
		return
	var inner: Variant = JSON.parse_string(str(rpc_res.payload))
	if typeof(inner) != TYPE_DICTIONARY:
		_fail("chat_probe payload unreadable: %s" % str(rpc_res.payload))
		return
	_probe = inner
	var probe: Dictionary = _probe
	if probe.get("has_user") != true:
		_fail("context has no user id")
	if probe.get("has_session") != true:
		_fail("context has no socket session id (keys: %s)" % str(probe.keys()))
	if probe.get("echoed") != true:
		_fail("server did not echo: %s" % str(probe.get("echo_error", probe)))

	# The directed push must arrive on THIS socket.
	var deadline: int = Time.get_ticks_msec() + 10000
	while _got.is_empty() and Time.get_ticks_msec() < deadline:
		await process_frame
	if _got.is_empty():
		_fail("no channel message within10s (topic seen: %s)" % _topic)
	var received: Dictionary = _got
	if not received.is_empty():
		var content: Variant = JSON.parse_string(str(received.get("state", received.get("content", ""))))
		if typeof(content) != TYPE_DICTIONARY or not content.has("message_id"):
			_fail("push content is not our chat shape: %s" % str(received.get("content", "")))
		elif str(content.get("text", "")) != "chat probe ok":
			_fail("unexpected text: %s" % str(content.get("text", "")))

	socket.close()
	_write_report()


func _write_report() -> void:
	if _done:
		return
	_done = true
	var ok: bool = _failures.is_empty()
	var out: Dictionary = {
		"ok": ok,
		"errors": _failures,
		"probe": _probe,
		"topic": _topic,
		"received": _got,
		"joined": _joined,
		"events": _events,
	}
	if not _report_path.is_empty():
		var file: FileAccess = FileAccess.open(_report_path, FileAccess.WRITE)
		if file != null:
			file.store_string(JSON.stringify(out, "  "))
			file.close()
	print("[ChatProbe] ok=%s topic=%s errors=%s" % [str(ok), _topic, str(_failures)])
	quit(0 if ok else 1)


func _on_channel_message(msg) -> void:
	# Kept as a canary: if the server ever routes as a channel message we
	# still see it (the probe asserts on ANY arrival).
	if _got.is_empty():
		_topic = str(msg.room_name)
		_got = {"via": "channel_message", "room_name": str(msg.room_name),
				"content": str(msg.content)}


## The REAL delivery path (proven by this probe): StreamSend arrives as
## StreamData on received_stream_state, filtered by our stream label.
func _on_stream_state(msg) -> void:
	if _got.is_empty() and msg.stream != null and str(msg.stream.label) == "eldmark":
		_topic = str(msg.stream.label)
		_got = {"via": "stream_state", "label": str(msg.stream.label),
				"state": str(msg.state), "reliable": bool(msg.reliable)}


func _fail(text: String) -> void:
	_failures.append(text)
	print("[ChatProbe] FAIL: %s" % text)
