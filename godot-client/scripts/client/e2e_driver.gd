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
var _spawn_names: Dictionary = {} # net_id -> display name (any SPAWN)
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
## M5 fortress acceptance: the structure spawn, the broadcast WAR notices and
## the phase results of the capture choreography.
var _fort_net_id: int = 0
var _war_events: Array = []
var _fortress_started: bool = false
var _fortress_contested: bool = false
var _fortress_captured: bool = false
var _fortress_progress_grew: bool = false
var _fortress_gate_broken: bool = false
var _fortress_gate_repaired: bool = false
## M5-3 progression phase: profile read, settle visibility and equip intent.
var _progression_read: bool = false
var _progression_settled: bool = false
var _progression_equipped: bool = false
var _progression_xp: int = 0
## M5-4 quest phase: accept, prerequisite denial, progress and claim.
var _quest_accepted: bool = false
var _quest_prereq_denied: bool = false
var _quest_claimed: bool = false
var _quest_xp: int = 0
## Choreography anchors. The bandit post (-14,-14) has a16 m perception
## radius: every position the attacker holds stays at least16.2 m from it
## (the kill spot is1.5 m north of the captain), and the passive garrison
## flag removes the fort's own defenders from the fight.
const CIRCLE_CENTER_FALLBACK := Vector3(-8.5, 10.2, 0)
const GATE_FALLBACK := Vector3(-16, 10.2, 0)
## Display names that are never the human peer (the Go wire carries no
## player bit in the record flags, so the peer is chosen from SPAWN names:
## dummy, bandit and the fortress garrison).
const NON_PLAYER_SPAWNS: Array = ["training_dummy", "Bandit Swordsman",
	"Hollow Guard", "Ford Captain", "Garrison Guard", "Garrison Captain"]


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
			elif spawn.kind == NetProtocol.EntityKind.STRUCTURE:
				# The fortress ("struct:" SPAWN translated by the transport).
				_fort_net_id = spawn.net_id
				print("[E2E] FORTRESS net=%d def=%s" % [spawn.net_id,
						spawn.definition_id])
			else:
				# Remember the name and pick the peer from it: the record
				# flags no longer carry a player bit (bit0 is grounded), so
				# the human peer is "the spawn that is not a known NPC".
				_spawn_names[spawn.net_id] = spawn.display_name
				if _peer_net_id == 0 and not NON_PLAYER_SPAWNS.has(spawn.display_name):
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
			elif event != null and event.event == NetMessages.EntityEvent.Kind.WAR:
				_war_events.append({"code": int(event.war_event),
					"realm": int(event.war_realm), "tick": int(event.tick)})
				print("[E2E] WAR code=%d realm=%d" % [int(event.war_event),
						int(event.war_realm)])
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
				elif _peer_net_id == 0 and _spawn_names.has(record.net_id) 						and not NON_PLAYER_SPAWNS.has(String(_spawn_names[record.net_id])):
					# Fallback when the peer's SPAWN was missed: same name
					# rule over the remembered spawn names.
					_peer_net_id = record.net_id
					_peer_spawn_name = String(_spawn_names[record.net_id])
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

	# M5-4 quests: accept the captain quest BEFORE the fortress phase kills
	# the captain (server events drive the progress), with the chained quest
	# refused until its prerequisite is done.
	if not await _run_quest_phase():
		_finish(1)
		return

	# M5 fortress acceptance: hold the capture circle through the observer's
	# contest until the fort is ours (after the bandit phase, so every
	# position stays outside the bandit's perception).
	if not await _run_fortress_phase():
		_finish(1)
		return

	# M5-3 progression: read the profile, watch the zone's kill settlement
	# land in Nakama Storage and equip the starter weapon (intent only).
	if not await _run_progression_phase():
		_finish(1)
		return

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


## M5 fortress acceptance (attacker role): enter the capture circle alone,
## wait out the observer's contest, let the progress grow to completion and
## verify the owner switch, the WAR notices and the gate repair.
func _run_fortress_phase() -> bool:
	if not await _wait_until(func() -> bool: return _fort_net_id != 0, 10.0):
		_errors.append("la fortaleza no apareció en el mundo")
		return false
	var circle: Dictionary = _capture_circle()
	var center: Vector3 = circle["center"]
	var own: int = _own_realm()
	if own == NetProtocol.Realm.NONE:
		_errors.append("el atacante no tiene reino configurado")
		return false
	# The circle only opens when the garrison captain falls: approach from
	# 1.5 m north of the spawn (>=16.2 m from the bandit post, see the
	# constants) and cut it down (the passive garrison stands still).
	var captain_spot: Vector3 = center + Vector3(0, 0, 1.5)
	if not await _walk_to(captain_spot, 0.5, 25.0):
		_errors.append("no llegó al capitán del fuerte")
		return false
	# captain_alive is the observable signal: the captain's death and the
	# capture start land on the same tick when the killer stands inside the
	# circle, so the VULNERABLE phase never reaches a snapshot.
	var opened: bool = await _swing_until(center, 30.0, func() -> bool: return _fort_state_latest() != null and not _fort_state_latest().captain_alive)
	if not opened:
		_errors.append("el capitán nunca cayó")
		return false
	await _shot("07a_fortress_captain.png")

	# Stand in the north-east arc of the circle: inside the radius, but
	# >=16.2 m from the bandit post (see the constants).
	var hold: Vector3 = center + Vector3(2.5, 0, 1.8)
	if not await _walk_to(hold, 0.4, 25.0):
		_errors.append("no llegó al círculo de captura")
		return false

	# With us alone inside, our realm starts the capture.
	var started: bool = await _wait_until(func() -> bool: return _fort_state_latest() != null and _fort_state_latest().phase == FortressState.Phase.CAPTURING and _fort_state_latest().capture_realm == own, 12.0)
	_fortress_started = started
	if not started:
		_errors.append("la captura no comenzó con nuestro reino")
		return false
	var progress0: float = _client._fortress_view.get_progress_fraction_now(_fort_net_id)

	# The observer contests (its own role asserts the WAR notice).
	_fortress_contested = await _wait_until(func() -> bool: return _fort_state_latest() != null and _fort_state_latest().contested, 45.0)
	if not _fortress_contested:
		_errors.append("la captura nunca se disputó")
		await _shot("07_fortress.png")
		return false

	# After the observer leaves, the progress must grow and complete.
	_fortress_progress_grew = await _wait_until(func() -> bool: return _client._fortress_view.get_progress_fraction_now(_fort_net_id) > progress0 + 0.01, 20.0)
	if not _fortress_progress_grew:
		_errors.append("el progreso no creció tras el abandono del observador")
	_fortress_captured = await _wait_until(func() -> bool: return _fort_state_latest() != null and _fort_state_latest().owner == own, 45.0)
	if not _fortress_captured:
		_errors.append("la captura nunca completó")
		await _shot("07_fortress.png")
		return false
	await _shot("07_fortress_capture.png")

	# The capture repaired the gate (nobody stands in the doorway).
	_fortress_gate_repaired = await _wait_until(func() -> bool: return _fort_state_latest() != null and _fort_state_latest().gate_health >= _fort_state_latest().gate_max, 10.0)
	if not _fortress_gate_repaired:
		_errors.append("la puerta no se reparó tras la captura")
	return _errors.is_empty()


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


func _own_realm() -> int:
	return int(_config.realm)


func _fort_state_latest() -> FortressState:
	if _client == null or _fort_net_id == 0:
		return null
	return _client._fortress_view.get_latest_state(_fort_net_id)


func _war_seen(code: int) -> bool:
	for w: Dictionary in _war_events:
		if int(w["code"]) == code:
			return true
	return false


## CaptureCircle marker of the fort scene (radius metadata), with the
## served geometry as fallback.
func _capture_circle() -> Dictionary:
	for node: Node in get_tree().get_nodes_in_group("capture_points"):
		var marker := node as Node3D
		if marker != null:
			return {"center": marker.global_position,
				"radius": float(marker.get_meta("radius", 5.0))}
	return {"center": CIRCLE_CENTER_FALLBACK, "radius": 5.0}


func _gate_pos() -> Vector3:
	for node: Node in get_tree().get_nodes_in_group("fort_gate"):
		var body := node as Node3D
		if body != null:
			return body.global_position
	return GATE_FALLBACK


## Walks toward target (re-aiming every frame) until within stop_dist of it.
func _walk_to(target: Vector3, stop_dist: float, timeout_s: float) -> bool:
	var rig = _combat_rig()
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	Input.action_press("move_forward")
	while Time.get_ticks_msec() / 1000.0 < deadline:
		var ch: Node = _local_character()
		if ch == null:
			break
		var pos: Vector3 = ch.global_position
		if Vector2(pos.x - target.x, pos.z - target.z).length() <= stop_dist:
			Input.action_release("move_forward")
			await get_tree().create_timer(0.2).timeout
			return true
		if rig != null:
			rig.set_look(_aim(pos, target), 0.0)
		await get_tree().process_frame
	Input.action_release("move_forward")
	return false


## Swings (short press bursts, re-aiming at target) until cond holds.
func _swing_until(target: Vector3, timeout_s: float, cond: Callable) -> bool:
	var rig = _combat_rig()
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while Time.get_ticks_msec() / 1000.0 < deadline:
		if cond.call():
			return true
		var ch: Node = _local_character()
		if ch == null:
			break
		_force_combat_cursor()
		if rig != null:
			rig.set_look(_aim(ch.global_position, target), 0.0)
		Input.action_press("primary_attack")
		await get_tree().create_timer(0.1).timeout
		_force_combat_cursor()
		Input.action_release("primary_attack")
		await _wait_until(cond, 1.4)
		await get_tree().create_timer(0.1).timeout
	return cond.call()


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

	# The movement proof runs at the END (before the report): a mid-run
	# window can land on a stationary slice (attacker aiming at the dummy
	# or waiting out the leash) and produce a false zero.
	if _dummy_net_id == 0:
		_errors.append("no vio el spawn del golem")
	elif _dummy_health_q >= 255:
		_errors.append("vida del golem nunca bajó (health_q=%d)" % _dummy_health_q)

	# M5 fortress acceptance: wait for the attacker's capture, contest it
	# and break the gate while it holds the circle.
	if not await _run_fortress_observer_phase():
		_finish(1)
		return

	# The attacker leaves after its checks: the despawn must replicate.
	var saw_despawn: bool = await _wait_until(func() -> bool: return _despawn_seen,
			DESPAWN_TIMEOUT_S)
	await _shot("03_after_despawn.png")
	if not saw_despawn:
		_errors.append("sin DESPAWN del compañero")

	if not _war_seen(6):
		_errors.append("el observador no vio el aviso de captura del fuerte")

	# Whole-trip movement proof (span over every sample ever recorded).
	if _peer_positions.size() < 2:
		_errors.append("sin snapshots del compañero")
	else:
		var min_x := float(_peer_positions[0]["x"])
		var max_x := min_x
		var min_z := float(_peer_positions[0]["z"])
		var max_z := min_z
		for p: Dictionary in _peer_positions:
			var px := float(p["x"])
			var pz := float(p["z"])
			min_x = minf(min_x, px)
			max_x = maxf(max_x, px)
			min_z = minf(min_z, pz)
			max_z = maxf(max_z, pz)
		var peer_moved := (max_x - min_x) + (max_z - min_z)
		print("[E2E] peer span n=%d moved=%.2f" % [_peer_positions.size(), peer_moved])
		if peer_moved < 0.3:
			_errors.append("el compañero no se movió: %s m" % str(peer_moved))

	var report: Dictionary = _base_report()
	report["peer_net_id"] = _peer_net_id
	report["peer_name"] = _peer_spawn_name
	report["peer_positions_seen"] = _peer_positions.size()
	report["dummy_health_q_min"] = _dummy_health_q
	report["despawn_peer_id"] = _despawn_peer_id
	_write_report(report)
	get_tree().quit(0 if _errors.is_empty() else 1)


## M5 fortress acceptance (observer role): enter the circle only once the
## attacker holds it (contesting the capture), leave through the north lane
## and batter the gate from the north of the opening, all while collecting
## the broadcast WAR notices (started/contested/gate/captured).
func _run_fortress_observer_phase() -> bool:
	if not await _wait_until(func() -> bool: return _fort_net_id != 0, 10.0):
		_errors.append("la fortaleza no apareció para el observador")
		return false
	var circle: Dictionary = _capture_circle()
	var center: Vector3 = circle["center"]
	var attacker_realm: int = 3 - _own_realm() # two realms:1 <-> 2

	# Wait until the attacker's realm is capturing (never start it ourselves).
	var started: bool = await _wait_until(func() -> bool: return _fort_state_latest() != null and _fort_state_latest().phase == FortressState.Phase.CAPTURING and _fort_state_latest().capture_realm == attacker_realm, 120.0)
	if not started:
		_errors.append("el atacante nunca comenzó la captura")
		return false
	var hold: Vector3 = center + Vector3(2.5, 0, 1.8)
	if not await _walk_to(hold, 0.4, 25.0):
		_errors.append("el observador no llegó al círculo")
		return false
	_fortress_contested = await _wait_until(func() -> bool: return (_fort_state_latest() != null and _fort_state_latest().contested) or _war_seen(4), 15.0)
	if not _fortress_contested:
		_errors.append("el observador nunca disputó la captura")

	# Leave through the north lane (skirting the circle) and go to the gate
	# from the north of the opening: every point stays >=16.2 m from the
	# bandit post and outside the capture circle once on the lane.
	if not await _walk_to(Vector3(0, center.y, 8), 2.0, 20.0):
		_errors.append("el observador no salió al norte")
	var gate: Vector3 = _gate_pos()
	if not await _walk_to(Vector3(gate.x + 1.5, center.y, 8), 1.5, 20.0):
		_errors.append("el observador no llegó al carril oeste")
	var gate_spot: Vector3 = Vector3(gate.x + 1.2, center.y, 2.5)
	if not await _walk_to(gate_spot, 0.8, 20.0):
		_errors.append("el observador no llegó a la puerta")

	# Batter the gate until it breaks (health0 on the record or the WAR
	# notice); the fort is neutral while capturing, so any realm may hit it.
	_fortress_gate_broken = await _swing_until(gate, 40.0, func() -> bool: return (_fort_state_latest() != null and _fort_state_latest().gate_health == 0) or _war_seen(5))
	if not _fortress_gate_broken:
		_errors.append("la puerta nunca se rompió")
	await _shot("08_fortress_gate.png")

	# Step away from the doorway so the capture's repair can run.
	await _walk_to(Vector3(4, center.y, 8), 2.0, 15.0)
	return _errors.is_empty()


## Creates a fresh Nakama client on a new node when the join's node is
## gone; the retained session token is reused.
func _rebuild_nakama_client() -> NakamaClient:
	var host: String = _config.nakama_address
	var port: int = NakamaFlow.DEFAULT_PORT
	var colon: int = host.rfind(":")
	if colon > 0:
		port = int(host.substr(colon + 1))
		host = host.substr(0, colon)
	if host.is_empty():
		return null
	var node: Node = load("res://addons/com.heroiclabs.nakama/Nakama.gd").new()
	_online.add_child(node)
	var client: NakamaClient = node.create_client(NakamaFlow.SERVER_KEY, host, port, "http")
	NakamaFlow.last_nakama = node
	NakamaFlow.last_client = client
	print("[E2E] Nakama client rebuilt on a fresh node")
	return client


## Calls a Nakama RPC and returns the parsed inner payload, or the gRPC
## error code (>0) as a second value when the server refused (the quest
## prerequisite probe asserts on it).
func _rpc_quest_code(id: String, payload: Dictionary) -> Dictionary:
	var session = NakamaFlow.last_session
	if session == null:
		_errors.append("sin sesión Nakama para " + id)
		return {"data": null, "code": -1}
	var client = NakamaFlow.last_client
	if client == null or not is_instance_valid(client) \
			or not is_instance_valid(NakamaFlow.last_nakama):
		client = _rebuild_nakama_client()
		if client == null:
			return {"data": null, "code": -1}
	var resp = await client.rpc_async(session, id, JSON.stringify(payload))
	if resp == null:
		_errors.append("%s sin respuesta" % id)
		return {"data": null, "code": -1}
	if resp.is_exception():
		var exc = resp.get_exception()
		return {"data": null, "code": int(exc.grpc_status_code)}
	var inner: Variant = JSON.parse_string(str(resp.payload))
	if typeof(inner) != TYPE_DICTIONARY:
		_errors.append("%s payload ilegible: %s" % [id, str(resp.payload)])
		return {"data": null, "code": -1}
	return {"data": inner, "code": 0}


## M5-4 acceptance (attacker role): accept the closed-loop quest before the
## fortress phase (its kill drives the progress) and prove the chained quest
## is refused until the prerequisite is completed.
func _run_quest_phase() -> bool:
	var character_id: String = "char-" + _config.display_name
	var res: Dictionary = await _rpc_quest_code("accept_quest",
			{"character_id": character_id, "quest_id": "ford_captain_felled"})
	var code: int = int(res["code"])
	if code != 0:
		_errors.append("accept_quest falló con código %d" % code)
		return false
	var accepted: Variant = res["data"]
	_quest_accepted = accepted != null and bool(accepted.get("ok", false))
	if not _quest_accepted:
		_errors.append("accept_quest no confirmó")
		return false

	# The chained fort quest must be refused while the prerequisite is open.
	res = await _rpc_quest_code("accept_quest",
			{"character_id": character_id, "quest_id": "fort_conquer"})
	code = int(res["code"])
	_quest_prereq_denied = code == 9 # FAILED_PRECONDITION
	if not _quest_prereq_denied:
		_errors.append("fort_conquer aceptado sin prerequisito (código %d)" % code)
	return _errors.is_empty()


## Calls a Nakama RPC over the retained session; returns the parsed inner
## payload or null (errors are appended).
func _rpc_progression(id: String, payload: Dictionary) -> Variant:
	var session = NakamaFlow.last_session
	if session == null:
		_errors.append("sin sesión Nakama para " + id)
		return null
	var client = NakamaFlow.last_client
	# Self-heal: a later flow step may have freed the join's Nakama node
	# (the HTTP adapter is its child); the session token outlives it.
	if client == null or not is_instance_valid(client) 			or not is_instance_valid(NakamaFlow.last_nakama):
		client = _rebuild_nakama_client()
		if client == null:
			_errors.append("sin cliente Nakama para " + id)
			return null
	var resp = await client.rpc_async(session, id, JSON.stringify(payload))
	if resp == null:
		_errors.append("%s sin respuesta" % id)
		return null
	if resp.is_exception():
		_errors.append("%s falló: %s" % [id, str(resp.get_exception())])
		return null
	var inner: Variant = JSON.parse_string(str(resp.payload))
	if typeof(inner) != TYPE_DICTIONARY:
		_errors.append("%s payload ilegible: %s" % [id, str(resp.payload)])
		return null
	return inner


## M5-3 acceptance (attacker role): get_profile (server-created defaults),
## wait until the zone's kill grants settle into Storage, submit the equip
## intent and read the result back — the client never sends XP/gold/level.
func _run_progression_phase() -> bool:
	var character_id: String = "char-" + _config.display_name
	var prof: Variant = await _rpc_progression("get_profile",
			{"character_id": character_id, "character_name": _config.display_name,
				"realm": int(_config.realm)})
	if prof == null:
		return false
	_progression_read = true
	# The profile is created here, but the fortress phase's kill grants may
	# already have settled (both phases run before this one): assert the
	# shape, not a zero baseline (the script resets storage for cross-run
	# cleanliness).
	if int(prof.get("level", 0)) < 1:
		_errors.append("perfil inicial ilegal: level=%s" % str(prof.get("level")))
	if len(prof.get("items", [])) < 3:
		_errors.append("perfil inicial sin objetos de inicio")

	# The captain kill (and any guard) must reach Storage through the zone's
	# HMAC settle path.
	var deadline: float = Time.get_ticks_msec() / 1000.0 + 20.0
	while Time.get_ticks_msec() / 1000.0 < deadline:
		prof = await _rpc_progression("get_profile", {"character_id": character_id})
		if prof != null and int(prof.get("xp_total", 0)) > 0:
			break
		await get_tree().create_timer(0.5).timeout
	if prof == null or int(prof.get("xp_total", 0)) <= 0:
		_errors.append("las recompensas de combate nunca llegaron a Storage")
		await _shot("09_progression_fail.png")
		return false
	_progression_settled = true
	_progression_xp = int(prof["xp_total"])

	# Equip intent: only the item uid travels; the server validates level,
	# slot and ownership and decides the outcome.
	var sword_uid: int = -1
	for raw in prof.get("items", []):
		var item: Dictionary = raw
		if item.get("def_id") == "rusty_sword":
			sword_uid = int(item.get("uid", -1))
	if sword_uid < 0:
		_errors.append("sin espata inicial en la bolsa")
		return false
	var equipped: Variant = await _rpc_progression("equip_item",
			{"character_id": character_id, "item_uid": sword_uid})
	if equipped == null:
		return false
	prof = await _rpc_progression("get_profile", {"character_id": character_id})
	if prof == null:
		return false
	for raw in prof.get("items", []):
		var item: Dictionary = raw
		if item.get("def_id") == "rusty_sword" and int(item.get("container", 0)) == 1:
			_progression_equipped = true
	if not _progression_equipped:
		_errors.append("la equipada no se reflejó en el perfil")
	await _shot("09_progression.png")

	# M5-4: the fortress phase killed the captain; the server must have
	# advanced the quest from that authoritative event. Claim it and read
	# the reward values the SERVER returns (never client-supplied).
	var quests: Variant = (await _rpc_quest_code("get_quests",
			{"character_id": character_id}))["data"]
	if quests == null:
		return false
	var complete := false
	for raw in quests.get("active", []):
		var entry: Dictionary = raw
		if entry.get("quest_id") == "ford_captain_felled" and entry.get("complete") == false:
			# still running: poll briefly for the kill event to land
			pass
		elif entry.get("quest_id") == "ford_captain_felled" and entry.get("complete") == true:
			complete = true
	if not complete:
		var questDeadline: float = Time.get_ticks_msec() / 1000.0 + 15.0
		while Time.get_ticks_msec() / 1000.0 < questDeadline and not complete:
			await get_tree().create_timer(0.4).timeout
			quests = (await _rpc_quest_code("get_quests",
					{"character_id": character_id}))["data"]
			if quests == null:
				return false
			for raw in quests.get("active", []):
				var entry: Dictionary = raw
				if entry.get("quest_id") == "ford_captain_felled" and entry.get("complete") == true:
					complete = true
	if not complete:
		_errors.append("la misión nunca completó con el evento de la zona")
		return false

	var claimRes: Dictionary = await _rpc_quest_code("claim_quest",
			{"character_id": character_id, "quest_id": "ford_captain_felled"})
	var claimCode: int = int(claimRes["code"])
	var claim: Variant = claimRes["data"]
	if claimCode != 0:
		_errors.append("claim_quest falló con código %d" % claimCode)
		return false
	_quest_xp = int(claim.get("xp_gained", 0))
	if _quest_xp <= 0 or int(claim.get("gold_gained", 0)) <= 0:
		_errors.append("recompensa de misión ilegítima: %s" % str(claim))
		return false
	_quest_claimed = true

	# Duplicate claim is refused (ALREADY_EXISTS=6).
	var dupRes: Dictionary = await _rpc_quest_code("claim_quest",
			{"character_id": character_id, "quest_id": "ford_captain_felled"})
	claimCode = int(dupRes["code"])
	if claimCode != 6:
		_errors.append("claim duplicado aceptado (código %d)" % claimCode)
	await _shot("09_quest_claim.png")
	return _errors.is_empty()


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
		# M5 fortress acceptance (both roles).
		"fortress_started": _fortress_started,
		"fortress_contested": _fortress_contested,
		"fortress_captured": _fortress_captured,
		"fortress_progress_grew": _fortress_progress_grew,
		"fortress_gate_broken": _fortress_gate_broken,
		"fortress_gate_repaired": _fortress_gate_repaired,
		"fortress_war": _war_events,
		# M5-3 progression (attacker role).
		"progression_read": _progression_read,
		"progression_settled": _progression_settled,
		"progression_equipped": _progression_equipped,
		"progression_xp": _progression_xp,
		# M5-4 quests (attacker role).
		"quest_accepted": _quest_accepted,
		"quest_prereq_denied": _quest_prereq_denied,
		"quest_claimed": _quest_claimed,
		"quest_xp": _quest_xp,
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
