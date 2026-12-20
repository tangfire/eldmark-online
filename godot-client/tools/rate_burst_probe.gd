extends SceneTree
## M6-2C-NIGHT-02 Q — independent bound-WebSocket rate-burst probe for
## the chat attempt10 acceptance (PREPARED, not executed tonight: needs a
## live Nakama; run from scripts/m6_party_e2e.sh real mode or manually):
##
##   godot --headless --path godot-client -s res://tools/rate_burst_probe.gd -- \
##     --host=127.0.0.1:8450 --key=<ZONE_TICKET_KEY> --report=/abs/path/rate.json \
##     --run-id=<run id>   (echoed into the report so the e2e validator
##                         can reject a stale file from an earlier run)
##
## What it pins (the STABLE rate acceptance, independent of any frame
## rate — typing speed must not decide the verdict):
##   1. self-seeds the zone presence (HMAC chat_presence) and binds the
##      socket via chat_bind, so chat_send's admission is real;
##   2. fires a rapid burst of8 unique lines, recording the SEND time and
##      the answer (code+message) of each;
##   3. reports admitted / rate-refused (code8 + the Spanish warning) /
##      other-refused counts and the inter-send spans, so a reviewer can
##      verify the bucket math (burst5,1/s) against arrivals — "8
##      messages spanning >3 s" is EXPECTED to refill and is not by
##      itself a counter-example; the report makes the math auditable.

const BURST: int =8

var _failures: PackedStringArray = []
var _sends: Array = []
var _report_path: String = ""
var _key: String = ""
var _run_id: String = ""
var _done: bool = false


func _init() -> void:
	call_deferred("_run")
	_watchdog()


func _watchdog() -> void:
	await create_timer(60.0).timeout
	if _done:
		return
	_failures.append("watchdog: probe timed out after60s")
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
	if _key.is_empty():
		_fail("missing --key (ZONE_TICKET_KEY): the presence report is signed")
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
		return
	var socket: NakamaSocket = node.create_socket_from(client)
	socket.received_stream_state.connect(_on_stream_state)
	var conn = await socket.connect_async(session, false, 3)
	if conn == null or conn.is_exception():
		_fail("socket connect: %s" % (str(conn.get_exception()) if conn != null else "null"))
		return

	#1. seed OUR presence (the zone normally does this; the probe signs
	# the same HMAC itself so it can run without a zone process — the
	# canonical input mirrors go-zone's PresenceSigInput byte for byte).
	var ref: String = "cr_" + device_id.substr(0, 12).to_upper()
	var ts: int = int(Time.get_unix_time_from_system())
	var gen: int = int(Time.get_ticks_msec())
	var sig_input: String = "chatpresence|probe_zone|127.0.0.1:1|%d|%d|1|%s" % [ts, gen, ref]
	var sig: String = hmac_sha256_base64url(_key.to_utf8_buffer(), sig_input)
	var pres_payload := JSON.stringify({
		"zone_id": "probe_zone", "query_addr": "127.0.0.1:1",
		"char_refs": [ref], "ts": ts,
		"gen": gen, "seq": 1, "sig": sig,
	})
	var pres_res = await socket.rpc_async("chat_presence", pres_payload)
	if pres_res == null or pres_res.is_exception():
		_fail("chat_presence: %s" % (str(pres_res.get_exception()) if pres_res != null else "null"))
		return

	#2. bind this socket to the character (the chat_send admission).
	var bind_res = await socket.rpc_async("chat_bind",
			JSON.stringify({"char_ref": ref, "zone_id": "probe_zone"}))
	if bind_res == null or bind_res.is_exception():
		_fail("chat_bind: %s" % (str(bind_res.get_exception()) if bind_res != null else "null"))
		return

	#3. the burst: unique texts, back to back, every answer recorded.
	var base_ms: int = Time.get_ticks_msec()
	for i: int in range(BURST):
		var sent_ms: int = Time.get_ticks_msec() - base_ms
		var payload := JSON.stringify({
			"actor_ref": ref,
			# the SERVER's exact constant: chat_send.go chatChannelZone=1
			# (ChatChannel.Id.ZONE) — the talk bucket the burst measures
			"channel": ChatChannel.Id.ZONE,
			"text": "burst line %d" % i,
			"request_id": "burst-%s-%d" % [device_id, i],
		})
		var res = await socket.rpc_async("chat_send", payload)
		# the runtime code lives on NakamaException.status_code — there
		# is NO "code" property (the old reader saw -1 on every refusal
		# and misclassified real rate limits as "other") — M6-2C-04 E
		var code: int = ProbeRpc.code_of(res)
		var message: String = ProbeRpc.error_of(res)
		_sends.append({"i": i, "sent_ms": sent_ms,
				"delta_ms": sent_ms - (0 if i == 0 else int(_sends[i - 1].sent_ms)),
				"code": code, "message": message})

	socket.close()
	_write_report()


func _write_report() -> void:
	if _done:
		return
	_done = true
	var admitted: int = 0
	var rate_refused: int = 0
	var other_refused: int =0
	var span: int =0
	if not _sends.is_empty():
		span = int(_sends[_sends.size() - 1].sent_ms)
		for s: Dictionary in _sends:
			if int(s.get("code", -1)) ==0:
				admitted +=1
			elif int(s.get("code", -1)) ==8:
				rate_refused +=1
			else:
				other_refused +=1
	# the report makes the bucket math auditable: burst5 +1/s refill
	var ok: bool = _failures.is_empty() and other_refused ==0 \
			and rate_refused >0 and admitted >0
	var out: Dictionary = {
		"ok": ok,
		"run_id": _run_id,
		"errors": _failures,
		"burst": BURST,
		"admitted": admitted,
		"rate_refused": rate_refused,
		"other_refused": other_refused,
		"span_ms": span,
		"sends": _sends,
		"note": "bucket rule: burst5,1 token/s; a burst spanning >3 s legitimately refills",
	}
	if not _report_path.is_empty():
		var file: FileAccess = FileAccess.open(_report_path, FileAccess.WRITE)
		if file != null:
			file.store_string(JSON.stringify(out, "  "))
			file.close()
	print("[RateBurst] ok=%s admitted=%d rate_refused=%d span=%dms" %
			[str(ok), admitted, rate_refused, span])
	quit(0 if ok else 1)


func _on_stream_state(msg) -> void:
	pass # chat_send's answer is the RPC result; pushes are not asserted here


func _fail(text: String) -> void:
	_failures.append(text)
	print("[RateBurst] FAIL: %s" % text)


## HMAC-SHA256, base64url (RawURLEncoding) — the SAME construction the
## Go side uses (hmacBase64). Built on HashingContext because the client
## has no HMAC primitive; PENDING engine verification like every GDScript
## line in this session (PARTY_MIGRATION §17).
func hmac_sha256_base64url(key: PackedByteArray, message: String) -> String:
	var block: int =64
	var k: PackedByteArray = key.duplicate()
	if k.size() > block:
		var ctx := HashingContext.new()
		ctx.start(HashingContext.HASH_SHA256)
		ctx.update(k)
		k = ctx.finish()
	k.resize(block) # zero-padded
	var opad: PackedByteArray = k.duplicate()
	var ipad: PackedByteArray = k.duplicate()
	for i: int in range(block):
		opad[i] = opad[i] ^0x5c
		ipad[i] = ipad[i] ^0x36
	var inner := HashingContext.new()
	inner.start(HashingContext.HASH_SHA256)
	inner.update(ipad)
	inner.update(message.to_utf8_buffer())
	var inner_hash: PackedByteArray = inner.finish()
	var outer := HashingContext.new()
	outer.start(HashingContext.HASH_SHA256)
	outer.update(opad)
	outer.update(inner_hash)
	return Marshalls.raw_to_base64(outer.finish()).replace("+", "-").replace("/", "_").replace("=", "")
