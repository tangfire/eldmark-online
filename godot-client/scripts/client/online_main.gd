class_name OnlineMain
extends Node
## Root of the networked client (docs/networking.md, sections 1.2, 3 and 17.5). The offline sandbox is still
## [ClientMain]; this scene is the one for [code]--connect[/code] and [code]--bot[/code].
## [br][br]
## [ClientLauncher] (which [code]boot.gd[/code] mounts) fills in [member config] with
## [method ClientConfig.from_args] and switches to
## [code]scenes/client/online_main.tscn[/code]. The flow:
## [codeblock]
## NetTransport + LocalPlayerController + NetClient.start()    loading screen, "Connecting" phase
## welcomed          loads the WELCOME's zone in a thread (ResourceLoader.load_threaded_request),
##                   with the loading screen ("Loading the zone" and its real progress); when done, it adds it,
##                   waits a few physics steps for its collisions to be in the physics space (like the server)
##                   and calls NetClient.notify_zone_ready() ("Entering" phase)
## local_spawned     camera, HUD and animated visual (in BOT mode, only controller.set_bot()); the
##                   [UIRoot] begins its session (Esc opens the game menu)
## rejected          back to the realm choice (or character selection) with the reason (in BOT mode:
##                   report and exit with code 1)
## disconnected      in the session (after the WELCOME): the [ConnectionNotice] with Retry and Back; before it,
##                   the realm choice with the reason
## [/codeblock]
## [br][br]
## [b]Screens (UI-06).[/b] The loading screen and the connection notice belong to the [UIRoot] (the one in the scene's
## [ClientServices]); this node only tells them what is happening. A dropped connection, a server that closes or is
## killed and a kick always end on a screen with a way out (Retry, when the same data can be used again, and Back); the
## game menu's Disconnect leaves at once, or after the countdown of [constant UIRoot.COMBAT_LEAVE_SECONDS] s when the body
## stays in the zone because the player is in combat (GUE-41).
## [br][b]Settings.[/b] [code]multiplayer_poll = false[/code] (every tick it is polled by [NetClient]) and, in
## headless, [code]Engine.max_fps = 120[/code] (section 1.3).
## [br][br]
## [b]BOT mode[/b]: no camera or HUD. Input comes from a [BotBrain] ([ClientBotBrains]: stroll, or
## combat with [code]--bot-brain=combat[/code], seed [member ClientConfig.bot_seed], around its
## spawn point) and, in headless, the zone is
## loaded without visuals ([method ZoneRoot.strip_for_server]), just like on the server. With
## [code]--quit-after-ticks=N[/code], after N local physics ticks (counted from when the session starts:
## connection and loading count) it writes the report ([code]--report[/code]), leaves the zone with
## CLIENT_LEAVE and exits with code 0; with 1 if it was rejected or disconnected before. During the last
## [constant IDLE_TAIL_TICKS] ticks (a quarter at most) the bot stands still, so that
## convergence tests compare steady states. When dead, the bot asks to respawn (RESPAWN_REQUEST, on the
## first point of the list) as soon as the server allows it, like someone pressing the death screen's button or a
## [code]SwarmBot[/code]: that way it respawns in the wave it is due for and not at the 30 s of the automatic one.
## [br][br]
## [b]Scenario[/b] ([code]--bot-scenario=progress[/code], [BotProgressScenario], docs/progression.md §15 P8): on
## spawning, the bot stands still and runs the scenario; after each step it rewrites the report (with the key
## [code]scenario[/code], for whoever watches from outside while it plays). On finishing it exits with code 0 if there is no
## [code]--quit-after-ticks[/code] (with it, it continues until those ticks); if it fails, report and code 1.
## [br][br]
## [b]Realm choice.[/b] If a client with a window starts without [code]--realm[/code],
## [RealmSelect] is shown (realm, address and name, validated before connecting). It also returns to it,
## with the reason as a notice, after a rejection, a connection failure or a disconnection: the zone,
## camera, HUD and network session are removed and "Entrar" (Enter) starts a new session. A bot or a
## client without a screen (headless) has nobody to ask: it enters as Vardheim with a notice, and on
## a failure writes the report and exits with code 1.
## [br][br]
## [b]With an account[/b] (docs/platform.md §5.5 and §13). With a ticket ([method ClientConfig.has_ticket]) the realm and
## name are the character's and there is no realm choice. If the session comes from [FrontMain]
## ([member ClientConfig.from_front]), a rejection or a disconnection returns to character selection with the reason
## (the account session continues). A bot with [code]--platform[/code] first goes through the account path with
## [AccountFlow]: logs in with [code]--login[/code] and the password from [code]--password-file[/code], creates the
## character if missing ([code]--character[/code] or [method NameRules.bot_name] of the seed), asks for [code]enter[/code]
## and connects with the ticket. A failure on that path (credentials, [code]character_busy[/code] after 30 s,
## [code]zone_unavailable[/code]…) exits with code 1 and the [code]code[/code] in the report ([code]platform[/code]).
## [br][br]
## [b]LOCAL mode[/b] ([code]--local[/code], section 1.4): before connecting, if
## [code]user://dev_server.json[/code] describes a live server its port is used; if not, one is launched
## ([LocalServerLauncher]) and connecting is retried for [constant LocalServerLauncher.CONNECT_RETRY_MS]
## ms with a short ENet timeout (each attempt is a new session: [NetClient],
## transport and controller). If the server believed to be alive does not answer, one is launched then. The
## client never shuts the server down: it turns itself off after [constant LocalServerLauncher.IDLE_QUIT_SECONDS]
## s without players.

const CAMERA_RIG_SCENE_PATH: String = "res://scenes/client/camera_rig.tscn"
const HUD_SCENE_PATH: String = "res://scenes/ui/hud.tscn"
const NET_DEBUG_SCENE_PATH: String = "res://scenes/ui/net_debug_overlay.tscn"
const WINDOW_TITLE: String = "Eldmark"
## Maximum frames per second in headless (section 1.3).
const MAX_FPS: int = 120
## Physics steps to wait after adding the zone before reporting that it is ready: the
## collision bodies (Terrain3D, above all) enter the physics space during the first
## steps, and the server waits the same before accepting players.
const WARMUP_PHYSICS_FRAMES: int = 3
## Default realm while there is no RealmSelect.
const DEFAULT_REALM: int = NetProtocol.Realm.VARDHEIM
## Maximum ticks a bot stands still before exiting.
const IDLE_TAIL_TICKS: int = 90
## Radius (m) a bot strolls around its spawn point.
const BOT_RADIUS: float = 30.0
## Ticks to wait, after leaving the zone, for the connection to close before closing.
const LEAVE_WAIT_TICKS: int = 30

## Consecutive automatic reconnects allowed without reaching the world again.
const MAX_RECONNECT_ATTEMPTS: int = 3
## Seconds between reconnect attempts when the Nakama join itself fails.
const RECONNECT_DELAY_S: float = 1.0
## How many local ticks a dead bot repeats its RESPAWN_REQUEST while it remains dead (1 s: after half an
## RTT the snapshot already shows it alive, and an extra request after respawning would be a server warning).
const BOT_RESPAWN_RETRY_TICKS: int = 60
const REALM_SELECT_SCENE_PATH: String = "res://scenes/ui/realm_select.tscn"
## Scene of the title screen and character selection (return from a session with [member ClientConfig.from_front]).
const FRONT_MAIN_SCENE_PATH: String = "res://scenes/client/front_main.tscn"
## Layers of the realm choice screen (below the loading one, which is 100).
const REALM_SELECT_LAYER: int = 90

## Client configuration. Filled in by [ClientLauncher]; if it is null on start-up, it is read from the
## user arguments.
static var config: ClientConfig
## Tests only: if valid, closing calls this hook with the exit code instead of
## closing the process.
static var quit_hook: Callable = Callable()
## Tests only: lock file of the local server that is checked in LOCAL mode (so a
## test does not touch the real [constant LocalServerLauncher.LOCK_PATH]).
static var lock_path: String = LocalServerLauncher.LOCK_PATH
## Tests only: the client behaves like one with a window even if headless: it shows
## [RealmSelect] if the realm is missing and returns to it after a failure (in headless, without this, it enters as
## Vardheim and a failure closes the process with code 1).
static var force_interactive: bool = false
## Tests only: if valid, returning to [FrontMain] calls this hook with the reason instead of changing
## scene.
static var front_hook: Callable = Callable()
## Tests only: [member PlatformApi.request_hook] hook for the bot's account path.
static var account_request_hook: Callable = Callable()

var _transport: NetTransport = null
var _client: NetClient = null
var _launcher: LocalServerLauncher = null
var _local_deadline_msec: int = 0
var _was_welcomed: bool = false
var _controller: LocalPlayerController = null
var _entities: Node3D = null
# M6-1 zone switch: the previous zone's session stays alive (no LEAVE yet)
# until the new zone has welcomed and spawned us; then it is torn down.
var _old_transport: NetTransport = null
var _old_client: NetClient = null
var _old_controller: LocalPlayerController = null
var _old_entities: Node3D = null
var _switching: bool = false
var _zone_switch_error: String = ""
var _switch_prev_config: Dictionary = {}
var _world: Node3D = null
var _camera_rig: CameraRig = null
var _hud: HUD = null
# Chat lines kept across a HUD rebuild (zone switch): the history is
# data, not presentation (M6-2B.1 §3.2 three-way count).
var _stashed_chat_lines: Array = []
var _interaction: InteractionDetector = null
var _interaction_ui: Array[Node] = []
var _net_debug: NetDebugOverlay = null
var _brain: BotBrain = null
var _loading_path: String = ""
var _loaded_path: String = ""
var _zone_id: String = ""
var _ui_root: UIRoot = null
# true from the WELCOME on: the connection was good, so losing it is a lost session and not a failed connection.
var _in_session: bool = false
# The player chose Disconnect in the game menu: the connection closes and then the session ends without an error.
var _leaving: bool = false
var _leave_in_combat: bool = false
var _realm_layer: CanvasLayer = null
var _realm_select: RealmSelect = null
var _returning_to_menu: bool = false
## Automatic reconnects attempted since the session last reached the world.
var _reconnect_attempts: int = 0
# Per-realm count from the last WELCOME (empty before the first connection) and the realm the server rejected
# for imbalance on the last attempt (REJECT 9): RealmSelect shows it on returning (GUE-42).
var _last_realm_counts: PackedInt32Array = PackedInt32Array()
var _imbalanced_realm: int = NetProtocol.Realm.NONE
var _idle_set: bool = false
# Local tick of the bot's last respawn request.
var _bot_respawn_request_tick: int = -BOT_RESPAWN_RETRY_TICKS
var _finishing: bool = false
var _leave_wait_ticks: int = 0
var _quitting: bool = false
var _report_written: bool = false
var _exit_code: int = 0
# The bot's account path with --platform: the API and what goes into the report ("platform" key).
var _api: PlatformApi = null
var _account_report: Dictionary = {}
# The bot's scenario (--bot-scenario), from when it spawns.
var _scenario: BotProgressScenario = null


func _ready() -> void:
	if config == null:
		config = ClientConfig.from_args(OS.get_cmdline_user_args())
	_apply_settings()
	for warning: String in config.warnings:
		push_warning("[Eldmark] %s" % warning)
	set_process(false)
	set_physics_process(config.quit_after_ticks > 0 or _is_bot())
	if not _is_bot():
		InputBindings.ensure_defaults()
		_setup_ui()
	if _uses_account():
		_enter_with_account()
		return
	if config.realm == NetProtocol.Realm.NONE and not config.has_ticket():
		if _is_interactive():
			_show_realm_select("")
			return
		push_warning("[Eldmark] Falta --realm=<reino>: se entra como %s"
				% NetProtocol.realm_display_name(DEFAULT_REALM))
		config.realm = DEFAULT_REALM
	_begin_session()


## Network client.
func get_client() -> NetClient:
	return _client


## Loaded zone (null until loading finishes).
func get_world() -> Node3D:
	return _world


## Action camera (null in bot mode or before spawning).
func get_camera_rig() -> CameraRig:
	return _camera_rig


## HUD (null in bot mode or before spawning).
func get_interaction() -> InteractionDetector:
	return _interaction


func get_hud() -> HUD:
	return _hud


## The interface manager (null in bot mode).
func get_ui_root() -> UIRoot:
	return _ui_root


## The loading screen (null in bot mode).
func get_loading_screen() -> LoadingScreen:
	return _ui_root.get_loading_screen() if _ui_root != null else null


## The lost-connection notice (null in bot mode).
func get_connection_notice() -> ConnectionNotice:
	return _ui_root.get_connection_notice() if _ui_root != null else null


## Network debugging, F3 and F4 (null in bot mode or before spawning).
func get_net_debug() -> NetDebugOverlay:
	return _net_debug


## Realm choice screen (null if it has never been shown).
func get_realm_select() -> RealmSelect:
	return _realm_select


## The bot's brain (null if it is not a bot or has not spawned yet).
func get_bot_brain() -> BotBrain:
	return _brain


## Code with which the process will close (or closed).
func get_exit_code() -> int:
	return _exit_code


## The platform API of the bot with an account (null if it does not use it).
func get_platform_api() -> PlatformApi:
	return _api


## The bot's scenario ([code]--bot-scenario[/code]; null without it or before spawning).
func get_bot_scenario() -> BotProgressScenario:
	return _scenario


## What goes into the report under [code]platform[/code] (empty without an account): [code]code[/code] (empty if it got in),
## [code]status[/code], [code]message[/code], [code]character_id[/code] and [code]created[/code].
func get_account_report() -> Dictionary:
	return _account_report


# Zone loading in a thread: the status is polled every frame.
func _process(_delta: float) -> void:
	if _loading_path.is_empty():
		return
	var progress: Array = []
	var status: ResourceLoader.ThreadLoadStatus = \
			ResourceLoader.load_threaded_get_status(_loading_path, progress)
	match status:
		ResourceLoader.THREAD_LOAD_IN_PROGRESS:
			var fraction: float = float(progress[0]) if not progress.is_empty() else 0.0
			_show_loading(fraction)
		ResourceLoader.THREAD_LOAD_LOADED:
			var path: String = _loading_path
			_loading_path = ""
			set_process(false)
			_enter_zone(path)
		_:
			_loading_path = ""
			set_process(false)
			_fail("No se pudo cargar la zona «%s»" % _zone_id)
			_client.leave()


func _physics_process(_delta: float) -> void:
	if _quitting or _client == null:
		return
	var local_tick: int = _client.get_local_tick()
	if _finishing:
		_leave_wait_ticks += 1
		if _leave_wait_ticks >= LEAVE_WAIT_TICKS:
			_quit(0)
		return
	if _brain != null:
		_request_bot_respawn(local_tick)
	if _scenario != null and not _scenario.is_finished():
		_scenario.step()
		if _scenario.is_failed():
			_fail("Escenario %s: %s" % [BotProgressScenario.NAME, _scenario.get_error()])
			return
		if _scenario.is_done() and config.quit_after_ticks <= 0:
			_finish_session()
			return
	var quit_after: int = config.quit_after_ticks
	if quit_after <= 0:
		return
	if _brain != null and not _idle_set \
			and local_tick >= quit_after - clampi(quit_after / 4, 0, IDLE_TAIL_TICKS):
		_idle_set = true
		_brain.set_idle_from(_client.get_prediction().get_predicted_tick() + 1)
	if local_tick >= quit_after:
		_finish_session()


# A dead bot asks to respawn as soon as the server allows it (the estimated server tick, which runs half an RTT
# behind, has reached its respawn tick: the request arrives on time, never before) and repeats it every
# BOT_RESPAWN_RETRY_TICKS while it remains dead. Point 0: if it is not valid for its realm, the server uses the first
# valid camp.
func _request_bot_respawn(local_tick: int) -> void:
	if _client.get_state() != NetClient.State.IN_WORLD or not _client.is_dead():
		return
	var respawn_tick: int = _client.get_respawn_tick()
	if respawn_tick <= 0 or _client.get_estimated_server_tick() < respawn_tick:
		return
	if local_tick - _bot_respawn_request_tick < BOT_RESPAWN_RETRY_TICKS:
		return
	_bot_respawn_request_tick = local_tick
	_client.send_respawn_request(0)


# --- Start-up ---------------------------------------------------------------------------------

func _apply_settings() -> void:
	get_window().title = WINDOW_TITLE
	var tree: SceneTree = get_tree()
	tree.multiplayer_poll = false
	if DisplayServer.get_name() == "headless":
		Engine.max_fps = MAX_FPS


func _is_bot() -> bool:
	return config.mode == ClientConfig.Mode.BOT


func _is_local() -> bool:
	return config.mode == ClientConfig.Mode.LOCAL


# A bot with --platform that does not yet have a ticket: the account path first.
func _uses_account() -> bool:
	return _is_bot() and not config.platform_url.is_empty() and not config.has_ticket()


# --- Bot with an account (docs/platform.md §5.5 and §13.3) --------------------------------------

# Logs in, ensures the character, asks for enter and connects with the ticket. Any failure closes with code 1.
func _enter_with_account() -> void:
	if config.login.is_empty() or config.password_file.is_empty():
		_fail_account("missing_login", 0,
				"El bot con --platform necesita --login=<correo> y --password-file=<ruta>")
		return
	var password: String = read_password_file(config.password_file)
	if password.is_empty():
		_fail_account("password_file", 0, "No se puede leer la contraseña de %s" % config.password_file)
		return
	_api = PlatformApi.new()
	_api.base_url = config.platform_url
	_api.request_hook = account_request_hook
	add_child(_api)
	var flow := AccountFlow.new(_api)
	var started_msec: int = Time.get_ticks_msec()
	print("[Eldmark] Iniciando sesión en %s como %s" % [config.platform_url, config.login])
	var login: ApiResult = await flow.login(config.login, password)
	if _quitting:
		return
	if not login.ok:
		_fail_account_result(login)
		return
	if flow.get_session().is_privacy():
		var restriction: Dictionary = flow.get_session().restriction
		var code: String = str(restriction.get("code", "account_suspended"))
		_fail_account(code, 403, PlatformErrors.text_for(ApiResult.failure(403, code, "", restriction)))
		return
	var character_name: String = config.character_name
	if character_name.is_empty():
		character_name = NameRules.bot_name(config.bot_seed)
	var realm_id: StringName = RealmCatalog.id_of_code(config.realm) \
			if RealmCatalog.is_realm_code(config.realm) else &""
	# --loadout is the character's starting template if it has to be created (docs/progression.md §2.5).
	var ensured: ApiResult = await flow.ensure_character(config.world_id, character_name, realm_id,
			StringName(config.loadout))
	if _quitting:
		return
	if not ensured.ok:
		_fail_account_result(ensured)
		return
	var character: Dictionary = ensured.data.get("character", {})
	var character_id: int = AccountFlow.parse_id(character.get("character_id"))
	_account_report = {"code": "", "status": 0, "message": "", "character_id": str(character_id),
			"created": bool(ensured.data.get("created", false))}
	var entered: ApiResult = await flow.enter(character_id, config)
	if _quitting:
		return
	if not entered.ok:
		_fail_account_result(entered)
		return
	config = entered.data["config"] as ClientConfig
	print("[Eldmark] Personaje %s (%s): billete para %s:%d en %d ms" % [config.display_name, character_id,
			config.address, config.port, Time.get_ticks_msec() - started_msec])
	_begin_session()


## The password from file [param path] (the first line, without the trailing newline); empty if it cannot be read.
static func read_password_file(path: String) -> String:
	if path.is_empty() or not FileAccess.file_exists(path):
		return ""
	var file: FileAccess = FileAccess.open(path, FileAccess.READ)
	if file == null:
		return ""
	var text: String = file.get_as_text()
	file.close()
	var line: String = text.get_slice("\n", 0).trim_suffix("\r")
	return line


func _fail_account_result(result: ApiResult) -> void:
	_fail_account(result.code, result.status, PlatformErrors.text_for(result))


func _fail_account(code: String, status: int, text: String) -> void:
	_account_report["code"] = code
	_account_report["status"] = status
	_account_report["message"] = text
	_fail("Cuenta: %s (%s)" % [text, code])


# --- Session ----------------------------------------------------------------------------------

# Starts a session: transport, controller, entities node and network client, and the connection. In
# LOCAL mode, the local server is reused or launched first.
func _begin_session() -> void:
	_was_welcomed = false
	_in_session = false
	_leaving = false
	_leave_in_combat = false
	if _is_local():
		_prepare_local_server()
	_create_session_nodes()
	print("[Eldmark] Conectando con %s:%d como %s (%s)%s" % [config.address, config.port,
			config.display_name, NetProtocol.realm_display_name(config.realm),
			" [bot, semilla %d]" % config.bot_seed if _is_bot() else ""])
	_show_connecting()
	_start_client()
	# Graphical E2E driver (m3): injects input, observes the wire, reports.
	if config != null and not config.e2e_role.is_empty() 			and get_node_or_null("E2EDriver") == null:
		var driver := E2EDriver.new()
		driver.name = "E2EDriver"
		add_child(driver)
		driver.begin(config, self)
	# M6-2C-05 §4 graphical party journey: the party lifecycle driven with
	# input events on real windows (its own report, never the E2E driver).
	# A separate flag, checked BEFORE the social/menu probe chain.
	if config != null and not config.party_live_role.is_empty() \
			and not _is_bot() and get_node_or_null("PartyLiveProbe") == null:
		var party_live := PartyLiveProbe.new()
		party_live.name = "PartyLiveProbe"
		add_child(party_live)
		party_live.begin(config, self)
	# M6-3A §C: a normal graphical client that watches the fort guards of a
	# live zone (snapshot trajectories + screenshots), never the E2E driver.
	if config != null and config.npc_observe and not _is_bot() \
			and get_node_or_null("NpcObserveProbe") == null:
		var npc_observe := NpcObserveProbe.new()
		npc_observe.name = "NpcObserveProbe"
		add_child(npc_observe)
		npc_observe.begin(config, self)
	# M6-2A Phase3 social probe: the friends & blocks window driven with
	# input events (Esc → Friends → …), never the E2E driver. Takes
	# precedence over the zone-switch probe when both flags are set.
	if config != null and config.social_probe and not _is_bot() \
			and get_node_or_null("SocialProbe") == null:
		var social := SocialProbe.new()
		social.name = "SocialProbe"
		add_child(social)
		social.begin(config, self)
	elif config != null and config.menu_probe and not _is_bot() \
			and get_node_or_null("MenuProbe") == null:
		var probe := MenuProbe.new()
		probe.name = "MenuProbe"
		add_child(probe)
		probe.begin(config, self)


func _create_session_nodes() -> void:
	# Go Zone path: UDP transport speaking the Go protocol (Nakama ticket in hand).
	_transport = GoZoneTransport.new() if config != null and config.use_go_zone 			else NetTransport.new()
	if config != null and config.use_go_zone and config.go_event_batch and _transport is GoZoneTransport:
		_transport.preferred_protocol_version = GoProtocol.VERSION_V4
	_transport.name = "NetTransport"
	add_child(_transport)
	_controller = LocalPlayerController.new()
	_controller.name = "LocalPlayerController"
	add_child(_controller)
	_entities = Node3D.new()
	_entities.name = "Entities"
	add_child(_entities)
	_client = NetClient.new()
	if not _account_report.is_empty():
		_client.report_extra = {"platform": _account_report}
	add_child(_client)
	_client.welcomed.connect(_on_welcomed)
	_client.rejected.connect(_on_rejected)
	_client.local_spawned.connect(_on_local_spawned)
	_client.disconnected.connect(_on_disconnected)
	_client.notice_received.connect(_on_notice)
	# M6-2B realtime chat: the session-scoped link. Opening needs the
	# Nakama session (absent in the local/original mode → the link stays
	# closed and send_chat keeps using the original transport). A second
	# session begin replaces the previous link (its generation guard
	# already invalidated its callbacks).
	if _chat_link != null and is_instance_valid(_chat_link):
		print("[ChatLink] replacing old link #%d" % _chat_link.get_instance_id())
		_chat_link.reset()
		_chat_link.free()
	_chat_link = ChatLink.new()
	_chat_link.name = "ChatLink"
	add_child(_chat_link)
	_client.attach_chat_link(_chat_link)
	_client.entered_world.connect(_on_chat_entered_world)
	print("[ChatLink] opening link #%d session=%s" % [
			_chat_link.get_instance_id(),
			str(NakamaFlow.last_session != null)])
	_chat_link.open(NakamaFlow.last_session, NakamaFlow.last_client, NakamaFlow.last_nakama)
	if _is_local():
		_client.connect_timeout_ms = LocalServerLauncher.CONNECT_TIMEOUT_MS


func _start_client() -> void:
	var error: Error = _client.start(config, _transport, _controller)
	if error != OK:
		_fail("No se pudo iniciar la conexión (%s)" % error_string(error))


# Removes the session's nodes (the client closes the transport on leaving the tree). It is not called
# from a signal of the client itself: it must be deferred.
func _free_session_nodes() -> void:
	for node: Node in [_client, _transport, _controller, _entities]:
		if is_instance_valid(node):
			if node.get_parent() == self:
				remove_child(node)
			node.free()
	_client = null
	_transport = null
	_controller = null
	_entities = null


# --- Zone switch (M6-1) --------------------------------------------------------------------------

## The zone-switch business path (M6-1A): shared by the game menu and the
## E2E driver so player and tests run the same code.
var _zone_flow: ZoneSwitchFlow = null
var _zone_menu: ZoneMenu = null
## Friends & blocks window (M6-2A §6), opened from the game menu.
var _friends_window: FriendsWindow = null
## The realtime chat connection (M6-2B), owned by THIS session — it
## outlives NakamaFlow's SDK node swaps and is reset on teardown.
var _chat_link: ChatLink = null


func get_zone_switch_flow() -> ZoneSwitchFlow:
	if _zone_flow == null:
		_zone_flow = ZoneSwitchFlow.new(self)
	return _zone_flow


## The display name the switch flow puts in tickets and character ids
## (read through the instance so the flow works in tests too).
func get_display_name() -> String:
	return str(config.display_name) if config != null else ""

## The realm the client asks for on first join (M6-2A): validated and
## persisted server-side; a stored realm always wins afterwards.
func get_realm() -> int:
	return int(config.realm) if config != null else 0


## Builds the target zone's session while the old one is still connected: the
## LEAVE to the old zone goes out only after the new zone has welcomed and
## spawned us (docs requirement4's order: ticket → AUTH → WELCOME/spawn → LEAVE).
## Returns "" when the new session is under way, or a reason string.
func begin_zone_switch(host: String, port: int, ticket: PackedByteArray, zone_id: String) -> String:
	if _switching:
		return "conmutación ya en curso"
	if _client == null or not is_instance_valid(_client) \
			or _client.get_state() != NetClient.State.IN_WORLD:
		return "no hay sesión activa para conmutar"
	# A previous switch's old session is still pending release (its LEAVE was
	# sent, the flush just had not completed): settle it now so the stash
	# below cannot overwrite it and leak the nodes (M6-1A rapid A→B→A).
	if _old_client != null:
		_free_old_session()
	_switching = true
	_zone_switch_error = ""
	# Stash the old session; it keeps running (no LEAVE yet) but its signals
	# are detached so its events cannot drive the new session's UI.
	_old_client = _client
	_old_transport = _transport
	_old_controller = _controller
	_old_entities = _entities
	_old_client.welcomed.disconnect(_on_welcomed)
	_old_client.rejected.disconnect(_on_rejected)
	_old_client.local_spawned.disconnect(_on_local_spawned)
	_old_client.disconnected.disconnect(_on_disconnected)
	_old_client.notice_received.disconnect(_on_notice)
	# Free the node names for the new session.
	_old_client.name = "OldNetClient"
	_old_transport.name = "OldNetTransport"
	_old_controller.name = "OldLocalPlayerController"
	_old_entities.name = "OldEntities"
	# Stash the config so an aborted switch restores the previous zone
	# (auto-reconnect must return to where the session actually lives).
	_switch_prev_config = {"address": config.address, "port": config.port,
			"ticket": config.ticket, "zone_id": config.zone_id}
	# The config now describes the target zone (reconnects must return there).
	config.address = host
	config.port = port
	config.ticket = ticket
	config.use_go_zone = true
	config.zone_id = zone_id
	_was_welcomed = false
	_in_session = false
	_leaving = false
	_create_session_nodes()
	_start_client()
	print("[Eldmark] Conmutación a %s (%s:%d) iniciada" % [zone_id, host, port])
	return ""


## Success path: the new zone already spawned us, so the old zone may be
## LEAVEd and its presentation torn down (the new spawn rebuilds it).
func _finish_zone_switch() -> void:
	_switching = false
	if _old_client == null:
		return
	# Presentation bound to the old session dies with it; the code below
	# (this caller) recreates camera/HUD/debug for the new character.
	# The chat history is NOT presentation: keep it for the new HUD.
	if _hud != null and is_instance_valid(_hud) and _hud.get_chat() != null:
		_stashed_chat_lines = _hud.get_chat().get_log().get_lines()
	for node: Node in [_net_debug, _hud, _camera_rig]:
		if is_instance_valid(node):
			if node.get_parent() != null:
				node.get_parent().remove_child(node)
			node.free()
	_net_debug = null
	_hud = null
	_camera_rig = null
	_free_interaction()
	if _ui_root != null:
		_ui_root.end_session()
	# LEAVE the old zone NOW (requirement4: only after the new spawn).
	var oc := _old_client
	# The release callbacks are bound to THIS old session by INSTANCE ID:
	# the lambdas must not capture the object itself — once either callback
	# frees it, invoking the other lambda raises "Lambda capture at index0
	# was freed" (M6-1A §4.3, seen in the m6 success log). An int capture
	# cannot be freed, and the id check makes a stale callback from an
	# earlier switch a no-op even when a newer session is stashed
	# (rapid A→B→A).
	var oc_id: int = oc.get_instance_id()
	oc.disconnected.connect(
			func(_text: String) -> void: _free_old_session_if(oc_id),
			CONNECT_ONE_SHOT)
	if oc.get_state() == NetClient.State.IN_WORLD \
			or oc.get_state() == NetClient.State.WELCOMED \
			or oc.get_state() == NetClient.State.READY_SENT:
		oc.leave()
	# Fallback if the flush never completes.
	get_tree().create_timer(2.0).timeout.connect(
			func() -> void: _free_old_session_if(oc_id))


## Frees the stashed old session only when it is STILL the session identified
## by [param expected_id] (M6-1A §4.3): a stale timer from a previous switch,
## a double release (disconnect first then timeout, or the reverse) or a late
## callback after a rapid A→B→A must never touch a newer stash. The argument
## is an instance id — an int can never be a freed capture. Deferred: this
## runs from the old client's own disconnected emission, where freeing it
## would hit the object lock (the node stays alive until the emission
## unwinds).
func _free_old_session_if(expected_id: int) -> void:
	if is_instance_valid(_old_client) \
			and _old_client.get_instance_id() == expected_id:
		call_deferred("_free_old_session_if_now", expected_id)


func _free_old_session_if_now(expected_id: int) -> void:
	if is_instance_valid(_old_client) \
			and _old_client.get_instance_id() == expected_id:
		_free_old_session()


## Frees the stashed old session (idempotent; deferred until the LEAVE flushed).
func _free_old_session() -> void:
	for node: Node in [_old_client, _old_transport, _old_controller, _old_entities]:
		if is_instance_valid(node):
			if node.get_parent() == self:
				remove_child(node)
			node.free()
	_old_client = null
	_old_transport = null
	_old_controller = null
	_old_entities = null
	print("[Eldmark] Sesión anterior liberada")


## Failure path: the target zone refused us or never spawned — drop the new
## session and restore the old one, which was never LEAVEd (no duplicate
## entity: only the old zone still holds the character).
func _abort_zone_switch(reason: String) -> void:
	if not _switching:
		return
	_switching = false
	_zone_switch_error = reason
	push_warning("[Eldmark] Conmutación abortada: %s" % reason)
	_free_session_nodes() # the failed NEW session
	_client = _old_client
	_transport = _old_transport
	_controller = _old_controller
	_entities = _old_entities
	_old_client = null
	_old_transport = null
	_old_controller = null
	_old_entities = null
	# Restore the previous zone's config and node names.
	if not _switch_prev_config.is_empty():
		config.address = _switch_prev_config["address"]
		config.port = _switch_prev_config["port"]
		config.ticket = _switch_prev_config["ticket"]
		config.zone_id = _switch_prev_config["zone_id"]
		# The aborted target's WELCOME already overwrote the loaded zone id:
		# put the restored session's own back (M6-1A).
		_zone_id = str(_switch_prev_config["zone_id"])
		_switch_prev_config = {}
	if _client != null and is_instance_valid(_client):
		_client.name = "NetClient"
		_transport.name = "NetTransport"
		_controller.name = "LocalPlayerController"
		_entities.name = "Entities"
		_client.welcomed.connect(_on_welcomed)
		_client.rejected.connect(_on_rejected)
		_client.local_spawned.connect(_on_local_spawned)
		_client.disconnected.connect(_on_disconnected)
		_client.notice_received.connect(_on_notice)
		_was_welcomed = true
		_in_session = true
		print("[Eldmark] Sesión anterior restaurada tras fallo de conmutación")


# --- Local server -----------------------------------------------------------------------------

# LOCAL mode: reuses the server described by the lock file if its process is still alive and, if
# not, launches one.
func _prepare_local_server() -> void:
	var running_port: int = LocalServerLauncher.get_running_port(_effective_lock_path())
	if running_port > 0:
		config.port = running_port
		_launcher = null
		print("[Eldmark] Servidor local ya en marcha (puerto %d): se reutiliza" % running_port)
		return
	_launch_local_server()


# Lock file of the local server: that of --dev-lock-path and, if not given, [member lock_path].
func _effective_lock_path() -> String:
	return config.dev_lock_path if not config.dev_lock_path.is_empty() else lock_path


# Launches the local server and opens the connection retry window. Returns false if it could not
# launch it.
func _launch_local_server() -> bool:
	_launcher = LocalServerLauncher.new()
	var pid: int = _launcher.launch(config.port,
			LocalServerLauncher.forwarded_args(OS.get_cmdline_user_args()))
	if pid < 0:
		_launcher = null
		return false
	_local_deadline_msec = Time.get_ticks_msec() + LocalServerLauncher.CONNECT_RETRY_MS
	print("[Eldmark] Servidor local lanzado (pid %d, puerto %d, registro en %s)" % [pid,
			config.port, LocalServerLauncher.log_path_for(config.dev_lock_path)])
	return true


# true if a failed connection in LOCAL mode should be retried: there has been no response from the server yet and
# there is time left (or the server must be launched because the one in the lock file did not answer).
func _should_retry_local() -> bool:
	if not _is_local() or _was_welcomed:
		return false
	if _launcher == null:
		return true
	return _launcher.is_server_alive() and Time.get_ticks_msec() < _local_deadline_msec


# New session after a failed attempt to connect to the local server.
func _retry_local_connection() -> void:
	if _quitting or not is_instance_valid(_client):
		return
	if _launcher == null and not _launch_local_server():
		_fail("No se pudo lanzar el servidor local")
		return
	_free_session_nodes()
	_create_session_nodes()
	_start_client()


# true when an unexpected disconnect should trigger the automatic reconnect flow (fresh Nakama
# login for a one-time zone ticket, session rebuild) instead of the notice/failure path.
func _should_auto_reconnect() -> bool:
	if config == null or not config.auto_reconnect:
		return false
	if _quitting or _finishing or _leaving or _returning_to_menu:
		return false
	if _is_local() or _reconnect_attempts >= MAX_RECONNECT_ATTEMPTS:
		return false
	return true


# Deferred entry: the disconnect comes from a client signal, whose node cannot be freed inside
# its own emission, so the teardown runs on the next idle frame.
func _start_reconnect() -> void:
	_reconnect_session()


# Automatic reconnect: tears the dead session down, logs in again through Nakama for a fresh
# one-time ticket (a used ticket can never be replayed) and rebuilds the session. A failed join
# is retried after RECONNECT_DELAY_S, up to MAX_RECONNECT_ATTEMPTS in a row.
func _reconnect_session() -> void:
	_reconnect_attempts += 1
	print("[Eldmark] Reconexión automática %d/%d tras caída de zona" % [
			_reconnect_attempts, MAX_RECONNECT_ATTEMPTS])
	# Player-visible hint (M6-1A): the loading screen says "connecting"
	# instead of the world silently sitting there during the retries.
	_show_connecting()
	_teardown_session()
	var error_text: String = await NakamaFlow.join(config, self)
	if _quitting or _returning_to_menu:
		return
	if not error_text.is_empty():
		push_warning("[Eldmark] Reconexión: join_zone falló: %s" % error_text)
		if _reconnect_attempts >= MAX_RECONNECT_ATTEMPTS:
			_fail("Reconexión fallida: %s" % error_text)
			return
		await get_tree().create_timer(RECONNECT_DELAY_S).timeout
		if _quitting or _returning_to_menu:
			return
		_reconnect_session()
		return
	_begin_session()


# --- Connection and loading -------------------------------------------------------------------

func _on_welcomed(welcome: NetMessages.Welcome) -> void:
	_was_welcomed = true
	_in_session = true
	_last_realm_counts = welcome.realm_counts.duplicate()
	_imbalanced_realm = NetProtocol.Realm.NONE
	_zone_id = welcome.zone_id
	var path: String = NetZones.scene_path(welcome.zone_id)
	if path.is_empty():
		# M6-1A: a switch target this client cannot load must fail THE SWITCH
		# (WELCOME landed, the spawn never will) and restore the old session —
		# not tear the whole session down.
		if _switching:
			call_deferred("_abort_zone_switch",
					"la zona destino «%s» no existe en este cliente" % welcome.zone_id)
			return
		_fail("El servidor usa una zona que este cliente no conoce: «%s»" % welcome.zone_id)
		_client.leave()
		return
	print("[Eldmark] Conectado. Zona del servidor: %s (%s)" % [welcome.zone_id, path])
	# M6-1: during a zone switch both instances serve the same scene, so the
	# loaded world is reused: arm the new session directly (no reload).
	if _switching and _world != null and path == _loaded_path:
		_client.get_fortress_view().set_zone(_world)
		_client.notify_zone_ready(_entities)
		return
	var error: Error = ResourceLoader.load_threaded_request(path, "PackedScene")
	if error != OK:
		if _switching:
			call_deferred("_abort_zone_switch",
					"no se pudo cargar la zona destino «%s» (%s)" % [
							welcome.zone_id, error_string(error)])
			return
		_fail("No se pudo empezar a cargar la zona «%s» (%s)" % [welcome.zone_id,
				error_string(error)])
		_client.leave()
		return
	_loading_path = path
	_show_loading(0.0)
	set_process(true)


# The zone is already loaded: it is added, we wait for its collisions to be ready and a notice is sent.
func _enter_zone(path: String) -> void:
	var packed: PackedScene = ResourceLoader.load_threaded_get(path) as PackedScene
	_world = packed.instantiate() as Node3D if packed != null else null
	if _world == null:
		_fail("No se pudo cargar la zona «%s»" % _zone_id)
		_client.leave()
		return
	_loaded_path = path
	if not _can_enter_zone():
		# The session ended while the zone was loading (shutdown, kick, timeout): the notice is the only thing on screen.
		_world.free()
		_world = null
		return
	add_child(_world)
	# The scene's fortresses (banners and gate) are found by FortressView in this zone.
	_client.get_fortress_view().set_zone(_world)
	_force_full_terrain_collision(_world)
	if _is_bot() and DisplayServer.get_name() == "headless":
		var zone_root: ZoneRoot = _world as ZoneRoot
		if zone_root != null:
			zone_root.strip_for_server()
	_show_entering()
	for _i: int in WARMUP_PHYSICS_FRAMES:
		await get_tree().physics_frame
	if not _can_enter_zone():
		return
	print("[Eldmark] Zona '%s' lista" % _zone_id)
	_client.notify_zone_ready(_entities)


# true while the session that asked for the zone is alive and no notice has taken the screen.
func _can_enter_zone() -> bool:
	if _quitting or _returning_to_menu or not is_instance_valid(_client):
		return false
	return _client.get_state() == NetClient.State.WELCOMED


# Terrain3D with full collision, the same one the server fixes (docs/networking.md, 1.3 and 19): the
# dynamic mode depends on the camera and could change the last bit of Jolt's queries. It is
# accessed by name so as not to depend on the extension when loading the script.
func _force_full_terrain_collision(root: Node) -> void:
	if not ClassDB.class_exists(&"Terrain3D"):
		return
	var full_game: int = 3
	if ClassDB.class_exists(&"Terrain3DCollision"):
		full_game = ClassDB.class_get_integer_constant(&"Terrain3DCollision", &"FULL_GAME")
	for node: Node in root.find_children("*", "Terrain3D", true, false):
		if int(node.get(&"collision_mode")) != full_game:
			node.set(&"collision_mode", full_game)


func _on_rejected(result: int, text: String) -> void:
	# M6-1: a refusal during a switch means the target zone said no — drop
	# the new session and restore the old one (still connected, never LEAVEd).
	# Deferred: the failing node cannot be freed inside its own signal.
	if _switching:
		if text.is_empty():
			text = NetProtocol.result_text(result)
		call_deferred("_abort_zone_switch", "rechazo en la zona destino (%d): %s" % [result, text])
		return
	_was_welcomed = true
	# Without text from the server, the one this client knows for the reason (also that of REJECT 9).
	if text.is_empty():
		text = NetProtocol.result_text(result)
	# A realm rejected for imbalance is remembered so as to offer another when returning to the choice.
	_imbalanced_realm = config.realm if result == NetProtocol.Result.IMBALANCE else NetProtocol.Realm.NONE
	push_warning("[Eldmark] Conexión rechazada (%d): %s" % [result, text])
	_fail("Conexión rechazada: %s" % text)


func _on_disconnected(text: String) -> void:
	# M6-1: the target session died mid-switch (before its spawn) — restore
	# the old session instead of treating it as a lost world session.
	# Deferred: the failing node cannot be freed inside its own signal.
	if _switching:
		call_deferred("_abort_zone_switch", "desconexión en la zona destino: %s" % text)
		return
	if _quitting:
		return
	if _finishing:
		print("[Eldmark] Sesión cerrada: %s" % text)
		_quit(0)
		return
	if _leaving:
		print("[Eldmark] Sesión cerrada: %s" % text)
		_after_leave.call_deferred()
		return
	if _should_retry_local():
		print("[Eldmark] %s; se reintenta (servidor local)" % text)
		_retry_local_connection.call_deferred()
		return
	if _should_auto_reconnect():
		print("[Eldmark] Desconectado: %s" % text)
		_start_reconnect.call_deferred()
		return
	if _is_local() and not _was_welcomed:
		text = "No se pudo conectar con el servidor local. Revisa %s" \
				% ProjectSettings.globalize_path(LocalServerLauncher.LOG_PATH)
	if _client.get_last_notice_text().is_empty():
		push_warning("[Eldmark] Desconectado: %s" % text)
	else:
		print("[Eldmark] Desconectado: %s" % text)
	if _in_session and _is_interactive() and _ui_root != null:
		# Called from a client signal, which cannot be freed at that moment.
		_show_session_lost.call_deferred()
		return
	_fail(text)


func _on_notice(code: int, block: NetMessages.MessageBlock) -> void:
	print("[Eldmark] Aviso del servidor (%d): %s" % [code, ServerMessages.describe(block)])


# --- The local character spawns ---------------------------------------------------------------

func _on_local_spawned(character: PlayerCharacter) -> void:
	_reconnect_attempts = 0
	_hide_loading()
	# M6-1: the new zone spawned us — only now may the old zone be LEAVEd
	# and its presentation torn down (this call rebuilds it below).
	if _switching:
		_finish_zone_switch()
	print("[Eldmark] Aparición en %s (net_id %d, tick %d, RTT %d ticks)" % [
		character.global_position, _client.get_net_id(), _client.get_spawn_tick(),
		_client.get_rtt_ticks(),
	])
	if _is_bot():
		_brain = ClientBotBrains.make(_client, config, character.global_position, BOT_RADIUS)
		_controller.set_bot(_brain)
		if config.bot_scenario == ClientConfig.BOT_SCENARIO_PROGRESS and _scenario == null:
			# The scenario does not walk: the bot stands still (equipping requires no action and being out of combat).
			_brain.set_idle_from(_client.get_prediction().get_predicted_tick() + 1)
			_idle_set = true
			_scenario = BotProgressScenario.new(_client)
			_scenario.phase_completed.connect(_on_scenario_phase)
			print("[Eldmark] Escenario %s: empieza" % BotProgressScenario.NAME)
		return

	# A presentation that still exists (respawn without a switch) hands
	# its chat history over before being replaced: the history is data,
	# not presentation (M6-2B.1 §3.2).
	if _hud != null and is_instance_valid(_hud) and _hud.get_chat() != null:
		_stashed_chat_lines = _hud.get_chat().get_log().get_lines()
	# Visual look: the animated humanoid replaces the provisional capsule, with the appearance from the own SPAWN (that
	# of its people by default if invalid or the zone has no progress; docs/progression.md §7.3).
	var visual: HumanoidVisual = HumanoidVisual.install_replacing_placeholder(character)
	if visual == null:
		push_warning("[Eldmark] Sin visual del humanoide: se usa la cápsula provisional")
	else:
		AppearanceApplier.apply_bytes(visual, _client.get_own_appearance(), config.realm)

	# Over-the-shoulder action camera, facing where the character faces.
	_camera_rig = _instantiate_scene(CAMERA_RIG_SCENE_PATH, CameraRig) as CameraRig
	if _camera_rig != null:
		add_child(_camera_rig)
		_camera_rig.set_target(character.get_camera_target(), character)
		_camera_rig.set_hide_when_close(character.get_node_or_null(^"Visual") as Node3D)
		_camera_rig.set_look(character.yaw, 0.0)
	_controller.setup(character, _camera_rig)
	# The session begins before the HUD, whose windows register in the manager's stack as they are built.
	if _ui_root != null:
		_ui_root.begin_session(_camera_rig, _controller, _client)

	_hud = _instantiate_scene(HUD_SCENE_PATH, HUD) as HUD
	if _hud != null:
		add_child(_hud)
		_hud.bind(character, _camera_rig)
		_hud.bind_net(_client, _world)
		# On the network, the HUD's debug panel starts hidden: F3 toggles it together with the network one.
		_hud.set_debug_visible(false)
		if not _stashed_chat_lines.is_empty() and _hud.get_chat() != null:
			_hud.get_chat().get_log().adopt(_stashed_chat_lines)
			_stashed_chat_lines = []

	_setup_interaction(character)

	# Network debugging (F3 and F4). It does not mark F3 as handled: the HUD receives it too.
	_net_debug = _instantiate_scene(NET_DEBUG_SCENE_PATH, NetDebugOverlay) as NetDebugOverlay
	if _net_debug != null:
		add_child(_net_debug)
		_net_debug.bind(_client)


# The "Press E" prompt and the window of inscriptions (UI-27, MUN-16), driven by an InteractionDetector over the zone's objects.
func _setup_interaction(character: PlayerCharacter) -> void:
	_free_interaction()
	if _world == null or _client == null:
		return
	var prompt: InteractionPrompt = InteractionPrompt.new()
	prompt.name = "InteractionPrompt"
	var window: InscriptionWindow = InscriptionWindow.new()
	# The prompt lives with the HUD (its own layer is the HUD's); the window goes with the other windows.
	add_child(prompt)
	if _ui_root != null:
		_ui_root.get_layer(UIRoot.Layer.WINDOWS).add_child(window)
		_ui_root.register_window(window, UIRoot.POLICY_WINDOW)
	else:
		add_child(window)
	window.bind_camera(_camera_rig)
	_interaction = InteractionDetector.new()
	_interaction.name = "InteractionDetector"
	add_child(_interaction)
	_interaction.bind(_world, character, _camera_rig, _client, prompt, window, _ui_root)
	var dialogue: DialogueWindow = DialogueWindow.new()
	if _ui_root != null:
		_ui_root.get_layer(UIRoot.Layer.WINDOWS).add_child(dialogue)
		_ui_root.register_window(dialogue, UIRoot.POLICY_WINDOW)
	else:
		add_child(dialogue)
	dialogue.bind_camera(_camera_rig)
	dialogue.bind(_client, _interaction.get_registry(), func() -> String: return config.display_name)
	# The service NPCs of the zone get a body: the server only knows them as markers.
	for item: Interactable in _interaction.get_registry().get_all():
		if item.type == Interactable.Type.NPC and item.source is Node3D:
			ServiceNpcBody.attach(item.source as Node3D, item.source.get(&"realm"))
	# The civilians that walk their routes: the same simulation as the server, read at the estimated server tick.
	var ambient := AmbientNpcView.new()
	ambient.name = "AmbientNpcView"
	add_child(ambient)
	ambient.bind(_world, func() -> int: return _client.get_estimated_server_tick() if _client != null else 0)
	_interaction_ui = [prompt, window, dialogue, ambient]


# Frees the detector and the prompt and window it built (a session ends or restarts).
func _free_interaction() -> void:
	for node: Node in _interaction_ui + [_interaction]:
		if is_instance_valid(node):
			node.get_parent().remove_child(node)
			node.free()
	_interaction_ui = []
	_interaction = null


# --- Realm choice -----------------------------------------------------------------------------

# true if someone is there who can choose: it is not a bot and there is a screen (or it is a test).
func _is_interactive() -> bool:
	return not _is_bot() and (force_interactive or DisplayServer.get_name() != "headless")


# Shows RealmSelect with the notice [param notice] (empty = none). Without a network session: whatever there was
# is removed first.
func _show_realm_select(notice: String) -> void:
	_hide_loading()
	_hide_connection_notice()
	Input.mouse_mode = Input.MOUSE_MODE_VISIBLE
	if _realm_select == null:
		var scene: PackedScene = load(REALM_SELECT_SCENE_PATH) as PackedScene
		_realm_select = scene.instantiate() as RealmSelect if scene != null else null
		if _realm_select == null:
			push_error("[Eldmark] No se pudo cargar la escena %s" % REALM_SELECT_SCENE_PATH)
			_show_failure(notice)
			return
		_realm_layer = CanvasLayer.new()
		_realm_layer.name = "RealmSelectLayer"
		_realm_layer.layer = REALM_SELECT_LAYER
		add_child(_realm_layer)
		_realm_layer.add_child(_realm_select)
		_realm_select.realm_chosen.connect(_on_realm_chosen)
		_realm_select.quit_requested.connect(_on_quit_requested)
	# The realm that can be chosen depends on the zone; before connecting only the one requested with --zone
	# is known or, failing that, the default one (the server rejects whatever it does not admit).
	var zone_id: String = NetZones.parse_zone_arg(OS.get_cmdline_user_args())
	if zone_id.is_empty():
		zone_id = NetZones.default_zone_id()
	_realm_select.setup(_address_text(), config.display_name, NetZones.allowed_realms(zone_id))
	_realm_select.set_address_editable(not _is_local())
	_realm_select.set_realm_counts(_last_realm_counts)
	_realm_select.set_rejected_realm(_imbalanced_realm)
	_realm_select.set_selected_template(config.get_loadout_template_id())
	if _imbalanced_realm == NetProtocol.Realm.NONE:
		_realm_select.select_realm(config.realm)
	else:
		# Rejected for imbalance: the realm with the fewest players is offered (if known).
		_realm_select.select_realm(_realm_select.get_recommended_realm())
	_realm_select.set_notice(notice)
	_realm_layer.visible = true
	_returning_to_menu = false


# Address from config as it is typed in the field: "host" or "host:port" (IPv6 in brackets).
func _address_text() -> String:
	var host: String = "[%s]" % config.address if config.address.contains(":") else config.address
	return host if config.port == NetProtocol.DEFAULT_PORT else "%s:%d" % [host, config.port]


func _on_realm_chosen(realm: int, address: String, display_name: String) -> void:
	if not _is_local():
		var parsed: Dictionary = ClientConfig.parse_address(address)
		if not String(parsed["error"]).is_empty():
			_realm_select.set_notice(String(parsed["error"]))
			return
		config.address = parsed["host"]
		config.port = int(parsed["port"]) if int(parsed["port"]) > 0 else NetProtocol.DEFAULT_PORT
	config.realm = realm
	config.display_name = display_name
	# Choosing a realm means entering without an account: never with an old ticket.
	config.ticket = PackedByteArray()
	config.character_id = 0
	# The chosen template goes out in a LOADOUT_SELECT as soon as the WELCOME arrives (NetClient); the default
	# one does not need to be requested.
	var template_id: int = _realm_select.get_selected_template()
	var template: EquipmentTemplate = CombatCatalog.template(template_id)
	config.loadout = String(template.id) \
			if template != null and template_id != CombatCatalog.default_template_id() else ""
	_realm_layer.visible = false
	_begin_session()


func _on_quit_requested() -> void:
	if quit_hook.is_valid():
		quit_hook.call(0)
		return
	get_tree().quit(0)


# Returns to the realm choice after a failure: removes the zone, the camera, the HUD and the network session.
func _return_to_realm_select(notice: String) -> void:
	if _quitting:
		return
	_teardown_session()
	_show_realm_select(notice)


# Removes everything a session built (zone, camera, HUD, network nodes) and ends the interface manager's session, so
# that a new one (the realm choice, Retry) starts clean.
func _teardown_session() -> void:
	# The chat connection dies with the session; its generation guard
	# already invalidated every pending callback (M6-2B §5.2).
	if _chat_link != null and is_instance_valid(_chat_link):
		_chat_link.reset()
	_loading_path = ""
	set_process(false)
	_free_interaction()
	# M6-1: a teardown during/after a switch also drops the stashed old session.
	_switching = false
	_zone_switch_error = ""
	_switch_prev_config = {}
	if _old_client != null:
		_free_old_session()
	if _ui_root != null:
		_ui_root.end_session()
	for node: Node in [_net_debug, _hud, _camera_rig, _world]:
		if is_instance_valid(node):
			node.get_parent().remove_child(node)
			node.free()
	_net_debug = null
	_hud = null
	_stashed_chat_lines = []
	_camera_rig = null
	_world = null
	_free_session_nodes()
	_brain = null
	_idle_set = false
	_bot_respawn_request_tick = -BOT_RESPAWN_RETRY_TICKS
	_finishing = false
	_leave_wait_ticks = 0
	_was_welcomed = false
	_in_session = false
	_leaving = false
	_leave_in_combat = false


# --- Shutdown ---------------------------------------------------------------------------------

# Normal end of a client with --quit-after-ticks: report, leaving the zone and shutdown.
func _finish_session() -> void:
	print("[Eldmark] Fin de la sesión: %d ticks locales (--quit-after-ticks)"
			% _client.get_local_tick())
	if _client.get_state() != NetClient.State.IN_WORLD:
		# Time ran out without entering the zone: that is a failure, not a normal shutdown.
		_fail("No se llegó a entrar en la zona (estado: %s)"
				% NetClient.State.keys()[_client.get_state()])
		return
	_finishing = true
	_leave_wait_ticks = 0
	_write_report()
	_client.leave()


# Connection or loading failure. In bot mode (or without a screen) the report is written and it closes with
# code 1; with a screen it returns to the realm choice with the reason as a notice.
func _fail(text: String) -> void:
	printerr("[Eldmark] %s" % text)
	if not _is_interactive():
		_exit_code = 1
		_write_report()
		_quit(1)
		return
	if _returning_to_menu:
		return
	_returning_to_menu = true
	if config.from_front:
		# The session came from character selection: it returns there with the reason (the account continues).
		_return_to_front.call_deferred(text)
		return
	# It is almost always called from a client signal, which cannot be freed at that moment.
	_return_to_realm_select.call_deferred(text)


# Returns to FrontMain (character selection) with [param notice] as a notice.
func _return_to_front(notice: String) -> void:
	if _quitting:
		return
	_loading_path = ""
	set_process(false)
	if _ui_root != null:
		_ui_root.end_session()
	FrontMain.return_notice = notice
	if front_hook.is_valid():
		front_hook.call(notice)
		return
	get_tree().change_scene_to_file(FRONT_MAIN_SCENE_PATH)


func _quit(code: int) -> void:
	if _quitting:
		return
	_quitting = true
	if code != 0:
		_exit_code = code
	_write_report()
	if quit_hook.is_valid():
		quit_hook.call(code)
		return
	get_tree().quit(code)


# A scenario step finished: to the log and the report (rewritten whole, without waiting for it to be written out: the final one comes out
# the same on exit).
func _on_scenario_phase(phase: String) -> void:
	print("[Eldmark] Escenario %s: %s" % [BotProgressScenario.NAME, phase])
	if config.report_path.is_empty() or _client == null or _report_written:
		return
	_client.report_extra["scenario"] = _scenario.to_report()
	var error: Error = _client.write_report(config.report_path)
	if error != OK:
		push_warning("[Eldmark] No se pudo escribir el informe '%s' (error %d)" % [config.report_path, error])


func _write_report() -> void:
	if _report_written or config.report_path.is_empty():
		return
	if _scenario != null and _client != null:
		_client.report_extra["scenario"] = _scenario.to_report()
	if _client == null:
		# The bot with an account that never got to connect: only the account part.
		if not _account_report.is_empty():
			_report_written = true
			_write_account_report()
		return
	_report_written = true
	var error: Error = _client.write_report(config.report_path)
	if error == OK:
		print("[Eldmark] Informe escrito en %s" % config.report_path)
	else:
		push_warning("[Eldmark] No se pudo escribir el informe '%s' (error %d)"
				% [config.report_path, error])


# Report of a bot with an account that never got to connect to the zone.
func _write_account_report() -> void:
	var report: Dictionary = {
		"version": 1, "build": BuildInfo.build_id(), "name": config.character_name, "mode": ClientConfig.Mode.keys()[config.mode],
		"state": "ACCOUNT", "rejected": false, "platform": _account_report,
	}
	var directory: String = config.report_path.get_base_dir()
	if not directory.is_empty() and not DirAccess.dir_exists_absolute(directory):
		DirAccess.make_dir_recursive_absolute(directory)
	var file: FileAccess = FileAccess.open(config.report_path, FileAccess.WRITE)
	if file == null:
		push_warning("[Eldmark] No se pudo escribir el informe '%s'" % config.report_path)
		return
	file.store_string(JSON.stringify(report, "\t"))
	file.close()
	print("[Eldmark] Informe escrito en %s" % config.report_path)


# --- Screens (UI-06) --------------------------------------------------------------------------

# Finds the interface manager of the scene's [ClientServices] and listens to what it asks the session to do.
func _setup_ui() -> void:
	var services: ClientServices = get_node_or_null(^"ClientServices") as ClientServices
	_ui_root = services.get_ui_root() if services != null else null
	if _ui_root == null:
		return
	_ui_root.leave_requested.connect(_on_leave_requested)
	_ui_root.quit_requested.connect(_on_ui_quit_requested)
	_ui_root.zones_requested.connect(_on_zones_requested)
	_ui_root.friends_requested.connect(_on_friends_requested)
	var notice: ConnectionNotice = _ui_root.get_connection_notice()
	notice.retry_requested.connect(_on_notice_retry)
	notice.back_requested.connect(_on_notice_back)
	# Zone menu (M6-1A): the player-facing switch window, bound to the same
	# ZoneSwitchFlow the E2E driver drives.
	_zone_menu = ZoneMenu.new()
	_zone_menu.name = "ZoneMenu"
	_ui_root.get_layer(UIRoot.Layer.MODALS).add_child(_zone_menu)
	_ui_root.register_window(_zone_menu, UIRoot.POLICY_WINDOW)
	_zone_menu.bind(get_zone_switch_flow(), self)
	_zone_menu.relogin_requested.connect(_on_zone_relogin)
	_zone_menu.reselect_requested.connect(_on_zone_reselect)
	# Friends & blocks window (M6-2A §6): server lists over HTTP refresh.
	_friends_window = FriendsWindow.new()
	_friends_window.name = "FriendsWindow"
	_ui_root.get_layer(UIRoot.Layer.MODALS).add_child(_friends_window)
	_ui_root.register_window(_friends_window, UIRoot.POLICY_WINDOW)
	_friends_window.bind(self)


# The session is fully in the world (own SPAWN): bind the chat link to
# the confirmed zone presence — fires again after every zone switch, so
# the route always names the CURRENT zone (M6-2B §5.1).
func _on_chat_entered_world() -> void:
	if _chat_link == null or not is_instance_valid(_chat_link) or config == null:
		return
	var char_ref: String = char_ref_from_ticket(config.ticket)
	if char_ref.is_empty():
		return # no parseable ticket: the link stays unbound (next spawn retries)
	_chat_link.bind(char_ref, str(_zone_id))


# The GLOBAL character ref (M6-2A CharRef) carried in the join ticket's
# claims — the same value the zone's presence table publishes.
static func char_ref_from_ticket(ticket: PackedByteArray) -> String:
	if ticket.is_empty():
		return ""
	var parts: PackedStringArray = ticket.get_string_from_utf8().split(".")
	if parts.size() < 2:
		return ""
	var body: String = parts[0].replace("-", "+").replace("_", "/")
	while body.length() % 4 != 0:
		body += "="
	var raw: PackedByteArray = Marshalls.base64_to_raw(body)
	if raw.is_empty():
		return ""
	var claims: Variant = JSON.parse_string(raw.get_string_from_utf8())
	if typeof(claims) != TYPE_DICTIONARY:
		return ""
	return str((claims as Dictionary).get("cr", ""))


# "Zone switch" in the game menu: open the zone list (M6-1A).
func _on_zones_requested() -> void:
	if _zone_menu != null and not _zone_menu.is_open():
		_zone_menu.open()


# "Friends" in the game menu: open the friends & blocks window (M6-2A §6).
func _on_friends_requested() -> void:
	if _friends_window != null and not _friends_window.is_open():
		_friends_window.open()


# ZoneMenu recovery: the old zone is gone too, so the way back is a fresh
# login (same spirit as the connection notice's Retry). The pinned zone may
# BE the dead one: the registry decides whether to keep the pin, and
# join_zone then allocates a live zone.
func _on_zone_relogin() -> void:
	if _quitting:
		return
	_hide_connection_notice()
	_teardown_session.call_deferred()
	_relogin_session.call_deferred()


func _relogin_session() -> void:
	_returning_to_menu = false
	if not str(config.zone_id).is_empty() and not await _zone_is_live(config.zone_id):
		config.zone_id = ""
	var error_text: String = await NakamaFlow.join(config, self)
	if _quitting or _returning_to_menu:
		return
	if not error_text.is_empty():
		push_warning("[Eldmark] Reintento de acceso: %s" % error_text)
		_fail("Reintento de acceso fallido: %s" % error_text)
		return
	_begin_session()


## true while the registry reports [param zone_id] as live; with no registry
## answer the pin is kept and join_zone itself decides (it returns a code).
func _zone_is_live(zone_id: String) -> bool:
	var r: Dictionary = await NakamaFlow.rpc("get_zones", {}, self)
	if int(r.get("code", -1)) != 0 or r.get("data") == null:
		return true
	for zone: Dictionary in (r["data"] as Dictionary).get("zones", []):
		if str(zone.get("zone_id", "")) == zone_id:
			return str(zone.get("status", "")) == "live"
	return false


# ZoneMenu recovery: leave to the realm/front choice (the connection
# notice's Back).
func _on_zone_reselect() -> void:
	if _quitting:
		return
	_hide_connection_notice()
	_go_back.call_deferred()


# "Connecting": the zone is not known yet.
func _show_connecting() -> void:
	if _ui_root != null and not _notice_is_up():
		_ui_root.get_loading_screen().show_phase(LoadingScreen.Phase.CONNECTING, "", _address_text())


# "Loading the zone" with [param fraction] of the thread's progress.
func _show_loading(fraction: float) -> void:
	if _ui_root == null or _notice_is_up():
		return
	var screen: LoadingScreen = _ui_root.get_loading_screen()
	screen.show_phase(LoadingScreen.Phase.LOADING, _zone_id)
	screen.set_progress(fraction)


# "Entering": the zone is in and the server is waiting for the first physics steps.
func _show_entering() -> void:
	if _ui_root != null and not _notice_is_up():
		_ui_root.get_loading_screen().show_phase(LoadingScreen.Phase.ENTERING, _zone_id)


# true while the connection notice is showing: no loading phase may be drawn over it.
func _notice_is_up() -> bool:
	return _ui_root != null and _ui_root.get_connection_notice().is_showing()


# Stops the zone load that is being polled: a screen that ends the session must not be followed by one more phase.
func _stop_loading() -> void:
	_loading_path = ""
	set_process(false)


func _hide_loading() -> void:
	if _ui_root != null:
		_ui_root.get_loading_screen().hide_screen()


func _hide_connection_notice() -> void:
	if _ui_root != null:
		_release_for_notice()
		_ui_root.get_connection_notice().hide_notice()


# The screen of a failure that has no realm choice to go back to (it could not even be built): the way out is to quit.
func _show_failure(text: String) -> void:
	if _ui_root == null:
		return
	_stop_loading()
	_hide_loading()
	_ui_root.end_session()
	_ui_root.get_connection_notice().show_notice(ConnectionNotice.Kind.LOST, text, false, false)


# The session was lost after the WELCOME (connection dropped, server killed or closing, kick): the notice, with Retry when
# the same data can be used again and Back to wherever the session came from. Deferred: it is called from a signal of the client.
func _show_session_lost() -> void:
	if _quitting or _returning_to_menu or _ui_root == null:
		return
	_returning_to_menu = true
	var kind: int = ConnectionNotice.Kind.LOST
	var detail: String = ""
	if is_instance_valid(_client):
		# Only the notices that close the session explain it; an informative one (stuck, moderation) has nothing to do with it.
		match _client.get_last_notice_code():
			NetProtocol.NoticeCode.SHUTDOWN:
				kind = ConnectionNotice.Kind.SHUTDOWN
				detail = _client.get_last_notice_text()
			NetProtocol.NoticeCode.KICK:
				kind = ConnectionNotice.Kind.KICKED
				detail = _client.get_last_notice_text()
	_stop_loading()
	_hide_loading()
	_ui_root.end_session()
	_hold_for_notice()
	# A one-time ticket from the platform cannot be used again: with an account, the way back is character selection.
	_ui_root.get_connection_notice().show_notice(kind, detail, not config.has_ticket(), config.from_front)


# The notice takes the cursor and the character's input while it is up (the camera would recapture the mouse otherwise).
func _hold_for_notice() -> void:
	var notice: ConnectionNotice = _ui_root.get_connection_notice()
	if is_instance_valid(_camera_rig):
		_camera_rig.set_ui_cursor_release(true, notice)
	if is_instance_valid(_controller):
		_controller.set_input_blocked(true, notice)
	Input.mouse_mode = Input.MOUSE_MODE_VISIBLE


func _release_for_notice() -> void:
	var notice: ConnectionNotice = _ui_root.get_connection_notice()
	if is_instance_valid(_camera_rig):
		_camera_rig.set_ui_cursor_release(false, notice)
	if is_instance_valid(_controller):
		_controller.set_input_blocked(false, notice)


# Retry: a new session with the same data.
func _on_notice_retry() -> void:
	if _quitting:
		return
	_hide_connection_notice()
	_teardown_session.call_deferred()
	_restart_session.call_deferred()


func _restart_session() -> void:
	_returning_to_menu = false
	_begin_session()


# Back: to the realm choice, or to character selection when the session came from an account.
func _on_notice_back() -> void:
	if _quitting:
		return
	_hide_connection_notice()
	_go_back.call_deferred()


func _go_back() -> void:
	if config.from_front:
		_return_to_front("")
	else:
		_returning_to_menu = true
		_return_to_realm_select("")


# Disconnect, from the game menu: CLIENT_LEAVE, and the session ends without an error. In combat the body stays in the zone
# for [constant UIRoot.COMBAT_LEAVE_SECONDS] s (GUE-41) and the notice counts them down.
func _on_leave_requested() -> void:
	if _client == null or _leaving or _quitting:
		return
	_leave_in_combat = _ui_root != null and _ui_root.is_leave_delayed()
	_leaving = true
	_client.leave()


# The connection of a player-requested leave closed.
func _after_leave() -> void:
	if _quitting or _ui_root == null:
		return
	if not _leave_in_combat:
		_go_back()
		return
	_returning_to_menu = true
	_stop_loading()
	_hide_loading()
	_ui_root.end_session()
	_hold_for_notice()
	_ui_root.get_connection_notice().show_leaving(UIRoot.COMBAT_LEAVE_SECONDS, config.from_front)


# Quit, from the game menu: leaves the world and closes the process once the connection is closed.
func _on_ui_quit_requested() -> void:
	if _client != null and not _finishing:
		_finishing = true
		_leave_wait_ticks = 0
		set_physics_process(true)
		_client.leave()
		return
	_on_quit_requested()


## Loads and instantiates a scene. If [param expected] is not null, the root must be of that type; if
## it is not, it is freed. Returns null (and logs the error) on failure.
func _instantiate_scene(path: String, expected: Script = null) -> Node:
	var scene: PackedScene = load(path) as PackedScene
	if scene == null:
		push_error("[Eldmark] No se pudo cargar la escena %s" % path)
		return null
	var instance: Node = scene.instantiate()
	if expected != null and not is_instance_of(instance, expected):
		push_error("[Eldmark] La raíz de %s no es un %s" % [path, expected.get_global_name()])
		instance.free()
		return null
	return instance
