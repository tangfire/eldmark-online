extends SceneTree
## M6-2C-NIGHT-02 Q / M6-2C-05 §6 — independent bound-WebSocket
## rate-burst probe for the chat attempt10 acceptance, judged
## SEPARATELY from the graphical chat input chain:
##
##   godot --headless --path godot-client -s res://tools/rate_burst_probe.gd -- \
##     --host=127.0.0.1:8450 --key=<ZONE_TICKET_KEY> --report=/abs/rate.json \
##     --run-id=<run id>
##
## What it pins (the STABLE rate acceptance — typing speed must never
## decide the verdict):
##   1. a REAL character: device auth → probe-owned zone registered →
##      join_zone issues the ticket (the CharRef comes from its claims —
##      chat_bind consults the character archive, a fabricated ref is
##      refused) → self-signed presence → chat_bind;
##   2. a rapid burst of unique lines recording SEND time and the
##      answer (status_code + message) of each. The burst runs on the
##      SAY channel — the same talk bucket the graphical input chain
##      spends — and the probe SERVES its own /chat_peers (signed like
##      the real zone) because Nakama's zone routing dials the
##      presence query_addr from inside its container;
##   3. an actual rate refusal AND a send AFTER the refusal that
##      SUCCEEDS — recovery with its timestamps, not just totals.
##      NOTE: over WebSocket Nakama's pipeline replaces every runtime
##      code with RUNTIME_FUNCTION_EXCEPTION (7), so a refusal is
##      recognized by its MESSAGE ("Hablas demasiado rápido." or the
##      empty line the one-per-second warn throttle leaves) — unique
##      texts rule out the repeat-line drop, which is the only other
##      empty-message path;
##   4. message ids: every admitted line arrives back (echo) exactly
##      once, no refused line is ever delivered.

const TOPIC: String = "eldmark"
const BURST: int = 8
const RECOVERY_WAIT_S: float = 3.5
const ECHO_WAIT_S: float = 4.0
const WATCHDOG_S: float = 90.0

var _failures: PackedStringArray = []
var _sends: Array = []
var _received: Array = []
var _report_path: String = ""
var _key: String = ""
var _run_id: String = ""
var _ref: String = ""
var _query_host: String = "127.0.0.1"
var _endpoint: ProbeEndpoint = null
var _pumping: bool = false
var _done: bool = false


func _init() -> void:
	call_deferred("_run")
	_watchdog()


func _watchdog() -> void:
	await create_timer(WATCHDOG_S).timeout
	if _done:
		return
	_failures.append("watchdog: probe timed out after %ds" % int(WATCHDOG_S))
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
		elif arg.begins_with("--key="):
			_key = arg.trim_prefix("--key=")
		elif arg.begins_with("--run-id="):
			_run_id = arg.trim_prefix("--run-id=")
		elif arg.begins_with("--query-host="):
			_query_host = arg.trim_prefix("--query-host=")
	if _key.is_empty():
		_fail("missing --key (ZONE_TICKET_KEY): the presence report is signed")
		_abort()
		return
	var parts: PackedStringArray = host.split(":")
	var nakama_host: String = parts[0]
	var nakama_port: int = int(parts[1]) if parts.size() > 1 else 8450

	var node: Node = load("res://addons/com.heroiclabs.nakama/Nakama.gd").new()
	root.add_child(node)
	var client: NakamaClient = node.create_client("defaultkey", nakama_host,
			nakama_port, "http")

	var device_id: String = "rate-probe-%d" % int(Time.get_unix_time_from_system())
	var session = await client.authenticate_device_async(device_id)
	if session == null or session.is_exception():
		_fail("device auth: %s" % (str(session.get_exception()) if session != null else "null"))
		_abort()
		return

	#1. a REAL character (M6-2C-05 §6): register the probe's own zone,
	#    then join_zone — the ticket's claims carry the CharRef that
	#    exists in the character archive (chat_bind looks it up; a
	#    fabricated ref is refused).
	var zone_id: String = "probe_zone"
	# VerifyHeartbeat demands port > 0 (the party probe passes its real
	# endpoint port; this probe has no listener, so an inert port1 —
	# Sessions=999999 keeps the allocator away from this record)
	var hb: Dictionary = await ProbeZoneReg.beat(client, session, zone_id,
			"127.0.0.1", 1, _key)
	if not bool(hb.get("ok", false)):
		_fail("zone_heartbeat: %s" % str(hb.get("error", hb)))
		_abort()
		return
	var join = await client.rpc_async(session, "join_zone", JSON.stringify({
		"character_id": "char-" + device_id.replace("-", ""),
		"character_name": "Rateprobe",
		"realm": 1,
		"zone_id": zone_id,
	}))
	if join == null or (join is NakamaAsyncResult and join.is_exception()):
		_fail("join_zone: %s" % (str(join.get_exception()) if join != null else "null"))
		_abort()
		return
	var claims: Variant = ProbeRpc.payload_of(join)
	var ticket: String = ""
	if claims is Dictionary:
		ticket = str((claims as Dictionary).get("ticket", ""))
	_ref = OnlineMain.char_ref_from_ticket(ticket.to_utf8_buffer())
	if _ref.is_empty():
		_fail("ticket carries no char_ref")
		_abort()
		return

	# the zone-route endpoint: Nakama (in its container) dials the
	# presence query_addr for every say/zone send — serve it here,
	# signed like the real zone, reachable as the host gateway
	_endpoint = ProbeEndpoint.new()
	_endpoint.zone_id = zone_id
	_endpoint.expected_ref = _ref
	_endpoint.key = _key
	_endpoint.advertise_host = _query_host
	if _endpoint.start("0.0.0.0").is_empty():
		_fail("chat_peers/status endpoint could not listen")
		_abort()
		return
	_pump_loop()

	var socket: NakamaSocket = node.create_socket_from(client)
	socket.received_stream_state.connect(_on_stream_state)
	var conn = await socket.connect_async(session, false, 3)
	if conn == null or (conn is NakamaAsyncResult and conn.is_exception()):
		_fail("socket connect: %s" % (str(conn.get_exception()) if conn != null else "null"))
		_abort()
		return
	# join the chat stream so the ECHOES can be verified (message ids)
	var joined = await socket.join_chat_async(TOPIC,
			NakamaRTMessage.ChannelJoin.ChannelType.Room, false, false)
	if joined == null or (joined is NakamaAsyncResult and joined.is_exception()):
		_fail("join_chat: %s" % (str(joined.get_exception()) if joined != null else "null"))
		_abort()
		return

	#2. seed OUR presence (self-signed HMAC — the zone normally does
	#    this; the canonical input mirrors Go byte for byte). The gen is
	#    wall-clock seconds: a fresh run is a fresh instance.
	var ts: int = int(Time.get_unix_time_from_system())
	var gen: int = ts
	var query_addr: String = _endpoint.url()
	var sig_input: String = ProbeRpc.presence_sig_input(zone_id,
			query_addr, ts, gen, 1, [_ref])
	var sig: String = ProbeRpc.hmac_sha256_base64url(_key.to_utf8_buffer(), sig_input)
	var pres_payload := JSON.stringify({
		"zone_id": zone_id, "query_addr": query_addr,
		"char_refs": [_ref], "ts": ts,
		"gen": gen, "seq": 1, "sig": sig,
	})
	var pres_res = await socket.rpc_async("chat_presence", pres_payload)
	if pres_res == null or (pres_res is NakamaAsyncResult and pres_res.is_exception()):
		_fail("chat_presence: %s" % (str(pres_res.get_exception()) if pres_res != null else "null"))
		_abort()
		return

	#3. bind this socket to the character (the chat_send admission).
	var bind_res = await socket.rpc_async("chat_bind",
			JSON.stringify({"char_ref": _ref, "zone_id": zone_id}))
	if bind_res == null or (bind_res is NakamaAsyncResult and bind_res.is_exception()):
		_fail("chat_bind: %s" % (str(bind_res.get_exception()) if bind_res != null else "null"))
		_abort()
		return

	#4. the burst: unique texts, back to back, every answer recorded.
	var base_ms: int = Time.get_ticks_msec()
	for i: int in range(BURST):
		await _send(socket, "burst line %d" % i, i, base_ms, device_id)

	#5. RECOVERY (M6-2C-05 §6): after the refusals the bucket must
	#    refill — one more send, later, must SUCCEED. Totals alone
	#    cannot prove recovery (all admitted could precede the refusals).
	await create_timer(RECOVERY_WAIT_S).timeout
	await _send(socket, "burst line recovery", BURST, base_ms, device_id)

	#6. delivery: every ADMITTED line echoes back exactly once, no
	#    REFUSED line is ever delivered (message ids in the report).
	var deadline: int = Time.get_ticks_msec() + int(ECHO_WAIT_S * 1000)
	while Time.get_ticks_msec() < deadline and not _all_admitted_echoed():
		await create_timer(0.1).timeout

	socket.close()
	quit(0 if _write_report() else 1)


func _pump_loop() -> void:
	_pumping = true
	while _pumping and not _done:
		if _endpoint != null:
			_endpoint.pump()
		await create_timer(0.05).timeout


func _send(socket: NakamaSocket, text: String, i: int, base_ms: int,
		device_id: String) -> void:
	var sent_ms: int = Time.get_ticks_msec() - base_ms
	var payload := JSON.stringify({
		"actor_ref": _ref,
		# the SAY channel: the graphical input chain's own channel and
		# the same talk bucket (chat_send spends rates.talk for every
		# non-whisper channel); zone routing is served by _endpoint
		"channel": ChatChannel.Id.SAY,
		"text": text,
		"request_id": "burst-%s-%d" % [device_id, i],
	})
	var res = await socket.rpc_async("chat_send", payload)
	# the runtime code lives on NakamaException.status_code — there is
	# NO "code" property (the old reader saw -1 on every refusal)
	var code: int = ProbeRpc.code_of(res)
	var message: String = ProbeRpc.error_of(res)
	_sends.append({"i": i, "text": text, "sent_ms": sent_ms,
			"delta_ms": sent_ms - (0 if _sends.is_empty()
					else int(_sends[_sends.size() - 1].sent_ms)),
			"code": code, "message": message})


func _on_stream_state(msg) -> void:
	if msg == null or msg.stream == null:
		return
	if str(msg.stream.label) != TOPIC:
		return
	var parsed: Variant = JSON.parse_string(str(msg.state))
	if typeof(parsed) != TYPE_DICTIONARY:
		return
	var entry: Dictionary = parsed
	var sender: Dictionary = {}
	if entry.get("sender", null) is Dictionary:
		sender = entry.get("sender")
	_received.append({"message_id": str(entry.get("message_id", "")),
			"text": str(entry.get("text", "")),
			"sender": str(sender.get("char_ref", "")),
			"ts": int(entry.get("ts", 0))})


## true when every admitted send's text has arrived back exactly once.
func _all_admitted_echoed() -> bool:
	for s: Dictionary in _sends:
		if int(s.get("code", -1)) != 0:
			continue
		if _count_text(str(s.get("text", ""))) != 1:
			return false
	return true


func _count_text(text: String) -> int:
	var n: int = 0
	for r: Dictionary in _received:
		if str(r.get("text", "")) == text:
			n += 1
	return n


## Over WebSocket Nakama sends code7 for EVERY runtime error, so the
## refusal is recognized by the server's own line — or by an empty
## message, which only the one-per-second warn throttle produces for
## the rate drop (unique texts rule out the repeat-line path).
func _is_rate_refusal(s: Dictionary) -> bool:
	var code: int = int(s.get("code", -1))
	if code == 0:
		return false # a successful send carries no refusal
	if code == 8:
		return true
	var msg: String = str(s.get("message", ""))
	return msg.contains("Hablas demasiado rápido.") or msg.is_empty()


func _fail(text: String) -> void:
	_failures.append(text)
	print("[RateBurst] FAIL: %s" % text)


## An early abort: write whatever we know, then LEAVE — a SceneTree
## script that merely returns never exits the engine, and the e2e
## would only see its timeout instead of this reason.
func _abort() -> void:
	_write_report()
	quit(1)


func _write_report() -> bool:
	if _done:
		return false
	_done = true
	_pumping = false
	# capture BEFORE close(): close() resets port, and the report must
	# show the address Nakama actually dialed
	var advertised: String = "" if _endpoint == null else _endpoint.url()
	if _endpoint != null:
		_endpoint.close()
	var admitted: int = 0
	var rate_refused: int = 0
	var other_refused: int = 0
	var first_refusal_ms: int = -1
	var recovery_ms: int = -1
	var span: int = 0
	if not _sends.is_empty():
		span = int(_sends[_sends.size() - 1].sent_ms)
		for s: Dictionary in _sends:
			if _is_rate_refusal(s):
				rate_refused += 1
				if first_refusal_ms < 0:
					first_refusal_ms = int(s.get("sent_ms", -1))
			elif int(s.get("code", -1)) == 0 and \
					str(s.get("message", "")).is_empty():
				admitted += 1
			else:
				other_refused += 1
	# recovery = a send AFTER the first refusal that was ADMITTED
	var recovered: bool = false
	if first_refusal_ms >= 0:
		for s: Dictionary in _sends:
			if int(s.get("sent_ms", -1)) > first_refusal_ms \
					and not _is_rate_refusal(s) \
					and int(s.get("code", -1)) == 0 \
					and str(s.get("message", "")).is_empty():
				recovered = true
				recovery_ms = int(s.get("sent_ms", -1))
				break
	# delivery: admitted lines echoed exactly once; refused never sent
	var echoed_ok: bool = true
	var refused_undelivered: bool = true
	for s: Dictionary in _sends:
		var text: String = str(s.get("text", ""))
		if not _is_rate_refusal(s) and int(s.get("code", -1)) == 0 \
				and str(s.get("message", "")).is_empty():
			if _count_text(text) != 1:
				echoed_ok = false
		elif _is_rate_refusal(s):
			if _count_text(text) != 0:
				refused_undelivered = false
	var messages_ok: bool = echoed_ok and refused_undelivered
	var message_ids: Array = []
	for r: Dictionary in _received:
		message_ids.append(str(r.get("message_id", "")))
	# the report makes the bucket math auditable: burst5 +1/s refill
	var ok: bool = _failures.is_empty() and other_refused == 0 \
			and rate_refused > 0 and admitted > 0 and recovered \
			and messages_ok
	var out: Dictionary = {
		"ok": ok,
		"run_id": _run_id,
		"errors": _failures,
		"ref": _ref,
		"channel": "say",
		"query_addr": advertised,
		"peer_queries": 0 if _endpoint == null else _endpoint.peer_queries,
		"burst": BURST,
		"admitted": admitted,
		"rate_refused": rate_refused,
		"other_refused": other_refused,
		"span_ms": span,
		"first_refusal_ms": first_refusal_ms,
		"recovery_ms": recovery_ms,
		"recovered_after_refusal": recovered,
		"messages_ok": messages_ok,
		"messages_received": _received.size(),
		"message_ids": message_ids,
		"sends": _sends,
		"note": "bucket rule: burst5,1 token/s; recovery = an admitted send AFTER the first refusal; messages_ok = every admitted line echoed once and no refused line delivered",
	}
	if _report_path.is_empty():
		return false
	var file: FileAccess = FileAccess.open(_report_path, FileAccess.WRITE)
	if file == null:
		print("[RateBurst] cannot write report at %s" % _report_path)
		return false
	file.store_string(JSON.stringify(out, "  "))
	file.close()
	print("[RateBurst] ok=%s admitted=%d refused=%d recovered=%s messages_ok=%s" %
			[str(ok), admitted, rate_refused, str(recovered), str(messages_ok)])
	return ok
