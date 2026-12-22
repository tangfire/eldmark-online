class_name GoZoneTransport
extends NetTransport
## Client transport for the Eldmark Online Go Dedicated Zone.
##
## Speaks the Go Zone DRAFT v1 protocol ([GoProtocol]) over a plain UDP socket
## and translates both directions so [NetClient], prediction, interpolation and
## the event/UI pipeline keep working unchanged:
## [br]- client -> zone: HELLO -> CLIENT_AUTH, INPUT_BATCH -> INPUT_BATCH (the
##   12 B PlayerInput record is byte-identical on both protocols), CLIENT_READY /
##   CLIENT_LEAVE -> READY / LEAVE; anything else (chat, party, respawn request,
##   debug...) is counted and dropped: the Go Zone does not implement it.
## [br]- zone -> client: WELCOME/REJECT/SNAPSHOT/EVENT are re-encoded as the
##   original NetMessages formats; events are acknowledged automatically (the
##   original protocol rides ENet's reliable channel).
## [br]
## Rules from [NetTransport] are honoured: signals are only emitted inside
## [method poll], nothing is sent before [signal peer_connected], and the owner
## calls poll at the tick head and flush at the tick tail.

# Client-side session states.
enum St { IDLE, CONNECTING, AUTH_SENT, CONNECTED, LEAVING, CLOSED }

const SERVER_PEER: int = 1
## Ticks without a WELCOME after our AUTH before giving up (10 s, like ENet auth).
const AUTH_TIMEOUT_TICKS: int = 600
## Ticks between AUTH retransmissions while no WELCOME has arrived (2 s: the
## zone resends the WELCOME for a duplicate AUTH, so a lost packet recovers
## without consuming the ticket again; the cadence stays under the zone's
## per-address auth rate limit).
const AUTH_RETRANSMIT_TICKS: int = 120
## Ticks between transport-level PINGs (1 s).
const PING_INTERVAL_TICKS: int = 60
## Ticks between disconnect_after_flush() and the local peer_disconnected
## (the Go Zone drops the session on LEAVE and sends no further packet).
const LEAVE_CLOSE_TICKS: int = 30
## Snapshot cadence of the Go Zone (must match zone.SnapshotIntervalTicks).
const SNAPSHOT_INTERVAL: int = 2

var _socket: PacketPeerUDP = null
var _state: int = St.IDLE
var _address: String = ""
var _port: int = 0
var _session_id: int = 0
var _seq: int = 0
var _last_server_seq: int = 0
var _ticket: PackedByteArray = PackedByteArray()
var _display_name: String = ""
var _auth_packet: PackedByteArray = PackedByteArray()
var _last_auth_tick: int = -999999
var _auth_emitted: bool = false
var _connected_pending: bool = false
var _auth_done: bool = false
var _auth_deadline_us: int = 0
var _leave_close_at: int = -1
# _now_tick, _app_in and _app_out are inherited from NetTransport.
var _last_ping_tick: int = -999999
var _rtt_ms: float = 0.0
## M6-1C §3 — the three guarantees of the reliable event lane, separated:
## [br]- per-event ACK: every ARRIVAL (first copy and retransmit) confirms
##   its own seq; delivery is exactly-once per seq regardless of arrival
##   order (lost acks recover via retransmit + re-ack);
## [br]- dedup: an arrival whose seq is already at or behind the playout
##   cursor, or already buffered, is re-acked and not delivered twice;
## [br]- business ORDER: the original stack consumed ENet's reliable
##   ORDERED events, so spawn/hit/despawn are applied in SERVER SEQ ORDER
##   via this playout buffer — UDP reorders arrivals, the buffer reorders
##   them back. A seq the server dropped after its retransmission bound
##   never arrives: once the head has waited [member event_skip_wait_us]
##   (above that bound) the gap is skipped and counted in
##   [member event_apply_gaps], so one lost event cannot stall the lane.
var _next_event_seq: int = 1
var _event_buffer: Dictionary = {} # seq(int) -> decoded event dict
var _event_head_wait_us: int = 0
## Client-side skip rule: > the server's EventMaxSends*EventRetransmitTicks
## (~3 s), so a seq skipped here has already been given up on.
var event_skip_wait_us: int =3500000
## Seqs skipped because the server dropped them (diagnostic).
var event_apply_gaps: int =0
## Hard bound on the buffer (stats/liveness safety; the skip rule keeps it
## far below this under the server's own event rate).
const EVENT_BUFFER_CAP: int =512
## Reassembles sharded snapshot frames (v2 MSG_SNAPSHOT_PART).
var _snapshot_asm := GoSnapshotAssembler.new()
var _own_net_id: int = 0
var _dummy_net_id: int = 0
## Max health per remote net id, learned from the SPAWN event (v3 carries
## max_health): the snapshot record only has the raw health, so quantizing
## with an assumed 100 made the 300/500 HP NPCs' health bars stay full until
## their last 100 points (M6-3C §F).
var _max_health_by_net: Dictionary = {}
# M6-4 §F: the Go zone announces projectiles with the existing SPAWN event
# (name "arrow") and DESPAWN reasons 4/5. They are transient (not player
# bodies): tracked here so they are not mistaken for ghost players; HIT
# events still reach feedback/VFX with the real bow attack id.
var _projectile_ids: Dictionary = {}
## NPC display name -> weapon (the Go wire carries no weapon id; the client
## already owns the npc_* weapon and clip resources, so the transport tells
## the remote view which weapon the body holds through a LOADOUT event).
const NPC_WEAPONS: Dictionary = {
	"Hollow Guard": &"npc_hollow",
	"Bandit Swordsman": &"npc_guard",
	"Garrison Guard": &"npc_guard",
	"Ford Captain": &"npc_captain",
	"Garrison Captain": &"npc_captain",
}
## Go zone CombatCatalog attack ids (alphabetical order of the attack names)
## -> client CombatCatalog attack id, for HIT events (own and remote).
const ZONE_ATTACK_NAMES: Dictionary = {
	1: &"bow_drawn",
	2: &"bow_quick",
	3: &"npc_captain_crush",
	4: &"npc_captain_sweep",
	5: &"npc_guard_bash",
	6: &"npc_guard_slash",
	7: &"npc_guardian_halberd",
	8: &"npc_guardian_thrust",
	9: &"npc_hollow_slam",
	10: &"npc_hollow_swipe",
	11: &"sword_heavy",
	12: &"sword_light_1",
	13: &"sword_light_2",
	14: &"sword_light_3",
}
var _own_attack_catalog_id: int = 0
var _malformed: int = 0
var _dropped_out: int = 0
var _dropped_in: int = 0
var _loss_window: Array = [] # [{missed: float, total: float}] ring of snapshot gaps
var _warned_drop: Dictionary = {}
# M5 fortress bridge: the frozen Go wire has no OBJECT_STATE/STRUCTURE/WAR
# messages, so this transport rebuilds them from the fort's snapshot record
# and the "struct:" SPAWN / packed-DESPAWN carriers (architecture/
# FORTRESS_MIGRATION.md section 2) and feeds the original client pipeline.
var _fort_net_id: int = 0
var _fort_gate_max: int = 0
var _fort_state: FortressState = null
var _fort_def: FortressDefinition = null
var _fort_under_attack_shown: bool = false
var _fort_last_sent: Dictionary = {} # FortressFields id -> value sent last


func _enter_tree() -> void:
	# No SceneMultiplayer: this transport is a plain UDP client. Keep the tree
	# from polling a multiplayer instance that does not exist.
	var tree: SceneTree = get_tree()
	if tree != null:
		tree.multiplayer_poll = false


func _exit_tree() -> void:
	close()


# --- Connection lifecycle ----------------------------------------------------------------

## Starts connecting to the Go Zone at address:port. The handshake begins on
## the first [method poll] through [signal peer_authenticating].
func connect_to(address: String, port: int, _connect_timeout_ms: int = 3000,
		_dtls_name: String = "", _dtls: TLSOptions = null) -> Error:
	if _socket != null:
		return ERR_ALREADY_IN_USE
	_address = address
	_port = port
	_socket = PacketPeerUDP.new()
	var err: Error = _socket.connect_to_host(address, port)
	if err != OK:
		_socket = null
		return err
	_reset_session()
	_state = St.CONNECTING
	return OK


## Captures the ticket from NetClient's HELLO and sends CLIENT_AUTH.
func send_auth(_peer_id: int, bytes: PackedByteArray) -> Error:
	if _socket == null or (_state != St.CONNECTING and _state != St.AUTH_SENT) \
			or _auth_done:
		return ERR_UNAVAILABLE
	var hello: NetMessages.Hello = NetMessages.Hello.decode(bytes)
	if hello == null:
		return ERR_INVALID_PARAMETER
	_ticket = hello.ticket
	_display_name = hello.display_name
	var out: PackedByteArray = GoProtocol.encode_auth(_ticket, Time.get_ticks_usec())
	_auth_packet = out.duplicate()
	_last_auth_tick = _now_tick
	_send_our(out, true)
	_state = St.AUTH_SENT
	_auth_deadline_us = Time.get_ticks_usec() + AUTH_TIMEOUT_TICKS * 16666
	return OK


## Accepts the zone's WELCOME; [signal peer_connected] follows on the next poll.
func complete_auth(_peer_id: int) -> Error:
	if _socket == null or _state != St.AUTH_SENT or _auth_done:
		return ERR_UNAVAILABLE
	_auth_done = true
	_connected_pending = true
	return OK


## Sends an application message (translated to the Go Zone protocol).
func send(_peer_id: int, _channel: int, bytes: PackedByteArray) -> Error:
	if _socket == null or _state != St.CONNECTED or bytes.is_empty():
		return ERR_UNAVAILABLE
	match bytes[0]:
		NetProtocol.MSG_INPUT_BATCH:
			var batch: NetMessages.InputBatch = NetMessages.InputBatch.decode(bytes)
			if batch == null:
				return ERR_INVALID_PARAMETER
			_send_input_batch(batch)
			return OK
		NetProtocol.MSG_CLIENT_READY:
			_send_our(GoProtocol.encode_empty(GoProtocol.MSG_READY), false)
			return OK
		NetProtocol.MSG_CLIENT_LEAVE:
			_send_our(GoProtocol.encode_empty(GoProtocol.MSG_LEAVE), false)
			return OK
		_:
			# Unsupported in the Go Zone slice (chat, party, respawn request,
			# loadout, debug...): counted, not delivered, but reported as sent so
			# the callers above do not tear the session down.
			_dropped_out += 1
			if not _warned_drop.has(bytes[0]):
				_warned_drop[bytes[0]] = true
				push_warning("[GoZone] mensaje C->S no soportado en la rodaja: 0x%02X" % bytes[0])
			return OK


## The zone cuts the session on LEAVE and sends nothing back: close locally a
## few ticks after the flush, which delivers [signal peer_disconnected].
func disconnect_after_flush(_peer_id: int) -> void:
	if _state == St.CONNECTED:
		_state = St.LEAVING
		_leave_close_at = _now_tick + LEAVE_CLOSE_TICKS


## Receives datagrams, emits signals and drives pings/timeouts. Tick head.
func poll(now_tick: int) -> void:
	_now_tick = now_tick
	if _socket == null or _state == St.CLOSED:
		return
	if _connected_pending and _state == St.AUTH_SENT:
		_connected_pending = false
		_state = St.CONNECTED
		peer_connected.emit(SERVER_PEER)
	if _state == St.CONNECTING and not _auth_emitted:
		_auth_emitted = true
		peer_authenticating.emit(SERVER_PEER)
	_read_packets()
	if _state == St.AUTH_SENT and not _auth_packet.is_empty() \
			and now_tick - _last_auth_tick >= AUTH_RETRANSMIT_TICKS:
		_last_auth_tick = now_tick
		_send_our(_auth_packet, true)
	if _state == St.AUTH_SENT and Time.get_ticks_usec() > _auth_deadline_us:
		close()
		connection_failed.emit()
		return
	if _state == St.CONNECTED and now_tick - _last_ping_tick >= PING_INTERVAL_TICKS:
		_last_ping_tick = now_tick
		_send_our(GoProtocol.encode_ping(Time.get_ticks_usec()), false)
	if _leave_close_at >= 0 and now_tick >= _leave_close_at:
		_leave_close_at = -1
		_socket.close()
		_socket = null
		_state = St.CLOSED
		peer_disconnected.emit(SERVER_PEER)


## Nothing is buffered: UDP packets go out immediately. Tick tail.
func flush() -> void:
	pass


## Closes the socket without emitting signals (contract of NetTransport.close).
func close() -> void:
	if _socket != null:
		_socket.close()
		_socket = null
	_reset_session()
	_state = St.CLOSED


# --- Statistics --------------------------------------------------------------------------

func get_rtt_ms(_peer_id: int) -> float:
	return _rtt_ms


## Loss estimate from snapshot gaps (the Go Zone has no ENet statistics):
## the fraction of expected snapshots that never arrived over a sliding window.
func get_packet_loss(_peer_id: int) -> float:
	var missed: float = 0.0
	var total: float = 0.0
	for sample: Dictionary in _loss_window:
		missed += sample["missed"]
		total += sample["total"]
	if total <= 0.0:
		return 0.0
	return clampf(missed / total, 0.0, 1.0)


func get_remote_address(_peer_id: int) -> String:
	return _address


func get_byte_counters() -> Dictionary:
	return {"app_in": _app_in, "app_out": _app_out,
		"wire_in": _app_in, "wire_out": _app_out}


func get_sim_round_trip_ticks() -> int:
	return 0


## Client only: the Go Zone is not a host.
func host(_port: int, _max_peers: int, _dtls: TLSOptions = null) -> Error:
	return ERR_UNCONFIGURED


## Client-side NetSim is not supported by this transport (impairment for the
## migration tests is injected server-side, see go-zone-server -impair-*).
func set_net_sim_spec(spec: String) -> void:
	if spec != "":
		push_warning("[GoZone] --net-sim no soportado en GoZoneTransport; use los flags de impairment del Go Zone")


# --- Internals ---------------------------------------------------------------------------

func _reset_session() -> void:
	_session_id = 0
	_seq = 0
	_last_server_seq = 0
	_auth_emitted = false
	_connected_pending = false
	_auth_done = false
	_auth_packet = PackedByteArray()
	_last_auth_tick = -999999
	_leave_close_at = -1
	_last_ping_tick = -999999
	# M6-1C §2: a session switch starts a fresh frame/gap window — the old
	# session's last tick must not seed the new stream's loss statistics,
	# and the playout buffer holds the old session's undelivered events.
	_last_snapshot_tick = 0
	_next_event_seq = 1
	_event_buffer.clear()
	_event_head_wait_us = 0
	_snapshot_asm.reset()
	_own_net_id = 0
	_own_attack_catalog_id = 0
	_rtt_ms = 0.0
	_loss_window.clear()


func _send_our(out: PackedByteArray, is_auth: bool) -> void:
	if _socket == null:
		return
	if not is_auth:
		_seq += 1
		GoProtocol.stamp_header(out, _session_id, _seq, _last_server_seq)
	var err: Error = _socket.put_packet(out)
	if err == OK:
		_app_out += out.size()
	else:
		_dropped_out += 1


func _send_input_batch(batch: NetMessages.InputBatch) -> void:
	var out: PackedByteArray = PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_INPUT_BATCH, 0, 0, 0)
	GoProtocol._app_u32(out, batch.ack_snapshot_tick)
	var view_offset: int = 0
	if not batch.view_offsets_q.is_empty():
		view_offset = batch.view_offsets_q[batch.view_offsets_q.size() - 1]
	GoProtocol._app_s16(out, clampi(view_offset, -32768, 32767))
	GoProtocol._app_u8(out, batch.inputs.size())
	for input: PlayerInput in batch.inputs:
		# PlayerInput.encode() is byte-identical to the Go zone's 12 B record.
		out.append_array(input.encode())
	_send_our(out, false)


func _send_event_ack(seq: int) -> void:
	_send_our(GoProtocol.encode_event_ack(seq), false)


func _read_packets() -> void:
	while _socket != null and _socket.get_available_packet_count() > 0:
		var packet: PackedByteArray = _socket.get_packet()
		_app_in += packet.size()
		_handle_datagram(packet)


## The real receive entry: header decode plus type dispatch. _read_packets
## pulls datagrams off the socket and lands here, and the M6-1C §2 tests
## inject ENCODED bytes here so the full decode path runs — calling the
## snapshot/event handlers directly would bypass exactly the dispatch and
## assembly under test.
func _handle_datagram(packet: PackedByteArray) -> void:
	var header: Dictionary = GoProtocol.read_header(packet)
	if header.is_empty():
		_malformed += 1
		return
	if _state == St.AUTH_SENT:
		_last_server_seq = maxi(_last_server_seq, header["sequence"])
	match header["type"]:
		GoProtocol.MSG_WELCOME:
			_on_welcome(packet)
		GoProtocol.MSG_REJECT:
			_on_reject(packet)
		GoProtocol.MSG_SNAPSHOT:
			_on_snapshot(packet)
		GoProtocol.MSG_SNAPSHOT_PART:
			_on_snapshot_part(packet)
		GoProtocol.MSG_EVENT:
			_on_event(packet)
		GoProtocol.MSG_PONG:
			_on_pong(packet)
		_:
			_dropped_in += 1


func _on_welcome(packet: PackedByteArray) -> void:
	if _state != St.AUTH_SENT:
		return
	var w: Dictionary = GoProtocol.decode_welcome(packet)
	if w.is_empty():
		_malformed += 1
		return
	_session_id = packet.decode_u64(6)
	_last_server_seq = packet.decode_u32(14)
	# Re-encode as the original WELCOME so NetClient validates it unchanged.
	var welcome := NetMessages.Welcome.new()
	welcome.protocol_version = NetProtocol.PROTOCOL_VERSION
	welcome.server_tick = w["server_tick"]
	welcome.tick_rate = Engine.physics_ticks_per_second
	welcome.snapshot_interval = SNAPSHOT_INTERVAL
	welcome.max_input_batch = NetProtocol.MAX_INPUTS_PER_BATCH
	welcome.max_rewind_ticks = NetProtocol.MAX_REWIND_TICKS
	welcome.realm = NetProtocol.Realm.NONE
	welcome.channel = 0
	welcome.zone_id = w["zone_id"]
	auth_received.emit(SERVER_PEER, welcome.encode())


func _on_reject(packet: PackedByteArray) -> void:
	if _state != St.AUTH_SENT:
		return
	var r: Dictionary = GoProtocol.decode_reject(packet)
	if r.is_empty():
		_malformed += 1
		return
	var reject := NetMessages.Reject.new()
	reject.result = _map_reject_code(r["code"])
	reject.text = r["reason"]
	auth_received.emit(SERVER_PEER, reject.encode())


func _map_reject_code(code: int) -> int:
	match code:
		GoProtocol.REJECT_BAD_TICKET, GoProtocol.REJECT_EXPIRED, GoProtocol.REJECT_REPLAY:
			return NetProtocol.Result.TICKET
		GoProtocol.REJECT_WRONG_ZONE:
			return NetProtocol.Result.REALM
		GoProtocol.REJECT_VERSION:
			return NetProtocol.Result.VERSION
		GoProtocol.REJECT_DUPLICATE:
			return NetProtocol.Result.BUSY
		GoProtocol.REJECT_FULL:
			return NetProtocol.Result.FULL
		GoProtocol.REJECT_RATE_LIMIT:
			return NetProtocol.Result.TOO_MANY_CONNECTIONS
		GoProtocol.REJECT_REALM:
			return NetProtocol.Result.REALM
		_:
			return NetProtocol.Result.MALFORMED


## FortressDefinition of the served fort: the client's own .tres (the
## original resolves the scene node by the same id); the served gate health
## comes from the SPAWN's MaxHealth, not from this table.
func _fort_load_definition(id: String) -> FortressDefinition:
	# The .tres file name need not match the definition id (vado_gris.tres
	# carries id "vado_gris_fort"): scan the folder for the matching id.
	var dir := DirAccess.open("res://data/fortresses")
	if dir != null:
		dir.list_dir_begin()
		var file_name := dir.get_next()
		while file_name != "":
			if file_name.ends_with(".tres"):
				var res: Resource = load("res://data/fortresses/%s" % file_name)
				if res is FortressDefinition and String(res.id) == id:
					return res
			file_name = dir.get_next()
	return FortressDefinition.new()


## STRUCTURE SPAWN ("struct:" prefix): remember the fort and hand the
## original message to the client pipeline (FortressView binds the scene
## node by definition id).
func _emit_structure_spawn(d: Dictionary, definition_id: String) -> void:
	_fort_net_id = int(d["target"])
	_fort_def = _fort_load_definition(definition_id)
	_fort_state = FortressState.initial(_fort_def, int(d["tick"]))
	_fort_gate_max = int(d.get("max_health", _fort_def.gate_health))
	# The served gate health is authoritative (tests shorten it).
	_fort_state.gate_max = _fort_gate_max
	_fort_state.gate_health = _fort_gate_max
	_fort_last_sent = {}
	_fort_under_attack_shown = false
	var spawn: NetMessages.EntitySpawn = NetMessages.EntitySpawn.for_fortress(
			_fort_net_id, int(d["tick"]), definition_id, _fort_state)
	var bytes: PackedByteArray = spawn.encode()
	if bytes.is_empty():
		return
	packet_received.emit(SERVER_PEER, bytes)


## Rebuilds the fortress state from one snapshot record and emits the
## changed FortressFields as an OBJECT_STATE. The capture anchors
## (start tick, progress, rate) are reconstructed from the integer progress
## percent by finite differences: the ratio the interface renders matches
## the server regardless of the local definition's capture length.
func _update_fort_from_record(entity: Dictionary, tick: int) -> void:
	if _fort_state == null:
		return
	var st: FortressState = _fort_state
	var flags: int = int(entity["flags"])
	var health: int = int(entity["health"])
	var pct: int = int(entity["action"])
	var capture_realm: int = int(entity["yaw"])
	var new_phase: int = (flags >> 2) & 3
	var progress_abs: int = pct * st.progress_max / 100

	if new_phase != st.phase:
		st.phase = new_phase
		st.phase_tick = tick
	if new_phase != FortressState.Phase.CAPTURING:
		st.capture_realm = 0
		st.capture_rate = 0
		st.capture_progress_at_start = 0
		st.capture_start_tick = tick
		st.contested = false
	else:
		st.capture_realm = capture_realm
		# Finite-difference the rate from the anchor; re-anchor when the
		# piecewise-linear server rate changed.
		if tick > st.capture_start_tick:
			var est: int = (progress_abs - st.capture_progress_at_start) \
					/ int(tick - st.capture_start_tick)
			if est != st.capture_rate:
				st.capture_start_tick = tick
				st.capture_progress_at_start = progress_abs
				st.capture_rate = est
		else:
			st.capture_start_tick = tick
			st.capture_progress_at_start = progress_abs
			st.capture_rate = 0
	st.owner = flags & 3
	st.contested = ((flags >> 4) & 1) != 0
	st.captain_alive = ((flags >> 7) & 1) != 0
	st.gate_health = health
	var under_attack: bool = ((flags >> 5) & 1) != 0
	if under_attack:
		st.under_attack_until_tick = tick + int(_fort_def.under_attack_ticks())
	else:
		st.under_attack_until_tick = tick

	var state := NetMessages.ObjectState.new()
	state.net_id = _fort_net_id
	state.tick = tick
	_add_fort_field(state, FortressFields.OWNER, st.owner)
	_add_fort_field(state, FortressFields.PHASE, st.phase)
	_add_fort_field(state, FortressFields.PHASE_TICK, st.phase_tick)
	_add_fort_field(state, FortressFields.CAPTAIN_ALIVE, 1 if st.captain_alive else 0)
	_add_fort_field(state, FortressFields.GATE_HEALTH, st.gate_health)
	_add_fort_field(state, FortressFields.GATE_MAX, st.gate_max)
	_add_fort_field(state, FortressFields.CAPTURE_REALM, st.capture_realm)
	_add_fort_field(state, FortressFields.CAPTURE_START_TICK, st.capture_start_tick)
	_add_fort_field(state, FortressFields.CAPTURE_RATE, st.capture_rate)
	_add_fort_field(state, FortressFields.CAPTURE_PROGRESS_AT_START,
			st.capture_progress_at_start)
	_add_fort_field(state, FortressFields.CONTESTED, 1 if st.contested else 0)
	var ua_changed: bool = under_attack != _fort_under_attack_shown
	if ua_changed:
		_fort_under_attack_shown = under_attack
		_add_fort_field(state, FortressFields.UNDER_ATTACK_UNTIL_TICK,
				st.under_attack_until_tick, true)
	if state.fields.is_empty():
		return
	var bytes: PackedByteArray = state.encode()
	if bytes.is_empty():
		return
	packet_received.emit(SERVER_PEER, bytes)


## Queues the field when its value differs from the last one sent.
func _add_fort_field(state: NetMessages.ObjectState, field_id: int, value: int,
		force: bool = false) -> void:
	if not force and _fort_last_sent.has(field_id) and int(_fort_last_sent[field_id]) == value:
		return
	_fort_last_sent[field_id] = value
	state.add_field(field_id, FortressFields.value_type(field_id), value)


func _on_snapshot(packet: PackedByteArray) -> void:
	if _state != St.CONNECTED and _state != St.LEAVING:
		return
	var d: Dictionary = GoProtocol.decode_snapshot(packet)
	if d.is_empty():
		_malformed += 1
		return
	# M6-1C §2: whole snapshots go through the SAME assembler as sharded
	# parts — only a non-empty complete frame may update the gap window,
	# the input ack and the entity list. A stale single behind a newer
	# assembled frame is dropped here (push_single), not applied.
	var frame: Dictionary = _snapshot_asm.push_single(d)
	if frame.is_empty():
		return
	_apply_snapshot(frame)


## One datagram of a sharded frame: feed the assembler and apply the frame
## only once every part arrived (never a partial entity set).
func _on_snapshot_part(packet: PackedByteArray) -> void:
	if _state != St.CONNECTED and _state != St.LEAVING:
		return
	var p: Dictionary = GoProtocol.decode_snapshot_part(packet)
	if p.is_empty():
		_malformed += 1
		return
	var frame: Dictionary = _snapshot_asm.push_part(p)
	if frame.is_empty():
		return
	_apply_snapshot(frame)


## Applies an assembled (or single) snapshot dictionary: translates the Go
## wire block into the original NetMessages.Snapshot the rest of the client
## already consumes.
func _apply_snapshot(d: Dictionary) -> void:
	_note_snapshot_gap(d["server_tick"])
	var snap := NetMessages.Snapshot.new()
	snap.server_tick = d["server_tick"]
	snap.input_ack_tick = d["input_ack_tick"]
	snap.input_margin = d["input_margin"]
	snap.substitutions = d["substitutions"]
	snap.own_teleport = 0
	var own: Dictionary = d["own"]
	snap.own_state = _build_own_state(own)
	snap.health = own["health"]
	snap.max_health = own["max_health"]
	snap.status = 0
	if (own["flags"] & GoProtocol.STATE_DEAD) != 0:
		snap.status |= NetMessages.STATUS_DEAD
	snap.respawn_tick = own["respawn_tick"]
	_track_own_attack(own)
	for entity: Dictionary in d["entities"]:
		if _fort_net_id != 0 and int(entity["net_id"]) == _fort_net_id:
			# The original snapshots carry no STRUCTURE records: the state
			# travels as OBJECT_STATE (reconstructed above).
			_update_fort_from_record(entity, int(d["server_tick"]))
			continue
		var record := EntityRecord.new()
		record.net_id = entity["net_id"]
		record.kind = NetProtocol.EntityKind.PLAYER
		record.position = Vector3(entity["x"], entity["y"], entity["z"])
		record.yaw = NetMath.dequantize_yaw16(entity["yaw"])
		record.velocity = Vector3.ZERO # not replicated by the Go zone slice
		# The zone record flags carry the Go semantics (bit0 dead, bit1
		# player, bit2 grounded — Eldmark's schema on the shared flags byte,
		# M6-1C §2). Translate to the client wire: bit0 = FLAG_GROUNDED,
		# bits1-2 = teleport counter (the zone slice never teleports, so0).
		# Before this the client hardcoded FLAG_GROUNDED because the Go bit0
		# meant DEAD — remote bodies never played the falling animation but
		# also never showed a real jump/landing (grounded was a constant).
		if int(entity["flags"]) & GoProtocol.ENT_FLAG_GROUNDED != 0:
			record.flags = EntityRecord.FLAG_GROUNDED
		else:
			record.flags = 0
		record.action = entity["action"]
		# Max health from the entity's SPAWN when known (NPCs 300/500 HP),
		# else the slice defaults: training dummy 300, players 100.
		var max_health: int = int(_max_health_by_net.get(int(entity["net_id"]), 0))
		if max_health <= 0:
			max_health = 300 if entity["net_id"] == _dummy_net_id else 100
		record.health_q = EntityRecord.quantize_health(entity["health"], max_health)
		snap.records.append(record)
	packet_received.emit(SERVER_PEER, snap.encode())


## PlayerState for the own block: movement from the zone, combat phase from the
## zone (action/action tick/combo), input-history fields left at 0 for
## [ClientPrediction.preserve_input_history] to refill from the ring.
func _build_own_state(own: Dictionary) -> PlayerState:
	var state := PlayerState.new()
	state.position = Vector3(own["x"], own["y"], own["z"])
	state.velocity = Vector3(own["vx"], own["vy"], own["vz"])
	state.yaw = NetMath.dequantize_yaw16(own["yaw"])
	state.grounded = (own["flags"] & GoProtocol.STATE_GROUNDED) != 0
	state.coyote_ticks = own["coyote"]
	state.jump_buffer_ticks = own["jump_buffer"]
	state.prev_buttons = 0
	state.last_input_tick = 0
	state.combat = CombatState.initial(CombatCatalog.rules(),
			CombatCatalog.default_weapon_id())
	if own["action"] == 1: # LIGHT, same value on both sides
		state.combat.action = CombatState.Action.LIGHT
		state.combat.action_id = _attack_catalog_id(own)
		state.combat.action_tick = own["action_tick"]
		state.combat.combo_step = own["combo_step"]
	return state


## Catalog id of the attack in progress: the zone's combo_step is the NEXT
## combo index, so the current one is (combo_step + 2) % 3 (sword_light_1..3).
func _attack_catalog_id(own: Dictionary) -> int:
	var index: int = (int(own["combo_step"]) + 2) % 3
	var attack_name: String = "sword_light_%d" % (index + 1)
	return CombatCatalog.attack_id(StringName(attack_name))


func _track_own_attack(own: Dictionary) -> void:
	if own["action"] == 1:
		_own_attack_catalog_id = _attack_catalog_id(own)


func _note_snapshot_gap(server_tick: int) -> void:
	if _loss_window.is_empty() and server_tick == 0:
		return
	var sample := {"missed": 0.0, "total": 1.0}
	if not _loss_window.is_empty():
		var last_tick: int = _last_snapshot_tick
		var gap: int = server_tick - last_tick
		if gap > SNAPSHOT_INTERVAL and last_tick > 0:
			sample["missed"] = gap / float(SNAPSHOT_INTERVAL) - 1.0
			sample["total"] = gap / float(SNAPSHOT_INTERVAL)
	_last_snapshot_tick = server_tick
	_loss_window.append(sample)
	if _loss_window.size() > 32:
		_loss_window.pop_front()


var _last_snapshot_tick: int = 0


func _on_event(packet: PackedByteArray) -> void:
	if _state != St.CONNECTED and _state != St.LEAVING:
		return
	var d: Dictionary = GoProtocol.decode_event(packet)
	if d.is_empty():
		_malformed += 1
		return
	var seq: int = d["seq"]
	# Transport-level ack on EVERY arrival (first copy and retransmit) —
	# independent of playout: a lost ack is recovered by the server's
	# retransmit plus this re-ack (per-event ACK contract).
	_send_event_ack(seq)
	# Already delivered? (behind the playout cursor — wrap-safe distance.)
	if _delta_seq(_next_event_seq, seq) > 0:
		return
	if _event_buffer.has(seq):
		return # duplicate of an event still waiting for its predecessors
	_event_buffer[seq] = d
	if _event_head_wait_us == 0 and not _event_buffer.has(_next_event_seq):
		_event_head_wait_us = Time.get_ticks_usec()
	if _event_buffer.size() > EVENT_BUFFER_CAP:
		_skip_event_gap()
		return
	_flush_events()


## Delivers the contiguous run starting at the playout cursor, then applies
## the skip rule when the head never arrives (server dropped it after its
## retransmission bound).
func _flush_events() -> void:
	while _event_buffer.has(_next_event_seq):
		var d: Dictionary = _event_buffer[_next_event_seq]
		_event_buffer.erase(_next_event_seq)
		_next_event_seq = (_next_event_seq + 1) & 0xFFFFFFFF
		if _next_event_seq == 0:
			_next_event_seq = 1 # seq0 is reserved ("no ack yet")
		_event_head_wait_us = 0
		_deliver_event_dict(d)
	if not _event_buffer.is_empty() and _event_head_wait_us != 0 \
			and Time.get_ticks_usec() - _event_head_wait_us > event_skip_wait_us:
		_skip_event_gap()


## Advances the cursor to the nearest buffered seq, counting the skipped run
## (wrap-safe): one event the server gave up on must not stall the lane.
func _skip_event_gap() -> void:
	var best := 0
	var have := false
	for s: int in _event_buffer.keys():
		if not have or _delta_seq(s, _next_event_seq) < _delta_seq(best, _next_event_seq):
			best = s
			have = true
	if not have:
		return
	var skipped := _delta_seq(best, _next_event_seq)
	if skipped > 0:
		event_apply_gaps += skipped
	_next_event_seq = best
	_event_head_wait_us = 0
	_flush_events()


## Signed distance a-b across the uint32 wraparound (same convention as the
## snapshot assembler): positive means a is behind b.
func _delta_seq(a: int, b: int) -> int:
	var d: int = (a - b) & 0xFFFFFFFF
	if d >= 0x80000000:
		d -= 0x100000000
	return d


## Hands one decoded event to the application (the ordered playout's
## delivery point).
func _deliver_event_dict(d: Dictionary) -> void:
	match d["kind"]:
		GoProtocol.EVENT_SPAWN:
			_emit_spawn(d)
		GoProtocol.EVENT_DESPAWN:
			_emit_despawn(d)
		GoProtocol.EVENT_HIT:
			_deliver_event(NetMessages.EntityEvent.hit(d["target"], d["tick"],
					d["attacker"], d["amount"], d["damage_type"], d["hit_flags"],
					_attack_id_for(d["attacker"], d["attack_id"])))
		GoProtocol.EVENT_DEATH:
			# The Go DEATH/KILL payloads carry no attack id (decode omits it).
			_deliver_event(NetMessages.EntityEvent.death(d["target"], d["tick"],
					d["killer"], _attack_id_for(d["killer"], int(d.get("attack_id", 0)))))
		GoProtocol.EVENT_KILL:
			_deliver_event(NetMessages.EntityEvent.kill(d["target"], d["tick"],
					d["killer"], _attack_id_for(d["killer"], int(d.get("attack_id", 0))),
					PackedInt32Array()))
		GoProtocol.EVENT_RESPAWN:
			var respawn := NetMessages.EntityEvent.new()
			respawn.event = NetMessages.EntityEvent.Kind.RESPAWN
			respawn.net_id = d["target"]
			respawn.tick = d["tick"]
			respawn.point = 0
			_deliver_event(respawn)
		_:
			_dropped_in += 1


## Translates the zone's catalog attack id (1..10: sword_shield and the NPC
## weapons npc_guard/npc_hollow/npc_captain) into the client's CombatCatalog
## attack id by name, so HIT events from NPCs (and own heavies) reach the
## feedback/VFX with the real attack (heavy vs light, crush, bash...). An
## unknown id falls back to the own attack tracked from our snapshots.
func _attack_id_for(attacker: int, zone_attack_id: int) -> int:
	var attack_name: StringName = ZONE_ATTACK_NAMES.get(zone_attack_id, &"")
	if attack_name != &"":
		var mapped: int = CombatCatalog.attack_id(attack_name)
		if mapped != 0:
			return mapped
	if attacker != 0 and attacker == _own_net_id:
		return _own_attack_catalog_id
	return 0


func _deliver_event(event: NetMessages.EntityEvent) -> void:
	packet_received.emit(SERVER_PEER, event.encode())


func _emit_spawn(d: Dictionary) -> void:
	var spawn_name: String = String(d["name"])
	if spawn_name.begins_with("struct:"):
		_emit_structure_spawn(d, spawn_name.substr(7))
		return
	if spawn_name == "arrow":
		_projectile_ids[int(d["target"])] = true
		return
	var spawn := NetMessages.EntitySpawn.new()
	spawn.net_id = d["target"]
	spawn.kind = NetProtocol.EntityKind.PLAYER
	spawn.spawn_tick = d["tick"]
	# M6-2A: the zone sends the body's verified realm and marks the
	# recipient's own SPAWN (SpawnFlagSelf) — no more display-name guessing
	# (two accounts may share a name).
	spawn.realm = int(d.get("realm", NetProtocol.Realm.NONE))
	spawn.is_yours = (int(d.get("flags", 0)) & GoProtocol.SPAWN_FLAG_SELF) != 0
	if spawn.is_yours:
		_own_net_id = spawn.net_id
	elif d["name"] == "training_dummy":
		_dummy_net_id = spawn.net_id
	spawn.state = PlayerState.new()
	spawn.state.position = Vector3(d["x"], d["y"], d["z"])
	spawn.state.yaw = d["yaw"]
	spawn.state.grounded = true
	spawn.display_name = d["name"]
	spawn.level = 0
	var spawn_max_health: int = int(d.get("max_health", 0))
	if spawn_max_health > 0:
		_max_health_by_net[spawn.net_id] = spawn_max_health
	packet_received.emit(SERVER_PEER, spawn.encode())
	# The Go wire has no weapon id: an NPC body's weapon is derived from its
	# display name and announced with the original LOADOUT event so the
	# remote animator picks the npc_* clip set for the action byte.
	var weapon_name: StringName = NPC_WEAPONS.get(spawn_name, &"")
	if not spawn.is_yours and weapon_name != &"":
		var npc_weapon: int = CombatCatalog.weapon_id(weapon_name)
		if npc_weapon != 0:
			_deliver_event(NetMessages.EntityEvent.loadout(
					spawn.net_id, int(d["tick"]), 0, npc_weapon, 0, 0))


func _emit_despawn(d: Dictionary) -> void:
	var target: int = int(d["target"])
	if _projectile_ids.has(target):
		_projectile_ids.erase(target)
		return
	if _fort_net_id != 0 and target == _fort_net_id:
		# Packed war notice: reason = code | realm<<4 (FORTRESS_MIGRATION
		# section 2) -> the original WAR EntityEvent the UI already renders.
		var reason: int = int(d["reason"])
		var war: NetMessages.EntityEvent = NetMessages.EntityEvent.war(
				_fort_net_id, int(d["tick"]), reason & 0x0F, (reason >> 4) & 0x0F)
		_deliver_event(war)
		return
	_max_health_by_net.erase(target)
	var despawn := NetMessages.EntityDespawn.new()
	despawn.net_id = d["target"]
	despawn.despawn_tick = d["tick"]
	despawn.reason = NetProtocol.DespawnReason.DISCONNECTED
	packet_received.emit(SERVER_PEER, despawn.encode())


func _on_pong(packet: PackedByteArray) -> void:
	var pong: Dictionary = GoProtocol.decode_pong(packet)
	if pong.is_empty():
		return
	var now_us: int = Time.get_ticks_usec()
	var sent_us: int = pong["client_time"]
	if sent_us <= 0 or sent_us > now_us:
		return
	var sample_ms: float = (now_us - sent_us) / 1000.0
	if _rtt_ms <= 0.0:
		_rtt_ms = sample_ms
	else:
		_rtt_ms = _rtt_ms * 0.8 + sample_ms * 0.2
