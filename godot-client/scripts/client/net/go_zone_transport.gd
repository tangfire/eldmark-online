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
var _last_event_seq: int = 0
## Seqs already delivered: events ride plain UDP and can arrive out of order,
## so "seq <= last" alone would drop a first-time event that overtakes a newer
## one (the reliable ENet channel used to guarantee order). Bounded: only the
## most recent window is remembered, older retransmits are re-acked anyway.
var _seen_event_seqs: Dictionary = {}
const SEEN_EVENT_CAP: int = 256
var _own_net_id: int = 0
var _dummy_net_id: int = 0
var _own_attack_catalog_id: int = 0
var _malformed: int = 0
var _dropped_out: int = 0
var _dropped_in: int = 0
var _loss_window: Array = [] # [{missed: float, total: float}] ring of snapshot gaps
var _warned_drop: Dictionary = {}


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
	_last_event_seq = 0
	_seen_event_seqs.clear()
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
		var header: Dictionary = GoProtocol.read_header(packet)
		if header.is_empty():
			_malformed += 1
			continue
		if _state == St.AUTH_SENT:
			_last_server_seq = maxi(_last_server_seq, header["sequence"])
		match header["type"]:
			GoProtocol.MSG_WELCOME:
				_on_welcome(packet)
			GoProtocol.MSG_REJECT:
				_on_reject(packet)
			GoProtocol.MSG_SNAPSHOT:
				_on_snapshot(packet)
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
		_:
			return NetProtocol.Result.MALFORMED


func _on_snapshot(packet: PackedByteArray) -> void:
	if _state != St.CONNECTED and _state != St.LEAVING:
		return
	var d: Dictionary = GoProtocol.decode_snapshot(packet)
	if d.is_empty():
		_malformed += 1
		return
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
		var record := EntityRecord.new()
		record.net_id = entity["net_id"]
		record.kind = NetProtocol.EntityKind.PLAYER
		record.position = Vector3(entity["x"], entity["y"], entity["z"])
		record.yaw = NetMath.dequantize_yaw16(entity["yaw"])
		record.velocity = Vector3.ZERO # not replicated by the Go zone slice
		record.flags = 0
		record.action = entity["action"]
		# The training dummy keeps its original 300 HP on the zone; players 100.
		var max_health: int = 300 if entity["net_id"] == _dummy_net_id else 100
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
	if _seen_event_seqs.has(seq):
		# Duplicate (retransmission): re-acknowledge, do not deliver twice.
		_send_event_ack(seq)
		return
	_seen_event_seqs[seq] = true
	if seq > _last_event_seq:
		_last_event_seq = seq
		if _seen_event_seqs.size() > SEEN_EVENT_CAP:
			var floor_seq: int = seq - SEEN_EVENT_CAP
			for seen: int in _seen_event_seqs.keys():
				if seen <= floor_seq:
					_seen_event_seqs.erase(seen)
	_send_event_ack(seq)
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
			_deliver_event(NetMessages.EntityEvent.death(d["target"], d["tick"],
					d["killer"], _attack_id_for(d["killer"], d["attack_id"])))
		GoProtocol.EVENT_KILL:
			_deliver_event(NetMessages.EntityEvent.kill(d["target"], d["tick"],
					d["killer"], _attack_id_for(d["killer"], d["attack_id"]),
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


## The zone's attack id is a per-swing counter, not a catalog id: translate it
## through the attack tracked from our own snapshots (the zone slice has no
## NPC attacks, so only the own character's swings carry a real id).
func _attack_id_for(attacker: int, _zone_attack_id: int) -> int:
	if attacker != 0 and attacker == _own_net_id:
		return _own_attack_catalog_id
	return 0


func _deliver_event(event: NetMessages.EntityEvent) -> void:
	packet_received.emit(SERVER_PEER, event.encode())


func _emit_spawn(d: Dictionary) -> void:
	var spawn := NetMessages.EntitySpawn.new()
	spawn.net_id = d["target"]
	spawn.kind = NetProtocol.EntityKind.PLAYER
	spawn.spawn_tick = d["tick"]
	spawn.realm = NetProtocol.Realm.NONE
	spawn.is_yours = d["name"] == _display_name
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
	packet_received.emit(SERVER_PEER, spawn.encode())


func _emit_despawn(d: Dictionary) -> void:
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
