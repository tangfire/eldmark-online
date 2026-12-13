extends TestCase
## Tests of [OnlineMain] (docs/networking.md, 1.2 and 17.5) against a real [ZoneServer] in the same process:
## the whole scene, with the zone loaded in a thread, and the shutdown via [code]--quit-after-ticks[/code]
## (which here does not close the process: [member OnlineMain.quit_hook] collects the exit code).
## [br]- Normal client: camera, HUD and animated humanoid on spawn, and the loading screen gone.
## [br]- Bot: no camera or HUD, report when finished, standing still at the end and exit code 0.
## [br]- Rejection, server shutdown and unknown zone: exit code 1 and a report.
## [br]- The [code]progress[/code] scenario ([BotProgressScenario], progression.md §15 P8): equips the bow,
## gives gold and a potion, rewrites the report at each step and exits with 0 and its progress in the
## report; if a step is not fulfilled, code 1 and the reason in the report.

const ONLINE_MAIN_SCENE: String = "res://scenes/client/online_main.tscn"
const REPORT_FILE: String = "test_online_main_report.json"
const WAIT_FRAMES: int = 900

var _root: Node
var _server_viewport: SubViewport
var _server: ZoneServer
var _online: OnlineMain
var _port: int = 0
var _exit_codes: Array[int] = []
var _saved_config: ClientConfig
var _saved_hook: Callable
var _saved_max_fps: int = 0
var _saved_interactive: bool = false
var _saved_front_hook: Callable
var _front_notices: Array[String] = []


func before_each() -> void:
	_saved_config = OnlineMain.config
	_saved_hook = OnlineMain.quit_hook
	_saved_max_fps = Engine.max_fps
	_saved_interactive = OnlineMain.force_interactive
	_saved_front_hook = OnlineMain.front_hook
	_front_notices.clear()
	_exit_codes.clear()
	OnlineMain.quit_hook = func(code: int) -> void: _exit_codes.append(code)
	DirAccess.remove_absolute(NetHarness.build_path(REPORT_FILE))
	_root = Node.new()
	_root.name = "OnlineMainTest"
	tree.root.add_child(_root)


func after_each() -> void:
	if is_instance_valid(_online):
		_online.get_parent().remove_child(_online)
		_online.free()
	_online = null
	if is_instance_valid(_server_viewport):
		_server_viewport.free()
	_server_viewport = null
	_server = null
	if is_instance_valid(_root):
		tree.root.remove_child(_root)
		_root.free()
	_root = null
	OnlineMain.config = _saved_config
	OnlineMain.quit_hook = _saved_hook
	Engine.max_fps = _saved_max_fps
	OnlineMain.force_interactive = _saved_interactive
	OnlineMain.front_hook = _saved_front_hook
	Input.action_release(&"move_forward")
	await wait_process_frames(2)


# --- Helpers ----------------------------------------------------------------------------------

## Server with the real test_world zone listening on a free port.
func _start_server(zone_id: String = "test_world", max_players: int = 8, debug_commands: bool = false) -> void:
	_port = NetHarness.free_udp_port()
	_server_viewport = NetHarness.make_world_viewport(_root, NetZones.scene_path("test_world"))
	var config := ServerConfig.new()
	config.port = _port
	config.zone_id = zone_id
	config.max_players = max_players
	config.debug_commands = debug_commands
	_server = NetHarness.start_server(_server_viewport, config)
	await wait_physics_frames(3)


## Networked client with the real scene.
func _start_online(mode: ClientConfig.Mode, configure: Callable = Callable()) -> void:
	var config := ClientConfig.new()
	config.mode = mode
	config.port = _port
	config.realm = NetProtocol.Realm.SOLMARCH
	config.display_name = "Ana"
	config.bot_seed = 3
	config.report_path = NetHarness.build_path(REPORT_FILE)
	if configure.is_valid():
		configure.call(config)
	OnlineMain.config = config
	var packed: PackedScene = load(ONLINE_MAIN_SCENE) as PackedScene
	_online = packed.instantiate() as OnlineMain
	tree.root.add_child(_online)


func _wait_until(condition: Callable, max_frames: int = WAIT_FRAMES) -> bool:
	for _i: int in max_frames:
		if condition.call():
			return true
		await tree.physics_frame
	return condition.call()


func _in_world() -> bool:
	return _online.get_client() != null and _online.get_client().get_state() == NetClient.State.IN_WORLD


func _exited() -> bool:
	return not _exit_codes.is_empty()


# --- Tests ------------------------------------------------------------------------------------

func test_human_client_loads_the_zone_and_mounts_camera_hud_and_visual() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.ONLINE)
	var client: NetClient = _online.get_client()
	assert_true(await _wait_until(_in_world), "gets into the world (state %s)"
			% NetClient.State.keys()[client.get_state()])
	var world: Node3D = _online.get_world()
	if not assert_not_null(world, "the zone was loaded"):
		return
	assert_eq(world.name, "TestWorld", "the one from the WELCOME")
	var character: PlayerCharacter = client.get_character()
	assert_not_null(character)
	assert_not_null(_online.get_camera_rig(), "with an action camera")
	assert_not_null(_online.get_hud(), "and HUD")
	assert_null(_online.get_bot_brain(), "and without a bot brain")
	var visual: HumanoidVisual = character.get_node_or_null(^"Visual/HumanoidVisual") \
			as HumanoidVisual
	assert_not_null(visual, "with the animated humanoid")
	for child: Node in character.get_node(^"Visual").get_children():
		assert_false(child is MeshInstance3D, "and without the provisional capsule")
	assert_false(_online.get_loading_screen().is_showing(), "the loading screen is removed on spawn")
	assert_true(_online.get_ui_root().is_session_active(), "and the interface manager's session has begun")
	assert_eq(_server.get_player_count(), 1)
	# A few seconds of play: the prediction matches the server.
	await wait_physics_frames(90)
	var stats: Dictionary = client.get_stats()
	assert_eq(stats["unexplained_diffs"], 0, "%s" % [stats])
	assert_true(stats["matches"] > 20)
	assert_true(_exit_codes.is_empty())


func test_bot_has_no_camera_and_finishes_with_a_report_and_code_zero() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.quit_after_ticks = 300)
	assert_true(await _wait_until(_in_world))
	assert_null(_online.get_camera_rig(), "a bot has no camera")
	assert_null(_online.get_hud(), "nor HUD")
	assert_not_null(_online.get_bot_brain(), "but it does have a brain")
	assert_null(_online.get_ui_root(), "nor screens")
	assert_null(_online.get_loading_screen())
	assert_true(await _wait_until(_exited), "on reaching --quit-after-ticks it closes")
	assert_eq(_exit_codes, [0] as Array[int], "with code 0, only once")
	var report: Dictionary = NetHarness.read_report(NetHarness.build_path(REPORT_FILE))
	assert_eq(report.get("name"), "Ana")
	assert_eq(report.get("mode"), "BOT")
	assert_eq(report.get("zone"), "test_world")
	assert_eq(report.get("rejected"), false)
	assert_eq(report.get("state"), "IN_WORLD", "the report is written before leaving the zone")
	assert_eq(int(report.get("unexplained_diffs", -1)), 0)
	assert_true(int(report.get("matches", 0)) > 50)
	var final_state: Dictionary = report.get("final", {})
	assert_true(bool(final_state.get("exact", false)))
	var velocity: Array = final_state.get("velocity", [1.0, 1.0, 1.0])
	assert_vec_near(Vector3(velocity[0], velocity[1], velocity[2]), Vector3.ZERO, 0.001,
			"the bot ends standing still")
	# Leaves the zone with CLIENT_LEAVE: the server is left without players.
	assert_true(await _wait_until(func() -> bool: return _server.get_player_count() == 0),
			"the server removes the bot that leaves")


func test_the_bot_brain_follows_bot_brain_and_bot_cheat() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.bot_brain = ClientConfig.BOT_BRAIN_COMBAT)
	assert_true(await _wait_until(_in_world))
	var brain: BotBrain = _online.get_bot_brain()
	if assert_not_null(brain, "with a brain"):
		assert_eq(brain.get_pattern(), BotBrain.Pattern.COMBAT, "--bot-brain=combat fights")
		assert_true(brain.has_enemy_finder(), "and knows how to look for enemies")


func test_a_combat_cheat_mode_gives_the_bot_the_cheaters_brain() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.bot_cheat = BotCheater.MODE_REACH)
	assert_true(await _wait_until(_in_world))
	var brain: BotBrain = _online.get_bot_brain()
	if assert_not_null(brain):
		assert_true(brain is BotCheatBrain, "--bot-cheat=reach uses the cheater's brain")
		assert_true(brain.has_enemy_finder())


# Phase 4 (war) revision: the dead bot asks to respawn as soon as it can, like someone pressing the button (without
# asking it would wait for the automatic respawn; with waves, that took it out of its own).
func test_a_dead_bot_asks_for_its_respawn_as_soon_as_it_can() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.BOT)
	assert_true(await _wait_until(_in_world))
	var client: NetClient = _online.get_client()
	var combatant: Combatant = _server.get_combat().get_combatant(client.get_net_id())
	if not assert_not_null(combatant):
		return
	var timing: CombatTiming = _server.get_combat_timing()
	timing.respawn = 60
	timing.auto_respawn = 100000
	_server.get_combat().kill(combatant, _server.get_tick() + 1)
	assert_true(await _wait_until(func() -> bool: return client.is_dead(), 120), "the bot knows it is dead")
	var back: bool = await _wait_until(func() -> bool: return combatant.is_alive(), 400)
	assert_true(back, "it respawns when asked, well before the automatic one")
	assert_true(int(client.get_stats()["respawn_requests"]) >= 1, "with its RESPAWN_REQUEST")
	assert_eq(_server.get_combat().stats[&"respawns"], 1)
	await wait_physics_frames(90)
	var peer: ServerPeer = _server.get_peer(_server.get_peer_ids()[0])
	assert_eq(peer.strikes_total, 0, "neither too early nor too much: no warning from the server")


func test_the_default_bot_brain_wanders() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.BOT)
	assert_true(await _wait_until(_in_world))
	var brain: BotBrain = _online.get_bot_brain()
	if assert_not_null(brain):
		assert_eq(brain.get_pattern(), BotBrain.Pattern.WANDER)
		assert_false(brain is BotCheatBrain)


func test_rejection_ends_with_code_one_and_the_reason_in_the_report() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.display_name = "ab"
		config.quit_after_ticks = 600)
	assert_true(await _wait_until(_exited), "it closes")
	assert_eq(_exit_codes, [1] as Array[int])
	var report: Dictionary = NetHarness.read_report(NetHarness.build_path(REPORT_FILE))
	assert_eq(report.get("rejected"), true)
	assert_eq(int(report.get("reject_result", 0)), NetProtocol.Result.NAME)
	assert_eq(report.get("reject_text"), NetProtocol.result_text(NetProtocol.Result.NAME))
	assert_eq(_server.get_player_count(), 0)


func test_server_shutdown_ends_with_code_one_and_keeps_the_report() -> void:
	await _start_server()
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.quit_after_ticks = 3000)
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(60)
	_server.stop("Cierre de prueba")
	assert_true(await _wait_until(_exited), "it closes when the server leaves")
	assert_eq(_exit_codes, [1] as Array[int])
	var report: Dictionary = NetHarness.read_report(NetHarness.build_path(REPORT_FILE))
	assert_eq(report.get("disconnect_text"), "Cierre de prueba")
	assert_eq(report.get("state"), "CLOSED")
	assert_true(int(report.get("matches", 0)) > 10, "with what was lived up to then")


func test_unknown_zone_from_the_server_ends_with_code_one() -> void:
	await _start_server("zona_que_no_existe")
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.quit_after_ticks = 600)
	assert_true(await _wait_until(_exited), "there is no zone to load: it closes")
	assert_eq(_exit_codes, [1] as Array[int])
	assert_true(await _wait_until(func() -> bool: return _server.get_player_count() == 0, 120),
			"and it is not recorded on the server")


func test_quit_after_ticks_without_entering_the_world_is_a_failure() -> void:
	# Without a server to reach: the tick limit arrives before the connection failure.
	_port = NetHarness.free_udp_port()
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.quit_after_ticks = 30)
	assert_true(await _wait_until(_exited, 300))
	assert_eq(_exit_codes, [1] as Array[int], "not getting into the zone is a failure")
	var report: Dictionary = NetHarness.read_report(NetHarness.build_path(REPORT_FILE))
	assert_eq(report.get("state"), "CONNECTING")


func test_the_progress_scenario_equips_the_bow_gives_gold_and_a_potion_and_leaves() -> void:
	await _start_server("test_world", 8, true)
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.realm = NetProtocol.Realm.VARDHEIM
		config.bot_scenario = ClientConfig.BOT_SCENARIO_PROGRESS)
	assert_true(await _wait_until(func() -> bool: return _online.get_bot_scenario() != null), "it appears with the scenario")
	var scenario: BotProgressScenario = _online.get_bot_scenario()
	# Each step rewrites the report: it is read right afterward (OnlineMain writes it earlier, it connected first).
	var phases: Array[String] = []
	scenario.phase_completed.connect(func(_phase: String) -> void:
		var interim: Dictionary = NetHarness.read_report(NetHarness.build_path(REPORT_FILE))
		phases.append(str((interim.get("scenario", {}) as Dictionary).get("phase", ""))))
	var net_id: int = _online.get_client().get_net_id()
	var server_record: Array[ProgressRecord] = []
	var gold_given: bool = await _wait_until(func() -> bool:
		var player: PlayerProgress = _server.get_progress().get_player(net_id)
		if player != null:
			server_record.assign([player.record.duplicate_record()])
		return scenario.get_phase() == "gold", 900)
	assert_true(gold_given, "it manages to give the gold")
	assert_true(await _wait_until(_exited, 900), "and on finishing it exits")
	assert_eq(_exit_codes, [0] as Array[int], "with code 0")
	assert_eq(phases, ["equip", "gold", "potion", "done"] as Array[String], "the report, rewritten after each step")
	var report: Dictionary = NetHarness.read_report(NetHarness.build_path(REPORT_FILE))
	var summary: Dictionary = report.get("scenario", {})
	assert_eq([summary.get("phase"), summary.get("error"), summary.get("completed")],
			["done", "", ["equip", "gold", "potion", "done"]], "the whole scenario, without error")
	assert_eq(summary.get("bow_slot"), [1.0, 1.0], "the bow, in WEAPON_2 (in JSON, numbers)")
	assert_false(bool(summary.get("already_equipped", true)), "he equipped it himself (the squire carries it in the bag)")
	var progress: Dictionary = report.get("progress", {})
	var by_slot: Dictionary = {}
	var potions: int = 0
	for item: Dictionary in progress.get("items", []):
		by_slot["%d:%d" % [int(item["container"]), int(item["slot"])]] = item["def_id"]
		if item["def_id"] == "potion_health":
			potions += int(item["count"])
	assert_eq([by_slot.get("1:0"), by_slot.get("1:1")], ["sword_shield_vado", "bow_vado"], "the report's equipment")
	assert_eq(potions, 4, "the three from the kit and the given one")
	assert_eq(progress.get("wallets"), [{"currency": 1.0, "balance": 50.0}, {"currency": 2.0, "balance": 0.0}],
			"and the balances")
	assert_eq(int(progress.get("active_weapon_slot", -1)), 0, "with the sword in hand")
	assert_eq(int(progress.get("pending", -1)), 0, "without requests in flight")
	if assert_eq(server_record.size(), 1, "the server had its record"):
		assert_eq(server_record[0].wallets[Currency.Code.GOLD], 50, "with the gold given")
	assert_true(await _wait_until(func() -> bool: return _server.get_player_count() == 0), "leaves the zone")


func test_a_progress_scenario_step_that_never_happens_ends_with_code_one() -> void:
	# Without --debug-commands in the zone, the gold never arrives.
	await _start_server()
	_start_online(ClientConfig.Mode.BOT, func(config: ClientConfig) -> void:
		config.realm = NetProtocol.Realm.VARDHEIM
		config.bot_scenario = ClientConfig.BOT_SCENARIO_PROGRESS)
	assert_true(await _wait_until(func() -> bool: return _online.get_bot_scenario() != null))
	_online.get_bot_scenario().step_timeout_ticks = 90
	assert_true(await _wait_until(_exited, 900), "it closes")
	assert_eq(_exit_codes, [1] as Array[int], "with code 1")
	var summary: Dictionary = NetHarness.read_report(NetHarness.build_path(REPORT_FILE)).get("scenario", {})
	assert_eq(summary.get("phase"), "equip", "the bow does")
	assert_true(str(summary.get("error", "")).contains("«gold»"), "and the reason: %s" % summary.get("error"))


# --- The session flow (UI-03, UI-06, UI-47, GUE-41, MUN-41) --------------------------------------

## A human client that stays in the session: with a screen (it is "interactive") and a realm, so there is no realm choice.
func _start_human() -> void:
	OnlineMain.force_interactive = true
	_start_online(ClientConfig.Mode.ONLINE)


func _press_key(key: Key) -> void:
	var event: InputEventKey = InputEventKey.new()
	event.keycode = key
	event.physical_keycode = key
	event.pressed = true
	tree.root.push_input(event)


func test_the_loading_screen_runs_through_its_phases_and_goes_away() -> void:
	await _start_server()
	_start_human()
	var seen: Array[String] = []
	for _i: int in WAIT_FRAMES:
		var phase: String = _online.get_loading_screen().get_phase_name()
		if not phase.is_empty() and not seen.has(phase):
			seen.append(phase)
		if _in_world():
			break
		await tree.physics_frame
	assert_true(_in_world(), "gets into the world")
	assert_true(seen.has("connecting"), "it starts connecting: %s" % [seen])
	assert_true(seen.has("loading") or seen.has("entering"), "then loads or enters: %s" % [seen])
	assert_false(_online.get_loading_screen().is_showing(), "and it is gone once the character spawns")


func test_a_server_that_closes_leaves_a_notice_with_retry_and_back() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	_server.stop("El servidor se reinicia")
	var notice: ConnectionNotice = _online.get_connection_notice()
	assert_true(await _wait_until(func() -> bool: return notice.is_showing()), "the notice appears")
	assert_eq(notice.get_kind(), ConnectionNotice.Kind.SHUTDOWN, "it knows the server is closing")
	assert_eq(notice.get_detail_label().text, "El servidor se reinicia", "with the server's own text")
	assert_true(notice.get_retry_button().visible, "Retry is offered")
	assert_true(notice.get_back_button().visible, "and so is Back")
	assert_false(_online.get_ui_root().is_session_active(), "Esc does nothing behind it")
	assert_true(_online.get_camera_rig().is_ui_holding_cursor(), "the cursor is free to press the buttons")
	assert_true(_exit_codes.is_empty(), "and the process does not close")


func test_back_returns_to_the_realm_choice() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	_server.stop("Cierre")
	var notice: ConnectionNotice = _online.get_connection_notice()
	assert_true(await _wait_until(func() -> bool: return notice.is_showing()))
	notice.get_back_button().pressed.emit()
	assert_true(await _wait_until(func() -> bool: return _online.get_realm_select() != null 			and _online.get_realm_select().is_visible_in_tree()), "Back leads to the realm choice")
	assert_false(notice.is_showing(), "and the notice is gone")
	assert_null(_online.get_hud(), "with the session's nodes removed")
	assert_null(_online.get_world())
	assert_false(_online.get_ui_root().is_session_active(), "and the manager's session is over")
	assert_eq(Input.mouse_mode, Input.MOUSE_MODE_VISIBLE, "with the cursor back")


func test_a_server_that_goes_silent_is_noticed_within_five_seconds_and_retry_connects_again() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	# The server stops answering without closing anything: what a killed process looks like from the client.
	_server.set_physics_process(false)
	var notice: ConnectionNotice = _online.get_connection_notice()
	var waited: int = 0
	while not notice.is_showing() and waited < 600:
		await tree.physics_frame
		waited += 1
	assert_true(notice.is_showing(), "the notice appears")
	assert_true(waited <= 5 * 60, "in less than 5 s (%d ticks)" % waited)
	assert_eq(notice.get_kind(), ConnectionNotice.Kind.LOST)
	assert_true(notice.get_retry_button().visible and notice.get_back_button().visible, "with Retry and Back")
	# The server comes back (and forgets the dead peer after its own timeout); Retry connects again.
	_server.set_physics_process(true)
	assert_true(await _wait_until(func() -> bool: return _server.get_player_count() == 0, 1200), "the old body is gone")
	notice.get_retry_button().pressed.emit()
	assert_false(notice.is_showing(), "Retry hides the notice at once")
	assert_true(await _wait_until(_in_world, 1800), "and connects again with the same data")
	assert_not_null(_online.get_hud(), "with a new session")
	assert_true(_online.get_ui_root().is_session_active(), "whose Esc works again")


func test_a_server_that_closes_while_the_zone_loads_leaves_only_the_notice() -> void:
	await _start_server()
	_start_human()
	# A slow zone load: the polling of the thread is held from the WELCOME on, and the server closes meanwhile.
	var closed: Array[bool] = [false]
	var client: NetClient = _online.get_client()
	client.welcomed.connect(func(_welcome: NetMessages.Welcome) -> void:
		_online.set_process(false)
		_server.stop("Mantenimiento")
		closed[0] = true)
	assert_true(await _wait_until(func() -> bool: return closed[0]), "the WELCOME arrives and the zone starts loading")
	assert_true(_online.get_loading_screen().is_showing(), "with the loading screen up")
	var notice: ConnectionNotice = _online.get_connection_notice()
	assert_true(await _wait_until(func() -> bool: return notice.is_showing()), "the notice appears")
	# The load finishes now (as it would have in the thread meanwhile).
	_online.set_process(true)
	await wait_physics_frames(120)
	assert_true(notice.is_showing(), "and stays")
	assert_false(_online.get_loading_screen().is_showing(), "the loading screen is not left over it")
	assert_null(_online.get_world(), "no zone is added to a dead session")
	assert_eq(notice.get_kind(), ConnectionNotice.Kind.SHUTDOWN)
	assert_eq(notice.get_detail_label().text, "Mantenimiento")
	assert_true(notice.get_index() > _online.get_loading_screen().get_index(), "and the notice is drawn above the loading screen")
	notice.get_back_button().pressed.emit()
	assert_true(await _wait_until(func() -> bool: return _online.get_realm_select() != null 			and _online.get_realm_select().is_visible_in_tree()), "Back leads to the realm choice")


func test_a_server_that_dies_after_the_ready_message_is_noticed_within_five_seconds() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(func() -> bool:
		return _online.get_client() != null and _online.get_client().get_state() == NetClient.State.WELCOMED, 1800),
			"the WELCOME arrives")
	# The server stops before it can answer CLIENT_READY with the SPAWN.
	_server.set_physics_process(false)
	assert_true(await _wait_until(func() -> bool:
		return _online.get_client().get_state() == NetClient.State.READY_SENT, 1800), "CLIENT_READY goes out")
	var notice: ConnectionNotice = _online.get_connection_notice()
	var waited: int = 0
	while not notice.is_showing() and waited < 900:
		await tree.physics_frame
		waited += 1
	assert_true(notice.is_showing(), "the notice appears")
	assert_true(waited <= 6 * 60, "within about 5 s (%d ticks)" % waited)
	assert_false(_online.get_loading_screen().is_showing(), "with no loading screen over it")
	assert_true(notice.get_back_button().visible, "and a way out")


func test_an_informative_notice_is_not_the_detail_of_a_lost_connection() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	var peer: ServerPeer = _server.get_peer(_server.get_peer_ids()[0])
	_server.send_notice(peer, "/atascado: interrumpido")
	assert_true(await _wait_until(func() -> bool: return _online.get_client().get_last_notice_code() 			== NetProtocol.NoticeCode.INFO), "the informative notice arrives")
	_server.set_physics_process(false)
	var notice: ConnectionNotice = _online.get_connection_notice()
	assert_true(await _wait_until(func() -> bool: return notice.is_showing(), 900), "the silence is noticed")
	assert_eq(notice.get_kind(), ConnectionNotice.Kind.LOST)
	assert_false(notice.get_detail_label().visible, "with no detail from an unrelated notice")


func test_a_session_from_an_account_offers_no_retry_and_goes_back_to_character_selection() -> void:
	await _start_server()
	OnlineMain.front_hook = func(notice: String) -> void: _front_notices.append(notice)
	OnlineMain.force_interactive = true
	_start_online(ClientConfig.Mode.ONLINE, func(config: ClientConfig) -> void:
		config.from_front = true)
	assert_true(await _wait_until(_in_world))
	_server.stop("Cierre")
	var notice: ConnectionNotice = _online.get_connection_notice()
	assert_true(await _wait_until(func() -> bool: return notice.is_showing()))
	assert_eq(notice.get_back_button().text, "Back to character selection")
	notice.get_back_button().pressed.emit()
	assert_true(await _wait_until(func() -> bool: return not _front_notices.is_empty()), "Back goes to the front")
	assert_eq(_front_notices, [""] as Array[String], "without an error: nothing went wrong on the player's side")


func test_esc_in_the_world_opens_the_menu_and_the_cursor_follows() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_process_frames(2)
	var ui: UIRoot = _online.get_ui_root()
	var rig: CameraRig = _online.get_camera_rig()
	assert_false(ui.is_game_menu_open())
	assert_false(rig.is_ui_holding_cursor())
	_press_key(KEY_ESCAPE)
	assert_true(ui.is_game_menu_open(), "Esc opens the game menu")
	assert_true(rig.is_ui_holding_cursor(), "freeing the cursor")
	assert_true(_online.get_client().get_controller().is_input_blocked(), "and the character stands still")
	var menu: GameMenu = ui.get_game_menu()
	assert_true(menu.get_stuck_button().visible and menu.get_disconnect_button().visible, "online: stuck and disconnect")
	_press_key(KEY_ESCAPE)
	assert_false(ui.is_game_menu_open(), "Esc closes it")
	assert_false(rig.is_ui_holding_cursor())


func test_the_hud_windows_are_registered_with_the_ui_47_table() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_process_frames(2)
	var ui: UIRoot = _online.get_ui_root()
	var hud: HUD = _online.get_hud()
	var rig: CameraRig = _online.get_camera_rig()
	var controller: LocalPlayerController = _online.get_client().get_controller()
	var table: Array[Dictionary] = [
		{"name": "map", "node": hud.get_world_map(), "policy": UIRoot.POLICY_VIEW},
		{"name": "scoreboard", "node": hud.get_scoreboard(), "policy": UIRoot.POLICY_PASSIVE},
		{"name": "chat", "node": hud.get_chat(), "policy": UIRoot.POLICY_WINDOW},
		{"name": "social menu", "node": hud.get_social_menu(), "policy": UIRoot.POLICY_WINDOW},
		{"name": "inventory", "node": hud.get_inventory_window(), "policy": UIRoot.POLICY_WINDOW},
		{"name": "character", "node": hud.get_character_window(), "policy": UIRoot.POLICY_WINDOW},
		{"name": "split dialog", "node": hud.get_split_dialog(), "policy": UIRoot.POLICY_WINDOW},
		{"name": "destroy dialog", "node": hud.get_destroy_dialog(), "policy": UIRoot.POLICY_WINDOW},
		{"name": "death screen", "node": hud.get_death_screen(), "policy": UIRoot.POLICY_SCREEN},
		{"name": "settings", "node": ClientServices.install(_online).get_settings_menu(), "policy": UIRoot.POLICY_WINDOW},
	]
	for entry: Dictionary in table:
		assert_true(ui.is_registered(entry["node"] as Node), "%s is registered" % entry["name"])
		assert_eq(ui.policy_of(entry["node"] as Node), int(entry["policy"]), "%s: its policy" % entry["name"])
	# Opening and closing each real window drives the cursor and the input as its policy says.
	var opens: Array[Dictionary] = [
		{"name": "map", "open": func() -> void: hud.get_world_map().open(), "close": func() -> void: hud.get_world_map().close(),
				"cursor": true, "block": false},
		{"name": "inventory", "open": func() -> void: hud.get_inventory_window().open(),
				"close": func() -> void: hud.get_inventory_window().close(), "cursor": true, "block": true},
		{"name": "character", "open": func() -> void: hud.get_character_window().open(),
				"close": func() -> void: hud.get_character_window().close(), "cursor": true, "block": true},
		{"name": "settings", "open": func() -> void: ClientServices.install(_online).toggle_settings(),
				"close": func() -> void: ClientServices.install(_online).toggle_settings(), "cursor": true, "block": true},
		{"name": "chat", "open": func() -> void: hud.get_chat().open(), "close": func() -> void: hud.get_chat().close(),
				"cursor": true, "block": true},
		{"name": "scoreboard", "open": func() -> void: hud.get_scoreboard().open(),
				"close": func() -> void: hud.get_scoreboard().close(), "cursor": false, "block": false},
	]
	for entry: Dictionary in opens:
		(entry["open"] as Callable).call()
		assert_eq(rig.is_ui_holding_cursor(), bool(entry["cursor"]), "%s open: the cursor" % entry["name"])
		assert_eq(controller.is_input_blocked(), bool(entry["block"]), "%s open: the input" % entry["name"])
		(entry["close"] as Callable).call()
		assert_false(rig.is_ui_holding_cursor(), "%s closed: the cursor is the game's" % entry["name"])
		assert_false(controller.is_input_blocked(), "%s closed: the input is back" % entry["name"])
		assert_false(rig.is_cursor_free(), "%s closed: the mouse is captured" % entry["name"])


func test_with_w_held_f10_stops_the_real_character_and_the_map_does_not() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	var character: PlayerCharacter = _online.get_client().get_character()
	var hud: HUD = _online.get_hud()
	Input.action_press(&"move_forward")
	await wait_physics_frames(60)
	assert_true(character.get_horizontal_speed() > 1.0, "walking with W held (%.2f)" % character.get_horizontal_speed())
	hud.get_world_map().open()
	await wait_physics_frames(15)
	assert_true(character.get_horizontal_speed() > 1.0, "the map does not stop it (%.2f)" % character.get_horizontal_speed())
	hud.get_world_map().close()
	_press_key(KEY_F10)
	assert_true(ClientServices.install(_online).get_settings_menu().is_open())
	await wait_physics_frames(15)
	assert_true(character.get_horizontal_speed() < 0.05,
			"F10 leaves it still (%.2f) although W is held" % character.get_horizontal_speed())
	_press_key(KEY_F10)
	await wait_physics_frames(30)
	assert_true(character.get_horizontal_speed() > 1.0, "and it walks again when the window closes")
	var stats: Dictionary = _online.get_client().get_stats()
	assert_eq(stats["unexplained_diffs"], 0, "the server and the prediction agree throughout: %s" % [stats])


func test_stuck_from_the_menu_channels_then_teleports_and_the_cooldown_shows() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	_server.get_unstuck().channel_ticks = 60
	_server.get_unstuck().cooldown_ticks = 300
	var ui: UIRoot = _online.get_ui_root()
	var channel: UnstuckChannel = ui.get_unstuck()
	ui.open_game_menu()
	ui.get_game_menu().get_stuck_button().pressed.emit()
	assert_true(await _wait_until(func() -> bool: return channel.get_state() == UnstuckChannel.State.CHANNELING, 120),
			"the server accepts and the client follows the channel")
	assert_true(ui.get_unstuck_bar().is_showing(), "with the bar on screen")
	assert_true(await _wait_until(func() -> bool: return channel.get_state() == UnstuckChannel.State.COOLDOWN, 400),
			"the channel completes (the server teleports)")
	assert_eq(_server.get_unstuck().completed_count, 1)
	assert_false(ui.get_unstuck_bar().is_showing(), "the bar goes")
	ui.open_game_menu()
	assert_true(ui.get_game_menu().get_stuck_button().disabled, "the button is off during the cooldown")
	assert_true(ui.get_game_menu().get_stuck_note().text.begins_with("Available again in"), "and says when it is back")


func test_a_hit_interrupts_the_stuck_channel_and_the_server_agrees() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	_server.get_unstuck().channel_ticks = 600
	var channel: UnstuckChannel = _online.get_ui_root().get_unstuck()
	assert_true(_online.get_ui_root().request_unstuck())
	assert_true(await _wait_until(func() -> bool: return channel.get_state() == UnstuckChannel.State.CHANNELING, 120))
	var net_id: int = _online.get_client().get_net_id()
	_server.get_combat().get_combatant(net_id).mark_combat(_server.get_tick())
	assert_true(await _wait_until(func() -> bool: return channel.get_state() == UnstuckChannel.State.IDLE, 240),
			"damage interrupts the channel")
	assert_eq(_server.get_unstuck().interrupted_count, 1, "on the server too")
	assert_eq(channel.get_last_reply(), UnstuckChannel.Reply.INTERRUPTED)
	assert_eq(_server.get_unstuck().completed_count, 0, "no teleport")
	# In combat the client does not even ask.
	assert_true(await _wait_until(func() -> bool: return _online.get_client().is_in_combat(), 120))
	assert_false(_online.get_ui_root().request_unstuck(), "in combat nothing is sent")


func test_the_stuck_chat_commands_reach_the_server() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	_server.get_unstuck().channel_ticks = 600
	var channel: UnstuckChannel = _online.get_ui_root().get_unstuck()
	_online.get_hud().get_chat().submit("/atascado")
	assert_true(await _wait_until(func() -> bool: return channel.get_state() == UnstuckChannel.State.CHANNELING, 120),
			"/atascado starts the channel")


func test_disconnect_out_of_combat_leaves_at_once_without_a_countdown() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	var ui: UIRoot = _online.get_ui_root()
	assert_false(ui.is_leave_delayed(), "out of combat leaving is immediate")
	ui.open_game_menu()
	ui.get_game_menu().get_disconnect_button().pressed.emit()
	assert_true(await _wait_until(func() -> bool: return _online.get_realm_select() != null \
			and _online.get_realm_select().is_visible_in_tree()), "straight to the realm choice")
	assert_false(_online.get_connection_notice().is_showing(), "with no countdown")
	assert_true(await _wait_until(func() -> bool: return _server.get_player_count() == 0), "the server removed the body at once")
	assert_eq(_server.get_lingering_count(), 0)
	assert_true(_exit_codes.is_empty())


func test_disconnect_in_combat_shows_the_countdown_and_the_body_stays_until_its_time() -> void:
	await _start_server()
	_start_human()
	assert_true(await _wait_until(_in_world))
	await wait_physics_frames(30)
	_server.linger_ticks = 90
	var net_id: int = _online.get_client().get_net_id()
	_server.get_combat().get_combatant(net_id).mark_combat(_server.get_tick())
	assert_true(await _wait_until(func() -> bool: return _online.get_client().is_in_combat(), 120), "the client knows it is in combat")
	var ui: UIRoot = _online.get_ui_root()
	assert_true(ui.is_leave_delayed())
	ui.open_game_menu()
	assert_true(ui.get_game_menu().get_disconnect_note().visible, "the menu warns before leaving")
	ui.get_game_menu().get_disconnect_button().pressed.emit()
	var notice: ConnectionNotice = _online.get_connection_notice()
	assert_true(await _wait_until(func() -> bool: return notice.is_showing()), "the countdown screen appears")
	assert_eq(notice.get_kind(), ConnectionNotice.Kind.LEAVING)
	assert_true(notice.is_counting())
	assert_true(notice.get_seconds_left() >= 14, "from 15 s (%d)" % notice.get_seconds_left())
	assert_true(await _wait_until(func() -> bool: return _server.is_lingering(net_id), 120), "the server keeps the body")
	assert_true(await _wait_until(func() -> bool: return not _server.is_lingering(net_id) and _server.get_player_count() == 0, 600),
			"and removes it when its time is up")
	notice.advance(UIRoot.COMBAT_LEAVE_SECONDS)
	assert_true(await _wait_until(func() -> bool: return _online.get_realm_select() != null \
			and _online.get_realm_select().is_visible_in_tree()), "the end of the countdown goes back")
	assert_false(notice.is_showing())
