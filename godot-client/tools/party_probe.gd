extends SceneTree
## M6-2C-03 §4.2 / M6-2C-04 — the party acceptance probe for
## scripts/m6_party_e2e.sh. STATIC entry point: argument parsing, the
## REAL backend (Nakama sessions, sockets, in-process /party_status
## endpoints) and the report file; the ordered flow itself lives in
## [ProbeJourney], which the fake-backend tests execute without a
## network (tests/test_party_probe.gd).
##
##   godot --headless --path godot-client -s res://tools/party_probe.gd -- \
##     --host=127.0.0.1:8450 --key=<ZONE_TICKET_KEY> --report=/abs/probe.json \
##     --run-id=<RUN_ID> --name-a=<letters> --name-b=<letters> \
##     --device-a=<id> --device-b=<id> --zone-a=<zone> --zone-b=<zone>
##
## The report lists one case per acceptance step with the recipients
## that ACTUALLY received the corresponding message (derived from the
## client inboxes — never hardcoded), so the e2e validator can compare
## them against the expectation as SETS. Journey order: bind → invite →
## cross-zone status → presence renewal (both still present) → chat
## echo → reconnect → SAME-PARTY confirmation → quest accept →
## cross-zone share (nobody) → B returns to A's zone (both zones
## re-reported in full, binds prove the directory) → same-zone share
## with progress → the leave LAST (its two-member party dissolves, so
## both views end empty).
##
## Honest scope (layered, M6-2C-04): the zone-side SAMPLER is not
## exercised by a headless probe — the probe self-seeds the HMAC
## presence (the proven chat_presence path) pointing at two in-process
## ProbeEndpoint instances that serve zone-shaped samples, so NAKAMA's
## pull → gate → merge → frame → push path runs for real over real
## sockets. The zone's own sampler stays covered by the Go tests.
## Quest progress uses the real accept_quest / get_quests /
## quest_share_* RPCs. Every socket, listener and child node is closed
## on success, failure and watchdog timeout.

const TOPIC: String = "eldmark"
const REALM_VARDHEIM: int = 1
const WATCHDOG_SECONDS: float = 600.0
const RENEW_SECONDS: float = 5.0
const ZONE_RENEW_SECONDS: float = 3.0
const PUMP_SECONDS: float = 0.05

var _host: String = "127.0.0.1:8450"
var _report_path: String = ""
var _run_id: String = ""
var _key: String = ""
var _name_a: String = ""
var _name_b: String = ""
var _device_a: String = ""
var _device_b: String = ""
var _zone_a: String = ""
var _zone_b: String = ""
var _query_host: String = "127.0.0.1"
var _done: bool = false
var _backend: RealBackend = null
var _journey: ProbeJourney = null


## The duck-typed backend ProbeJourney drives — REAL sockets, REAL
## RPCs, REAL in-process HTTP endpoints (the fake backend of
## tests/test_party_probe.gd implements the same interface).
class RealBackend:
	extends RefCounted

	var host: String = "127.0.0.1:8450"
	## The ZONE_TICKET_KEY: signs the probe zones' heartbeats.
	var key: String = ""
	## What the presence reports as query_addr (Nakama's pull target):
	## "host.docker.internal" when Nakama runs in this round's compose
	## container — its loopback is the container itself (M6-2C-05 §4).
	var query_host: String = "127.0.0.1"
	var errors: PackedStringArray = []
	var zone_a: String = ""
	var zone_b: String = ""
	var _zones_registered: bool = false
	var endpoint_a: ProbeEndpoint = null
	var endpoint_b: ProbeEndpoint = null
	var clients: Array = []
	## Injected by the entry point (a RefCounted cannot reach SceneTree.root).
	var root_child: Callable = Callable()
	var _nodes: Array = []

	## Starts BOTH status endpoints and refuses to continue unless they
	## are listening — the pump loop must never serve a dead endpoint
	## (M6-2C-04 E: ready BEFORE pump).
	func start(p_zone_a: String, p_zone_b: String) -> bool:
		zone_a = p_zone_a
		zone_b = p_zone_b
		endpoint_a = ProbeEndpoint.new()
		endpoint_a.zone_id = p_zone_a
		endpoint_b = ProbeEndpoint.new()
		endpoint_b.zone_id = p_zone_b
		endpoint_a.advertise_host = query_host
		endpoint_b.advertise_host = query_host
		# bind every interface: the pull arrives from the compose
		# network, not from loopback
		var addr_a: String = endpoint_a.start("0.0.0.0")
		var addr_b: String = endpoint_b.start("0.0.0.0")
		return not addr_a.is_empty() and not addr_b.is_empty() \
				and endpoint_a.is_ready() and endpoint_b.is_ready()

	func pump() -> void:
		if endpoint_a != null:
			endpoint_a.pump()
		if endpoint_b != null:
			endpoint_b.pump()

	func status_addr(zone: String) -> String:
		if endpoint_a != null and endpoint_a.zone_id == zone:
			return endpoint_a.url()
		if endpoint_b != null and endpoint_b.zone_id == zone:
			return endpoint_b.url()
		return ""

	## The instance version the presence reports for this zone — the
	## served samples must carry the same gen or Apply drops them all.
	func set_gen(zone: String, zone_gen: int) -> void:
		var ep: ProbeEndpoint = _endpoint(zone)
		if ep != null:
			ep.gen = zone_gen

	func set_sample(zone: String, ref: String, health_q: int, x: float) -> void:
		var ep: ProbeEndpoint = _endpoint(zone)
		if ep != null:
			ep.set_sample(ref, health_q, x)

	func clear_sample(zone: String, ref: String) -> void:
		var ep: ProbeEndpoint = _endpoint(zone)
		if ep != null:
			ep.clear_sample(ref)

	func _endpoint(zone: String) -> ProbeEndpoint:
		if endpoint_a != null and endpoint_a.zone_id == zone:
			return endpoint_a
		if endpoint_b != null and endpoint_b.zone_id == zone:
			return endpoint_b
		return null

	## The real ticker pushes status frames on its own cadence — nothing
	## to do here (the fake backend delivers immediately instead).
	func notify_status_ready() -> void:
		pass

	func open_client(label: String, display_name: String, device: String,
			zone: String) -> ProbeClient:
		var c: ProbeClient = ProbeClient.new()
		c.label = label
		c.display_name = display_name
		c.device_id = device
		var parts: PackedStringArray = host.split(":")
		var nakama_host: String = parts[0]
		var nakama_port: int = int(parts[1]) if parts.size() > 1 else 8450
		c.node = load("res://addons/com.heroiclabs.nakama/Nakama.gd").new()
		_nodes.append(c.node)
		if root_child.is_valid():
			root_child.call(c.node)
		c.client = c.node.create_client("defaultkey", nakama_host, nakama_port, "http")
		var session = await c.client.authenticate_device_async(device)
		if session == null or session.is_exception():
			errors.append("%s device auth: %s" % [label,
					str(session.get_exception()) if session != null else "null"])
			return null
		c.session = session
		# Register OUR probe-owned zone ids first (M6-2C-05 §4): the
		# probe's ids are not in the registry, and join_zone's explicit
		# id is strict — plus the switch intent (char auth) must name
		# the probe's id for the presence takeover to be authorized.
		if not _zones_registered:
			for z: String in [zone_a, zone_b]:
				var hb: Dictionary = await ProbeZoneReg.beat(c.client,
						c.session, z, _host_of_status(z), _port_of_status(z), key)
				if not bool(hb.get("ok", false)):
					errors.append("zone_heartbeat(%s): %s" % [z, str(hb.get("error", hb))])
					return null
			_zones_registered = true
		# join_zone creates-or-joins the character and hands back the
		# zone ticket (its claims carry the CharRef — the flow the game runs)
		var resp = await c.client.rpc_async(session, "join_zone", JSON.stringify({
			"character_id": "char-" + display_name,
			"character_name": display_name,
			"realm": REALM_VARDHEIM,
			"zone_id": zone,
		}))
		if resp == null or (resp is NakamaAsyncResult and resp.is_exception()):
			errors.append("%s join_zone: %s" % [label,
					str(resp.get_exception()) if resp != null else "null"])
			return null
		var inner: Variant = ProbeRpc.payload_of(resp)
		if typeof(inner) != TYPE_DICTIONARY:
			errors.append("%s join_zone payload unreadable: %s" % [label, str(resp.payload)])
			return null
		var ticket: String = str((inner as Dictionary).get("ticket", ""))
		var zone_id: String = str((inner as Dictionary).get("zone_id", zone))
		if ticket.is_empty():
			errors.append("%s join_zone returned no ticket" % label)
			return null
		c.zone_id = zone_id
		c.character_id = "char-" + display_name
		c.char_ref = OnlineMain.char_ref_from_ticket(ticket.to_utf8_buffer())
		if c.char_ref.is_empty():
			errors.append("%s ticket carries no char_ref" % label)
			return null
		clients.append(c)
		print("[Probe] %s: ref=%s zone=%s" % [label, c.char_ref, zone_id])
		return c

	func open_chat(c: ProbeClient) -> bool:
		c.socket = c.node.create_socket_from(c.client)
		c.socket.received_stream_state.connect(
				func(msg) -> void: _on_stream(msg, c))
		var conn = await c.socket.connect_async(c.session, false, 3)
		if conn == null or (conn is NakamaAsyncResult and conn.is_exception()):
			errors.append("%s socket connect: %s" % [c.label,
					str(conn.get_exception()) if conn != null else "null"])
			c.socket = null
			return false
		var join = await c.socket.join_chat_async(TOPIC,
				NakamaRTMessage.ChannelJoin.ChannelType.Room, false, false)
		if join == null or (join is NakamaAsyncResult and join.is_exception()):
			errors.append("%s join_chat: %s" % [c.label,
					str(join.get_exception()) if join != null else "null"])
			c.socket = null
			return false
		c.chat_open = true
		return true

	func rpc(c: ProbeClient, id: String, payload: String) -> Dictionary:
		c.log_rpc(id)
		if c.socket == null:
			return {"ok": false, "code": -1, "error": "no socket"}
		var res = await c.socket.rpc_async(id, payload)
		return _decode(res)

	## {ok, applied, error}: applied=false (a stale instance or an
	## out-of-order sequence) is reported, never treated as success —
	## the journey decides how loudly to fail (M6-2C-05 finding4).
	func seed_presence(c: ProbeClient, payload: Dictionary) -> Dictionary:
		c.log_rpc("chat_presence")
		if c.socket == null:
			return {"ok": false, "applied": false, "error": "no socket"}
		var res = await c.socket.rpc_async("chat_presence", JSON.stringify(payload))
		if res == null or (res is NakamaAsyncResult and res.is_exception()):
			return {"ok": false, "applied": false,
					"error": str(res.get_exception()) if res != null else "no answer"}
		var data: Variant = ProbeRpc.payload_of(res)
		var applied: bool = true
		if data is Dictionary:
			applied = bool((data as Dictionary).get("applied", true))
		return {"ok": true, "applied": applied, "error": ""}

	## A fresh join_zone ticket for another zone (the journey re-seeds
	## presence and re-binds itself afterwards — the zone-switch order).
	func rejoin_zone(c: ProbeClient, zone: String) -> bool:
		var resp = await c.client.rpc_async(c.session, "join_zone", JSON.stringify({
			"character_id": c.character_id, "character_name": c.display_name,
			"realm": REALM_VARDHEIM, "zone_id": zone,
		}))
		if resp == null or (resp is NakamaAsyncResult and resp.is_exception()):
			errors.append("%s join_zone(%s): %s" % [c.label, zone,
					str(resp.get_exception()) if resp != null else "null"])
			return false
		var inner: Variant = ProbeRpc.payload_of(resp)
		if typeof(inner) != TYPE_DICTIONARY \
				or str((inner as Dictionary).get("ticket", "")).is_empty():
			errors.append("%s join_zone(%s) incomplete: %s" % [c.label, zone, str(resp.payload)])
			return false
		c.zone_id = str((inner as Dictionary).get("zone_id", zone))
		return true

	func reconnect_chat(c: ProbeClient) -> bool:
		if c.socket != null:
			c.socket.close()
			c.socket = null
		c.chat_open = false
		return await open_chat(c)

	## Closes every socket and endpoint and frees the SDK nodes —
	## called on success, failure and watchdog timeout (M6-2C-04 E).
	func cleanup() -> void:
		for c: ProbeClient in clients:
			if c.socket != null:
				c.socket.close()
				c.socket = null
			c.chat_open = false
		if endpoint_a != null:
			endpoint_a.close()
		if endpoint_b != null:
			endpoint_b.close()
		for node: Variant in _nodes:
			if node is Node and is_instance_valid(node):
				node.queue_free()
		_nodes.clear()

	## Renew both probe zones' registry records (the registry goes
	## "lost" after ~3 heartbeat intervals — a mid-run join_zone for
	## the switch intent needs them live).
	func renew_zones() -> bool:
		if clients.is_empty() or not _zones_registered:
			return false
		var ok: bool = true
		for z: String in [zone_a, zone_b]:
			var hb: Dictionary = await ProbeZoneReg.beat(clients[0].client,
					clients[0].session, z, _host_of_status(z), _port_of_status(z), key)
			if not bool(hb.get("ok", false)):
				ok = false
				errors.append("zone_heartbeat renew(%s): %s" % [z, str(hb.get("error", hb))])
		return ok

	func _host_of_status(zone: String) -> String:
		var addr: String = status_addr(zone)
		var parts: PackedStringArray = addr.split(":")
		return parts[0] if not parts.is_empty() else "127.0.0.1"

	func _port_of_status(zone: String) -> int:
		var addr: String = status_addr(zone)
		var parts: PackedStringArray = addr.split(":")
		return int(parts[1]) if parts.size() > 1 else 0

	func _decode(res) -> Dictionary:
		if res == null:
			return {"ok": false, "code": -1, "error": "no answer"}
		var code: int = ProbeRpc.code_of(res)
		if code != 0 or (res is NakamaAsyncResult and res.is_exception()):
			return {"ok": false, "code": code, "error": ProbeRpc.error_of(res)}
		return {"ok": true, "code": 0, "data": ProbeRpc.payload_of(res)}

	func _on_stream(msg, c: ProbeClient) -> void:
		if msg == null or msg.stream == null:
			return
		if str(msg.stream.label) != TOPIC:
			return
		var parsed: Variant = JSON.parse_string(str(msg.state))
		if typeof(parsed) == TYPE_DICTIONARY:
			c.inbox.append(parsed)


func _init() -> void:
	call_deferred("_run")
	_watchdog()


func _watchdog() -> void:
	await create_timer(WATCHDOG_SECONDS).timeout
	if _done:
		return
	_done = true
	if _backend != null:
		_backend.errors.append("watchdog: probe timed out after %ds" % int(WATCHDOG_SECONDS))
		_backend.cleanup()
	_write_report()
	quit(1)


func _run() -> void:
	if not _parse_args():
		_write_report()
		quit(1)
		return
	_backend = RealBackend.new()
	_backend.query_host = _query_host
	_backend.host = _host
	_backend.key = _key
	_backend.root_child = func(node: Node) -> void: root.add_child(node)
	if not _backend.start(_zone_a, _zone_b):
		_backend.errors.append("status endpoints refused to listen")
		_write_report()
		quit(1)
		return
	_pump_loop()
	_zone_renew_loop()
	_journey = ProbeJourney.new()
	_journey.setup(_backend, {
		"run_id": _run_id, "key": _key,
		"zone_a": _zone_a, "zone_b": _zone_b,
		"name_a": _name_a, "name_b": _name_b,
		"device_a": _device_a, "device_b": _device_b,
	})
	_renew_loop()
	await _journey.run()
	_backend.cleanup()
	_done = true
	# persist FIRST: the success path used to build the report in memory
	# and quit without ever writing it, so a green run had no probe.json
	# for the e2e validator to read
	_write_report()
	var report: Dictionary = _journey.build_report(_backend.errors)
	print("[Probe] ok=%s cases=%d errors=%d" % [
			str(report.get("ok", false)), (_journey.cases as Array).size(),
			(report.get("errors", []) as Array).size()])
	quit(0 if bool(report.get("ok", false)) else 1)


func _parse_args() -> bool:
	var args: PackedStringArray = OS.get_cmdline_user_args()
	for arg: String in args:
		if arg.begins_with("--host="):
			_host = arg.trim_prefix("--host=")
		elif arg.begins_with("--key="):
			_key = arg.trim_prefix("--key=")
		elif arg.begins_with("--report="):
			_report_path = arg.trim_prefix("--report=")
		elif arg.begins_with("--run-id="):
			_run_id = arg.trim_prefix("--run-id=")
		elif arg.begins_with("--name-a="):
			_name_a = arg.trim_prefix("--name-a=")
		elif arg.begins_with("--name-b="):
			_name_b = arg.trim_prefix("--name-b=")
		elif arg.begins_with("--device-a="):
			_device_a = arg.trim_prefix("--device-a=")
		elif arg.begins_with("--device-b="):
			_device_b = arg.trim_prefix("--device-b=")
		elif arg.begins_with("--zone-a="):
			_zone_a = arg.trim_prefix("--zone-a=")
		elif arg.begins_with("--zone-b="):
			_zone_b = arg.trim_prefix("--zone-b=")
		elif arg.begins_with("--query-host="):
			_query_host = arg.trim_prefix("--query-host=")
	for pair: Array in [[_report_path, "--report"], [_run_id, "--run-id"],
			[_name_a, "--name-a"], [_name_b, "--name-b"],
			[_device_a, "--device-a"], [_device_b, "--device-b"],
			[_zone_a, "--zone-a"], [_zone_b, "--zone-b"], [_key, "--key"]]:
		if str(pair[0]).is_empty():
			if _backend == null:
				_backend = RealBackend.new()
				_backend.query_host = _query_host
			_backend.errors.append("missing " + str(pair[1]))
			return false
	return true


func _write_report() -> void:
	if _report_path.is_empty():
		return
	var errors: PackedStringArray = PackedStringArray()
	var cases: Array = []
	if _journey != null:
		var journey_report: Dictionary = _journey.build_report(
				_backend.errors if _backend != null else PackedStringArray())
		errors = journey_report.get("errors", PackedStringArray())
		cases = journey_report.get("cases", [])
	elif _backend != null:
		errors = _backend.errors
	var ok: bool = errors.is_empty()
	for entry: Dictionary in cases:
		if str(entry.get("result", "")) != "pass":
			ok = false
	var out: Dictionary = {"run_id": _run_id, "ok": ok,
			"cases": cases, "errors": errors}
	var file: FileAccess = FileAccess.open(_report_path, FileAccess.WRITE)
	if file == null:
		print("[Probe] cannot write report at %s" % _report_path)
		return
	file.store_string(JSON.stringify(out, "  "))
	file.close()


func _pump_loop() -> void:
	while not _done:
		if _backend != null:
			_backend.pump()
		await create_timer(PUMP_SECONDS).timeout


func _renew_loop() -> void:
	while not _done:
		await create_timer(RENEW_SECONDS).timeout
		if _done or _journey == null:
			return
		await _journey.renew_presence()


## The probe zones' registry records expire after ~6 s (3 x the default
## heartbeat interval) — renew them on their own, faster cadence so a
## mid-run join_zone (the switch intent) always finds them live.
func _zone_renew_loop() -> void:
	while not _done:
		await create_timer(ZONE_RENEW_SECONDS).timeout
		if _done or _backend == null:
			return
		_backend.renew_zones()
