extends SceneTree
## M6-2C-03 §4.2 — the party acceptance probe for scripts/m6_party_e2e.sh
## (PREPARED and static-checked only tonight: it needs the live stack the
## e2e script starts; see PARTY_MIGRATION §17).
##
##   godot --headless --path godot-client -s res://tools/party_probe.gd -- \
##     --host=127.0.0.1:8450 --key=<ZONE_TICKET_KEY> --report=/abs/probe.json \
##     --run-id=<RUN_ID> --name-a=<letters> --name-b=<letters> \
##     --device-a=<id> --device-b=<id> --zone-a=<zone> --zone-b=<zone>
##
## Two REAL clients (device auth → join_zone → real characters with real
## CharRefs → real chat sockets → chat_bind → the same party/chat/quest
## RPCs the UI sends). The report lists one case per acceptance step with
## the recipients that ACTUALLY received the corresponding message, so the
## e2e validator can compare them against the expectation.
##
## Cases (the §4.2 list): bind both clients → invite/accept with both
## rosters → cross-zone status frames (A in zone-a, B in zone-b) → party
## chat echo → B's reconnect snapshot restore → B's leave clearing both
## views → a cross-zone share reaching NOBODY → B returning to A's zone
## and accepting the shared quest (its own progress shows it).
##
## Honest scope: the zone-side SAMPLER is not exercised here (a headless
## probe has no game entities) — the probe self-seeds the HMAC presence
## (the proven chat_presence path) pointing at two in-process fake
## /party_status endpoints that serve zone-shaped samples, so NAKAMA's
## pull → gate → merge → frame → push path runs for real over real
## sockets. The zone's own sampler is covered by the Go tests
## (party_status_isolation_test, kill_reward…). Quest progress uses the
## real accept_quest / get_quests / quest_share_* RPCs.

const TOPIC: String = "eldmark"
const CHANNEL_PARTY: int =3 # ChatChannel.Id.PARTY
const RENEW_SECONDS: float =5.0
const PUMP_SECONDS: float =0.05
const OFFER_COOLDOWN_SECONDS: float =3.2
const REALM_VARDHEIM: int =1
const WATCHDOG_SECONDS: float =600.0
const WAIT_DEFAULT: float =8.0

var _failures: PackedStringArray = []
var _cases: Array = []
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
var _done: bool = false
var _client_a: ProbeClient = null
var _client_b: ProbeClient = null
var _status_a: StatusFake = null
var _status_b: StatusFake = null


## One probe participant: a real Nakama session, a real character and a
## real chat socket with its inbox of pushed messages.
class ProbeClient:
	extends RefCounted

	var label: String = ""
	var display_name: String = ""
	var device_id: String = ""
	var zone_id: String = ""
	var node: Node = null
	var client: NakamaClient = null
	var session: NakamaSession = null
	var socket: NakamaSocket = null
	var char_ref: String = ""
	var character_id: String = ""
	var presence_gen: int = 0
	var inbox: Array = []


## A stand-in for one zone's /party_status endpoint (see the honest
## scope note above): same JSON shape the real zone serves, sample list
## updated by the probe as characters move.
class StatusFake:
	extends RefCounted

	var zone_id: String = ""
	var server: TCPServer = null
	var port: int = 0
	var samples: Array = []
	var seq: int = 0
	var pulls: int = 0

	func start() -> String:
		server = TCPServer.new()
		if server.listen(0, "127.0.0.1") != OK:
			return ""
		port = server.get_local_port()
		return "127.0.0.1:%d" % port

	func url() -> String:
		return "127.0.0.1:%d" % port

	func set_sample(ref: String, health_q: int, x: float) -> void:
		seq += 1
		var next: Array = []
		for sample: Dictionary in samples:
			if str(sample.get("CharRef", "")) != ref:
				next.append(sample)
		next.append({"CharRef": ref, "HealthQ": health_q, "Stamina": 200,
				"Status": 0, "X": x, "Y": 0.0, "Z": 0.0, "Seq": seq})
		samples = next

	func clear_sample(ref: String) -> void:
		var next: Array = []
		for sample: Dictionary in samples:
			if str(sample.get("CharRef", "")) != ref:
				next.append(sample)
		samples = next

	## Accepts every pending connection and answers it (the pull cadence
	## is Nakama's; this only ever answers, never initiates).
	func pump() -> void:
		if server == null:
			return
		while server.is_connection_available():
			var peer: StreamPeerTCP = server.take_connection()
			if peer != null:
				_handle(peer)

	func _handle(peer: StreamPeerTCP) -> void:
		peer.set_no_delay(true)
		var buf: PackedByteArray = PackedByteArray()
		var header_end: int = -1
		var need: int = -1
		var deadline: int = Time.get_ticks_msec() +2000
		while Time.get_ticks_msec() < deadline:
			peer.poll()
			var available: int = peer.get_available_bytes()
			if available > 0:
				var got: Array = peer.get_data(available)
				if got[0] == OK:
					buf.append_array(got[1])
			if header_end < 0:
				header_end = _header_end(buf)
				if header_end >= 0:
					need = _content_length(buf, header_end)
			if header_end >= 0 and need >= 0 and buf.size() >= header_end +4 + need:
				break
			if peer.get_status() != StreamPeerTCP.STATUS_CONNECTED:
				break
		pulls += 1
		var body: String = JSON.stringify({"zone_id": zone_id, "gen": 1,
				"ts": int(Time.get_unix_time_from_system()), "samples": samples})
		var head: String = "HTTP/1.1200 OK\r\nContent-Type: application/json\r\n" + \
				"Content-Length: %d\r\nConnection: close\r\n\r\n" % body.to_utf8_buffer().size()
		peer.put_data((head + body).to_utf8_buffer())
		peer.disconnect_from_host()

	func _header_end(buf: PackedByteArray) -> int:
		for i: int in range(buf.size() -3):
			if buf[i] == 13 and buf[i + 1] == 10 and buf[i + 2] == 13 and buf[i + 3] == 10:
				return i
		return -1

	func _content_length(buf: PackedByteArray, header_end: int) -> int:
		var head: String = buf.slice(0, header_end).get_string_from_utf8().to_lower()
		for line: String in head.split("\r\n"):
			if line.begins_with("content-length:"):
				return int(line.substr(15).strip_edges())
		return 0


func _init() -> void:
	call_deferred("_run")
	_watchdog()


func _watchdog() -> void:
	await create_timer(WATCHDOG_SECONDS).timeout
	if _done:
		return
	_failures.append("watchdog: probe timed out after %ds" % int(WATCHDOG_SECONDS))
	_write_report()
	quit(1)


func _run() -> void:
	if not _parse_args():
		_write_report()
		quit(1)
		return
	# two in-process status endpoints, one per zone id
	_status_a = StatusFake.new()
	_status_a.zone_id = _zone_a
	_status_b = StatusFake.new()
	_status_b.zone_id = _zone_b
	var addr_a: String = _status_a.start()
	var addr_b: String = _status_b.start()
	if addr_a.is_empty() or addr_b.is_empty():
		_failures.append("status fake endpoints refused to listen")
		_write_report()
		quit(1)
		return
	_pump_loop()
	_renew_loop()

	# --- real clients: device auth → join_zone → real characters ---
	_client_a = await _open_client("A", _name_a, _device_a, _zone_a)
	_client_b = await _open_client("B", _name_b, _device_b, _zone_b)
	if _client_a == null or _client_b == null:
		_write_report()
		quit(1)
		return
	_status_a.set_sample(_client_a.char_ref, 240, 10.0)
	_status_b.set_sample(_client_b.char_ref, 180, -20.0)
	if not await _seed_presence(_client_a, addr_a):
		_write_report()
		quit(1)
		return
	if not await _seed_presence(_client_b, addr_b):
		_write_report()
		quit(1)
		return
	if not await _open_chat(_client_a) or not await _open_chat(_client_b):
		_write_report()
		quit(1)
		return

	var ok_bind_a: bool = await _bind(_client_a)
	var ok_bind_b: bool = await _bind(_client_b)
	var bind_recips: Array = []
	if ok_bind_a:
		bind_recips.append(_client_a.char_ref)
	if ok_bind_b:
		bind_recips.append(_client_b.char_ref)
	_case("bind_both", ok_bind_a and ok_bind_b, bind_recips,
			[_client_a.char_ref, _client_b.char_ref],
			"chat_bind refused (see errors)")
	if _failures.size() > 0:
		_write_report()
		quit(1)
		return

	# --- invite / accept → both rosters (the real prompt path) ---
	var invite := await _rpc(_client_a, "party_invite", JSON.stringify({
		"actor_ref": _client_a.char_ref, "target_name": _client_b.display_name,
		"request_id": "probe-invite-%s" % _run_id}))
	var invitation: Dictionary = {}
	if bool(invite.get("ok", false)):
		invitation = await _wait_for_msg(_client_b, "party_invitation",10.0)
	var responded: Dictionary = {}
	if not invitation.is_empty():
		responded = await _rpc(_client_b, "party_respond", JSON.stringify({
			"actor_ref": _client_b.char_ref,
			"invite_id": str(invitation.get("invite_id", "")),
			"target_ref": str(invitation.get("from", "")),
			"accept": true, "request_id": "probe-respond-%s" % _run_id}))
	var roster_a: Dictionary = {}
	var roster_b: Dictionary = {}
	if bool(responded.get("ok", false)):
		roster_a = await _wait_roster(_client_a, 2, 10.0)
		roster_b = await _wait_roster(_client_b, 2, 10.0)
	var party_id: String = str(roster_a.get("party_id", ""))
	var invite_ok: bool = not invitation.is_empty() \
			and bool(responded.get("ok", false)) \
			and not roster_a.is_empty() and not roster_b.is_empty()
	_case("invite_and_roster", invite_ok,
			_recips_of([[not roster_a.is_empty(), _client_a.char_ref],
				[not roster_b.is_empty(), _client_b.char_ref]]),
			[_client_a.char_ref, _client_b.char_ref],
			"invite=%s respond=%s rosterA=%d rosterB=%d" % [
				str(invite.get("error", invite)), str(responded.get("error", responded)),
				roster_a.size(), roster_b.size()])
	if party_id.is_empty():
		party_id = str(roster_b.get("party_id", ""))

	# --- cross-zone status frames: A in zone-a, B in zone-b ---
	var status_a: Dictionary = await _wait_status(_client_a,12.0)
	var status_b: Dictionary = await _wait_status(_client_b,12.0)
	var zones_ok: bool = _status_frame_has(status_a, _client_a.char_ref, _zone_a) \
			and _status_frame_has(status_a, _client_b.char_ref, _zone_b) \
			and _status_frame_has(status_b, _client_a.char_ref, _zone_a) \
			and _status_frame_has(status_b, _client_b.char_ref, _zone_b)
	_case("cross_zone_status", zones_ok and not status_a.is_empty() and not status_b.is_empty(),
			_recips_of([[not status_a.is_empty(), _client_a.char_ref],
				[not status_b.is_empty(), _client_b.char_ref]]),
			[_client_a.char_ref, _client_b.char_ref],
			"frames: A=%s B=%s" % [str(status_a.get("type", "none")),
				str(status_b.get("type", "none"))])

	# --- party chat echo ---
	var echo_text: String = "probe echo %s" % _run_id
	var sent := await _rpc(_client_a, "chat_send", JSON.stringify({
		"actor_ref": _client_a.char_ref, "channel": CHANNEL_PARTY,
		"text": echo_text, "request_id": "probe-chat-%s" % _run_id}))
	var echoed: bool = await _wait_text(_client_b, echo_text, 8.0)
	_case("party_chat_echo", bool(sent.get("ok", false)) and echoed,
			_recips_of([[echoed, _client_b.char_ref]]),
			[_client_b.char_ref],
			"send=%s echoed=%s" % [str(sent.get("error", sent)), str(echoed)])

	# --- B reconnects: the snapshot restores the roster ---
	_client_b.socket.close()
	_client_b.socket = null
	var rechat: bool = await _open_chat(_client_b)
	var rebind: bool = rechat and await _bind(_client_b)
	var snap: Dictionary = {}
	if rebind:
		snap = await _rpc(_client_b, "party_snapshot", "{}")
	var snap_ok: bool = false
	if bool(snap.get("ok", false)):
		var data: Variant = snap.get("data", null)
		var snap_members: Variant = data.get("members", []) \
				if data is Dictionary else null
		snap_ok = data is Dictionary \
				and str(data.get("type", "")) == "party_snapshot" \
				and snap_members is Array and (snap_members as Array).size() == 2
	_case("reconnect_restore", rebind and snap_ok,
			_recips_of([[snap_ok, _client_b.char_ref]]),
			[_client_b.char_ref],
			"rebind=%s snapshot=%s" % [str(rebind), str(snap.get("error", snap))])

	# --- B leaves: both views clear ---
	var left := await _rpc(_client_b, "party_leave", JSON.stringify({
		"actor_ref": _client_b.char_ref, "party_id": party_id,
		"request_id": "probe-leave-%s" % _run_id}))
	var cleared_b: bool = await _wait_empty_roster(_client_b, 8.0)
	var cleared_a: bool = await _wait_roster_count(_client_a, 1, 8.0)
	_case("leave_clears_both_views", bool(left.get("ok", false)) and cleared_b and cleared_a,
			_recips_of([[cleared_a, _client_a.char_ref],
				[cleared_b, _client_b.char_ref]]),
			[_client_a.char_ref, _client_b.char_ref],
			"leave=%s clearA=%s clearB=%s" % [str(left.get("error", left)),
				str(cleared_a), str(cleared_b)])

	# --- A holds a quest; a CROSS-zone share must reach nobody ---
	var accepted := await _rpc(_client_a, "accept_quest", JSON.stringify({
		"character_id": _client_a.character_id,
		"quest_id": "ford_captain_felled"}))
	var offer1 := await _rpc(_client_a, "quest_share_offer", JSON.stringify({
		"actor_ref": _client_a.char_ref, "quest_id": ""}))
	var leaked: Dictionary = await _wait_for_msg(_client_b, "quest_share_offer", 1.5)
	_case("cross_zone_share_reaches_nobody",
			bool(accepted.get("ok", false)) and bool(offer1.get("ok", false))
					and leaked.is_empty(),
			_recips_of([[false, _client_b.char_ref]]),
			[],
			"accept=%s offer=%s leaked=%s" % [str(accepted.get("error", accepted)),
				str(offer1.get("error", offer1)), str(leaked.get("offer_id", ""))])

	# --- B returns to A's zone (the §4.2 order) and accepts the share ---
	await create_timer(OFFER_COOLDOWN_SECONDS).timeout # the per-sender cooldown
	if not await _move_zone(_client_b, _zone_a, addr_a):
		_case("share_same_zone_progress", false, [], [_client_b.char_ref],
				"B could not return to " + _zone_a)
		_write_report()
		quit(1)
		return
	_status_a.set_sample(_client_b.char_ref, 200, 12.0)
	_status_b.clear_sample(_client_b.char_ref)
	var offer2 := await _rpc(_client_a, "quest_share_offer", JSON.stringify({
		"actor_ref": _client_a.char_ref, "quest_id": ""}))
	var offer_msg: Dictionary = {}
	if bool(offer2.get("ok", false)):
		offer_msg = await _wait_for_msg(_client_b, "quest_share_offer", 10.0)
	var answered: Dictionary = {}
	if not offer_msg.is_empty():
		answered = await _rpc(_client_b, "quest_share_respond", JSON.stringify({
			"actor_ref": _client_b.char_ref,
			"offer_id": str(offer_msg.get("offer_id", "")), "accept": true}))
	var progress: Dictionary = {}
	if bool(answered.get("ok", false)):
		progress = await _rpc(_client_b, "get_quests", JSON.stringify({
			"character_id": _client_b.character_id}))
	var active: Array = []
	if progress.get("data") is Dictionary:
		active = (progress["data"] as Dictionary).get("active", [])
	var has_quest: bool = false
	for entry: Variant in active:
		if entry is Dictionary and str(entry.get("quest_id", "")) == "ford_captain_felled":
			has_quest = true
	var titled: bool = not str(offer_msg.get("title", "")).is_empty()
	_case("share_same_zone_progress",
			bool(offer2.get("ok", false)) and not offer_msg.is_empty() and titled
					and bool(answered.get("ok", false)) and has_quest,
			_recips_of([[not offer_msg.is_empty(), _client_b.char_ref]]),
			[_client_b.char_ref],
			"offer=%s titled=%s answer=%s progress=%s" % [
				str(offer2.get("error", offer2)), str(titled),
				str(answered.get("error", answered)), str(has_quest)])

	_finish()


# --- plumbing -------------------------------------------------------------------------------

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
	for pair: Array in [[_report_path, "--report"], [_run_id, "--run-id"],
			[_name_a, "--name-a"], [_name_b, "--name-b"],
			[_device_a, "--device-a"], [_device_b, "--device-b"],
			[_zone_a, "--zone-a"], [_zone_b, "--zone-b"], [_key, "--key"]]:
		if str(pair[0]).is_empty():
			_failures.append("missing " + str(pair[1]))
			return false
	return true


func _open_client(label: String, display_name: String, device: String,
		zone: String) -> ProbeClient:
	var c: ProbeClient = ProbeClient.new()
	c.label = label
	c.display_name = display_name
	c.device_id = device
	var parts: PackedStringArray = _host.split(":")
	var nakama_host: String = parts[0]
	var nakama_port: int = int(parts[1]) if parts.size() > 1 else 8450
	c.node = load("res://addons/com.heroiclabs.nakama/Nakama.gd").new()
	root.add_child(c.node)
	c.client = c.node.create_client("defaultkey", nakama_host, nakama_port, "http")
	var session = await c.client.authenticate_device_async(device)
	if session == null or session.is_exception():
		_failures.append("%s device auth: %s" % [label,
				str(session.get_exception()) if session != null else "null"])
		return null
	c.session = session
	# join_zone creates-or-joins the character and hands back the zone
	# ticket (its claims carry the CharRef — the same flow the game runs)
	var resp = await c.client.rpc_async(session, "join_zone", JSON.stringify({
		"character_id": "char-" + display_name,
		"character_name": display_name,
		"realm": REALM_VARDHEIM,
		"zone_id": zone,
	}))
	if resp == null or (resp is NakamaAsyncResult and resp.is_exception()):
		_failures.append("%s join_zone: %s" % [label,
				str(resp.get_exception()) if resp != null else "null"])
		return null
	var inner: Variant = JSON.parse_string(str(resp.payload))
	if typeof(inner) != TYPE_DICTIONARY:
		_failures.append("%s join_zone payload unreadable: %s" % [label, str(resp.payload)])
		return null
	var ticket: String = str((inner as Dictionary).get("ticket", ""))
	var zone_id: String = str((inner as Dictionary).get("zone_id", zone))
	if ticket.is_empty():
		_failures.append("%s join_zone returned no ticket" % label)
		return null
	c.zone_id = zone_id
	c.character_id = "char-" + display_name
	c.char_ref = OnlineMain.char_ref_from_ticket(ticket.to_utf8_buffer())
	if c.char_ref.is_empty():
		_failures.append("%s ticket carries no char_ref" % label)
		return null
	print("[Probe] %s: ref=%s zone=%s" % [label, c.char_ref, zone_id])
	return c


func _open_chat(c: ProbeClient) -> bool:
	c.socket = c.node.create_socket_from(c.client)
	c.socket.received_stream_state.connect(
			func(msg) -> void: _on_stream(msg, c))
	var conn = await c.socket.connect_async(c.session, false, 3)
	if conn == null or (conn is NakamaAsyncResult and conn.is_exception()):
		_failures.append("%s socket connect: %s" % [c.label,
				str(conn.get_exception()) if conn != null else "null"])
		c.socket = null
		return false
	var join = await c.socket.join_chat_async(TOPIC,
			NakamaRTMessage.ChannelJoin.ChannelType.Room, false, false)
	if join == null or (join is NakamaAsyncResult and join.is_exception()):
		_failures.append("%s join_chat: %s" % [c.label,
				str(join.get_exception()) if join != null else "null"])
		c.socket = null
		return false
	return true


func _bind(c: ProbeClient) -> bool:
	var res: Dictionary = await _rpc(c, "chat_bind", JSON.stringify({
		"char_ref": c.char_ref, "zone_id": c.zone_id}))
	if not bool(res.get("ok", false)):
		_failures.append("%s chat_bind: %s" % [c.label, str(res.get("error", res))])
		return false
	return true


func _seed_presence(c: ProbeClient, query_addr: String) -> bool:
	if c.presence_gen == 0:
		c.presence_gen = int(Time.get_ticks_msec())
	var ts: int = int(Time.get_unix_time_from_system())
	var sig_input: String = "chatpresence|%s|%s|%d|%d|1|%s" % [
			c.zone_id, query_addr, ts, c.presence_gen, c.char_ref]
	var sig: String = _hmac_sha256_base64url(_key.to_utf8_buffer(), sig_input)
	var res = await c.socket.rpc_async("chat_presence", JSON.stringify({
		"zone_id": c.zone_id, "query_addr": query_addr,
		"char_refs": [c.char_ref], "ts": ts,
		"gen": c.presence_gen, "seq": 1, "sig": sig}))
	if res == null or (res is NakamaAsyncResult and res.is_exception()):
		_failures.append("%s chat_presence: %s" % [c.label,
				str(res.get_exception()) if res != null else "null"])
		return false
	return true


## B (or anyone) moves to another zone: a fresh join_zone ticket, a
## presence re-seed against the new zone's endpoint and a re-bind — the
## normal zone-switch order the client runs.
func _move_zone(c: ProbeClient, zone: String, query_addr: String) -> bool:
	var resp = await c.client.rpc_async(c.session, "join_zone", JSON.stringify({
		"character_id": c.character_id, "character_name": c.display_name,
		"realm": REALM_VARDHEIM, "zone_id": zone,
	}))
	if resp == null or (resp is NakamaAsyncResult and resp.is_exception()):
		_failures.append("%s join_zone(%s): %s" % [c.label, zone,
				str(resp.get_exception()) if resp != null else "null"])
		return false
	var inner: Variant = JSON.parse_string(str(resp.payload))
	if typeof(inner) != TYPE_DICTIONARY or str((inner as Dictionary).get("ticket", "")).is_empty():
		_failures.append("%s join_zone(%s) incomplete: %s" % [c.label, zone, str(resp.payload)])
		return false
	c.zone_id = str((inner as Dictionary).get("zone_id", zone))
	if not await _seed_presence(c, query_addr):
		return false
	return await _bind(c)


func _rpc(c: ProbeClient, id: String, payload: String) -> Dictionary:
	if c.socket == null:
		return {"ok": false, "code": -1, "error": "no socket"}
	var res = await c.socket.rpc_async(id, payload)
	if res == null:
		return {"ok": false, "code": -1, "error": "no answer"}
	if res is NakamaAsyncResult and res.is_exception():
		var exc = res.get_exception()
		var code: int = -1
		if "status_code" in exc:
			code = int(exc.status_code)
		return {"ok": false, "code": code, "error": str(exc.message)}
	var parsed: Variant = null
	if "payload" in res:
		parsed = JSON.parse_string(str(res.payload))
	return {"ok": true, "code": 0, "data": parsed}


func _on_stream(msg, c: ProbeClient) -> void:
	if msg == null or msg.stream == null:
		return
	if str(msg.stream.label) != TOPIC:
		return
	var parsed: Variant = JSON.parse_string(str(msg.state))
	if typeof(parsed) == TYPE_DICTIONARY:
		c.inbox.append(parsed)


func _finish() -> void:
	_done = true
	var ok: bool = _failures.is_empty()
	for entry: Dictionary in _cases:
		if str(entry.get("result", "")) != "pass":
			ok = false
	_write_report()
	print("[Probe] ok=%s cases=%d failures=%d" % [str(ok), _cases.size(), _failures.size()])
	quit(0 if ok else 1)


func _write_report() -> void:
	var ok: bool = _failures.is_empty()
	for entry: Dictionary in _cases:
		if str(entry.get("result", "")) != "pass":
			ok = false
	var out: Dictionary = {"run_id": _run_id, "ok": ok,
			"cases": _cases, "errors": _failures}
	if _report_path.is_empty():
		return
	var file: FileAccess = FileAccess.open(_report_path, FileAccess.WRITE)
	if file == null:
		print("[Probe] cannot write report at %s" % _report_path)
		return
	file.store_string(JSON.stringify(out, "  "))
	file.close()


func _case(name: String, ok: bool, recipients: Array, expect: Array,
		detail: String) -> void:
	_cases.append({"name": name, "result": "pass" if ok else "fail",
			"recipients": recipients, "expect_recipients": expect})
	if ok:
		print("[Probe] PASS %s" % name)
	else:
		print("[Probe] FAIL %s: %s" % [name, detail])
		_failures.append("%s: %s" % [name, detail])


# --- waits ------------------------------------------------------------------------------------

func _wait_for_msg(c: ProbeClient, type: String, timeout_s: float) -> Dictionary:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s *1000)
	while Time.get_ticks_msec() < deadline:
		for entry: Dictionary in c.inbox:
			if str(entry.get("type", "")) == type:
				return entry
		await create_timer(PUMP_SECONDS).timeout
	for entry: Dictionary in c.inbox:
		if str(entry.get("type", "")) == type:
			return entry
	return {}


func _wait_roster(c: ProbeClient, members: int, timeout_s: float) -> Dictionary:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s *1000)
	while Time.get_ticks_msec() < deadline:
		var found: Dictionary = _latest_roster(c, members)
		if not found.is_empty():
			return found
		await create_timer(PUMP_SECONDS).timeout
	return _latest_roster(c, members)


func _latest_roster(c: ProbeClient, members: int) -> Dictionary:
	var best: Dictionary = {}
	for entry: Dictionary in c.inbox:
		if str(entry.get("type", "")) != "party_roster":
			continue
		var list: Variant = entry.get("members", [])
		var size: int = (list as Array).size() if list is Array else -1
		if size == members:
			best = entry
	return best


func _wait_empty_roster(c: ProbeClient, timeout_s: float) -> bool:
	var found: Dictionary = await _wait_roster(c, 0, timeout_s)
	return not found.is_empty()


func _wait_roster_count(c: ProbeClient, members: int, timeout_s: float) -> bool:
	var found: Dictionary = await _wait_roster(c, members, timeout_s)
	return not found.is_empty()


func _wait_status(c: ProbeClient, timeout_s: float) -> Dictionary:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s *1000)
	while Time.get_ticks_msec() < deadline:
		for entry: Dictionary in c.inbox:
			if str(entry.get("type", "")) == "party_status":
				return entry
		await create_timer(PUMP_SECONDS).timeout
	return {}


func _status_frame_has(frame: Dictionary, ref: String, zone: String) -> bool:
	for entry: Variant in frame.get("members", []):
		if entry is Dictionary and str(entry.get("ref", "")) == ref \
				and str(entry.get("zone", "")) == zone:
			return true
	return false


func _wait_text(c: ProbeClient, text: String, timeout_s: float) -> bool:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s *1000)
	while Time.get_ticks_msec() < deadline:
		for entry: Dictionary in c.inbox:
			if JSON.stringify(entry).contains(text):
				return true
		await create_timer(PUMP_SECONDS).timeout
	return false


## [[condition, ref], …] → the refs whose condition held (who actually
## received), as the report's recipients list.
func _recips_of(pairs: Array) -> Array:
	var out: Array = []
	for pair: Variant in pairs:
		if pair is Array and pair.size() == 2 and bool(pair[0]):
			out.append(str(pair[1]))
	return out


# --- background loops --------------------------------------------------------------------------

func _pump_loop() -> void:
	while not _done:
		if _status_a != null:
			_status_a.pump()
		if _status_b != null:
			_status_b.pump()
		await create_timer(PUMP_SECONDS).timeout


func _renew_loop() -> void:
	while not _done:
		await create_timer(RENEW_SECONDS).timeout
		if _done:
			return
		# presence TTL is15 s: renew both records for the whole run
		if _client_a != null and _client_a.socket != null \
				and not _client_a.char_ref.is_empty() and _status_a != null:
			await _seed_presence_quiet(_client_a, _status_a.url())
		if _client_b != null and _client_b.socket != null \
				and not _client_b.char_ref.is_empty():
			var target: StatusFake = _status_a
			if _client_b.zone_id == _zone_b:
				target = _status_b
			if target != null:
				await _seed_presence_quiet(_client_b, target.url())


func _seed_presence_quiet(c: ProbeClient, query_addr: String) -> void:
	var ts: int = int(Time.get_unix_time_from_system())
	var sig_input: String = "chatpresence|%s|%s|%d|%d|1|%s" % [
			c.zone_id, query_addr, ts, c.presence_gen, c.char_ref]
	var sig: String = _hmac_sha256_base64url(_key.to_utf8_buffer(), sig_input)
	await c.socket.rpc_async("chat_presence", JSON.stringify({
		"zone_id": c.zone_id, "query_addr": query_addr,
		"char_refs": [c.char_ref], "ts": ts,
		"gen": c.presence_gen, "seq": 1, "sig": sig}))


## HMAC-SHA256, base64url (RawURLEncoding) — the SAME construction the
## Go side uses (hmacBase64), copied from tools/rate_burst_probe.gd.
func _hmac_sha256_base64url(key: PackedByteArray, message: String) -> String:
	var block: int = 64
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
		opad[i] = opad[i] ^ 0x5c
		ipad[i] = ipad[i] ^ 0x36
	var inner := HashingContext.new()
	inner.start(HashingContext.HASH_SHA256)
	inner.update(ipad)
	inner.update(message.to_utf8_buffer())
	var inner_hash: PackedByteArray = inner.finish()
	var outer := HashingContext.new()
	outer.start(HashingContext.HASH_SHA256)
	outer.update(opad)
	outer.update(inner_hash)
	return Marshalls.b64_encode(outer.finish()) \
			.replace("+", "-").replace("/", "_").replace("=", "")
