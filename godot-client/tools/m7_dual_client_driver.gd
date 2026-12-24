extends SceneTree
## M7-04 §C local dual graphical client driver (no Docker/Nakama).
##
## Uses the production OnlineMain scene, GoZoneTransport and NetClient against
## an independent cmd/go-zone process. The Zone verifies a normal HMAC join
## ticket (same verifier as production); only the Nakama login/database layer
## is absent. This is a local direct demonstration, not the complete Nakama
## acceptance and not a replacement for real DB verification.
##
## Usage (from wt-integration):
##   godot --path godot-client -s res://tools/m7_dual_client_driver.gd -- \
##     --host=127.0.0.1 --port=PORT --ticket=TOKEN --name=DemoA --realm=1 \
##     --role=A --partner-name=DemoB --ignore-names=DemoFiller --out-dir=/path/demo --duration-ms=26000
##
## The driver renders the real vado_gris map with the production HUD/camera,
## injects real input actions (move/jump/dodge/attacks/abilities), captures
## screenshots of the actual rendered viewport, samples both clients' remote
## NPC raw snapshot trajectories, and writes a per-process JSON report.

var _host := "127.0.0.1"
var _port := 24700
var _ticket := ""
var _name := "DemoA"
var _partner_name := ""
var _realm := 1
var _role := "A"
var _ignore_names: Array = []
var _out_dir := "."
var _duration_ms := 26000
var _git_sha := ""
var _event_batch := false
var _protocol_info: Dictionary = {}

var _cfg: ClientConfig
var _online: OnlineMain
var _client: NetClient
var _connected_signals := false
var _scene_requested := false
var _scene_ms := 0
var _boot_ms := 0
var _run_start_ms := 0
var _phase := "boot"
var _done := false
var _failed := ""
var _exit_code := 0
var _leaving := false
var _leave_ms := 0
var _ready_flag_written := false
var _entered_world := false
var _input_log: Array = []

var _pressed: Dictionary = {}
var _release_at: Dictionary = {}
var _last_fps_ms := 0
var _fps_samples: Array = []
var _frames := 0
var _screenshots: Array = []
var _capture_busy := false
var _capture_seq := 0
var _shot_on_projectile := false
var _shot_on_status := false
var _shot_on_attack := false

var _events_total: Dictionary = {}
var _events_own: Dictionary = {}
var _event_log: Array = []
var _projectiles_seen := 0
var _own_hits := 0
var _own_deaths := 0
var _own_kills := 0
var _own_respawns := 0
var _own_action_seen: Array = []
var _own_actions_counts: Dictionary = {}
var _airborne_seen := false
var _own_death_seen := false
var _ability_hits: Dictionary = {}
var _status_events: Array = []
var _status_summary: Dictionary = {"applied_events": 0, "slowed_hits": 0, "client_active_seen": false, "client_expired_seen": false, "target_net_id": 0, "until_tick": 0, "applied_tick": 0, "active_ticks": [], "samples": 0}
var _own_respawn_after_death := false
var _own_health_min := 100
var _respawn_requests := 0
var _last_respawn_req_ms := 0
var _death_shot_ms := -1
var _respawn_shot_ms := -1

var _start_pos := Vector3.ZERO
var _last_pos := Vector3.ZERO
var _moved_total := 0.0
var _min_y := 1e9
var _max_y := -1e9
var _saw_other_player := false
var _other_players: Dictionary = {}
var _npc_names: Dictionary = {}
var _npc_traj: Dictionary = {}
var _npc_last_tick: Dictionary = {}
var _npc_last_pos: Dictionary = {}
var _last_npc_move_check_ms := 0
var _npc_positions_changed := false

var _step_state: Dictionary = {}
var _aim_npc_id := 0
var _welcome_zone := ""
var _welcome_tick_rate := 0
var _snapshots0 := 0
var _rejected_text := ""

const ACTION_NAMES := {
	0: "NONE", 1: "LIGHT", 2: "HEAVY", 3: "CHARGE", 4: "BLOCK", 5: "DODGE",
	6: "STAGGER", 7: "STUN", 8: "DEAD", 9: "ABILITY", 10: "SWAP",
}


func _init() -> void:
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--host="):
			_host = arg.trim_prefix("--host=")
		elif arg.begins_with("--port="):
			_port = int(arg.trim_prefix("--port="))
		elif arg.begins_with("--ticket="):
			_ticket = arg.trim_prefix("--ticket=")
		elif arg.begins_with("--name="):
			_name = arg.trim_prefix("--name=")
		elif arg.begins_with("--partner-name="):
			_partner_name = arg.trim_prefix("--partner-name=")
		elif arg.begins_with("--realm="):
			_realm = int(arg.trim_prefix("--realm="))
		elif arg.begins_with("--role="):
			_role = arg.trim_prefix("--role=")
		elif arg.begins_with("--ignore-names="):
			for nm in arg.trim_prefix("--ignore-names=").split(",", false):
				_ignore_names.append(nm)
		elif arg.begins_with("--out-dir="):
			_out_dir = arg.trim_prefix("--out-dir=")
		elif arg.begins_with("--duration-ms="):
			_duration_ms = int(arg.trim_prefix("--duration-ms="))
		elif arg.begins_with("--git-sha="):
			_git_sha = arg.trim_prefix("--git-sha=")
		elif arg == "--event-batch":
			_event_batch = true
	_boot_ms = Time.get_ticks_msec()
	_git_sha = OS.get_environment("M7_GIT_SHA") if _git_sha.is_empty() else _git_sha
	DirAccess.make_dir_recursive_absolute(_out_dir)


func _ready() -> void:
	pass


func _setup_window() -> void:
	var screen: Vector2i = DisplayServer.screen_get_size()
	var w: int = min(960, max(640, int(screen.x / 2) - 8))
	var h: int = min(540, max(360, int(float(w) * 0.5625)))
	var x: int = 0 if _role == "A" else w + 8
	if x + w > screen.x:
		x = max(0, screen.x - w)
	DisplayServer.window_set_size(Vector2i(w, h))
	DisplayServer.window_set_position(Vector2i(x, 0))
	print("DUAL_CLIENT_WINDOW role=%s size=%dx%d pos=%d,0 screen=%dx%d" % [_role, w, h, x, screen.x, screen.y])


func _start_scene() -> void:
	if _ticket.is_empty():
		_fail("missing --ticket")
		return
	_setup_window()
	_cfg = ClientConfig.new()
	_cfg.mode = ClientConfig.Mode.ONLINE
	_cfg.address = _host
	_cfg.port = _port
	_cfg.use_go_zone = true
	_cfg.auto_enter = false
	_cfg.realm = _realm
	_cfg.display_name = _name
	_cfg.character_id = 1
	_cfg.go_event_batch = _event_batch
	_cfg.ticket = _ticket.to_utf8_buffer()
	_cfg.quit_after_ticks = 0
	OnlineMain.config = _cfg
	_scene_ms = Time.get_ticks_msec()
	var err: Error = change_scene_to_file("res://scenes/client/online_main.tscn")
	if err != OK:
		_fail("change_scene_to_file error=%d" % err)
		return
	_scene_requested = true
	_phase = "wait_scene"


func _connect_signals() -> void:
	if _connected_signals or _client == null:
		return
	_connected_signals = true
	_client.combat_event.connect(_on_combat_event)
	_client.projectile_spawned.connect(_on_projectile_spawned)
	_client.rejected.connect(_on_rejected)
	_client.disconnected.connect(_on_disconnected)
	var s: Dictionary = _client.get_stats()
	_snapshots0 = int(s.get("snapshots", 0)) if s.has("snapshots") else 0


func _fail(reason: String) -> void:
	if _done:
		return
	_failed = reason
	_exit_code = 1
	_release_all()
	_write_report()
	_done = true
	quit(1)


func _on_rejected(code: int, text: String) -> void:
	_rejected_text = "rejected code=%d text=%s" % [code, text]
	if not _leaving:
		_fail(_rejected_text)


func _on_disconnected(text: String) -> void:
	if _leaving:
		return
	if not _done:
		_fail("disconnected before demo end: %s" % text)


func _on_combat_event(event: NetMessages.EntityEvent, own: bool) -> void:
	if event == null:
		return
	var key := str(event.event)
	_events_total[key] = int(_events_total.get(key, 0)) + 1
	if own:
		_events_own[key] = int(_events_own.get(key, 0)) + 1
		if event.event == NetMessages.EntityEvent.Kind.HIT:
			_own_hits += 1
		elif event.event == NetMessages.EntityEvent.Kind.DEATH:
			_own_deaths += 1
		elif event.event == NetMessages.EntityEvent.Kind.KILL:
			_own_kills += 1
		elif event.event == NetMessages.EntityEvent.Kind.RESPAWN:
			_own_respawns += 1
	if event.event == NetMessages.EntityEvent.Kind.HIT and event.attack_id >= 0x4000:
		var ak: String = str(event.attack_id)
		_ability_hits[ak] = int(_ability_hits.get(ak, 0)) + 1
		if event.attack_id == 16386:
			_status_summary["slowed_hits"] = int(_status_summary.get("slowed_hits", 0)) + 1
			# The client synthesizes STATUS APPLIED from this HIT; record that
			# the authoritative slow-shot skill id actually landed server-side.
	if event.event == NetMessages.EntityEvent.Kind.STATUS:
		_status_events.append({"t_ms": Time.get_ticks_msec() - _run_start_ms, "net_id": event.net_id,
			"attacker": event.attacker, "op": event.op, "status_id": event.status_id,
			"stacks": event.stacks, "until_tick": event.until_tick, "tick": event.tick,
			"source_entity": event.source_entity, "own": own})
		if event.status_id == 6 and event.op == NetMessages.EntityEvent.StatusOp.APPLIED:
			# Track the latest application only: a later slow hit resets the
			# display-window evidence so both clients compare the same hit tick.
			_status_summary["applied_events"] = int(_status_summary.get("applied_events", 0)) + 1
			_status_summary["target_net_id"] = event.net_id
			_status_summary["applied_tick"] = event.tick
			_status_summary["until_tick"] = event.until_tick
			_status_summary["duration_ticks"] = event.until_tick - event.tick
			_status_summary["source_entity"] = event.attacker
			_status_summary["client_active_seen"] = false
			_status_summary["client_expired_seen"] = false
			_status_summary["active_ticks"] = []
			_status_summary.erase("client_active_first_tick")
			_status_summary.erase("client_active_last_tick")
			_status_summary.erase("client_expired_tick")
			_shot_on_status = false
	if _event_log.size() < 256:
		_event_log.append({"t_ms": Time.get_ticks_msec() - _run_start_ms, "event": event.event,
			"net_id": event.net_id, "attacker": event.attacker, "own": own,
			"amount": event.amount, "attack_id": event.attack_id, "tick": event.tick,
			"op": event.op, "status_id": event.status_id, "stacks": event.stacks,
			"until_tick": event.until_tick, "source_entity": event.source_entity})


func _on_projectile_spawned(_spawn: NetMessages.EntitySpawn) -> void:
	_projectiles_seen += 1
	if not _shot_on_projectile:
		_shot_on_projectile = true
		_capture("projectile")


func _press(action: String, hold_ms: int) -> void:
	var now := Time.get_ticks_msec()
	if action != "move_forward" and action != "sprint" and _input_log.size() < 128:
		_input_log.append({"t_ms": now - _run_start_ms, "action": action, "hold_ms": hold_ms})
	if not _pressed.get(action, false):
		Input.action_press(action)
		_pressed[action] = true
	_release_at[action] = max(int(_release_at.get(action, 0)), now + hold_ms)


func _release(action: String) -> void:
	if _pressed.get(action, false):
		Input.action_release(action)
		_pressed[action] = false
	_release_at.erase(action)


func _release_all() -> void:
	for action: String in _pressed.keys():
		if _pressed[action]:
			Input.action_release(action)
	_pressed.clear()
	_release_at.clear()


func _process_releases() -> void:
	var now := Time.get_ticks_msec()
	for action: String in _release_at.keys():
		if now >= int(_release_at[action]):
			_release(action)


func _lead_target(base: Vector3, windup_s: float, speed_mps: float) -> Vector3:
	# Predict the nearest NPC's position at projectile arrival from the last
	# two raw snapshot samples (tick -> position). Bounded lead so a stationary
	# or jittery target never pulls the aim far off.
	var arr: Array = _npc_traj.get(_aim_npc_id, [])
	if arr.size() < 2:
		return base
	var a: Array = arr[arr.size() - 2]
	var b: Array = arr[arr.size() - 1]
	var dt_ticks: float = float(int(b[0]) - int(a[0]))
	if dt_ticks <= 0.0:
		return base
	var vel := Vector3((float(b[1]) - float(a[1])) / (dt_ticks / 60.0), 0.0,
		(float(b[3]) - float(a[3])) / (dt_ticks / 60.0))
	var ch: PlayerCharacter = _client.get_character()
	if ch == null:
		return base
	var own: Vector3 = ch.global_position
	var horiz: float = Vector2(base.x - own.x, base.z - own.z).length()
	var flight: float = windup_s + horiz / speed_mps
	var lead := Vector3(vel.x * flight, 0.0, vel.z * flight)
	var max_lead: float = 2.5
	if lead.length() > max_lead:
		lead = lead.normalized() * max_lead
	return base + lead


func _camera_look_at(target: Vector3) -> void:
	var ch: PlayerCharacter = _client.get_character()
	if ch == null:
		return
	var cam: CameraRig = _online.get_camera_rig()
	if cam == null:
		return
	var dx: float = target.x - ch.global_position.x
	var dz: float = target.z - ch.global_position.z
	var yaw: float = atan2(-dx, -dz)
	var horiz: float = sqrt(dx * dx + dz * dz)
	var pitch: float = 0.0
	if horiz > 0.1:
		pitch = atan2((target.y + 1.0) - (ch.global_position.y + 1.4), horiz)
		pitch = clampf(pitch, deg_to_rad(-35.0), deg_to_rad(35.0))
	cam.set_look(yaw, pitch)


func _views() -> Array:
	if _client == null:
		return []
	var rw: RemoteWorld = _client.get_remote_world()
	if rw == null:
		return []
	return rw.get_views()


func _is_ignored_name(nm: String) -> bool:
	return _ignore_names.has(nm)


func _is_partner_view(v: RemotePlayerView) -> bool:
	var nm: String = v.get_display_name()
	return not _partner_name.is_empty() and nm == _partner_name


func _nearest_npc() -> RemotePlayerView:
	var ch: PlayerCharacter = _client.get_character()
	if ch == null:
		return null
	var own: Vector3 = ch.global_position
	var best: RemotePlayerView = null
	var best_d: float = INF
	for v: RemotePlayerView in _views():
		if v.is_despawn_scheduled():
			continue
		var nm: String = v.get_display_name()
		if nm.is_empty() or nm == _name or _is_partner_view(v) or _is_ignored_name(nm):
			continue
		var p: Vector3 = v.get_drawn_position()
		var d: float = Vector2(p.x - own.x, p.z - own.z).length()
		if d < best_d:
			best_d = d
			best = v
	return best


func _sample_views() -> void:
	var own_name: String = _name
	for v: RemotePlayerView in _views():
		var nm: String = v.get_display_name()
		if _is_partner_view(v):
			if not v.is_despawn_scheduled():
				_saw_other_player = true
				_other_players[nm] = {
					"net_id": v.get_net_id(),
					"pos": [v.get_drawn_position().x, v.get_drawn_position().y, v.get_drawn_position().z],
					"action": v.get_drawn_action(),
					"health_q": v.get_drawn_health_q(),
				}
			continue
		if nm.is_empty() or nm == own_name or _is_ignored_name(nm):
			continue
		# The frozen Go wire has no NPC entity kind; any remote body that is
		# not the known partner name is an NPC in this local demo.
		_npc_names[nm] = true
		var id: int = v.get_net_id()
		var interp: RemoteInterpolator = v.get_interpolator()
		if interp == null:
			continue
		var newest: int = interp.get_newest_tick()
		var prev: int = int(_npc_last_tick.get(id, 0))
		if newest > prev:
			var pos_list: PackedVector3Array = interp.get_sample_positions()
			if pos_list.size() > 0:
				var p: Vector3 = pos_list[pos_list.size() - 1]
				var arr: Array = _npc_traj.get(id, [])
				arr.append([newest, p.x, p.y, p.z, v.get_drawn_action(), v.get_drawn_health_q()])
				if arr.size() > 1024:
					arr.pop_front()
				_npc_traj[id] = arr
				_npc_last_tick[id] = newest
				if _npc_last_pos.has(id):
					var oldp: Vector3 = _npc_last_pos[id]
					if oldp.distance_to(p) > 0.02:
						_npc_positions_changed = true
				_npc_last_pos[id] = p


func _sample_status() -> void:
	if _client == null or int(_status_summary.get("target_net_id", 0)) == 0:
		return
	var tr: StatusTracker = _client.get_status_tracker(int(_status_summary["target_net_id"]))
	if tr == null:
		return
	var tick: int = _client.get_estimated_server_tick()
	_status_summary["samples"] = int(_status_summary.get("samples", 0)) + 1
	var active_ids: Array = []
	for entry: StatusTracker.Entry in tr.get_active(tick):
		active_ids.append(entry.status_id)
	var present: bool = active_ids.has(6)
	if present:
		_status_summary["client_active_seen"] = true
		if int(_status_summary.get("client_active_first_tick", -1)) < 0:
			_status_summary["client_active_first_tick"] = tick
		_status_summary["client_active_last_tick"] = tick
		var at: Array = _status_summary.get("active_ticks", [])
		if at.is_empty() or int(at[at.size() - 1]) != tick:
			at.append(tick)
			if at.size() > 64:
				at.pop_front()
			_status_summary["active_ticks"] = at
		if not _shot_on_status:
			_shot_on_status = true
			_capture("slowed_status")
	elif bool(_status_summary.get("client_active_seen", false)) \
			and not bool(_status_summary.get("client_expired_seen", false)) \
			and tick >= int(_status_summary.get("until_tick", 0)):
		_status_summary["client_expired_seen"] = true
		_status_summary["client_expired_tick"] = tick
		_capture("slowed_expired")


func _sample_own() -> void:
	var ch: PlayerCharacter = _client.get_character()
	if ch == null:
		return
	var pos: Vector3 = ch.global_position
	if _last_pos == Vector3.ZERO:
		_start_pos = pos
		_last_pos = pos
	else:
		_moved_total += _last_pos.distance_to(pos)
		_last_pos = pos
	_min_y = min(_min_y, pos.y)
	_max_y = max(_max_y, pos.y)
	if not ch.grounded:
		_airborne_seen = true
	var act: int = ch.combat.action if ch.combat != null else 0
	var aname: String = str(ACTION_NAMES.get(act, str(act)))
	_own_actions_counts[aname] = int(_own_actions_counts.get(aname, 0)) + 1
	if not _own_action_seen.has(aname):
		_own_action_seen.append(aname)
	var hp: int = _client.get_health()
	_own_health_min = min(_own_health_min, hp)
	var now := Time.get_ticks_msec()
	if _client.is_dead():
		if not _own_death_seen:
			_own_death_seen = true
			_death_shot_ms = now - _run_start_ms
			_capture("death")
		if now - _last_respawn_req_ms > 400:
			var rt: int = _client.get_respawn_tick()
			if rt <= 0 or _client.get_estimated_server_tick() >= rt:
				_client.send_respawn_request(0)
				_respawn_requests += 1
				_last_respawn_req_ms = now
	elif _own_death_seen and not _own_respawn_after_death:
		_own_respawn_after_death = true
		_respawn_shot_ms = now - _run_start_ms
		_capture("respawn")


func _run_steps(now_ms: int) -> void:
	var t: int = now_ms - _run_start_ms
	var ch: PlayerCharacter = _client.get_character()
	if ch == null:
		return
	if _step_state.is_empty():
		_step_state = {"screenshots": {}, "last_shot": -1000, "last_press": -1000,
			"last_ability": -1000, "last_jump": -1000, "last_dodge": -1000,
			"moved_out": false, "last_tick_shot": -1000,
			"did_charge": false, "did_volley": false, "did_slow": false,
			"did_evade": false, "did_bash": false, "did_rush": false}
	# Aim and approach the nearest NPC (or north toward the fixture ring).
	var npc: RemotePlayerView = _nearest_npc()
	var own_pos: Vector3 = ch.global_position
	var target_pos: Vector3 = Vector3(0.0, 10.2, -11.0)
	if npc != null:
		target_pos = npc.get_drawn_position()
		_aim_npc_id = npc.get_net_id()
	_camera_look_at(target_pos)
	var dist: float = Vector2(target_pos.x - own_pos.x, target_pos.z - own_pos.z).length()
	# Initial screenshot and staged visual captures.
	var want: Dictionary = {}
	if t >= 900:
		want["spawn"] = true
	if not _client.is_dead():
		# Approach until ~5.5 m from the nearest NPC, then demonstrate actions.
		if dist > 4.0 and t < _duration_ms - 4000:
			_press("move_forward", 250)
			_press("sprint", 250)
		else:
			_release("move_forward")
			_release("sprint")
	else:
		_release("move_forward")
		_release("sprint")
	# Movement/jump/dodge demonstrations (both clients).
	if t >= 1600 and int(_step_state["last_jump"]) < 0:
		_press("jump", 90)
		_step_state["last_jump"] = t
		want["jump"] = true
	if t >= 2500 and not _own_action_seen.has("DODGE") and ch.grounded \
			and not _client.is_dead() and t - int(_step_state.get("last_dodge", -1000)) >= 1000:
		_press("move_forward", 250)
		_press("dodge", 90)
		_step_state["last_dodge"] = t
		if not _step_state["screenshots"].has("dodge"):
			want["dodge"] = true
	if t >= 3400 and not _step_state["moved_out"]:
		want["approach"] = true
		_step_state["moved_out"] = true
	# Combat (both local clients use the bow fixture): quick arrow, charged
	# bow_drawn, and all three bow abilities (volley, slowing, evasive shot).
	if not _client.is_dead() and t >= 3000 and dist <= 14.0:
		if t >= 3600 and int(_step_state["last_shot"]) < 0 and dist <= 11.5:
			_press("primary_attack", 80) # quick arrow
			_step_state["last_shot"] = t
			if not _shot_on_attack:
				_shot_on_attack = true
				_capture("quick_arrow")
		elif t >= 5000 and not _step_state["did_charge"] and dist <= 11.5:
			_press("primary_attack", 1050) # charged bow_drawn
			_step_state["did_charge"] = true
			want["charge"] = true
		elif t >= 7000 and t - int(_step_state.get("last_ability", -1000)) >= 950 \
				and not _step_state["did_slow"] and dist <= 7.0:
			_press("ability_2", 180) # bow_slowing_shot first (skill id 16386 -> slowed status 6)
			_step_state["did_slow"] = true
			_step_state["last_slow"] = t
			_step_state["last_ability"] = t
			want["slowing_shot"] = true
		elif t >= 8200 and t - int(_step_state.get("last_ability", -1000)) >= 950 \
				and not _step_state["did_volley"] and dist <= 7.0:
			_press("ability_1", 90) # bow_volley
			_step_state["did_volley"] = true
			_step_state["last_ability"] = t
			want["volley"] = true
		elif t >= 9400 and t - int(_step_state.get("last_ability", -1000)) >= 950 \
				and not _step_state["did_evade"] and dist <= 7.0:
			_press("ability_3", 90) # bow_evasive_shot
			_step_state["did_evade"] = true
			_step_state["last_ability"] = t
			want["evasive_shot"] = true
		elif t >= 20000 and t - int(_step_state.get("last_slow", 7000)) >= 12500 \
				and int(_status_summary.get("applied_events", 0)) == 0 \
				and t - int(_step_state.get("last_ability", -1000)) >= 950 and dist <= 7.0:
			_press("ability_2", 180) # retry after the 12 s cooldown if no slow hit yet
			_step_state["last_slow"] = t
			_step_state["last_ability"] = t
			want["slowing_shot_retry"] = true
		elif t >= 11200 and t - int(_step_state.get("last_ability", -1000)) >= 950 \
				and t - int(_step_state["last_tick_shot"]) >= 900 and dist <= 12.0 and ch.combat != null:
			_press("primary_attack", 80)
			_step_state["last_tick_shot"] = t
	# Timed visual screenshots.
	for pair: Array in [[5600, "combat1"], [7800, "combat2"], [10400, "combat3"], [13600, "combat4"], [17000, "combat5"]]:
		if t >= int(pair[0]) and not _step_state["screenshots"].has(pair[1]) and not _capture_busy:
			_step_state["screenshots"][pair[1]] = 1
			want[pair[1]] = true
	for tag: String in want.keys():
		if not _step_state["screenshots"].has(tag):
			_step_state["screenshots"][tag] = 1
			_capture(tag)
			break


func _capture(tag: String) -> void:
	if _capture_busy or _online == null:
		return
	_capture_busy = true
	await process_frame
	await RenderingServer.frame_post_draw
	var img: Image = root.get_texture().get_image()
	if img == null:
		_capture_busy = false
		return
	var path: String = _out_dir.path_join("%s_%02d_%s.png" % [_role, _capture_seq, tag])
	_capture_seq += 1
	var err: Error = img.save_png(path)
	var center: Color = img.get_pixel(img.get_width() / 2, img.get_height() / 2)
	_screenshots.append({
		"tag": tag, "path": path, "error": err,
		"width": img.get_width(), "height": img.get_height(),
		"center_rgba": [center.r, center.g, center.b, center.a],
		"t_ms": Time.get_ticks_msec() - _run_start_ms,
	})
	_capture_busy = false


func _capture_protocol_info() -> void:
	if _client == null or not is_instance_valid(_client):
		return
	var trc: NetTransport = _client.get_transport()
	if trc is GoZoneTransport:
		var info: Dictionary = (trc as GoZoneTransport).get_go_protocol_info()
		# A graceful LEAVE closes the transport and _reset_session() zeroes the
		# per-session flags/counters. Never overwrite an already captured live
		# view with such an all-zero reset view.
		var reset_view: bool = int(info.get("events_delivered", 0)) == 0 \
			and int(info.get("single_event_events", 0)) == 0 \
			and int(info.get("event_batch_events", 0)) == 0 \
			and int(info.get("event_batch_datagrams", 0)) == 0 \
			and int(info.get("ack_single_datagrams", 0)) == 0 \
			and int(info.get("ack_batch_datagrams", 0)) == 0 \
			and not _protocol_info.is_empty()
		if not reset_view:
			_protocol_info = info


func _write_report() -> void:
	_capture_protocol_info()
	var now := Time.get_ticks_msec()
	var fps_min := 0.0
	var fps_max := 0.0
	var fps_avg := 0.0
	if not _fps_samples.is_empty():
		fps_min = 1e9
		var sum := 0.0
		for f: float in _fps_samples:
			fps_min = min(fps_min, f)
			fps_max = max(fps_max, f)
			sum += f
		fps_avg = sum / float(_fps_samples.size())
	_report["role"] = _role
	_report["style"] = "bow"
	_report["name"] = _name
	_report["partner_name"] = _partner_name
	_report["realm"] = _realm
	_report["host"] = _host
	_report["port"] = _port
	_report["zone"] = _welcome_zone
	_report["welcome_tick_rate"] = _welcome_tick_rate
	_report["welcome_realm"] = _realm
	_report["mode"] = "local_direct_go_zone_no_nakama"
	_report["go_event_batch_requested"] = _event_batch
	_report["protocol_info"] = _protocol_info
	_report["ability_hits"] = _ability_hits
	_report["status_events"] = _status_events
	_report["status_summary"] = _status_summary
	_report["godot_version"] = str(Engine.get_version_info().get("string", ""))
	_report["godot_version_full"] = Engine.get_version_info()
	_report["os"] = OS.get_name()
	_report["git_sha"] = _git_sha
	_report["started_ms"] = _boot_ms
	_report["duration_ms"] = now - _run_start_ms if _run_start_ms > 0 else 0
	_report["failed"] = _failed
	_report["rejected_text"] = _rejected_text
	_report["exit_code"] = _exit_code
	_report["net_id"] = _client.get_net_id() if _client != null else 0
	_report["entered_world"] = _entered_world
	_report["in_world"] = _client != null and _client.get_state() == NetClient.State.IN_WORLD
	_report["input_log"] = _input_log
	_report["local_tick_end"] = _client.get_local_tick() if _client != null else 0
	_report["last_snapshot_tick"] = _client.get_last_snapshot_tick() if _client != null else 0
	_report["client_stats"] = _client.get_stats() if _client != null else {}
	_report["fps"] = {"samples": _fps_samples.size(), "min": fps_min, "avg": fps_avg, "max": fps_max,
		"frames": _frames, "last": Engine.get_frames_per_second()}
	_report["own"] = {
		"start_pos": [_start_pos.x, _start_pos.y, _start_pos.z],
		"final_pos": [_last_pos.x, _last_pos.y, _last_pos.z],
		"moved_total_m": _moved_total,
		"min_y": _min_y if _min_y < 1e8 else 0.0,
		"max_y": _max_y if _max_y > -1e8 else 0.0,
		"airborne_seen": _airborne_seen,
		"actions_seen": _own_action_seen,
		"actions_counts": _own_actions_counts,
		"health_min": _own_health_min,
		"death_seen": _own_death_seen,
		"respawn_after_death": _own_respawn_after_death,
		"respawn_requests": _respawn_requests,
		"death_shot_ms": _death_shot_ms,
		"respawn_shot_ms": _respawn_shot_ms,
		"hits": _own_hits,
		"deaths": _own_deaths,
		"kills": _own_kills,
		"respawns": _own_respawns,
	}
	_report["events_total"] = _events_total
	_report["events_own"] = _events_own
	_report["event_log"] = _event_log
	_report["projectiles_seen"] = _projectiles_seen
	_report["saw_other_player"] = _saw_other_player
	_report["other_players"] = _other_players
	_report["npc_names"] = _npc_names.keys()
	_report["npc_trajectories"] = _npc_traj
	_report["npc_positions_changed"] = _npc_positions_changed
	_report["screenshots"] = _screenshots
	var txt: String = JSON.stringify(_report, "  ")
	var path: String = _out_dir.path_join("%s_report.json" % _role)
	var f: FileAccess = FileAccess.open(path, FileAccess.WRITE)
	if f != null:
		f.store_string(txt)
		f.close()
	print("DUAL_CLIENT_REPORT %s failed=%s exit=%d in_world=%s" % [
		path, _failed, _exit_code, str(_report["in_world"])])


var _report: Dictionary = {}


func _finish_ok() -> void:
	if _done:
		return
	# Capture final protocol and send/receive counters BEFORE leave/reset.
	_capture_protocol_info()
	_release_all()
	_exit_code = 0
	_leaving = true
	_phase = "leaving"
	_leave_ms = Time.get_ticks_msec()
	if _client != null and _client.get_state() == NetClient.State.IN_WORLD:
		_client.leave()


func _finish_quit() -> void:
	if _done:
		return
	_release_all()
	_write_report()
	_done = true
	quit(_exit_code)


func _process(_delta: float) -> bool:
	var now := Time.get_ticks_msec()
	if _done:
		return true
	match _phase:
		"boot":
			_start_scene()
		"wait_scene":
			if current_scene is OnlineMain:
				_online = current_scene as OnlineMain
				_phase = "wait_client"
			elif now - _scene_ms > 25000:
				_fail("timeout loading OnlineMain scene")
		"wait_client":
			if _online != null and _online.get_client() != null:
				_client = _online.get_client()
				_connect_signals()
				_phase = "wait_world"
			elif now - _scene_ms > 25000:
				_fail("timeout creating NetClient")
		"wait_world":
			if _client != null and _client.get_state() == NetClient.State.IN_WORLD \
					and _client.get_character() != null and _online.get_world() != null:
				_welcome_zone = _client.get_welcome().zone_id if _client.get_welcome() != null else ""
				_welcome_tick_rate = _client.get_welcome().tick_rate if _client.get_welcome() != null else 0
				var tr: NetTransport = _client.get_transport()
				if tr is GoZoneTransport:
					_protocol_info = (tr as GoZoneTransport).get_go_protocol_info()
				_entered_world = true
				_run_start_ms = now
				_phase = "run"
				print("DUAL_CLIENT_IN_WORLD role=%s name=%s net_id=%d zone=%s local_tick=%d" % [
					_role, _name, _client.get_net_id(), _welcome_zone, _client.get_local_tick()])
				if not _ready_flag_written:
					_ready_flag_written = true
					var rf := FileAccess.open(_out_dir.path_join("%s_ready.flag" % _role), FileAccess.WRITE)
					if rf != null:
						rf.store_string(str(_client.get_net_id()))
						rf.close()
				_capture("spawn")
			elif now - _scene_ms > 35000:
				var st: String = NetClient.State.keys()[_client.get_state()] if _client != null else "no_client"
				_fail("timeout entering world state=%s rejected=%s" % [st, _rejected_text])
		"run":
			_frames += 1
			if _client == null or _client.get_character() == null:
				_fail("client/character disappeared during run")
				return true
			_process_releases()
			if now - _last_fps_ms >= 100:
				_last_fps_ms = now
				_fps_samples.append(Engine.get_frames_per_second())
			_sample_views()
			_sample_own()
			_sample_status()
			_run_steps(now)
			if now - _run_start_ms >= _duration_ms:
				_finish_ok()
			elif now - _run_start_ms > _duration_ms + 25000:
				_fail("watchdog timeout")
		"leaving":
			_process_releases()
			if now - _leave_ms >= 900:
				_finish_quit()
	if _phase == "run" and _exit_code != 0 and _done:
		return true
	return false
