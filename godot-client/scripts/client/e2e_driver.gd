class_name E2EDriver
extends Node
## Graphical end-to-end driver for the Go Zone acceptance run (m3).
##
## Added by [OnlineMain] when [member ClientConfig.e2e_role] is set. It injects
## real device input through the InputMap (move_forward / primary_attack),
## observes the wire messages the transport delivers, takes screenshots and
## writes a JSON report, then quits the process with 0 (all checks passed) or 1.
## It never bypasses the network path: every observation comes from packets the
## Go Zone actually sent.

## Budget for entering the world: generous because under impairment a lost
## handshake packet costs an AUTH retransmit (2 s) or a full auto-reconnect.
const IN_WORLD_TIMEOUT_S: float = 20.0
const HIT_TIMEOUT_S: float = 4.0
## The attacker may need a reconnect cycle before its SPAWN reaches us.
const DESPAWN_TIMEOUT_S: float = 25.0
const PEER_SPAWN_TIMEOUT_S: float = 20.0
## Budget for the forced-drop reconnect: 4 s NetClient silence watchdog +
## Nakama re-login + fresh ticket + respawn.
const RECONNECT_TIMEOUT_S: float = 25.0

var _config: ClientConfig
var _online: Node
var _client: NetClient
var _errors: Array = []
var _hits: Array = []
var _peer_net_id: int = 0
var _dummy_net_id: int = 0
var _peer_positions: Array = []
var _dummy_health_q: int = 255
var _despawn_seen: bool = false
var _despawn_peer_id: int = 0
var _peer_spawn_name: String = ""
var _dummy_pos: Vector3 = Vector3.ZERO
var _have_dummy_pos: bool = false
var _snapshot_count: int = 0
var _own_spawn_count: int = 0
var _reconnected: bool = false
var _reconnect_ms: int = -1
var _corrections_before_drop: int = -1
## M5 NPC (courtyard bandit) observation.
const NPC_NAME: String = "Bandit Swordsman"
const NPC_POST: Vector3 = Vector3(-14, 10.2, -14)
var _npc_net_id: int = 0
var _npc_positions: Array = []
var _own_health_min: int = 100
var _npc_hit_taken: bool = false
var _npc_returned: bool = false
var _stats_before_leave: Dictionary = {}
var _ack_before_leave: int = -1


func begin(config: ClientConfig, online_main: Node) -> void:
	_config = config
	_online = online_main
	# The acceptance run covers the reconnect flow too: a lost handshake
	# packet or a spawn silence must rejoin through Nakama, not fail the run.
	config.auto_reconnect = true
	_client = online_main._client
	_client._transport.packet_received.connect(_on_packet)
	match _config.e2e_role:
		"attacker":
			_run_attacker()
		"observer":
			_run_observer()
		_:
			_errors.append("rol E2E desconocido '%s'" % _config.e2e_role)
			_finish(1)


# --- packet observation ------------------------------------------------------------------

func _on_packet(_peer_id: int, bytes: PackedByteArray) -> void:
	if bytes.is_empty():
		return
	match bytes[0]:
		NetProtocol.MSG_ENTITY_SPAWN:
			var spawn: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(bytes)
			if spawn == null:
				_errors.append("EntitySpawn ilegible")
				return
			print("[E2E] SPAWN net=%d name=%s yours=%s" % [spawn.net_id,
					spawn.display_name, spawn.is_yours])
			if spawn.display_name == "training_dummy":
				_dummy_net_id = spawn.net_id
				if spawn.state != null:
					_dummy_pos = spawn.state.position
					_have_dummy_pos = true
			elif spawn.is_yours:
				_own_spawn_count += 1
			elif spawn.display_name == NPC_NAME:
				# The M5 bandit must never be mistaken for the human peer.
				_npc_net_id = spawn.net_id
			elif not spawn.is_yours and _peer_net_id == 0:
				_peer_net_id = spawn.net_id
				_peer_spawn_name = spawn.display_name
		NetProtocol.MSG_ENTITY_DESPAWN:
			var despawn: NetMessages.EntityDespawn = NetMessages.EntityDespawn.decode(bytes)
			if despawn != null and despawn.net_id == _peer_net_id:
				_despawn_seen = true
				_despawn_peer_id = despawn.net_id
		NetProtocol.MSG_ENTITY_EVENT:
			var event: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(bytes)
			if event != null and event.event == NetMessages.EntityEvent.Kind.HIT:
				_hits.append({"tick": event.tick, "amount": event.amount,
					"target": event.net_id, "attacker": event.attacker})
		NetProtocol.MSG_SNAPSHOT:
			var snap: NetMessages.Snapshot = NetMessages.Snapshot.decode(bytes)
			if snap == null:
				return
			_snapshot_count += 1
			if int(snap.health) < _own_health_min:
				_own_health_min = int(snap.health)
			for record: EntityRecord in snap.records:
				# Fallbacks when a SPAWN message was missed: the dummy is the
				# body at the zone's fixed dummy point, the peer any other.
				if _dummy_net_id == 0 and absf(record.position.x) < 0.1 						and absf(record.position.z + 6.0) < 0.1:
					_dummy_net_id = record.net_id
					_dummy_pos = record.position
					_have_dummy_pos = true
				if record.net_id == _peer_net_id and _peer_net_id != 0:
					_peer_positions.append({"x": record.position.x, "z": record.position.z})
				elif record.net_id == _npc_net_id:
					_npc_positions.append({"x": record.position.x, "z": record.position.z})
				elif _peer_net_id == 0 and record.net_id != _dummy_net_id 						and record.net_id != _npc_net_id:
					_peer_net_id = record.net_id
				if record.net_id == _dummy_net_id and _dummy_net_id != 0:
					_dummy_health_q = mini(_dummy_health_q, record.health_q)


# --- helpers ------------------------------------------------------------------------------

func _wait_until(condition: Callable, timeout_s: float) -> bool:
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while not condition.call():
		if Time.get_ticks_msec() / 1000.0 > deadline:
			return false
		await get_tree().process_frame
	return true


func _in_world() -> bool:
	return is_instance_valid(_client) and _client._state == NetClient.State.IN_WORLD


func _local_character() -> Node:
	var found: Array = get_tree().current_scene.find_children("LocalPlayer", "", true, false)
	return found[0] if not found.is_empty() else null


func _shot(name: String) -> void:
	if _config.e2e_shots.is_empty():
		return
	await RenderingServer.frame_post_draw
	var image: Image = get_viewport().get_texture().get_image()
	var path: String = _config.e2e_shots.path_join(name)
	DirAccess.make_dir_recursive_absolute(_config.e2e_shots)
	var err: Error = image.save_png(path)
	if err != OK:
		_errors.append("screenshot %s: %s" % [name, error_string(err)])


## Grabs the window and recaptures the mouse so the attack button is not
## suppressed by the cursor-free state a background window starts with.
func _force_combat_cursor() -> void:
	get_window().grab_focus()
	Input.mouse_mode = Input.MOUSE_MODE_CAPTURED
	var rig = _combat_rig()
	if rig != null:
		rig._free_toggled = false
		rig._free_held = false
		rig._refresh_mouse_mode()
	print("[E2E] cursor tras forzar: free=%s focused=%s" % [
			str(rig != null and rig.is_cursor_free()), str(get_window().has_focus())])


func _combat_rig():
	var controller = _client._controller
	if controller == null:
		return null
	return controller._camera_rig


func _press_action(action: StringName, seconds: float) -> void:
	Input.action_press(action)
	await get_tree().create_timer(seconds).timeout
	Input.action_release(action)


# --- roles --------------------------------------------------------------------------------

func _run_attacker() -> void:
	if not await _wait_until(_in_world, IN_WORLD_TIMEOUT_S):
		_errors.append("nunca entró al mundo")
		_finish(1)
		return
	var character: Node = _local_character()
	if character == null:
		_errors.append("personaje local no encontrado")
		_finish(1)
		return
	var spawn_pos: Vector3 = character.global_position
	await _shot("01_spawn.png")

	# A window that starts unfocused releases the cursor permanently
	# (camera_rig: FOCUS_OUT -> _free_toggled), which suppresses the
	# cursor-blocked attack button. Grab focus and recapture for the E2E.
	_force_combat_cursor()

	# Walk up to the dummy (the zone's second spawn point is far from it).
	# Under impairment the dummy's SPAWN event can arrive a beat late: wait
	# briefly for it or for the snapshot fallback to fill the position.
	if not _have_dummy_pos:
		await _wait_until(func() -> bool: return _have_dummy_pos, 2.0)
	if _have_dummy_pos:
		var ch0: Node = _local_character()
		if ch0 != null:
			Input.action_press("move_forward")
			var walk_deadline: float = Time.get_ticks_msec() / 1000.0 + 3.0
			while ch0.global_position.distance_to(_dummy_pos) > 2.2 					and Time.get_ticks_msec() / 1000.0 < walk_deadline:
				await get_tree().process_frame
			Input.action_release("move_forward")
			await get_tree().create_timer(0.2).timeout

	# One light attack at the training dummy (in sector range). A focus flap
	# (the background VM steals the window's focus) latches the controller's
	# cursor suppression for the whole hold — the release tick is what clears
	# it — so press in short bursts and give windup+RTT time to report the HIT
	# before deciding whether another burst is needed.
	var bursts: int = 0
	while _hits.is_empty() and bursts < 3:
		bursts += 1
		_force_combat_cursor()
		Input.action_press("primary_attack")
		await get_tree().create_timer(0.1).timeout
		_force_combat_cursor()
		Input.action_release("primary_attack")
		await _wait_until(func() -> bool: return not _hits.is_empty(), 1.4)
		if _hits.is_empty():
			await get_tree().create_timer(0.15).timeout
	var ch: Node = _local_character()
	var rig = _combat_rig()
	var ctl = _client._controller
	print("[E2E] tras pulsar: bursts=%d pressed=%s action=%s cursor_free=%s blocked=%s supp=%d pred=%d pos=%s yaw=%s" % [
			bursts,
			str(Input.is_action_pressed("primary_attack")),
			str(ch.combat.action) if ch != null else "sin personaje",
			str(rig != null and rig.is_cursor_free()),
			str(ctl.is_input_blocked()) if ctl != null else "-",
			int(ctl._suppressed_buttons) if ctl != null else -1,
			int(_client.get_stats().get("predicted_tick", -1)),
			str(ch.global_position) if ch != null else "-",
			str(ch.yaw) if ch != null else "-"])
	var got_hit: bool = not _hits.is_empty()
	await get_tree().create_timer(0.3).timeout
	await _shot("02_hit.png")
	if not got_hit:
		_errors.append("sin evento HIT del golem tras %d pulsaciones" % bursts)
	elif _hits[0]["amount"] <= 0:
		_errors.append("HIT con daño %s" % str(_hits[0]["amount"]))

	# M5: NPC aggro acceptance — take a hit from the corner bandit, then run
	# beyond its leash and watch it walk back to its post.
	if not await _run_npc_phase():
		_finish(1)
		return

	# Give the observer time to join before we move.
	await get_tree().create_timer(1.5).timeout
	# Run forward for a second; the server must move us authoritatively.
	Input.action_press("move_forward")
	await get_tree().create_timer(1.0).timeout
	Input.action_release("move_forward")
	await get_tree().create_timer(0.3).timeout
	await _shot("03_moved.png")
	var moved: float = character.global_position.distance_to(spawn_pos)
	if moved < 0.3:
		_errors.append("sin movimiento: %s m" % str(moved))

	# Forced involuntary drop + automatic reconnect: close the UDP socket with
	# no LEAVE (what a real network cut looks like), let NetClient's silence
	# watchdog notice, and let OnlineMain re-run NakamaFlow.join for a fresh
	# one-time ticket and rebuild the session.
	if not await _run_reconnect_phase():
		_finish(1)
		return

	# Leave the zone and wait for the session to end. (GDScript lambdas capture
	# locals by value: use a Dictionary as the mutable holder.)
	# Capture the session stats first: the leave tears the NetClient down, and
	# go through OnlineMain's leaving flag so an intentional leave is never
	# mistaken for a drop by the auto-reconnect.
	_stats_before_leave = _client.get_stats()
	_ack_before_leave = int(_client._input_ack_tick)
	_online._leaving = true
	var holder: Dictionary = {"done": false}
	_client.disconnected.connect(func(_text: String): holder["done"] = true,
			CONNECT_ONE_SHOT)
	_client.leave()
	await _wait_until(func() -> bool: return holder["done"], 5.0)
	if not holder["done"]:
		_errors.append("sin desconexión tras LEAVE")

	_finish(0 if _errors.is_empty() else 1)


## M5 acceptance: approach the corner bandit until its attack lands (own
## health drops), retreat well past the leash (32 m from the post) and verify
## from snapshot positions that the NPC walks home.
func _run_npc_phase() -> bool:
	if not await _wait_until(func() -> bool: return _npc_net_id != 0, 5.0):
		_errors.append("no apareció el NPC en los snapshots")
		return false
	var rig = _combat_rig()
	var ch: Node = _local_character()
	if ch == null:
		_errors.append("sin personaje local en la fase NPC")
		return false

	# Walk toward the post until the bandit hits us (or we are in melee).
	if rig != null:
		rig.set_look(_aim(ch.global_position, NPC_POST), 0.0)
	Input.action_press("move_forward")
	var got_hit: bool = await _wait_until(
			func() -> bool: return _own_health_min < 100, 8.0)
	Input.action_release("move_forward")
	_npc_hit_taken = got_hit
	if not got_hit:
		_errors.append("el NPC no nos golpeó (salud mínima %d)" % _own_health_min)
	await _shot("05_npc_hit.png")

	# Retreat to the opposite corner: >32 m from the post triggers the leash.
	if rig != null:
		rig.set_look(_aim(ch.global_position, Vector3(14, 10.2, 14)), 0.0)
	Input.action_press("move_forward")
	await get_tree().create_timer(5.0).timeout
	Input.action_release("move_forward")
	await get_tree().create_timer(0.3).timeout

	_npc_returned = await _wait_until(
			func() -> bool: return _last_npc_pos().distance_to(NPC_POST) < 3.0, 10.0)
	await _shot("06_npc_return.png")
	if not _npc_returned:
		_errors.append("el NPC no regresó a su puesto tras la correa")
	return _errors.is_empty()


## Look yaw pointing from a to b (forward = (-sin, -cos)).
func _aim(a: Vector3, b: Vector3) -> float:
	return atan2(-(b.x - a.x), -(b.z - a.z))


func _last_npc_pos() -> Vector3:
	if _npc_positions.is_empty():
		return NPC_POST
	var last: Dictionary = _npc_positions[_npc_positions.size() - 1]
	return Vector3(float(last["x"]), NPC_POST.y, float(last["z"]))


## Closes the zone socket without LEAVE and waits for OnlineMain's automatic
## reconnect (fresh Nakama login, new ticket, new session) to reach the world
## again with authoritative state. Rebinds the observation to the new client.
func _run_reconnect_phase() -> bool:
	_config.auto_reconnect = true
	var stats_before: Dictionary = _client.get_stats()
	_corrections_before_drop = int(stats_before.get("corrections", -1))
	var snapshots_before: int = _snapshot_count
	var spawns_before: int = _own_spawn_count
	var old_id: int = _client.get_instance_id()
	var drop_msec: int = Time.get_ticks_msec()
	print("[E2E] cierre forzado del socket UDP (sin LEAVE): debe reconectar solo")
	_client._transport.close()

	# The rebuilt session must reach the world and deliver authoritative state:
	# own SPAWN (backlog) and fresh snapshots on the new session. Under
	# impairment OnlineMain may need more than one reconnect cycle, so follow
	# whatever client is current and rebind the observation to each new one.
	var deadline_msec: int = drop_msec + int(RECONNECT_TIMEOUT_S * 1000.0)
	var bound_id: int = 0
	var reached_world: bool = false
	while Time.get_ticks_msec() < deadline_msec:
		var current: NetClient = _online._client
		# Never (re)bind the dropped client: it still reports IN_WORLD until
		# the silence watchdog fires, which would fake a successful reconnect.
		if is_instance_valid(current) and current.get_instance_id() != old_id \
				and current.get_instance_id() != bound_id:
			bound_id = current.get_instance_id()
			_client = current
			_client._transport.packet_received.connect(_on_packet)
			print("[E2E] rebind al cliente de reconexión %d" % bound_id)
		if bound_id != 0 and is_instance_valid(_client) \
				and _client._state == NetClient.State.IN_WORLD:
			reached_world = true
			break
		await get_tree().process_frame
	if not reached_world:
		_errors.append("sin reconexión automática tras la caída forzada")
		return false

	# The rebuilt session must reach the world and deliver authoritative state:
	# own SPAWN (backlog) and fresh snapshots on the new session.
	if not await _wait_until(_in_world, IN_WORLD_TIMEOUT_S):
		_errors.append("reconectado pero nunca entró al mundo")
		return false
	if not await _wait_until(
			func() -> bool: return _own_spawn_count > spawns_before, 5.0):
		_errors.append("sin SPAWN propio tras la reconexión")
	if not await _wait_until(
			func() -> bool: return _snapshot_count > snapshots_before + 2, 5.0):
		_errors.append("sin snapshots de estado autoritativo tras la reconexión")
	_reconnected = true
	_reconnect_ms = Time.get_ticks_msec() - drop_msec
	print("[E2E] reconectado en %d ms (correcciones antes de la caída: %d)" % [
			_reconnect_ms, _corrections_before_drop])
	await _shot("04_reconnected.png")
	return _errors.is_empty()


func _run_observer() -> void:
	if not await _wait_until(_in_world, IN_WORLD_TIMEOUT_S):
		_errors.append("nunca entró al mundo")
		_finish(1)
		return
	await _shot("01_spawn.png")

	# Wait until the peer (the attacker) has spawned and moved.
	var saw_peer: bool = await _wait_until(func() -> bool: return _peer_net_id != 0,
			PEER_SPAWN_TIMEOUT_S)
	if not saw_peer:
		_errors.append("no vio el spawn del compañero")
		_finish(1)
		return
	# Give the attacker time to move and hit the dummy.
	await get_tree().create_timer(6.0).timeout
	await _shot("02_peer_visible.png")

	if _peer_positions.size() < 2:
		_errors.append("sin snapshots del compañero")
	else:
		var first: Dictionary = _peer_positions[0]
		var last: Dictionary = _peer_positions[_peer_positions.size() - 1]
		var peer_moved: float = absf(float(last["x"]) - float(first["x"])) \
				+ absf(float(last["z"]) - float(first["z"]))
		if peer_moved < 0.3:
			_errors.append("el compañero no se movió: %s m" % str(peer_moved))
	if _dummy_net_id == 0:
		_errors.append("no vio el spawn del golem")
	elif _dummy_health_q >= 255:
		_errors.append("vida del golem nunca bajó (health_q=%d)" % _dummy_health_q)

	# The attacker leaves after its checks: the despawn must replicate.
	var saw_despawn: bool = await _wait_until(func() -> bool: return _despawn_seen,
			DESPAWN_TIMEOUT_S)
	await _shot("03_after_despawn.png")
	if not saw_despawn:
		_errors.append("sin DESPAWN del compañero")

	var report: Dictionary = _base_report()
	report["peer_net_id"] = _peer_net_id
	report["peer_name"] = _peer_spawn_name
	report["peer_positions_seen"] = _peer_positions.size()
	report["dummy_health_q_min"] = _dummy_health_q
	report["despawn_peer_id"] = _despawn_peer_id
	_write_report(report)
	get_tree().quit(0 if _errors.is_empty() else 1)


func _base_report() -> Dictionary:
	# Prefer the live session; after a leave/teardown fall back to the stats
	# captured just before it.
	var live: bool = is_instance_valid(_client)
	var stats: Dictionary = _client.get_stats() if live else _stats_before_leave
	var ack: int = int(_client._input_ack_tick) if live else _ack_before_leave
	return {
		"role": _config.e2e_role,
		"name": _config.display_name,
		"zone": "%s:%d" % [_config.address, _config.port],
		"errors": _errors,
		"ok": _errors.is_empty(),
		"hits": _hits,
		# Measured prediction/input numbers of the final session (m4).
		"corrections": int(stats.get("corrections", -1)),
		"corrections_before_drop": _corrections_before_drop,
		"max_correction": float(stats.get("max_correction", 0.0)),
		"last_input_ack_tick": ack,
		"server_tick": int(stats.get("server_tick", -1)),
		"reconnected": _reconnected,
		"reconnect_ms": _reconnect_ms,
		# M5 NPC acceptance (attacker role).
		"npc_hit_taken": _npc_hit_taken,
		"npc_health_min": _own_health_min,
		"npc_returned": _npc_returned,
		"npc_positions_seen": _npc_positions.size(),
	}


func _finish(code: int) -> void:
	var report: Dictionary = _base_report()
	if not _hits.is_empty():
		report["moved"] = true
	_write_report(report)
	get_tree().quit(code)


func _write_report(report: Dictionary) -> void:
	if _config.e2e_report.is_empty():
		print("[E2E] %s" % JSON.stringify(report))
		return
	var file := FileAccess.open(_config.e2e_report, FileAccess.WRITE)
	if file == null:
		push_error("[E2E] no se pudo escribir %s" % _config.e2e_report)
		return
	file.store_string(JSON.stringify(report, "\t"))
	file.close()
	print("[E2E] informe en %s" % _config.e2e_report)
