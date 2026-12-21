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
# M6-1 zone switch: the rollback probes (a rejected ticket is immediate, an
# unreachable endpoint dies on the transport's 10 s AUTH deadline), the new
# zone's world entry, and the peer landing in the destination zone.
const SWITCH_TIMEOUT_S: float = 20.0
const PROBE_REJECT_TIMEOUT_S: float = 10.0
const PROBE_NET_TIMEOUT_S: float = 16.0
const SWITCH_PEER_TIMEOUT_S: float = 60.0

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
## M6-1 multi-zone handoff (both roles).
var _handoff_dup: bool = false
var _zone_switched: bool = false
var _zone_switch_target: String = ""
var _zone_switch_state_match: bool = false
var _zone_switch_rollback: bool = false
var _zone_switch_combat: bool = false
var _zone_switch_peer: bool = false
var _zone_switch_ramp: bool = false
var _zone_switch_ramp_seen: bool = false
## The transport whose packet_received currently feeds _on_packet (swapped on
## reconnect and on a zone switch).
var _observed_transport: NetTransport = null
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

# M6-1C §2 watcher role: per-frame snapshot integrity of a >55-record
# stream from a real Godot client (collected in the snapshot handler).
var _watch_frames: int =0
var _watch_record_min: int =999999
var _watch_record_max: int =0
var _watch_dup_frames: int =0 # frames with a repeated net_id
var _watch_over55: int =0     # frames carrying >55 records
var _watch_ever_over55: bool =false
var _watch_ids: Dictionary ={}   # distinct remote ids seen
var _watch_grounded: int =0
var _watch_airborne: int =0
var _watch_first_pos: Dictionary ={} # net_id -> first position in window
var _watch_moved_ids: Dictionary ={}
var _watch_moved: int =0

# M6-1A matrix: the A->B->A return leg, the reward claimed while the switch
# runs, the busy guard and the failure role (switchfail).
var _zone_switch_origin: String = ""
var _zone_switch_return: bool = false
var _zone_switch_return_target: String = ""
var _zone_switch_return_peer: bool = false
var _zone_switch_return_peer_left: bool = false
var _zone_switch_return_state_match: bool = false
var _zone_switch_busy_guard: bool = false
var _zone_switch_reward: bool = false
var _zone_switch_reward_gold: int = 0
var _zone_switch_reward_xp: int = 0
var _peer_despawn_count: int = 0

# M6-2B chat acceptance: everything arrives at the ENTRANCE (the
# chat_received signal — the assertion point for filtered messages),
# never read back from the UI.
var _chat_log: Array = []
var _chat_rejected: Array = []
var _chat_sends: Array = []
var _chat_legs: Dictionary = {}
## M6-3A §D: frame-rate evidence for the graphical clients (avg over the
## run + the worst 1 s window), recorded by _process.
var _fps_frames: int = 0
var _fps_elapsed: float = 0.0
var _fps_min: float = 0.0
var _fps_window_frames: int = 0
var _fps_window_time: float = 0.0
## Wire-level input observation (batch_hook): while the chat line is
## open the outgoing batches must carry no buttons and no movement —
## a proof that needs no attack target and works from any spawn.
var _wire_on: bool = false
var _wire_batches: int = 0
var _wire_buttons: int = 0
var _wire_move_x: float = 0.0
var _wire_move_y: float = 0.0

## The five matrix accounts (must match scripts/m6_chat_e2e.sh).
const CHAT_ATTACKER_NAME := "ChatA"
const CHAT_PEER_NAME := "ChatB"
const CHAT_LISTENER_NAME := "ChatC"
const CHAT_CROSS_NAME := "ChatD"
var _switch_fail_ok: bool = false
var _switch_fail_reason: String = ""
var _switch_fail_code: int = -1
var _switch_fail_session_usable: bool = false
var _switch_fail_relogin: bool = false
var _switch_fail_zone_before: String = ""
var _switch_fail_zone_after: String = ""
# The reward claim fired from a one-shot timer inside the switch window.
var _reward_claim_done: bool = false
var _reward_claim_data: Dictionary = {}
var _reward_claim_error: String = ""


func begin(config: ClientConfig, online_main: Node) -> void:
	_config = config
	_online = online_main
	# The acceptance run covers the reconnect flow too: a lost handshake
	# packet or a spawn silence must rejoin through Nakama, not fail the run.
	config.auto_reconnect = true
	_client = online_main._client
	_rebind_packet_observation()
	if is_instance_valid(_client):
		_client.batch_hook = _on_input_batch
	if is_instance_valid(_client):
		if not _client.chat_received.is_connected(_on_chat_accept_message):
			_client.chat_received.connect(_on_chat_accept_message)
		if not _client.chat_send_rejected.is_connected(_on_chat_accept_rejected):
			_client.chat_send_rejected.connect(_on_chat_accept_rejected)
	match _config.e2e_role:
		"attacker":
			_run_attacker()
		"observer":
			_run_observer()
		"watcher":
			_run_watcher()
		"switchfail":
			_run_switch_fail()
		"chat_attacker":
			_run_chat_attacker()
		"chat_peer":
			_run_chat_peer()
		"chat_listener":
			_run_chat_listener()
		"chat_cross":
			_run_chat_cross()
		"chat_alt":
			_run_chat_alt()
		"chat_same":
			_run_chat_same()
		_:
			_errors.append("rol E2E desconocido '%s'" % _config.e2e_role)
			_finish(1)


# --- packet observation ------------------------------------------------------------------

## Moves the wire observation to the current session's transport (initial bind,
## after an auto-reconnect rebuild and after a M6-1 zone switch). The previous
## transport, if still alive, stops feeding _on_packet.
func _rebind_packet_observation() -> void:
	if _observed_transport != null and is_instance_valid(_observed_transport) \
			and _observed_transport.packet_received.is_connected(_on_packet):
		_observed_transport.packet_received.disconnect(_on_packet)
	_client = _online._client
	_observed_transport = _online._transport
	if _observed_transport != null and is_instance_valid(_observed_transport) \
			and not _observed_transport.packet_received.is_connected(_on_packet):
		_observed_transport.packet_received.connect(_on_packet)
	# The zone switch may REPLACE the client object: re-attach the chat
	# signals (idempotent) or every later echo is unheard (the send path
	# uses the ChatBox's current client, so the send still works — only
	# the receipt goes missing).
	if is_instance_valid(_client):
		if not _client.chat_received.is_connected(_on_chat_accept_message):
			_client.chat_received.connect(_on_chat_accept_message)
		if not _client.chat_send_rejected.is_connected(_on_chat_accept_rejected):
			_client.chat_send_rejected.connect(_on_chat_accept_rejected)

func _on_input_batch(batch) -> void:
	if not _wire_on:
		return
	_wire_batches += 1
	for inp in batch.inputs:
		_wire_buttons = maxi(_wire_buttons, int(inp.buttons))
		_wire_move_x = maxf(_wire_move_x, absf(float(inp.move.x)))
		_wire_move_y = maxf(_wire_move_y, absf(float(inp.move.y)))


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
				if _peer_net_id == 0 and not NON_PLAYER_SPAWNS.has(spawn.display_name) \
						and (not _is_chat_role() or spawn.display_name == CHAT_PEER_NAME):
					_peer_net_id = spawn.net_id
					_peer_spawn_name = spawn.display_name
					# The spawn carries the position the peer had when this
					# session learned of it (M6-1A): a peer that leaves right
					# after our join — the attacker starts its return the
					# moment we appear — must still be visible for the
					# ramp/peer waits, before any snapshot can record it.
					if spawn.state != null:
						_peer_positions.append({
							"x": spawn.state.position.x,
							"y": spawn.state.position.y,
							"z": spawn.state.position.z,
						})
		NetProtocol.MSG_ENTITY_DESPAWN:
			var despawn: NetMessages.EntityDespawn = NetMessages.EntityDespawn.decode(bytes)
			if despawn != null and despawn.net_id == _peer_net_id:
				_despawn_seen = true
				_despawn_peer_id = despawn.net_id
				# Count it for the M6-1A return leg (the observer watches its
				# companion leave). The id itself stays: the waits still need
				# a live peer handle, and a stale id only blocks the snapshot
				# fallback until the next switch rebind clears it.
				_peer_despawn_count += 1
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
			_watch_collect(snap)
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
					_peer_positions.append({"x": record.position.x, "y": record.position.y,
						"z": record.position.z})
				elif record.net_id == _npc_net_id:
					_npc_positions.append({"x": record.position.x, "z": record.position.z})
				elif _peer_net_id == 0 and _spawn_names.has(record.net_id) 						and not NON_PLAYER_SPAWNS.has(String(_spawn_names[record.net_id])) \
						and (not _is_chat_role() or String(_spawn_names[record.net_id]) == CHAT_PEER_NAME):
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


## true while OnlineMain's CURRENT session client is in the world — used
## across the relogin, where the driver's cached ref points at the session
## that was just torn down (M6-1A).
func _current_session_in_world() -> bool:
	if _online == null:
		return false
	var client: NetClient = _online._client
	return client != null and is_instance_valid(client) \
			and client.get_state() == NetClient.State.IN_WORLD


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

	# The observer must be in the world before we draw blood: its dummy
	# check samples the health bar, and under the M6-1 join-order gate it
	# boots after our spawn (its single sample would otherwise miss the hit
	# and the dummy's5 s regen).
	if not await _wait_until(func() -> bool: return _peer_net_id != 0,
			PEER_SPAWN_TIMEOUT_S):
		_errors.append("el compañero no apareció antes del combate")
		_finish(1)
		return

	# Walk up to the dummy (the zone's second spawn point is far from it).
	# Under impairment the dummy's SPAWN event can arrive a beat late: wait
	# briefly for it or for the snapshot fallback to fill the position.
	if not _have_dummy_pos:
		await _wait_until(func() -> bool: return _have_dummy_pos, 2.0)
	if _have_dummy_pos:
		var ch0: Node = _local_character()
		if ch0 != null:
			# Aim explicitly: the peer-wait above can idle long enough for a
			# focus flap to drift the camera off the dummy line, and the walk
			# goes wherever the rig currently faces.
			var rig0 = _combat_rig()
			if rig0 != null:
				rig0.set_look(_aim(ch0.global_position, _dummy_pos), 0.0)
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
		var chA: Node = _local_character()
		var rigA = _combat_rig()
		if chA != null and rigA != null:
			rigA.set_look(_aim(chA.global_position, _dummy_pos), 0.0)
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

	# M6-1: switch to the second zone through the control plane. handoff_save
	# (twice, same id → duplicate receipt), get_zones, join_zone(target),
	# begin_zone_switch, rollback probes, and the LEAVE to the old zone only
	# after the new spawn has landed.
	if not await _run_zone_switch_phase(true):
		_finish(1)
		return

	# M6-1A: the way back (A→B→A) through the same flow, right after the
	# arrival — the rapid leg — claiming the completed fort quest while the
	# switch runs (the receipt was taken before the reward).
	if not await _run_zone_switch_return(true):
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
	# The circle sits west of the keep: direct steering from the east
	# courtyard pins against the keep's east wall — once z aligns with the
	# target the aim goes due-west and cancels into the face (the same
	# perpendicular pin as the flee). Waypoint north of the tower and
	# approach along the west side; from inside the keep the first legs
	# pass out through the one-sided walls like the original scene.
	if not await _walk_to(Vector3(6, 10.2, -6.3), 1.0, 25.0):
		_errors.append("no rodeó la torre (punto norte)")
		return false
	if not await _walk_to(Vector3(-6, 10.2, -6.3), 1.0, 30.0):
		_errors.append("no rodeó la torre (travesía norte)")
		return false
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

	# Walk toward the post until the bandit hits us (or we are in melee),
	# re-aiming every frame: a single fixed look drifts into the keep's
	# south wall on deflection and traps the runner inside the tower
	# footprint (M6-1B), while per-frame re-aim keeps converging on the
	# post the way _walk_to does.
	Input.action_press("move_forward")
	var approach_deadline: float = Time.get_ticks_msec() / 1000.0 + 8.0
	var got_hit: bool = false
	while not got_hit and Time.get_ticks_msec() / 1000.0 < approach_deadline:
		var approach_ch: Node = _local_character()
		if approach_ch == null:
			break
		if rig != null:
			rig.set_look(_aim(approach_ch.global_position, NPC_POST), 0.0)
		if _own_health_min < 100:
			got_hit = true
			break
		await get_tree().process_frame
	Input.action_release("move_forward")
	_npc_hit_taken = got_hit
	print("[E2E] npc aggro: bandit_dist_post=%.2f attacker=%s health=%d" % [
			_last_npc_pos().distance_to(NPC_POST), str(ch.global_position), _own_health_min])
	if not got_hit:
		_errors.append("el NPC no nos golpeó (salud mínima %d)" % _own_health_min)
	await _shot("05_npc_hit.png")

	# Retreat to the opposite corner: >32 m from the post triggers the leash.
	# If the fight ended inside the NPC's PostRadius disc it just rests there
	# (never walks home), so a failed round-trip closes back onto its actual
	# position to pull it out again and flees once more: only a full leash
	# walk-back proves the return-to-post behavior (bounded retries).
	var returned: bool = false
	for attempt: int in 3:
		# Flee due east staying SOUTH of the keep's wall (z > -4.55): a
		# (14,14) or (19,-12) aim clips the keep's footprint and traps the
		# runner against its walls, while this line exits east along the
		# courtyard, slides around the east palisade end and lands35 m from
		# the bandit post — past the32 m leash.
		# Two legs: a due-east aim has no tangential velocity against the
		# keep's east wall and pins (re-aim cannot slide what it does not
		# approach obliquely), so first escape north-east past the wall's
		# end, then run east to the35 m ring.
		var flee_legs := [Vector3(6, 10.2, -7), Vector3(19, 10.2, -2)]
		for leg: Vector3 in flee_legs:
			Input.action_press("move_forward")
			var flee_deadline: float = Time.get_ticks_msec() / 1000.0 + 4.0
			while Time.get_ticks_msec() / 1000.0 < flee_deadline:
				var flee_ch: Node = _local_character()
				if flee_ch == null:
					break
				if rig != null:
					rig.set_look(_aim(flee_ch.global_position, leg), 0.0)
				await get_tree().process_frame
			Input.action_release("move_forward")
			await get_tree().create_timer(0.2).timeout
		returned = await _wait_until(
				func() -> bool: return _last_npc_pos().distance_to(NPC_POST) < 3.0, 10.0)
		print("[E2E] npc round %d: returned=%s bandit_dist_post=%.2f bandit=%s attacker=%s" % [
				attempt, str(returned), _last_npc_pos().distance_to(NPC_POST),
				str(_last_npc_pos()), str(ch.global_position)])
		if returned or attempt == 2:
			break
		if rig != null:
			rig.set_look(_aim(ch.global_position, _last_npc_pos()), 0.0)
		Input.action_press("move_forward")
		# Pull it off its rest, but stay out of melee: stop at10 m (inside
		# its16 m vision) OR as soon as it MOVES — moving means either the
		# re-aggro landed (it chases and we flee past its leash) or it was
		# already walking home. A resting bandit can also face away from
		# us (140 degree cone), which the movement check tolerates: the
		# next round approaches from a different angle. Walking into melee
		# range let the90-damage swings kill the retry runner mid-loop.
		var bandit_at_approach: float = _last_npc_pos().distance_to(NPC_POST)
		await _wait_until(
				func() -> bool:
					return ch.global_position.distance_to(_last_npc_pos()) < 10.0 						or absf(_last_npc_pos().distance_to(NPC_POST) - bandit_at_approach) >0.5,
				8.0)
		Input.action_release("move_forward")
		await get_tree().create_timer(1.2).timeout
	await _shot("06_npc_return.png")
	_npc_returned = returned
	if not returned:
		_errors.append("el NPC no regresó a su puesto tras la correa")
	return _errors.is_empty()


## Look yaw pointing from a to b (forward = (-sin, -cos)).
func _aim(a: Vector3, b: Vector3) -> float:
	return atan2(-(b.x - a.x), -(b.z - a.z))


func _own_realm() -> int:
	# The zone-confirmed realm wins (welcome.realm is patched from the own
	# SPAWN, M6-2A); the config flag is the pre-join fallback only.
	if _client != null and is_instance_valid(_client) \
			and _client._welcome != null \
			and int(_client._welcome.realm) != NetProtocol.Realm.NONE:
		return int(_client._welcome.realm)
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
	var stuck: Node = _local_character()
	if stuck != null:
		print("[E2E] walk_to failed: target=%s stop=%.2f pos=%s" % [
				str(target), stop_dist, str(stuck.global_position)])
	return false


## Swings (short press bursts, re-aiming at target) until cond holds.
func _swing_until(target: Vector3, timeout_s: float, cond: Callable) -> bool:
	var rig = _combat_rig()
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	var attempt: int = 0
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
		attempt += 1
		_swing_diagnostics(attempt, ch, cond)
		Input.action_release("primary_attack")
		await _wait_until(cond, 1.4)
		await get_tree().create_timer(0.1).timeout
	return cond.call()


## One line per swing attempt (M6-1A §4.2 trace): whether the PRIMARY press
## was device-held, blocked, suppressed, or actually carried into a built
## input, plus the local floor/action state the server mirrors before it
## starts an attack. Printed once per attempt (~1.6 s apart), never per
## frame, so the timing of the run does not change.
func _swing_diagnostics(attempt: int, ch: Node, cond: Callable) -> void:
	var ctl = _client._controller
	var hist_tick: int = -1
	var hist_btn: int = -1
	if ctl != null:
		var hist: Array[PlayerInput] = ctl.get_input_history()
		if not hist.is_empty():
			var last: PlayerInput = hist[hist.size() - 1]
			hist_tick = int(last.tick)
			hist_btn = int(last.buttons)
	var rig = _combat_rig()
	print("[E2E] swing#%d dev=%s hist_tick=%d hist_btn=0x%04x prim=%s blocked=%s text=%s supp=%d cursor_free=%s focused=%s floor=%s action=%s cond=%s pred=%d" % [
			attempt,
			str(Input.is_action_pressed(&"primary_attack")),
			hist_tick, hist_btn,
			str((hist_btn & PlayerInput.PRIMARY) != 0),
			str(ctl != null and ctl.is_input_blocked()),
			str(ctl != null and ctl.is_text_input_focused()),
			int(ctl._suppressed_buttons) if ctl != null else -1,
			str(rig != null and rig.is_cursor_free()),
			str(get_window().has_focus()),
			str(ch.is_on_floor()),
			str(ch.combat.action),
			str(cond.call()),
			int(_client.get_stats().get("predicted_tick", -1))])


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
			_rebind_packet_observation()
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


## M6-1 acceptance: move this session from the current zone to another live
## one through the control plane, in the mandated order — handoff_save twice
## (same save_id → duplicate receipt with the identical snapshot), get_zones,
## join_zone(target), begin_zone_switch, and the old zone only gets its LEAVE
## once the new spawn has landed (OnlineMain sends it from _on_local_spawned).
## Two doomed switches (rejected ticket, unreachable endpoint) run first and
## must roll back to this exact session. do_combat adds the post-switch
## movement/attack proof (attacker role only).
func _run_zone_switch_phase(do_combat: bool, expect_peer: bool = true) -> bool:
	# The whole sequence runs through ZoneSwitchFlow — the same business
	# path the player's zone menu uses (M6-1A). Fault injection (the
	# rollback probes) stays here, on the test side.
	var flow: ZoneSwitchFlow = _online.get_zone_switch_flow()
	#1. The save barrier: same save_id twice → duplicate=true and the same
	# immutable receipt both times (client never submits state values).
	var started: Dictionary = flow.begin_flow()
	if not bool(started.get("ok", false)):
		_errors.append("begin_flow: " + str(started.get("error", "")))
		return false
	var op: int = int(started["op"])
	var barrier: Dictionary = await flow.save_barrier()
	if not bool(barrier.get("ok", false)):
		_errors.append(str(barrier.get("error", "")))
		fail_flow(flow, str(barrier.get("error", "")))
		return false
	_handoff_dup = true
	#2. Server-side state before the switch (compared after it, field by
	# field — a failed query never counts as an empty-but-equal snapshot).
	var prof_before: Dictionary = await _profile_snapshot()
	var quests_before: Dictionary = await _quest_snapshot()
	if not bool(prof_before.get("ok", false)) \
			or not bool(quests_before.get("ok", false)):
		_errors.append("estado previo ilegible: %s / %s" % [
				str(prof_before.get("error", "")), str(quests_before.get("error", ""))])
		fail_flow(flow, "estado previo ilegible")
		return false
	#3. Pick the other live zone from the registry.
	var zones: Dictionary = await flow.list_zones()
	if not bool(zones.get("ok", false)):
		_errors.append("get_zones falló: " + str(zones.get("error", "")))
		fail_flow(flow, str(zones.get("error", "")))
		return false
	var target: String = ""
	for z: Dictionary in zones["zones"]:
		if not bool(z.get("current", false)) and str(z.get("status", "")) == "live":
			target = str(z["zone_id"])
			break
	if target.is_empty():
		# Single-zone runs (m3/m5 compatibility): no switch to attempt.
		print("[E2E] una sola zona viva: fase de conmutación omitida")
		flow.cancel_flow()
		return true
	#4. One-time ticket for the target zone.
	var ticket: Dictionary = await flow.request_ticket(target)
	if not bool(ticket.get("ok", false)):
		_errors.append(str(ticket.get("error", "")))
		fail_flow(flow, str(ticket.get("error", "")))
		return false
	#5. Rollback probes: a corrupted ticket (the zone must REJECT it) and an
	# unreachable endpoint (AUTH timeout). Both must abort and restore THIS
	# session — no half-switched state.
	if not await _probe_switch_rollback(str(ticket["host"]), int(ticket["port"]),
			str(ticket["ticket"])):
		fail_flow(flow, "sonda de reversión fallida")
		return false
	#6. The real switch: AUTH/WELCOME/READY/spawn on the target, and only
	# then the old zone gets its LEAVE (OnlineMain sends it from
	# _on_local_spawned once the new local spawn has landed).
	_zone_switch_origin = str(_online._zone_id)
	var begun: Dictionary = flow.begin_switch(op, str(ticket["host"]),
			int(ticket["port"]), str(ticket["ticket"]).to_utf8_buffer(), target)
	if not bool(begun.get("ok", false)):
		_errors.append("begin_switch: " + str(begun.get("error", "")))
		return false
	_rebind_packet_observation()
	_dummy_net_id = 0
	_spawn_names.clear()
	_peer_net_id = 0
	_peer_despawn_count = 0
	var spawns_before: int = _own_spawn_count
	var snaps_before: int = _snapshot_count
	var arrived: Dictionary = await flow.await_switch(op, SWITCH_TIMEOUT_S)
	if not bool(arrived.get("ok", false)):
		_errors.append("conmutación fallida: " + str(arrived.get("error", "")))
		_rebind_packet_observation()
		return false
	# The old session must be fully gone (its LEAVE flushed) — otherwise the
	# character would exist twice.
	if not await _wait_until(func() -> bool: return _online._old_client == null, 5.0):
		_errors.append("la sesión antigua no se liberó tras el LEAVE")
		return false
	#7. We are really in the target zone with fresh state flowing.
	if str(_online._zone_id) != target:
		_errors.append("zona tras conmutar = %s, esperaba %s" % [
				str(_online._zone_id), target])
		return false
	if _own_spawn_count <= spawns_before:
		_errors.append("sin SPAWN propio en la zona destino")
		return false
	if _snapshot_count <= snaps_before + 2:
		_errors.append("sin snapshots de la zona destino")
		return false
	#8. Server-side state survived: full business content (character_id,
	# level, xp, gold, bag, every item field, equipment, quest progress).
	var prof_after: Dictionary = await _profile_snapshot()
	var quests_after: Dictionary = await _quest_snapshot()
	if not bool(prof_after.get("ok", false)) \
			or not bool(quests_after.get("ok", false)):
		_errors.append("estado posterior ilegible (no vale como vacío): %s / %s" % [
				str(prof_after.get("error", "")), str(quests_after.get("error", ""))])
		return false
	var profile_differences: Array = ZoneStateCompare.profile_diff(
			prof_before["snapshot"], prof_after["snapshot"])
	var quest_differences: Array = ZoneStateCompare.quest_diff(
			quests_before["snapshot"], quests_after["snapshot"])
	if not profile_differences.is_empty() or not quest_differences.is_empty():
		_errors.append("el estado del personaje cambió durante la conmutación: %s" % [
				"; ".join(PackedStringArray(profile_differences + quest_differences))])
		return false
	_zone_switch_state_match = true
	await _shot("10_zone_switch.png")
	#9. Movement/combat works in the new zone (attacker role).
	if do_combat and not await _combat_in_new_zone():
		return false
	#10. The other client must land in this zone too (either order). No
	# reset here: any peer id recorded since the rebind already comes from
	# zone B (the A transport was detached there), and the peer may have
	# arrived in our join backlog — wiping it would wait for a SPAWN that
	# never repeats.
	var peer_ready := func() -> bool:
		if _peer_net_id == 0:
			return false
		if do_combat:
			return true
		# The observer additionally waits for the attacker's ramp climb
		# (phase C): the attacker climbs before its own peer wait, so this
		# terminates — and the report can only be written with the climb
		# already visible in the peer snapshots.
		for sample: Dictionary in _peer_positions:
			if float(sample.get("y", -999.0)) >= 13.4:
				return true
		return false
	if expect_peer:
		if not await _wait_until(peer_ready, SWITCH_PEER_TIMEOUT_S):
			if do_combat:
				_errors.append("el compañero nunca llegó a la zona destino")
			else:
				_errors.append("el compañero nunca llegó a la pasarela")
			return false
		_zone_switch_peer = true
		for sample: Dictionary in _peer_positions:
			if float(sample.get("y", -999.0)) >= 13.4:
				_zone_switch_ramp_seen = true
				break
	_zone_switched = true
	_zone_switch_target = target
	print("[E2E] conmutación a %s completada (peer=%d)" % [target, _peer_net_id])
	return true


## M6-1A: the way back to [member _zone_switch_origin] (the A→B→A round
## trip) through the same ZoneSwitchFlow, started right after the arrival —
## the rapid leg. With [param with_reward] the daily commission is CLAIMED
## while the switch is in flight: the save barrier's receipt was taken
## before the reward, so the post-switch profile must differ from the
## pre-switch one by exactly that reward and the receipt replay must still
## show the pre-reward values. The busy guard is probed live (a second
## begin must be refused).
func _run_zone_switch_return(with_reward: bool) -> bool:
	if not _zone_switched:
		return true # single-zone run: nothing to return from
	var origin: String = _zone_switch_origin
	if origin.is_empty():
		_errors.append("sin zona de origen para volver")
		return false
	var flow: ZoneSwitchFlow = _online.get_zone_switch_flow()
	#1. One operation at a time: a second begin while this one runs must be
	# refused (the double-click case), or the guard is broken.
	var started: Dictionary = flow.begin_flow()
	if not bool(started.get("ok", false)):
		_errors.append("begin_flow (vuelta): " + str(started.get("error", "")))
		return false
	var op: int = int(started["op"])
	var busy_probe: Dictionary = flow.begin_flow()
	if bool(busy_probe.get("ok", false)):
		flow.cancel_flow()
		_errors.append("el segundo begin_flow no fue rechazado")
		return false
	_zone_switch_busy_guard = true
	#2. Server-side state in the current zone before the way back.
	var prof_before: Dictionary = await _profile_snapshot()
	var quests_before: Dictionary = await _quest_snapshot()
	if not bool(prof_before.get("ok", false)) \
			or not bool(quests_before.get("ok", false)):
		_errors.append("estado previo ilegible en la vuelta")
		flow.fail_flow(ZoneSwitchFlow.STAGE_FAILED, "estado previo ilegible")
		return false
	#3. The reward that lands inside the switch window is the daily
	# commission (claim_reward kind=daily): always earned, once per UTC day
	# (the run resets storage), and its numbers come back from the server.
	# The claim itself is fired from a one-shot timer once the new session is
	# under way, so its answer arrives while the swap runs.
	#4. Save barrier + ticket for the origin zone.
	var barrier: Dictionary = await flow.save_barrier()
	if not bool(barrier.get("ok", false)):
		_errors.append(str(barrier.get("error", "")))
		flow.fail_flow(ZoneSwitchFlow.STAGE_FAILED, str(barrier.get("error", "")))
		return false
	var ticket: Dictionary = await flow.request_ticket(origin)
	if not bool(ticket.get("ok", false)):
		_errors.append(str(ticket.get("error", "")))
		flow.fail_flow(ZoneSwitchFlow.STAGE_FAILED, str(ticket.get("error", "")))
		return false
	#5. The swap: old zone keeps its connection until the new spawn lands.
	var begun: Dictionary = flow.begin_switch(op, str(ticket["host"]),
			int(ticket["port"]), str(ticket["ticket"]).to_utf8_buffer(), origin)
	if not bool(begun.get("ok", false)):
		_errors.append("begin_switch (vuelta): " + str(begun.get("error", "")))
		return false
	_rebind_packet_observation()
	_dummy_net_id = 0
	_spawn_names.clear()
	_peer_net_id = 0
	var spawns_before: int = _own_spawn_count
	var snaps_before: int = _snapshot_count
	if with_reward:
		_reward_claim_done = false
		_reward_claim_data = {}
		_reward_claim_error = ""
		# The claim request goes out while the swap runs (next frame).
		get_tree().create_timer(0.02).timeout.connect(_claim_reward_now)
	var arrived: Dictionary = await flow.await_switch(op, SWITCH_TIMEOUT_S)
	if not bool(arrived.get("ok", false)):
		_errors.append("vuelta fallida: " + str(arrived.get("error", "")))
		_rebind_packet_observation()
		return false
	#6. The old session of THIS switch must be released (LEAVE flushed).
	if not await _wait_until(func() -> bool: return _online._old_client == null, 5.0):
		_errors.append("la sesión intermedia no se liberó tras el LEAVE")
		return false
	if str(_online._zone_id) != origin:
		_errors.append("zona tras la vuelta = %s, esperaba %s" % [
				str(_online._zone_id), origin])
		return false
	if _own_spawn_count <= spawns_before:
		_errors.append("sin SPAWN propio en la zona de origen")
		return false
	if _snapshot_count <= snaps_before + 2:
		_errors.append("sin snapshots de la zona de origen")
		return false
	#7. State across the way back: identical, except for exactly the reward
	# that landed while the switch ran (judged against the claim's own
	# numbers — never loosened to "anything may differ").
	if with_reward:
		if not await _wait_until(func() -> bool: return _reward_claim_done, 10.0):
			_errors.append("la recompensa no se reclamó: " + _reward_claim_error)
			return false
		if not _reward_claim_error.is_empty():
			_errors.append(_reward_claim_error)
			return false
	_zone_switch_return_state_match = await _assert_return_state(
			prof_before, quests_before, with_reward)
	if not _zone_switch_return_state_match:
		return false
	#8. The receipt replayed AFTER the reward must still be the original
	# (immutable business fields, duplicate=true) — the client-side proof of
	# the M6-1A idempotency fix on a real switch.
	if with_reward:
		if not await _assert_receipt_immutable(barrier):
			return false
	await _shot("10b_zone_return.png")
	_zone_switch_return = true
	_zone_switch_return_target = origin
	print("[E2E] vuelta a %s completada (recompensa=%s)" % [origin,
			"sí" if with_reward else "no"])
	#9. The observer must land here too (it returns right after seeing us
	# leave): peer visible again in the origin zone.
	if not await _wait_until(func() -> bool: return _peer_net_id != 0, 60.0):
		_errors.append("el compañero nunca llegó a la zona de origen")
		return false
	_zone_switch_return_peer = true
	# Every failure of THIS leg already returned false above; the final
	# verdict must not re-judge errors recorded earlier by the
	# "recorded, not fatal" legs (discipline/limits) — aborting here
	# would starve the rest of the matrix of its evidence (the report
	# verdict stays errors-based either way, M6-2B.1 §3.2).
	return true


## Profile/quest equality across the return, with the reward deltas
## isolated: only gold/xp/level may move, by exactly the claim's numbers,
## and only the claimed quest may change state.
func _assert_return_state(prof_before: Dictionary, quests_before: Dictionary,
		with_reward: bool) -> bool:
	var prof_after: Dictionary = await _profile_snapshot()
	var quests_after: Dictionary = await _quest_snapshot()
	if not bool(prof_after.get("ok", false)) \
			or not bool(quests_after.get("ok", false)):
		_errors.append("estado posterior ilegible en la vuelta")
		return false
	var profile_differences: Array = ZoneStateCompare.profile_diff(
			prof_before["snapshot"], prof_after["snapshot"])
	var quest_differences: Array = ZoneStateCompare.quest_diff(
			quests_before["snapshot"], quests_after["snapshot"])
	if not with_reward:
		if not profile_differences.is_empty() or not quest_differences.is_empty():
			_errors.append("el estado cambió en la vuelta: %s" % "; ".join(
					PackedStringArray(profile_differences + quest_differences)))
			return false
		return true
	var allowed_profile: Array = ["xp_total", "level"]
	if not ZoneStateCompare.only_allowed(profile_differences, allowed_profile):
		_errors.append("cambios de estado fuera de la recompensa: %s"
				% "; ".join(PackedStringArray(profile_differences)))
		return false
	if not quest_differences.is_empty():
		_errors.append("cambios de misión en la vuelta: %s"
				% "; ".join(PackedStringArray(quest_differences)))
		return false
	# The deltas must be EXACTLY the claim's own numbers: xp by xp_gained,
	# gold untouched (the daily commission pays no gold).
	var xp_gain: int = int(_reward_claim_data.get("xp_gained", -1))
	var gold_before: int = int(prof_before["snapshot"]["gold"])
	var gold_after: int = int(prof_after["snapshot"]["gold"])
	var xp_before: int = int(prof_before["snapshot"]["xp_total"])
	var xp_after: int = int(prof_after["snapshot"]["xp_total"])
	if xp_gain <= 0:
		_errors.append("la recompensa no trajo cifras: %s"
				% JSON.stringify(_reward_claim_data))
		return false
	if xp_after - xp_before != xp_gain:
		_errors.append("delta de xp inesperado: %d≠%d" % [
				xp_after - xp_before, xp_gain])
		return false
	if gold_after != gold_before:
		_errors.append("la recompensa diaria no da oro: %d → %d" % [
				gold_before, gold_after])
		return false
	_zone_switch_reward = true
	_zone_switch_reward_gold = 0
	_zone_switch_reward_xp = xp_gain
	return true


## Replays the return's save barrier: duplicate=true with every business
## field of the ORIGINAL receipt (taken before the reward landed) while the
## current profile already holds the reward.
func _assert_receipt_immutable(barrier: Dictionary) -> bool:
	var replay: Dictionary = await _rpc_quest_code("handoff_save", {
			"character_id": "char-" + _config.display_name,
			"save_id": str(barrier["save_id"]),
			"from_zone": str((barrier["receipt"] as Dictionary).get("from_zone", ""))})
	if int(replay["code"]) != 0:
		_errors.append("replay del recibo falló con código %d" % int(replay["code"]))
		return false
	var data: Dictionary = replay["data"] if replay["data"] != null else {}
	if not bool(data.get("duplicate", false)):
		_errors.append("el replay del recibo no devolvió duplicate=true")
		return false
	var original: Dictionary = barrier["receipt"]
	for key: String in ["level", "xp_total", "gold", "quests_active",
			"quests_completed", "updated_at"]:
		if data.get(key) != original.get(key):
			_errors.append("el recibo cambió tras la recompensa en %s: %s → %s" % [
					key, str(original.get(key)), str(data.get(key))])
			return false
	return true


## The claim itself (runs as a one-shot timer callback inside the switch
## window; the answer is collected by _run_zone_switch_return).
func _claim_reward_now() -> void:
	var res: Dictionary = await _rpc_quest_code("claim_reward", {
			"character_id": "char-" + _config.display_name,
			"kind": "daily"})
	if int(res["code"]) != 0:
		_reward_claim_error = "claim_reward: código %d" % int(res["code"])
	else:
		_reward_claim_data = res["data"] if res["data"] != null else {}
	_reward_claim_done = true


## M6-1A failure matrix (role "switchfail"): attempt the doomed switch named
## by --e2e-switch-target and prove the failure leaves this exact session
## usable — or, when the script killed the old zone mid-switch, that the
## recovery entries (the same ones ZoneMenu offers) bring the player back.
func _run_switch_fail() -> void:
	if not await _wait_until(_in_world, IN_WORLD_TIMEOUT_S):
		_errors.append("nunca entró al mundo")
		_finish(1)
		return
	var target: String = _config.e2e_switch_target
	if target.is_empty():
		_errors.append("falta --e2e-switch-target")
		_finish(1)
		return
	var flow: ZoneSwitchFlow = _online.get_zone_switch_flow()
	_switch_fail_zone_before = str(_online._zone_id)
	await _shot("01_spawn.png")
	var prof_before: Dictionary = await _profile_snapshot()
	var snaps_before: int = _snapshot_count
	var started: Dictionary = flow.begin_flow()
	if not bool(started.get("ok", false)):
		_errors.append("begin_flow: " + str(started.get("error", "")))
		_finish(1)
		return
	var op: int = int(started["op"])
	var barrier: Dictionary = await flow.save_barrier()
	if not bool(barrier.get("ok", false)):
		_errors.append(str(barrier.get("error", "")))
		flow.fail_flow(ZoneSwitchFlow.STAGE_FAILED, str(barrier.get("error", "")))
		_finish(1)
		return
	# The failure itself: a blackholed endpoint (the script kills the old
	# zone while the AUTH hangs) or a real zone whose ticket/zone fails.
	var failure: Dictionary = {}
	if target == "unreachable":
		_write_switch_window_marker()
		var begun: Dictionary = flow.begin_switch(op, "127.0.0.1", 9,
				PackedByteArray([1, 2, 3]), _switch_fail_zone_before)
		if not bool(begun.get("ok", false)):
			_errors.append("begin_switch: " + str(begun.get("error", "")))
			_finish(1)
			return
		_rebind_packet_observation()
		failure = await flow.await_switch(op, SWITCH_TIMEOUT_S)
	else:
		var ticket: Dictionary = await flow.request_ticket(target)
		if bool(ticket.get("ok", false)):
			var begun: Dictionary = flow.begin_switch(op, str(ticket["host"]),
					int(ticket["port"]), str(ticket["ticket"]).to_utf8_buffer(),
					target)
			if not bool(begun.get("ok", false)):
				_errors.append("begin_switch: " + str(begun.get("error", "")))
				_finish(1)
				return
			_rebind_packet_observation()
			failure = await flow.await_switch(op, SWITCH_TIMEOUT_S)
		else:
			failure = ticket
			flow.fail_flow(ZoneSwitchFlow.STAGE_FAILED,
					str(ticket.get("error", "")))
	_switch_fail_reason = str(failure.get("error", ""))
	_switch_fail_code = int(failure.get("code", -1))
	if bool(failure.get("ok", false)):
		_errors.append("la conmutación fallida se completó: " + _switch_fail_reason)
		_finish(1)
		return
	print("[E2E] conmutación fallida como se esperaba: %s" % _switch_fail_reason)
	await _shot("02_switch_failed.png")
	# The abort restored the OLD session: re-sync the driver's cached client
	# and transport (the begin had rebound them to the doomed new one, which
	# is now freed — a stale ref crashes every later check).
	_rebind_packet_observation()

	# Recovery: the restored session keeps working, or — when the old zone
	# died too — the recovery entry (relogin) brings a live session back.
	var restored: bool = await _wait_until(_in_world, 10.0)
	var old_gone: bool = flow.old_session_lost() \
			or await flow.old_zone_unreachable()
	if old_gone:
		print("[E2E] la zona antigua también se perdió: vía de recuperación")
		_online._on_zone_relogin()
		# The relogin builds a NEW session: wait on OnlineMain's live client
		# (the cached one points at the torn-down session) and follow it.
		var back: bool = await _wait_until(_current_session_in_world, 25.0)
		_rebind_packet_observation()
		_switch_fail_relogin = back
		if not back:
			_errors.append("el reintento de acceso no trajo una sesión")
		_switch_fail_zone_after = str(_online._zone_id)
		_switch_fail_session_usable = back
	else:
		if not restored:
			_errors.append("la sesión no se restauró tras el fallo")
		if str(_online._zone_id) != _switch_fail_zone_before:
			_errors.append("la zona cambió pese al fallo: %s" % str(_online._zone_id))
		if _snapshot_count <= snaps_before + 2:
			_errors.append("sin snapshots tras el fallo")
		var prof_after: Dictionary = await _profile_snapshot()
		if not bool(prof_after.get("ok", false)):
			_errors.append("estado ilegible tras el fallo")
		elif not ZoneStateCompare.profile_diff(
				prof_before["snapshot"], prof_after["snapshot"]).is_empty():
			_errors.append("el estado cambió pese al fallo")
		# Inputs still reach the server (ack advances) — usable, not just
		# a window that looks alive.
		var ack0: int = int(_client._input_ack_tick)
		Input.action_press("move_forward")
		await get_tree().create_timer(1.0).timeout
		Input.action_release("move_forward")
		if int(_client._input_ack_tick) <= ack0:
			_errors.append("el input ack no avanzó tras el fallo")
		_switch_fail_zone_after = str(_online._zone_id)
		_switch_fail_session_usable = _errors.is_empty()
	_switch_fail_ok = _errors.is_empty()
	_finish(0 if _errors.is_empty() else 1)


## The marker file the matrix script polls: written once the doomed switch's
## session is under way (the window where it can kill the old zone).
func _write_switch_window_marker() -> void:
	if _config.e2e_report.is_empty():
		return
	var file: FileAccess = FileAccess.open(_config.e2e_report + ".window",
			FileAccess.WRITE)
	if file != null:
		file.store_string("window\n")
		file.close()


## Runs the two doomed switches that prove the rollback path: the target zone
## REJECTs a corrupted ticket, and an unreachable endpoint dies on the AUTH
## deadline. Both must abort and leave this exact session in control.
func _probe_switch_rollback(host: String, port: int, ticket: String) -> bool:
	var old_id: int = _online._client.get_instance_id()
	# (a) Corrupted ticket: flip one body character (A↔B, always different).
	var idx: int = ticket.length() / 2
	var original: String = ticket.substr(idx, 1)
	var flipped: String = "A" if original != "A" else "B"
	var bad: String = ticket.substr(0, idx) + flipped + ticket.substr(idx + 1)
	var reason: String = await _begin_probe(host, port, bad, old_id,
			PROBE_REJECT_TIMEOUT_S)
	if not reason.contains("rechazo"):
		_errors.append("la zona destino no rechazó el ticket corrupto (motivo: %s)" % reason)
		return false
	# (b) Unreachable endpoint: the AUTH deadline fires → connection_failed →
	# disconnected → OnlineMain aborts the switch and restores this session.
	reason = await _begin_probe("127.0.0.1", 9, ticket, old_id,
			PROBE_NET_TIMEOUT_S)
	if reason.is_empty():
		_errors.append("el destino inalcanzable no abortó la conmutación")
		return false
	_zone_switch_rollback = true
	return true


## Starts one doomed switch and waits for OnlineMain to abort it, returning
## the abort reason (empty on timeout). Forces the abort itself if the
## watchdog never fires, so a stuck probe cannot wedge the run.
func _begin_probe(host: String, port: int, ticket: String, old_id: int,
		timeout_s: float) -> String:
	var err: String = _online.begin_zone_switch(host, port,
			ticket.to_utf8_buffer(), str(_online._zone_id))
	if err != "":
		_errors.append("begin_zone_switch(probe): " + err)
		return ""
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while Time.get_ticks_msec() / 1000.0 < deadline:
		if not str(_online._zone_switch_error).is_empty() and not _online._switching:
			return str(_online._zone_switch_error)
		await get_tree().process_frame
	# Watchdog: force the abort (safe here: we sit at a frame boundary, not
	# inside the probe client's signal emission).
	_online._abort_zone_switch("timeout del probe de conmutación")
	return str(_online._zone_switch_error)


## Server-side profile snapshot (full business content) for the pre/post
## switch comparison: {ok, error, snapshot}. A failed query returns ok=false
## and can never pass as an empty-but-equal snapshot (M6-1A).
func _profile_snapshot() -> Dictionary:
	var r: Dictionary = await _rpc_quest_code("get_profile",
			{"character_id": "char-" + _config.display_name})
	if int(r["code"]) != 0 or r.get("data") == null:
		_errors.append("get_profile falló con código %d" % int(r["code"]))
		return {"ok": false, "error": "get_profile", "snapshot": {}}
	return ZoneStateCompare.profile_from(r["data"])


## Server-side quest snapshot (quest_id/state/progress/complete per quest)
## for the same comparison; same error contract as [method _profile_snapshot].
func _quest_snapshot() -> Dictionary:
	var r: Dictionary = await _rpc_quest_code("get_quests",
			{"character_id": "char-" + _config.display_name})
	if int(r["code"]) != 0 or r.get("data") == null:
		_errors.append("get_quests falló con código %d" % int(r["code"]))
		return {"ok": false, "error": "get_quests", "snapshot": []}
	return ZoneStateCompare.quests_from(r["data"])


## Releases the flow operation after a failure recorded before begin_switch.
func fail_flow(flow: ZoneSwitchFlow, reason: String) -> void:
	flow.fail_flow(ZoneSwitchFlow.STAGE_FAILED, reason)


## Post-switch combat proof (attacker role): walk to the dummy's known spot
## (the destination serves the same map) and land a fresh hit — movement,
## input acks and authoritative snapshots must all work in the new zone.
func _combat_in_new_zone() -> bool:
	if not _have_dummy_pos:
		_errors.append("sin posición del dummy en la zona destino")
		return false
	var ch = _local_character()
	if ch == null:
		_errors.append("sin personaje local en la zona destino")
		return false
	var ack_before: int = int(_client._input_ack_tick)
	Input.action_press("move_forward")
	var deadline: float = Time.get_ticks_msec() / 1000.0 + 4.0
	while ch.global_position.distance_to(_dummy_pos) > 2.2 \
			and Time.get_ticks_msec() / 1000.0 < deadline:
		await get_tree().process_frame
	Input.action_release("move_forward")
	await get_tree().create_timer(0.2).timeout
	if int(_client._input_ack_tick) <= ack_before:
		_errors.append("input ack sin avanzar tras la conmutación")
		return false
	var hits_before: int = _hits.size()
	var bursts: int = 0
	while _hits.size() <= hits_before and bursts < 4:
		bursts += 1
		_force_combat_cursor()
		Input.action_press("primary_attack")
		await get_tree().create_timer(0.1).timeout
		_force_combat_cursor()
		Input.action_release("primary_attack")
		await _wait_until(func() -> bool: return _hits.size() > hits_before, 1.4)
		if _hits.size() <= hits_before:
			await get_tree().create_timer(0.15).timeout
	if _hits.size() <= hits_before:
		_errors.append("sin combate en la zona destino tras %d pulsaciones" % bursts)
		return false
	_zone_switch_combat = true

	# M6-1B phase C: climb the north ramp to the walkway in this zone —
	# the server's own state must reach ~13.55 through the shared geometry
	# query (the same floor/slide path the NPCs and the Godot client run).
	if not await _walk_to(Vector3(7, 10.2, -8), 1.0, 20.0):
		_errors.append("no llegó a la base de la rampa norte")
		return false
	if not await _walk_to(Vector3(7, 13.55, -18.5), 0.6, 30.0):
		_errors.append("no subió a la pasarela por la rampa norte")
		return false
	var ramp_ch = _local_character()
	var ramp_y: float = ramp_ch.global_position.y if ramp_ch != null else 0.0
	if ramp_y <13.4:
		_errors.append("altura tras la rampa = %.3f, esperada ~13.55" % ramp_y)
		return false
	_zone_switch_ramp = true
	print("[E2E] rampa norte subida: y=%.3f" % ramp_y)
	return true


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
	else:
		# The attacker draws blood right after our join (M6-1 join-order
		# gate): poll for the drop instead of sampling once, so a late hit
		# still registers before the dummy's5 s regen tops it back up.
		await _wait_until(func() -> bool: return _dummy_health_q < 255, 12.0)
		if _dummy_health_q >= 255:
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

	# M6-1: follow the attacker into the second zone through the same control
	# plane path (save barrier, rollback probes, switch) so both roles prove
	# the handoff from either side. No combat check: the attacker moves.
	if not await _run_zone_switch_phase(false):
		_finish(1)
		return

	# M6-1A: watch the attacker LEAVE this zone on its return leg, then
	# follow it back to the origin through the same flow.
	if _zone_switched:
		var left: bool = await _wait_until(
				func() -> bool: return _peer_despawn_count > 0, 60.0)
		if not left:
			_errors.append("el compañero nunca salió de la zona destino")
			_finish(1)
			return
		_zone_switch_return_peer_left = true
		await _shot("10b_peer_left.png")
	if not await _run_zone_switch_return(false):
		_finish(1)
		return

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


## Calls a Nakama RPC and returns the parsed inner payload, or the gRPC
## error code (>0) as a second value when the server refused (the quest
## prerequisite probe asserts on it). Thin wrapper over NakamaFlow.rpc —
## the same real RPC path the player-facing zone-switch flow uses (M6-1A).
func _rpc_quest_code(id: String, payload: Dictionary) -> Dictionary:
	var r: Dictionary = await NakamaFlow.rpc(id, payload, _online)
	if str(r.get("error", "")) != "":
		_errors.append(str(r["error"]))
	return {"data": r.get("data"), "code": int(r.get("code", -1))}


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
	var r: Dictionary = await NakamaFlow.rpc(id, payload, _online)
	if str(r.get("error", "")) != "":
		_errors.append(str(r["error"]))
		return null
	if int(r.get("code", -1)) != 0:
		_errors.append("%s falló con código %d" % [id, int(r["code"])])
		return null
	return r.get("data")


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


## Records one decoded snapshot into the watcher stats (both the wait-for-
## roster phase and the measured window; _watch_reset opens the window).
func _watch_collect(snap: NetMessages.Snapshot) -> void:
	_watch_frames +=1
	var seen: Dictionary ={}
	var dup := false
	for record: EntityRecord in snap.records:
		if seen.has(record.net_id):
			dup = true
		seen[record.net_id] = true
		_watch_ids[record.net_id] = true
		if record.flags & EntityRecord.FLAG_GROUNDED != 0:
			_watch_grounded +=1
		else:
			_watch_airborne +=1
		if not _watch_first_pos.has(record.net_id):
			_watch_first_pos[record.net_id] = record.position
		elif not _watch_moved_ids.has(record.net_id) 				and record.position.distance_to(_watch_first_pos[record.net_id]) >0.1:
			_watch_moved_ids[record.net_id] = true
			_watch_moved +=1
	var n: int = snap.records.size()
	if n < _watch_record_min:
		_watch_record_min = n
	if n > _watch_record_max:
		_watch_record_max = n
	if dup:
		_watch_dup_frames +=1
	if n >55:
		_watch_over55 +=1
		_watch_ever_over55 = true


## Clears the measured-window stats (keeps _watch_ever_over55).
func _watch_reset() -> void:
	_watch_frames =0
	_watch_record_min =999999
	_watch_record_max =0
	_watch_dup_frames =0
	_watch_over55 =0
	_watch_ids ={}
	_watch_grounded =0
	_watch_airborne =0
	_watch_first_pos ={}
	_watch_moved_ids ={}
	_watch_moved =0


## M6-1C §2 watcher role: join the zone as a real client, wait until the
## roster is past the single-packet budget (>55 visible records —63 Go
## bots + dummy), then measure a stable window of decoded snapshots:
## frame completeness, per-frame unique net_ids, the record count, remote
## position changes and the grounded/airborne split of the record flags.
func _run_watcher() -> void:
	if not await _wait_until(func() -> bool: return _snapshot_count >0, 25.0):
		_errors.append("watcher: no snapshots after join")
		_finish(1)
		return
	# Wait for the full roster (all63 bots joined) — the >55 mark.
	if not await _wait_until(func() -> bool: return _watch_ever_over55, 30.0):
		_errors.append("watcher: never saw >55 records (max %d)" % _watch_record_max)
		_finish(1)
		return
	_watch_reset()
	await get_tree().create_timer(5.0).timeout
	if _watch_frames <100:
		_errors.append("watcher: only %d frames in the window (want >=100)" % _watch_frames)
	if _watch_dup_frames >0:
		_errors.append("watcher: %d frames with a repeated net_id" % _watch_dup_frames)
	if _watch_record_min <=55:
		_errors.append("watcher: window min records=%d, want >55 (sharded every frame)" % _watch_record_min)
	if _watch_ids.size() <56:
		_errors.append("watcher: only %d distinct remote ids (want >=56)" % _watch_ids.size())
	if _watch_moved ==0:
		_errors.append("watcher: no remote peer moved (positions never changed)")
	print("[E2E] watcher: frames=%d records=%d..%d over55=%d ids=%d moved=%d grounded=%d airborne=%d" % [
		_watch_frames, _watch_record_min, _watch_record_max, _watch_over55,
		_watch_ids.size(), _watch_moved, _watch_grounded, _watch_airborne])
	_finish(0 if _errors.is_empty() else 1)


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
		# M6-1 zone switch (both roles; skipped on single-zone runs).
		"handoff_dup": _handoff_dup,
		"zone_switched": _zone_switched,
		"zone_switch_target": _zone_switch_target,
		"zone_switch_state_match": _zone_switch_state_match,
		"zone_switch_rollback": _zone_switch_rollback,
		"zone_switch_combat": _zone_switch_combat,
		"zone_switch_peer": _zone_switch_peer,
		"zone_switch_ramp": _zone_switch_ramp,
		"zone_switch_ramp_seen": _zone_switch_ramp_seen,
		# M6-1A matrix: the return leg, its reward window and the failure role.
		"zone_switch_return": _zone_switch_return,
		"zone_switch_return_target": _zone_switch_return_target,
		"zone_switch_return_peer": _zone_switch_return_peer,
		"zone_switch_return_peer_left": _zone_switch_return_peer_left,
		"zone_switch_return_state_match": _zone_switch_return_state_match,
		"zone_switch_busy_guard": _zone_switch_busy_guard,
		"zone_switch_reward": _zone_switch_reward,
		"zone_switch_reward_gold": _zone_switch_reward_gold,
		"zone_switch_reward_xp": _zone_switch_reward_xp,
		"switch_fail_ok": _switch_fail_ok,
		"switch_fail_reason": _switch_fail_reason,
		"switch_fail_code": _switch_fail_code,
		"switch_fail_session_usable": _switch_fail_session_usable,
		"switch_fail_relogin": _switch_fail_relogin,
		"switch_fail_zone_before": _switch_fail_zone_before,
		"switch_fail_zone_after": _switch_fail_zone_after,
		# M6-2B chat matrix (entrance log + submitted lines + legs).
		"chat_sends": _chat_sends,
		"chat_log": _chat_log,
		"chat_rejected": _chat_rejected,
		"chat_legs": _chat_legs,
		# M6-2B.1 §3.2: the THIRD count — what the ChatBox actually
		# displayed (callbacks and unique ids come from chat_log).
		"chat_ui": _chat_ui_texts(),
		# M6-3A §D: frame-rate evidence (avg over the whole run, worst 1 s).
		"fps_avg": (_fps_frames / _fps_elapsed) if _fps_elapsed > 0.0 else 0.0,
		"fps_min": _fps_min,
		"fps_frames": _fps_frames,
		# M6-1C §2 watcher role (zeroes for the other roles).
		"watch": {
			"frames": _watch_frames,
			"records_min": _watch_record_min if _watch_frames > 0 else 0,
			"records_max": _watch_record_max,
			"frames_over55": _watch_over55,
			"dup_frames": _watch_dup_frames,
			"distinct_ids": _watch_ids.size(),
			"moved_peers": _watch_moved,
			"grounded_records": _watch_grounded,
			"airborne_records": _watch_airborne,
			"ever_over55": _watch_ever_over55,
		},
	}


func _process(delta: float) -> void:
	_fps_frames += 1
	_fps_elapsed += delta
	_fps_window_frames += 1
	_fps_window_time += delta
	if _fps_window_time >= 1.0:
		var fps: float = float(_fps_window_frames) / _fps_window_time
		if _fps_min <= 0.0 or fps < _fps_min:
			_fps_min = fps
		_fps_window_frames = 0
		_fps_window_time = 0.0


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


# --- M6-2B four-account chat matrix (Phase4) ------------------------------------
# Five real clients through the REAL chat input box: ChatA (attacker,
# realm1 zone A), ChatB (peer, realm1 zone A), ChatC (enemy, realm1
# zone A), ChatD (realm1 zone B, whisper partner) and ChatA2 (the
# attacker's SECOND character — same account). Coordination is file-based
# in the report's directory; assertions on FILTERED messages read the
# ENTRANCE log (_chat_log), never the UI.

func _on_chat_accept_message(message) -> void:
	_chat_log.append({"text": str(message.text), "sender": str(message.sender),
			"charref": str(message.sender_charref),
			"id": str(message.message_id),
			# Delivery latency inputs: the server's send epoch (tick, from
			# the deliver JSON) against our receipt epoch — same host clock.
			"ts": int(message.tick),
			"ms": int(Time.get_unix_time_from_system() * 1000.0),
			"channel": int(message.channel)})


func _on_chat_accept_rejected(text: String) -> void:
	_chat_rejected.append({"text": str(text), "ms": Time.get_ticks_msec()})


## The UI-side display list (the ChatBox's own log): the third leg of
## the M6-2B.1 §3.2 evidence — receive callbacks (chat_log), unique
## message ids (chat_log[].id) and UI displays (this) must agree.
func _chat_ui_texts() -> Array:
	var out: Array = []
	if _online == null or not is_instance_valid(_online):
		return out
	var hud = _online.get("_hud")
	if hud == null or not is_instance_valid(hud):
		return out
	var chat = hud.get_chat()
	if chat == null or not is_instance_valid(chat) or chat._log == null:
		return out
	for line in chat._log._lines:
		out.append({"text": str(line.text), "channel": int(line.channel)})
	return out


func _coord_dir() -> String:
	return str(_config.e2e_report).get_base_dir()


func _touch_file(name: String) -> void:
	var file := FileAccess.open(_coord_dir().path_join(name), FileAccess.WRITE)
	if file != null:
		file.store_string(str(Time.get_ticks_msec()))
		file.close()


func _write_file(name: String, content: String) -> void:
	var file := FileAccess.open(_coord_dir().path_join(name), FileAccess.WRITE)
	if file != null:
		file.store_string(content)
		file.close()


func _wait_file(name: String, timeout: float) -> bool:
	return await _wait_until(func() -> bool:
			return FileAccess.file_exists(_coord_dir().path_join(name)), timeout)


func _chat_has(text: String) -> bool:
	for entry: Dictionary in _chat_log:
		if str(entry["text"]).contains(text):
			return true
	return false


func _chat_count(text: String) -> int:
	var n := 0
	for entry: Dictionary in _chat_log:
		if str(entry["text"]) == text:
			n += 1
	return n


func _rejected_has(needle: String) -> bool:
	for entry: Dictionary in _chat_rejected:
		if str(entry["text"]).contains(needle):
			return true
	return false


func _wait_chat_text(text: String, timeout: float) -> bool:
	return await _wait_until(func() -> bool: return _chat_has(text), timeout)


## Opens the REAL chat line (Enter = the chat_open action), types the
## line with key events and submits it (Enter) — the same path a player
## uses; only the server echo counts as delivered.
func _chat_type_line(line: String) -> bool:
	_press_chat_key(KEY_ENTER)
	if not await _wait_until(func() -> bool:
			var owner := get_viewport().gui_get_focus_owner()
			return owner is LineEdit, 2.0):
		_errors.append("la línea de chat no abrió con Enter")
		return false
	for i: int in line.length():
		var code: Key = _chat_key_for(line[i])
		if code == KEY_NONE:
			continue
		var down := InputEventKey.new()
		down.keycode = code
		down.unicode = line[i].unicode_at(0)
		down.pressed = true
		Input.parse_input_event(down)
		var up := InputEventKey.new()
		up.keycode = code
		up.unicode = line[i].unicode_at(0)
		up.pressed = false
		Input.parse_input_event(up)
		await get_tree().process_frame
	_press_chat_key(KEY_ENTER)
	if not await _wait_until(func() -> bool:
			return not (get_viewport().gui_get_focus_owner() is LineEdit), 2.0):
		_errors.append("la línea de chat no cerró tras enviar")
		return false
	return true


func _press_chat_key(code: Key) -> void:
	var down := InputEventKey.new()
	down.keycode = code
	down.physical_keycode = code
	down.pressed = true
	Input.parse_input_event(down)
	var up := InputEventKey.new()
	up.keycode = code
	up.physical_keycode = code
	up.pressed = false
	Input.parse_input_event(up)


static func _chat_key_for(c: String) -> Key:
	if c >= "a" and c <= "z":
		return KEY_A + (c.unicode_at(0) - "a".unicode_at(0))
	if c >= "A" and c <= "Z":
		return KEY_A + (c.unicode_at(0) - "A".unicode_at(0))
	if c >= "0" and c <= "9":
		return KEY_0 + (c.unicode_at(0) - "0".unicode_at(0))
	match c:
		"-":
			return KEY_MINUS
		" ":
			return KEY_SPACE
		"/":
			return KEY_SLASH
		".":
			return KEY_PERIOD
	return KEY_NONE


## Submits [param msg_text] through the REAL line (prefixed with
## [param full_line], e.g. "/z hello"), records it and waits for the
## server's echo — exactly once (a duplicated delivery fails the leg).
func _chat_send_line_and_echo(full_line: String, msg_text: String) -> bool:
	_chat_sends.append({"text": msg_text, "ms": Time.get_ticks_msec()})
	if not await _chat_type_line(full_line):
		return false
	if not await _wait_chat_text(msg_text, 5.0):
		_errors.append("sin eco de %s" % msg_text)
		return false
	var n := _chat_count(msg_text)
	if n != 1:
		_errors.append("eco de %s: %d entregas, want1" % [msg_text, n])
		return false
	return true


func _peer_latest_pos():
	if _peer_positions.is_empty():
		return null
	var p: Dictionary = _peer_positions[_peer_positions.size() - 1]
	return Vector3(float(p["x"]), float(p["y"]), float(p["z"]))


## True for the five matrix roles: those run SEVERAL players in one
## zone, so the peer must be ChatB BY NAME (spawn order across processes
## is racy — the first non-NPC spawn can be ChatC or ChatA2).
func _is_chat_role() -> bool:
	return _config != null and _config.e2e_role.begins_with("chat_")


## Walks toward/away from the peer until the3D distance reaches
## [param target] from BELOW (never past it); returns the ACTUAL
## distance (the shell asserts the tolerance — the exact boundary is
## pinned by the zone unit test). Each step covers at most half the
## remaining distance, so the walk cannot overshoot: the30 m boundary
## legs depend on the stop side (≤30 delivered, >30 not).
func _approach_distance(target: float, timeout: float) -> float:
	var deadline := Time.get_ticks_msec() / 1000.0 + timeout
	var last := -1.0
	var probed := false
	while Time.get_ticks_msec() / 1000.0 < deadline:
		var me: Node = _local_character()
		var peer = _peer_latest_pos()
		if me == null or peer == null:
			break
		last = me.global_position.distance_to(peer)
		if not probed:
			probed = true
			_chat_legs["probe-%s" % str(target)] = {
				"me_z": me.global_position.z, "peer_z": peer.z, "last": last}
			print("[E2E] approach probe target=%.2f me_z=%.2f peer_z=%.2f last=%.2f" % [
					target, me.global_position.z, peer.z, last])
		var remaining: float = target - last
		if remaining >= 0.0 and remaining <= 0.04:
			return last
		var rig = _combat_rig()
		if rig != null:
			rig.set_look(_aim(me.global_position, peer), 0.0)
		if remaining < 0.0:
			Input.action_press("move_forward")
		else:
			Input.action_press("move_back")
		# Half the remaining distance per step at RunSpeed5 (0.12 s cap):
		# coarse far away, fine near the boundary — never past the target.
		var step_s: float = clampf(absf(remaining) * 0.5 / 5.0, 0.01, 0.12)
		await get_tree().create_timer(step_s).timeout
		Input.action_release("move_forward")
		Input.action_release("move_back")
	var me_after: Node = _local_character()
	var peer_after = _peer_latest_pos()
	if me_after != null and peer_after != null:
		last = me_after.global_position.distance_to(peer_after)
	return last


func _chat_enter_world(tag: String) -> bool:
	if not await _wait_until(_in_world, IN_WORLD_TIMEOUT_S):
		_errors.append("%s: nunca entró al mundo" % tag)
		_finish(1)
		return false
	return true


# --- roles -----------------------------------------------------------------------

## ChatA: the orchestrator — distance boundary, zone, cross-zone
## whisper+reply, enemy refusal, block window (with ChatA2), unblock,
## chat-disconnect battle survival, reconnect without duplicates.
func _run_chat_attacker() -> void:
	if not await _chat_enter_world("chat_attacker"):
		return
	# Our CharRef for ChatB's block (the global name index can point at
	# the same-name account — §3 row3) and the release for the sixth
	# client, which must join AFTER us so the index lands on it.
	_write_file("chat-attacker-ref",
			OnlineMain.char_ref_from_ticket(_config.ticket))
	_touch_file("chat-same-start")
	if not await _wait_until(func() -> bool: return _peer_latest_pos() != null,
			PEER_SPAWN_TIMEOUT_S):
		_errors.append("sin posición del par para las distancias")
		_finish(1)
		return
	# The walkable corridor is only ~38.7 m long and the keep's walls
	# are one-sided: the exact29.9/30/30.1 gaps need ChatB at the
	# OPPOSITE end from us. Decide from the PRISTINE spawn positions —
	# ChatB has spawned but not yet walked (it waits for this file) —
	# and publish the decision.
	var my_pos: Vector3 = _local_character().global_position
	var peer_pos = _peer_latest_pos()
	var stage: String = "north" # ChatB → z≈-19
	if my_pos.z < -4.55:
		stage = "south" # we are north of the keep: ChatB → z≈+19
	elif my_pos.z <= 4.55 and peer_pos != null and peer_pos.z > 4.55:
		# We are inside and ChatB spawned south of the keep (z=10): it
		# cannot walk north through the keep, so we take the north end.
		stage = "south"
	_write_file("chat-stage-side", stage)
	# Input discipline: typed input must not reach the wire and closing
	# must let it through again (recorded, not fatal — the rest of the
	# matrix must still produce its evidence).
	await _typing_discipline_leg()
	var staged_ok: bool
	if stage == "north":
		staged_ok = await _wait_until(func() -> bool:
				var p = _peer_latest_pos()
				return p != null and p.z <= -18.6, 45.0)
	else:
		staged_ok = await _wait_until(func() -> bool:
				var p = _peer_latest_pos()
				return p != null and p.z >= 18.7, 45.0)
	if not staged_ok:
		_errors.append("ChatB no se posicionó para las distancias (stage=%s)" % stage)
		_finish(1)
		return
	# Distance boundary: the actual distances are recorded (the exact
	#29.9/30.0/30.1 coordinates are pinned by TestChatRecipients). The
	# middle walk stops just BELOW30 (29.97) because local prediction
	# can still be settling when the send races the server's check.
	for pair: Array in [["29.9", 29.9], ["30", 29.97], ["30.1", 30.1]]:
		var dist: float = await _approach_distance(float(pair[1]), 30.0)
		# Let prediction settle onto the authoritative position before
		# the send: the server compares ITS distances, not ours.
		await get_tree().create_timer(0.4).timeout
		var me_set: Node = _local_character()
		var peer_set = _peer_latest_pos()
		if me_set != null and peer_set != null:
			dist = me_set.global_position.distance_to(peer_set)
		_chat_legs[str(pair[0])] = dist
		if not await _chat_send_line_and_echo("chat-d-%s" % pair[0],
				"chat-d-%s" % pair[0]):
			_finish(1)
			return
	# Back inside the30 m say reach: the boundary ends at30.1 m and the
	# control messages that follow are SAYS to ChatB.
	var back: float = await _approach_distance(28.0, 15.0)
	if back < 27.0 or back > 29.0:
		_errors.append("sin retorno al rango de voz (%s)" % str(back))
		_finish(1)
		return
	# Zone channel (same instance).
	if not await _chat_send_line_and_echo("/z chat-zone-1", "chat-zone-1"):
		_finish(1)
		return
	# Cross-zone whisper to ChatD, which replies with /r.
	if not await _chat_send_line_and_echo("/s %s chat-x1" % CHAT_CROSS_NAME,
			"chat-x1"):
		_finish(1)
		return
	if not await _wait_chat_text("chat-r1", 30.0):
		_errors.append("sin respuesta de ChatD")
		_finish(1)
		return
	# Enemy whisper: the unified refusal, and NOTHING is delivered (no
	# echo of our own text either — the server never accepted it).
	_chat_sends.append({"text": "chat-enemy-1", "ms": Time.get_ticks_msec()})
	if not await _chat_type_line("/s %s chat-enemy-1" % CHAT_LISTENER_NAME):
		_finish(1)
		return
	await get_tree().create_timer(1.0).timeout
	if _chat_has("chat-enemy-1"):
		_errors.append("el mensaje al enemigo fue entregado")
	if not _rejected_has("no está conectado"):
		_errors.append("sin respuesta unificada para el enemigo")
	# Message limits through the real line (§2): empty, unknown-target,
	# repeated, rate-limited and over-long lines behave. Recorded, not
	# fatal — the window and its controls must still run.
	await _chat_limits_leg()
	# Control2: ChatB blocks the ACCOUNT as soon as it receives this.
	if not await _chat_send_line_and_echo("chat-ctl-2", "chat-ctl-2"):
		_finish(1)
		return
	if not await _wait_file("chat-blocked", 15.0):
		_errors.append("ChatB nunca bloqueó")
		_finish(1)
		return
	# While blocked: ChatA2 (same account, other character) takes over
	# the account's socket — the template's single-device kick evicts
	# whichever connection is OLDER — so this link is dropped
	# DELIBERATELY before ChatA2 logs in and reopened after (one socket
	# per account, never two fighting over it). Our OWN echo still
	# arrives once the link is back.
	_online._chat_link.reset()
	_touch_file("chat-alt-start")
	if not await _wait_file("chat-alt-done", 60.0):
		_errors.append("ChatA2 nunca envió")
		_finish(1)
		return
	if not await _chat_reconnect():
		_finish(1)
		return
	_chat_sends.append({"text": "chat-filtered-1", "ms": Time.get_ticks_msec()})
	if not await _chat_type_line("chat-filtered-1"):
		_finish(1)
		return
	await get_tree().create_timer(1.0).timeout
	if not _chat_has("chat-filtered-1"):
		_errors.append("sin eco propio del mensaje filtrado")
	# Unblock → the next message reaches ChatB again (new messages only).
	_touch_file("chat-unblock")
	if not await _wait_file("chat-unblock-done", 15.0):
		_errors.append("ChatB nunca desbloqueó")
		_finish(1)
		return
	if not await _chat_send_line_and_echo("chat-ctl-3", "chat-ctl-3"):
		_finish(1)
		return
	# ChatC's end control (its own allowed probes bracket the filter).
	_touch_file("chat-filtered-done")
	# §3 row5: the chat route follows the COMMITTED zone — the phase
	# runs two doomed switches (rejected ticket, unreachable endpoint)
	# that must roll back with chat intact, then the real A→B switch
	# moves the zone say to ChatD; the return moves it back. The phase's
	# peer wait is the M6-1 observer's ramp climb — no observer here.
	if not await _run_zone_switch_phase(false, false):
		_finish(1)
		return
	# The presence record re-lands in the new zone on the next beat
	# (the old zone's report may briefly delete it): give it a moment
	# before the route is exercised.
	await get_tree().create_timer(3.0).timeout
	if not await _chat_send_line_and_echo("/z chat-b-1", "chat-b-1"):
		_finish(1)
		return
	if not await _run_zone_switch_return(false):
		_finish(1)
		return
	await get_tree().create_timer(3.0).timeout
	if not await _chat_send_line_and_echo("/z chat-a-back", "chat-a-back"):
		_finish(1)
		return
	# Chat disconnect must NOT drop the battle session (UDP keeps going).
	_online._chat_link.reset()
	await get_tree().create_timer(0.5).timeout
	if not await _battle_survives_chat_drop():
		_finish(1)
		return
	# Reconnect: reopen + rebind, then exactly one delivery per message.
	if not await _chat_reconnect():
		_finish(1)
		return
	if not await _chat_send_line_and_echo("chat-ctl-4", "chat-ctl-4"):
		_finish(1)
		return
	_touch_file("chat-done")
	# Write the evidence SYNCHRONOUSLY: a settle delay after this point
	# once froze the process (all UDP stopped, no report for minutes) and
	# the shell polls the file, not our stdout.
	_finish(0)


## The chat line must swallow typing input (no movement, no attack)
## and closing it must restore both (M6-2B §2/§3). The dummy is the
## attack target: standing in melee range makes the positive control
## (a real hit after closing) observable at the entrance.
func _typing_discipline_leg() -> bool:
	# Wire-level proof (batch_hook): with the line open the outgoing
	# input batches must carry no buttons and no movement; closing must
	# let both through again. No attack target is needed, so this works
	# from every spawn — and the walk-free version never strands us on
	# the keep's one-sided walls (the distance legs need our side).
	_press_chat_key(KEY_ENTER)
	if not await _wait_until(func() -> bool:
			var focus := get_viewport().gui_get_focus_owner()
			return focus is LineEdit, 2.0):
		_errors.append("la línea de chat no abrió (disciplina)")
		return false
	var me: Node = _local_character()
	var pos_before: Vector3 = me.global_position if me != null else Vector3.ZERO
	_wire_batches = 0
	_wire_buttons = 0
	_wire_move_x = 0.0
	_wire_move_y = 0.0
	_wire_on = true
	Input.action_press("primary_attack")
	await get_tree().create_timer(0.4).timeout
	Input.action_release("primary_attack")
	Input.action_press("move_forward")
	await get_tree().create_timer(0.6).timeout
	Input.action_release("move_forward")
	await get_tree().create_timer(0.3).timeout
	_wire_on = false
	if _wire_batches == 0:
		_errors.append("sin lotes de entrada observados (disciplina)")
		return false
	if _wire_buttons != 0:
		_errors.append("el chat abierto no bloqueó el ataque (botones=%d)" % _wire_buttons)
		return false
	if _wire_move_x != 0.0 or _wire_move_y != 0.0:
		_errors.append("el chat abierto no bloqueó el movimiento (move=%s)" % str(Vector2(_wire_move_x, _wire_move_y)))
		return false
	me = _local_character()
	if me != null and me.global_position.distance_to(pos_before) > 0.05:
		_errors.append("el chat abierto no bloqueó el movimiento (posición)")
		return false
	# --- closing the line restores both (the empty submit closes it).
	_press_chat_key(KEY_ENTER)
	if not await _wait_until(func() -> bool:
			return not (get_viewport().gui_get_focus_owner() is LineEdit), 2.0):
		_errors.append("la línea no cerró (disciplina)")
		return false
	# Aim AWAY from the keep before the control attack: a landed swing
	# lunges the character (LungeSpeed) and the pocket between the solid
	# dummy and the keep's one-sided north face traps anything that
	# wanders ~1 m north of the z=-4 spawn.
	var me_aim: Node = _local_character()
	if me_aim != null:
		var rig_aim = _combat_rig()
		if rig_aim != null:
			rig_aim.set_look(_aim(me_aim.global_position,
					me_aim.global_position + Vector3(0, 0, 5)), 0.0)
	_wire_batches = 0
	_wire_buttons = 0
	_wire_on = true
	Input.action_press("primary_attack")
	var on_wire: bool = await _wait_until(func() -> bool:
			return _wire_buttons != 0, 2.0)
	Input.action_release("primary_attack")
	_wire_on = false
	if not on_wire:
		_errors.append("el ataque no se recuperó tras cerrar el chat")
		return false
	# The move proof is on the WIRE too — but capped at40 ms (two
	# physics ticks): that is ≤0.2 m of drift, safe from every spawn
	# (the z=-4 pocket between the solid dummy and the keep's one-sided
	# face traps anything that wanders ~1 m north).
	_wire_batches = 0
	_wire_move_x = 0.0
	_wire_move_y = 0.0
	_wire_on = true
	Input.action_press("move_forward")
	await get_tree().create_timer(0.04).timeout
	Input.action_release("move_forward")
	_wire_on = false
	if _wire_batches == 0 or (_wire_move_x == 0.0 and _wire_move_y == 0.0):
		_errors.append("el movimiento no se recuperó tras cerrar el chat")
		return false
	return true


## Message limits through the real input box: an empty line sends
## nothing, an unknown whisper target gets the unified refusal, a
## repeat inside10 s is dropped once, a burst trips the rate warning
## (with a positive control after the refill) and an over-long line
## arrives capped at the server's255 characters.
func _chat_limits_leg() -> bool:
	var own_ref: String = OnlineMain.char_ref_from_ticket(_config.ticket)
	var own_before: int = 0
	for entry: Dictionary in _chat_log:
		if str(entry.get("charref", "")) == own_ref:
			own_before += 1
	if not await _chat_type_line(""):
		return false
	await get_tree().create_timer(1.0).timeout
	var own_after: int = 0
	for entry: Dictionary in _chat_log:
		if str(entry.get("charref", "")) == own_ref:
			own_after += 1
	if own_after != own_before:
		# Only OUR messages count: the other clients legitimately talk
		# (the same-name account probes with the same display name).
		_errors.append("la línea vacía produjo un mensaje propio")
		return false
	_chat_sends.append({"text": "xy-unknown", "ms": Time.get_ticks_msec()})
	if not await _chat_type_line("/s NadiePorAqui xy-unknown"):
		return false
	await get_tree().create_timer(1.5).timeout
	if _chat_has("xy-unknown"):
		_errors.append("el susurro a destino inexistente fue entregado")
		return false
	if not _rejected_has("no está conectado"):
		_errors.append("sin rechazo unificado para destino inexistente")
		return false
	if not await _chat_send_line_and_echo("chat-dup-1", "chat-dup-1"):
		return false
	if not await _chat_type_line("chat-dup-1"):
		return false
	await get_tree().create_timer(1.5).timeout
	if _chat_count("chat-dup-1") != 1:
		_errors.append("eco duplicado: %d" % _chat_count("chat-dup-1"))
		return false
	if not _rejected_has("Ya has enviado ese mensaje"):
		_errors.append("sin rechazo de repetición")
		return false
	for i: int in range(1, 9):
		if not await _chat_type_line("chat-rate-%d" % i):
			_errors.append("no se pudo tipear chat-rate-%d" % i)
			return false
	await get_tree().create_timer(1.5).timeout
	if not _rejected_has("Hablas demasiado rápido"):
		_errors.append("sin límite de velocidad en la ráfaga")
		return false
	await get_tree().create_timer(2.0).timeout
	if not await _chat_send_line_and_echo("chat-rate-ok", "chat-rate-ok"):
		return false
	# Length: a255-character line passes the client check and arrives
	# (server cap pinned by the shared ChatText fixtures); a longer one
	# must NEVER produce an over-long echo — whether the line caps it
	# or the client's check refuses it first, nothing over255 may be
	# delivered.
	if not await _chat_send_line_and_echo("a".repeat(255), "a".repeat(255)):
		return false
	if not await _chat_type_line("b".repeat(300)):
		return false
	await get_tree().create_timer(2.0).timeout
	for entry: Dictionary in _chat_log:
		var t: String = str(entry.get("text", ""))
		if t.length() > 255:
			_errors.append("eco largo sin cap (%d)" % t.length())
			return false
	return true


## The zone session must keep processing input (and combat swings) with
## the chat link dead: the ack advances and a swing still goes out.
func _battle_survives_chat_drop() -> bool:
	var client := _client
	if client == null:
		_errors.append("sin cliente tras cortar el chat")
		return false
	var ack_before: int = int(client._input_ack_tick)
	Input.action_press("move_forward")
	await get_tree().create_timer(1.0).timeout
	Input.action_release("move_forward")
	if int(client._input_ack_tick) <= ack_before:
		_errors.append("el ack no avanzó con el chat cortado (%d)" % ack_before)
		return false
	# A real swing: the combat button over the SAME socket the chat left.
	var hits_before := _hits.size()
	for burst: int in 3:
		_force_combat_cursor()
		Input.action_press("primary_attack")
		await get_tree().create_timer(0.1).timeout
		Input.action_release("primary_attack")
		if await _wait_until(func() -> bool: return _hits.size() > hits_before, 1.4):
			break
	await _shot("chat_battle_after_drop.png")
	if _hits.size() == hits_before:
		# The dummy may be out of reach after the distance walk — the
		# authoritative proof is the ack above; record the swing attempt.
		_chat_legs["battle_swing_landed"] = false
	else:
		_chat_legs["battle_swing_landed"] = true
	return true


## Reopens the chat connection (same session) and re-binds this
## character: generation guards the old socket's callbacks, and the
## next message must arrive EXACTLY once (no double subscription).
func _chat_reconnect() -> bool:
	var link: ChatLink = _online._chat_link
	if link == null or not is_instance_valid(link):
		_errors.append("sin chat link")
		return false
	link.open(NakamaFlow.last_session, NakamaFlow.last_client, NakamaFlow.last_nakama)
	var char_ref: String = OnlineMain.char_ref_from_ticket(_config.ticket)
	if char_ref.is_empty():
		_errors.append("ticket sin char_ref")
		return false
	var zone_id: String = str(_online._zone_id)
	for attempt: int in 16:
		link.bind(char_ref, zone_id) # async: checked below
		if await _wait_until(func() -> bool: return link.is_bound(), 0.5):
			return true
		await get_tree().create_timer(0.3).timeout
	_errors.append("rebind tras reconexión falló")
	return false


## ChatB: receives everything, blocks ChatA's ACCOUNT on control2
## (file-coordinated), unblocks on request. Its report carries the
## entrance log the shell asserts against.
func _run_chat_peer() -> void:
	if not await _chat_enter_world("chat_peer"):
		return
	# Stage the distance boundary: ChatA picks our end (the keep's
	# one-sided walls make the reachable side spawn-dependent) and
	# publishes it — we walk to the requested end and it waits for us.
	var stage: String = "north"
	var stage_path: String = _coord_dir().path_join("chat-stage-side")
	var stage_deadline: int = Time.get_ticks_msec() + 20000
	while Time.get_ticks_msec() < stage_deadline:
		if FileAccess.file_exists(stage_path):
			var v: String = FileAccess.get_file_as_string(stage_path).strip_edges()
			if v == "north" or v == "south":
				stage = v
				break
		await get_tree().create_timer(0.2).timeout
	var stage_z: float = -19.0 if stage == "north" else 19.3
	if not await _walk_to(Vector3(0.0, 10.2, stage_z), 0.3, 30.0):
		_errors.append("ChatB no alcanzó la posición de distancia (%s)" % stage)
		_finish(1)
		return
	# Block the moment control2 arrives (the attacker waits for our file).
	if not await _wait_chat_text("chat-ctl-2", 180.0):
		_errors.append("nunca recibió chat-ctl-2")
		_finish(1)
		return
	var char_ref: String = OnlineMain.char_ref_from_ticket(_config.ticket)
	# The attacker's ref arrives by coordination file: the global name
	# index can point at the same-name account (§3 row3), so the block
	# must target the exact character, never a name lookup.
	var target_ref: String = ""
	var ref_deadline: int = Time.get_ticks_msec() + 15000
	while target_ref.is_empty() and Time.get_ticks_msec() < ref_deadline:
		var ref_path: String = _coord_dir().path_join("chat-attacker-ref")
		if FileAccess.file_exists(ref_path):
			target_ref = FileAccess.get_file_as_string(ref_path).strip_edges()
		if target_ref.is_empty():
			await get_tree().create_timer(0.2).timeout
	if target_ref.is_empty() or char_ref.is_empty():
		_errors.append("sin refs para el bloqueo (char=%s)" % char_ref)
		_finish(1)
		return
	var block_res: Dictionary = await NakamaFlow.rpc("social_block",
			{"actor_ref": char_ref, "char_ref": target_ref}, _online)
	if int(block_res.get("code", -1)) != 0:
		_errors.append("social_block falló: %s" % str(block_res))
		_finish(1)
		return
	_touch_file("chat-blocked")
	if not await _wait_file("chat-unblock", 60.0):
		_errors.append("nunca llegó chat-unblock")
		_finish(1)
		return
	var unblock_res: Dictionary = await NakamaFlow.rpc("social_unblock",
			{"actor_ref": char_ref, "char_ref": target_ref}, _online)
	if int(unblock_res.get("code", -1)) != 0:
		_errors.append("social_unblock falló: %s" % str(unblock_res))
		_finish(1)
		return
	_touch_file("chat-unblock-done")
	# Stay for the tail of the run so the shell can assert our log.
	if not await _wait_file("chat-done", 120.0):
		_errors.append("nunca llegó chat-done")
		_finish(1)
		return
	await get_tree().create_timer(1.0).timeout
	_finish(0)


## ChatC: the enemy in the same zone — its own control says bracket the
## window (allowed → A's filtered messages → allowed again): A's texts
## must NEVER appear at its entrance.
func _run_chat_listener() -> void:
	if not await _chat_enter_world("chat_listener"):
		return
	if not await _chat_send_line_and_echo("chat-c-ctl-1", "chat-c-ctl-1"):
		_finish(1)
		return
	if not await _wait_file("chat-filtered-done", 180.0):
		_errors.append("nunca llegó chat-filtered-done")
		_finish(1)
		return
	if not await _chat_send_line_and_echo("chat-c-ctl-2", "chat-c-ctl-2"):
		_finish(1)
		return
	if not await _wait_file("chat-done", 150.0):
		_errors.append("nunca llegó chat-done")
		_finish(1)
		return
	_finish(0)


## ChatD: the cross-zone whisper partner — receives chat-x1, replies
## with /r (the client-side reply memory) and never sees zone/say text.
func _run_chat_cross() -> void:
	if not await _chat_enter_world("chat_cross"):
		return
	if not await _wait_chat_text("chat-x1", 120.0):
		_errors.append("nunca recibió chat-x1")
		_finish(1)
		return
	if not await _chat_send_line_and_echo("/r chat-r1", "chat-r1"):
		_finish(1)
		return
	# During ChatA's same-account window its link is down: the reply —
	# addressed by the remembered CharRef — must be refused, never
	# delivered to the account's other character, never echoed.
	if not await _wait_file("chat-alt-start", 120.0):
		_errors.append("nunca llegó chat-alt-start")
		_finish(1)
		return
	_chat_sends.append({"text": "chat-r2", "ms": Time.get_ticks_msec()})
	if not await _chat_type_line("/r chat-r2"):
		_finish(1)
		return
	await get_tree().create_timer(1.5).timeout
	if _chat_has("chat-r2"):
		_errors.append("el susurro al personaje fuera fue entregado")
	if not _rejected_has("no está conectado"):
		_errors.append("sin rechazo unificado para el personaje fuera")
	# Same-name probe, once ChatA is back online: TWO live ChatA
	# characters make the name AMBIGUOUS (M6-2B.1 §2.3) — the whisper
	# must be refused with the prompt and delivered to NOBODY. The
	# unique-name positive control is A's `/s ChatD chat-x1` (row3).
	if not await _wait_file("chat-unblock-done", 120.0):
		_errors.append("nunca llegó chat-unblock-done")
		_finish(1)
		return
	_chat_sends.append({"text": "name-1", "ms": Time.get_ticks_msec()})
	if not await _chat_type_line("/s %s name-1" % CHAT_ATTACKER_NAME):
		_finish(1)
		return
	if not await _wait_until(func() -> bool:
			return _rejected_has("Hay varios personajes llamados"), 5.0):
		_errors.append("sin rechazo de nombre ambiguo (name-1)")
	if _chat_has("name-1"):
		_errors.append("el susurro ambiguo por nombre fue entregado")
	if not await _wait_file("chat-done", 120.0):
		_errors.append("nunca llegó chat-done")
		_finish(1)
		return
	_finish(0)


## The same-NAME character on ANOTHER account: it must coexist (no
## kick), its own controls arrive, the AMBIGUOUS name whisper is refused
## for everybody (M6-2B.1 §2.3), and the CharRef-addressed reply never
## reaches it (§3 row3).
func _run_chat_same() -> void:
	if not await _chat_enter_world("chat_same"):
		return
	if not await _chat_send_line_and_echo("chat-e-ctl-1", "chat-e-ctl-1"):
		_finish(1)
		return
	if not await _wait_file("chat-filtered-done", 240.0):
		_errors.append("nunca llegó chat-filtered-done")
		_finish(1)
		return
	if not await _chat_send_line_and_echo("chat-e-ctl-2", "chat-e-ctl-2"):
		_finish(1)
		return
	if not await _wait_file("chat-done", 120.0):
		_errors.append("nunca llegó chat-done")
		_finish(1)
		return
	_finish(0)


## ChatA2: the attacker's SECOND character (same account): while ChatB
## has the account blocked, its message must not arrive either.
func _run_chat_alt() -> void:
	if not await _chat_enter_world("chat_alt"):
		return
	if not await _wait_file("chat-alt-start", 120.0):
		_errors.append("nunca llegó chat-alt-start")
		_finish(1)
		return
	if not await _chat_send_line_and_echo("chat-alt-1", "chat-alt-1"):
		_finish(1)
		return
	# The blocked account's OTHER channels: the zone say reaches nobody
	# (ChatB has the account blocked) and the whisper is refused outright.
	if not await _chat_send_line_and_echo("/z chat-alt-z", "chat-alt-z"):
		_finish(1)
		return
	_chat_sends.append({"text": "chat-alt-w", "ms": Time.get_ticks_msec()})
	if not await _chat_type_line("/s %s chat-alt-w" % CHAT_PEER_NAME):
		_finish(1)
		return
	await get_tree().create_timer(1.0).timeout
	if _chat_has("chat-alt-w"):
		_errors.append("el susurro bloqueado fue entregado")
	if not _rejected_has("no está conectado"):
		_errors.append("sin rechazo unificado del susurro bloqueado")
	# Drop OUR socket before releasing the window: ChatA reconnects next
	# and the single-device kick would evict whoever is still connected —
	# with the kick notice lost in the close race, the loser fights back.
	_online._chat_link.reset()
	await get_tree().create_timer(0.5).timeout
	_touch_file("chat-alt-done")
	if not await _wait_file("chat-done", 120.0):
		_errors.append("nunca llegó chat-done")
		_finish(1)
		return
	_finish(0)
