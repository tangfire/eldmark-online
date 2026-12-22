class_name NpcObserveProbe
extends MenuProbe
## M6-3A §C: a NORMAL graphical client that watches the fort guards of a
## live Go Zone for OBSERVE_SECONDS. It records the authoritative guard
## trajectories from its OWN snapshots (net_id, server tick, position — the
## display layer only consumes snapshots; the Zone simulates every NPC),
## aims the camera at the nearest guard and screenshots it every few
## seconds, then writes its report (guards + samples + fps) to
## --e2e-report and exits. Added by OnlineMain when --npc-observe is set.
##
## The neutral Hollow garrison notices every player in its sight, so the
## probe first walks to a safe observation spot: inside the keep room when
## it spawned there (the keep walls block sight), otherwise to (-6, -12),
## beyond the north guard's 12 m leash. It then creates --e2e-ready so the
## orchestrator releases the live protocol observer only once both
## graphical observers stand in place.

const OBSERVE_SECONDS: float = 150.0
const SHOT_EVERY_S: float = 8.0
const GUARD_NAMES: Array = ["Hollow Guard", "Garrison Guard", "Ford Captain",
		"Garrison Captain"]
## Inside the keep room (the keep collision walls: x in [-4.5, 4.25], z in
## [-4.5, 4.25]); a client spawned here stays hidden behind the walls.
const KEEP_SPOT: Vector2 = Vector2(2.0, 1.0)
## Outside the north guard's 12 m leash around its post (12, -12), out of
## the keep: the guard may notice a player here from its patrol point but
## cannot reach it.
const LEASH_SPOT: Vector2 = Vector2(-6.0, -12.0)

var _names: Dictionary = {}   # net_id -> spawn display name
var _traj: Dictionary = {}    # net_id -> [[tick, x, y, z], ...]
var _transport = null
var _last_tick: int = -1
var _snap_samples: int = 0
var _fps_frames: int = 0
var _fps_elapsed: float = 0.0
var _fps_min: float = 0.0
var _fps_win_frames: int = 0
var _fps_win_time: float = 0.0
var _spot: Vector2 = Vector2.ZERO
var _spot_ok: bool = false
var _spawn: Vector3 = Vector3.ZERO
var _own_net: int = 0


func _process(delta: float) -> void:
	_fps_frames += 1
	_fps_elapsed += delta
	_fps_win_frames += 1
	_fps_win_time += delta
	if _fps_win_time >= 1.0:
		var fps: float = float(_fps_win_frames) / _fps_win_time
		if _fps_min <= 0.0 or fps < _fps_min:
			_fps_min = fps
		_fps_win_frames = 0
		_fps_win_time = 0.0


func _run() -> void:
	# Hook the wire FIRST (synchronously, inside begin()): the join roster
	# (SPAWN names of the guards) arrives during the world entry.
	_transport = _online._transport
	if _transport != null and not _transport.packet_received.is_connected(_on_packet):
		_transport.packet_received.connect(_on_packet)
	if not await _wait_until(_in_world, 60.0):
		_fail("nunca entró al mundo")
		return
	if not await _wait_until(func() -> bool: return _local_node() != null, 10.0):
		_fail("sin personaje local")
		return
	_step("en el mundo en %s" % str(_online._zone_id))
	await _shot("01_world.png")
	var start: Vector3 = _local_pos()
	_spawn = start
	_own_net = _own_net_id()
	if _config.npc_observe_mode == "control":
		# M6-3B.2 control group: a non-interfering position only exists inside
		# the keep (the walls hide the observer from every guard and no route
		# comes within 4 m); the orchestrator starts the graphical observers
		# first so both get the two keep spawns.
		_spot = KEEP_SPOT
	elif absf(start.x) <= 4.6 and absf(start.z) <= 4.6:
		_spot = KEEP_SPOT
	else:
		_spot = LEASH_SPOT
	_step("modo %s: spawn en (%.2f, %.2f) -> puesto (%.1f, %.1f)" % [
			_config.npc_observe_mode, start.x, start.z, _spot.x, _spot.y])
	_spot_ok = await _walk_vector(_spot, 0.6, 15.0)
	if not _spot_ok:
		_fail("no llegó al puesto seguro (%.1f, %.1f)" % [_spot.x, _spot.y])
		return
	_step("en el puesto (%.2f, %.2f)" % [_local_pos().x, _local_pos().z])
	_write_ready()
	await _shot("02_spot.png")
	var start_ms: int = Time.get_ticks_msec()
	var deadline: float = Time.get_ticks_msec() / 1000.0 + OBSERVE_SECONDS
	var next_shot: float = Time.get_ticks_msec() / 1000.0 + SHOT_EVERY_S
	var shot_i: int = 3
	while Time.get_ticks_msec() / 1000.0 < deadline:
		await get_tree().process_frame
		if Time.get_ticks_msec() / 1000.0 >= next_shot:
			next_shot += SHOT_EVERY_S
			_aim_at_nearest_guard()
			await _shot("%02d_guard.png" % shot_i)
			shot_i += 1
	_step("observado %d ms: %d snapshots, %d NPCs" % [Time.get_ticks_msec() - start_ms,
			_snap_samples, _names.size()])
	_write_report(true)


func _on_packet(_peer_id: int, bytes: PackedByteArray) -> void:
	if bytes.is_empty():
		return
	match bytes[0]:
		NetProtocol.MSG_ENTITY_SPAWN:
			var spawn: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(bytes)
			if spawn != null and GUARD_NAMES.has(String(spawn.display_name)):
				_names[spawn.net_id] = String(spawn.display_name)
		NetProtocol.MSG_SNAPSHOT:
			var snap: NetMessages.Snapshot = NetMessages.Snapshot.decode(bytes)
			if snap == null:
				return
			var tick: int = int(snap.server_tick)
			if tick == _last_tick:
				return
			_last_tick = tick
			_snap_samples += 1
			for record: EntityRecord in snap.records:
				var id: int = int(record.net_id)
				if not _names.has(id):
					continue
				if not _traj.has(id):
					_traj[id] = []
				(_traj[id] as Array).append([tick, record.position.x,
						record.position.y, record.position.z])


func _local_node() -> Node3D:
	var scene: Node = get_tree().current_scene
	if scene == null:
		return null
	var found: Array = scene.find_children("LocalPlayer", "", true, false)
	if found.is_empty():
		return null
	return found[0] as Node3D


func _own_net_id() -> int:
	if _online == null:
		return 0
	var client = _online.get_client()
	if client == null or not is_instance_valid(client):
		return 0
	return int(client.get_net_id())


func _local_pos() -> Vector3:
	var node: Node3D = _local_node()
	if node == null:
		return Vector3.ZERO
	return node.global_position


## Walks toward target (re-aiming every frame) with the real forward action
## until within stop_dist; no injected state, the normal input path.
func _walk_vector(target: Vector2, stop_dist: float, timeout_s: float) -> bool:
	var rig: CameraRig = _online.get_camera_rig()
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	Input.action_press("move_forward")
	while Time.get_ticks_msec() / 1000.0 < deadline:
		var ch: Node3D = _local_node()
		if ch == null:
			break
		var pos: Vector3 = ch.global_position
		if Vector2(pos.x, pos.z).distance_to(target) <= stop_dist:
			Input.action_release("move_forward")
			await get_tree().create_timer(0.2).timeout
			return true
		if rig != null:
			rig.set_scripted_look(true)
			rig.set_look(atan2(-(target.x - pos.x), -(target.y - pos.z)), 0.0)
		await get_tree().process_frame
	Input.action_release("move_forward")
	return false


func _write_ready() -> void:
	if _config == null or _config.e2e_ready.is_empty():
		return
	var file: FileAccess = FileAccess.open(_config.e2e_ready, FileAccess.WRITE)
	if file == null:
		_errors.append("no se pudo escribir el marcador %s" % _config.e2e_ready)
		return
	file.store_string("ready")
	file.close()


func _aim_at_nearest_guard() -> void:
	var rig: CameraRig = _online.get_camera_rig()
	if rig == null:
		return
	var own: Vector3 = _local_pos()
	var target: Vector3 = Vector3.ZERO
	var best: float = 1e9
	for id: Variant in _traj.keys():
		var arr: Array = _traj[id]
		if arr.is_empty():
			continue
		var s: Array = arr[arr.size() - 1]
		var p: Vector3 = Vector3(float(s[1]), float(s[2]), float(s[3]))
		var d: float = p.distance_to(own)
		if d < best:
			best = d
			target = p
	if best > 1e8:
		return
	var d3: Vector3 = target - own
	var yaw: float = atan2(-d3.x, -d3.z)
	var pitch: float = clampf(atan2(d3.y, Vector2(d3.x, d3.z).length()), -0.6, 0.4)
	rig.set_scripted_look(true)
	rig.set_look(yaw, pitch)


func _write_report(success: bool) -> void:
	if _config == null or _config.e2e_report.is_empty():
		return
	var guards: Array = []
	for id: Variant in _traj.keys():
		guards.append({"net_id": int(id), "name": str(_names.get(id, "")),
				"samples": _traj[id]})
	var final_pos: Vector3 = _local_pos()
	var report: Dictionary = {
		"probe": "npc_observe",
		"role": "npc_observe",
		"mode": _config.npc_observe_mode,
		"ok": success and _errors.is_empty(),
		"errors": _errors,
		"steps": _steps,
		"screenshots": _shots,
		"device_id": _config.device_id,
		"display_name": _config.display_name,
		"character": _config.display_name,
		"own_net": _own_net,
		"run_id": OS.get_environment("M6_RUN_ID"),
		"build_version": OS.get_environment("M6_BUILD"),
		"zone": str(_online._zone_id),
		"guards": guards,
		"names": _names,
		"spawn": [_spawn.x, _spawn.y, _spawn.z],
		"spot": [_spot.x, _spot.y],
		"spot_ok": _spot_ok,
		"final_pos": [final_pos.x, final_pos.y, final_pos.z],
		"snap_samples": _snap_samples,
		"fps_avg": (_fps_frames / _fps_elapsed) if _fps_elapsed > 0.0 else 0.0,
		"fps_min": _fps_min,
		"fps_frames": _fps_frames,
	}
	var file: FileAccess = FileAccess.open(_config.e2e_report, FileAccess.WRITE)
	if file == null:
		push_error("[NpcObserve] no se pudo escribir %s" % _config.e2e_report)
		get_tree().quit(1)
		return
	file.store_string(JSON.stringify(report, "  "))
	file.close()
	print("[NpcObserve] informe escrito: guards=%d samples=%d ok=%s" % [
			guards.size(), _snap_samples, str(report["ok"])])
	get_tree().quit(0 if bool(report["ok"]) else 1)
