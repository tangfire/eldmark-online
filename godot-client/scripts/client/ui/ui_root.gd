class_name UIRoot
extends Node
## Interface manager (UI-03): the layers the windows live in, the stack of open windows and the rules that tie them to the
## cursor and to the game's input. It is mounted the same way in [ClientMain] and [OnlineMain] (a child of
## [ClientServices]) and found with [method find].
## [br][br]
## [b]Layers.[/b] [enum Layer]: the HUD (its own [CanvasLayer]), windows, modals (the game menu and the dialogs), alerts
## and the loading screen, each a [CanvasLayer] from [method get_layer]. The tooltip layer sits between alerts and
## loading.
## [br][br]
## [b]Window stack.[/b] A window is anything with [code]opened[/code] and [code]closed[/code] signals, [code]is_open()[/code]
## and [code]close()[/code]: [UIWindow], the map, the chat line, the death screen, the dialogs and the scoreboard. It is
## registered once with a policy ([method register_window]); from then on opening it pushes it on the stack and applies its
## policy, and closing it (or freeing it) undoes it:
## [br]- [constant CURSOR]: the cursor is released through [CameraRig.set_ui_cursor_release], so the camera stops turning and
## clicks are for the interface. The last window to close gives it back. The holder is the window itself, the same key the
## window uses when it is bound to the camera by hand, so nothing is counted twice.
## [br]- [constant BLOCK]: [method LocalPlayerController.set_input_blocked], so the character stands still and uses no
## buttons while it is open, even with W held (UI-47).
## [br]- [constant CLOSES_ON_CANCEL]: Esc closes it.
## [br][br]
## [b]Which windows block movement (UI-47).[/b] Windows you operate with the mouse and that hide the world's controls block:
## the settings, the game menu, the dialogs, the inventory and character windows, the social menu and the chat line. The
## full-screen map and the scoreboard do not: you can read them while you keep walking or fighting, and the map needs the
## cursor but not a still character. The death screen has no input to block (the character is dead). The table is
## [constant POLICY_WINDOW], [constant POLICY_VIEW], [constant POLICY_SCREEN] and [constant POLICY_PASSIVE].
## [br][br]
## [b]Esc.[/b] While a session is running ([method begin_session]) Esc closes the top window that closes on cancel
## and, if there is none, opens the game menu ([GameMenu]); with the menu open, Esc closes it. Esc no longer just frees the
## cursor ([constant CameraRig]'s [code]toggle_cursor[/code] is never reached in a session: Alt still frees it while held).
## A registered window never handles Esc by itself ([method owns_cancel]): the stack decides, so with a dialog over the
## inventory it is the dialog that closes. While a text field has focus, [LocalPlayerController] sends neutral input.
## [br][br]
## Client only.

## A window opened or closed (the stack changed).
signal stack_changed
## "Disconnect" was chosen in the game menu: whoever owns the session leaves the world (see [method request_disconnect]).
signal leave_requested
## "Zone switch" was chosen in the game menu: the session owner opens the
## zone list ([ZoneMenu], M6-1A).
signal zones_requested
signal friends_requested
## "Quit" was confirmed in the game menu.
signal quit_requested

const GROUP: StringName = &"ui_root"
## Metadata a window carries once the stack owns its Esc.
const CANCEL_META: StringName = &"ui_root_cancel"

enum Layer { HUD, WINDOWS, MODALS, ALERTS, LOADING }

## [member CanvasLayer.layer] of each [enum Layer]. The HUD is its own scene and keeps the default layer.
const LAYER_INDEX: Dictionary = {
	Layer.HUD: 1, Layer.WINDOWS: 80, Layer.MODALS: 84, Layer.ALERTS: 88, Layer.LOADING: 100,
}

## What an open window does to the game. They are flags of a policy.
const CURSOR: int = 1
const BLOCK: int = 2
const CLOSES_ON_CANCEL: int = 4
## A window to operate: settings, menu, dialogs, inventory, character, social menu, chat line.
const POLICY_WINDOW: int = CURSOR | BLOCK | CLOSES_ON_CANCEL
## A view you read while you play: the full-screen map.
const POLICY_VIEW: int = CURSOR | CLOSES_ON_CANCEL
## A screen that is not closed by hand and has no game input to block: the death screen.
const POLICY_SCREEN: int = CURSOR
## Something that is open but takes nothing from the player: the scoreboard (held with Tab).
const POLICY_PASSIVE: int = 0

## Seconds a player must wait after leaving in combat: the body stays in the zone that long (GUE-41).
const COMBAT_LEAVE_SECONDS: float = 15.0

var _layers: Dictionary = {}
# Instance id -> policy of each registered window.
var _policies: Dictionary = {}
# Open windows, from the oldest to the newest.
var _stack: Array[Node] = []
var _rig: CameraRig = null
var _controller: LocalPlayerController = null
var _client: NetClient = null
var _session_active: bool = false
var _menu: GameMenu = null
var _quit_confirm: UIConfirmDialog = null
var _settings_menu: UIWindow = null
var _loading: LoadingScreen = null
var _notice: ConnectionNotice = null
var _unstuck: UnstuckChannel = null
var _unstuck_bar: UnstuckBar = null


## The interface manager of the scene [param from] lives in, or null if there is none.
static func find(from: Node) -> UIRoot:
	if from == null or not from.is_inside_tree():
		return null
	return from.get_tree().get_first_node_in_group(GROUP) as UIRoot


## true if [param window] is registered with a policy that closes it on Esc: it must not handle Esc by itself.
static func owns_cancel(window: Node) -> bool:
	return window != null and window.has_meta(CANCEL_META)


func _init() -> void:
	name = "UIRoot"
	add_to_group(GROUP)


func _ready() -> void:
	for layer: int in [Layer.WINDOWS, Layer.MODALS, Layer.ALERTS, Layer.LOADING]:
		var canvas: CanvasLayer = CanvasLayer.new()
		canvas.name = "%sLayer" % String(Layer.keys()[layer]).capitalize()
		canvas.layer = int(LAYER_INDEX[layer])
		add_child(canvas)
		_layers[layer] = canvas
	_unstuck = UnstuckChannel.new()
	_unstuck.name = "UnstuckChannel"
	add_child(_unstuck)


func _exit_tree() -> void:
	for window: Node in _stack:
		if is_instance_valid(window):
			_apply(window, false)
	_stack.clear()


func _input(event: InputEvent) -> void:
	if not _session_active:
		return
	if event.is_action_pressed(&"toggle_cursor") or event.is_action_pressed(&"ui_cancel"):
		handle_cancel()
		get_viewport().set_input_as_handled()


# --- Layers -------------------------------------------------------------------------------------

## The [CanvasLayer] of [param layer] (null for [constant Layer.HUD], which is the HUD's own).
func get_layer(layer: int) -> CanvasLayer:
	return _layers.get(layer) as CanvasLayer


## Layer index of [param layer], for scenes that make their own [CanvasLayer].
static func layer_index(layer: int) -> int:
	return int(LAYER_INDEX[layer])


# --- Window stack -------------------------------------------------------------------------------

## Registers [param window] with [param policy] (the flags of [constant POLICY_WINDOW] and its siblings). Calling it
## again changes the policy. If the window is already open it is pushed on the stack at once.
func register_window(window: Node, policy: int = POLICY_WINDOW) -> void:
	if window == null:
		return
	var key: int = window.get_instance_id()
	var known: bool = _policies.has(key)
	_policies[key] = policy
	_sync_cancel_meta(window)
	if not known:
		window.connect(&"opened", _on_window_opened.bind(window))
		window.connect(&"closed", _on_window_closed.bind(window))
		window.tree_exiting.connect(_on_window_exiting.bind(window), CONNECT_ONE_SHOT)
	if _is_open(window) and not _stack.has(window):
		_on_window_opened(window)


## true if [param window] is registered.
func is_registered(window: Node) -> bool:
	return window != null and _policies.has(window.get_instance_id())


## The policy [param window] was registered with (0 if it is not).
func policy_of(window: Node) -> int:
	return int(_policies.get(window.get_instance_id(), 0)) if window != null else 0


## The open windows, from the oldest to the newest.
func get_stack() -> Array[Node]:
	_prune()
	return _stack.duplicate()


## The newest open window (null if there is none).
func get_top_window() -> Node:
	_prune()
	return _stack.back() if not _stack.is_empty() else null


## true if any registered window is open.
func has_open_window() -> bool:
	_prune()
	return not _stack.is_empty()


## true if some open window holds the cursor (the camera does not turn).
func is_cursor_held() -> bool:
	for window: Node in get_stack():
		if (policy_of(window) & CURSOR) != 0:
			return true
	return false


## true if some open window blocks the game's input.
func is_input_blocked() -> bool:
	for window: Node in get_stack():
		if (policy_of(window) & BLOCK) != 0:
			return true
	return false


## Esc: closes the newest window that closes on cancel and, if there is none, opens the game menu. Returns what it did:
## [code]"closed"[/code], [code]"menu"[/code] or [code]""[/code] (nothing to do).
func handle_cancel() -> String:
	for i: int in range(_stack.size() - 1, -1, -1):
		var window: Node = _stack[i]
		if is_instance_valid(window) and (policy_of(window) & CLOSES_ON_CANCEL) != 0:
			_close_window(window)
			return "closed"
	if _menu != null and not _menu.is_open():
		open_game_menu()
		return "menu"
	return ""


# --- Session ------------------------------------------------------------------------------------

## A game session starts: Esc now opens the menu, and the windows registered from here on act on [param rig] (the action
## camera) and [param controller] (the local player). [param client] is null in the offline sandbox.
func begin_session(rig: CameraRig, controller: LocalPlayerController, client: NetClient = null) -> void:
	_rig = rig
	_controller = controller
	_client = client
	_session_active = true
	_sync_all_cancel_meta()
	_ensure_menu()
	_unstuck.bind(client)
	_unstuck.reset()
	_menu.bind(client, _unstuck)
	if _unstuck_bar != null:
		_unstuck_bar.bind(_unstuck)
	# What was opened before the camera existed catches up.
	for window: Node in _stack:
		_apply(window, true)


## The session ended (back to the realm choice or the title): nothing is held any more and Esc does nothing.
func end_session() -> void:
	for window: Node in _stack:
		_apply(window, false)
	_session_active = false
	_sync_all_cancel_meta()
	_rig = null
	_controller = null
	_client = null
	if _menu != null and _menu.is_open():
		_menu.close()
	if _unstuck != null:
		_unstuck.bind(null)
		_unstuck.reset()
	if _menu != null:
		_menu.bind(null, _unstuck)


## true while a session runs.
func is_session_active() -> bool:
	return _session_active


## The action camera of the session.
func get_camera_rig() -> CameraRig:
	return _rig


## The local player's controller of the session.
func get_controller() -> LocalPlayerController:
	return _controller


## The network client of the session (null in the sandbox).
func get_client() -> NetClient:
	return _client


# --- Game menu ----------------------------------------------------------------------------------

## The game menu ([GameMenu]); it is built on first use.
func get_game_menu() -> GameMenu:
	_ensure_menu()
	return _menu


## Opens the game menu. It does nothing outside a session.
func open_game_menu() -> void:
	if not _session_active:
		return
	_ensure_menu()
	_menu.open()


func close_game_menu() -> void:
	if _menu != null:
		_menu.close()


func is_game_menu_open() -> bool:
	return _menu != null and _menu.is_open()


## The window opened by the menu's "Settings" ([SettingsMenu]; [ClientServices] sets it).
func set_settings_menu(window: UIWindow) -> void:
	_settings_menu = window


## "Disconnect" of the menu: the owner of the session ([OnlineMain]) leaves the world. Out of combat it is at once; in combat
## the body stays [constant COMBAT_LEAVE_SECONDS] s and the owner shows the countdown ([method is_leave_delayed]).
func request_disconnect() -> void:
	close_game_menu()
	leave_requested.emit()


## true if leaving now would leave the body in the world for [constant COMBAT_LEAVE_SECONDS] s (GUE-41): the player is in
## combat.
func is_leave_delayed() -> bool:
	return is_instance_valid(_client) and _client.get_state() == NetClient.State.IN_WORLD and _client.is_in_combat()


## "Quit": asks for confirmation and then emits [signal quit_requested].
func request_quit() -> void:
	_ensure_menu()
	if _quit_confirm == null:
		quit_requested.emit()
		return
	_quit_confirm.open(L10n.t("Quit the game", &"quit_dialog"),
			L10n.t("Close Eldmark and return to the desktop?", &"quit_dialog"), L10n.t("Quit", &"button"),
			L10n.t("Cancel", &"button"), true, true)


## Asks the server to take the player to a safe point ([UnstuckChannel]). Returns whether the request went out.
func request_unstuck() -> bool:
	return _unstuck != null and _unstuck.request()


## The stuck command's state ([UnstuckChannel]).
func get_unstuck() -> UnstuckChannel:
	return _unstuck


## The channel bar of the stuck command, on the alerts layer.
func get_unstuck_bar() -> UnstuckBar:
	_ensure_menu()
	return _unstuck_bar


# --- Loading and connection screens ---------------------------------------------------------------

## The loading screen ([LoadingScreen]), above everything; it is built on first use.
func get_loading_screen() -> LoadingScreen:
	if _loading == null:
		_loading = LoadingScreen.new()
		_loading.name = "LoadingScreen"
		get_layer(Layer.LOADING).add_child(_loading)
	return _loading


## The connection notice ([ConnectionNotice]): lost connection, server closing and leaving in combat.
func get_connection_notice() -> ConnectionNotice:
	if _notice == null:
		_notice = ConnectionNotice.new()
		_notice.name = "ConnectionNotice"
		get_layer(Layer.LOADING).add_child(_notice)
	return _notice


# --- Internals ----------------------------------------------------------------------------------

func _ensure_menu() -> void:
	if _menu != null or not is_inside_tree():
		return
	_menu = GameMenu.new()
	_menu.name = "GameMenu"
	get_layer(Layer.MODALS).add_child(_menu)
	_menu.settings_requested.connect(_on_menu_settings)
	_menu.zones_requested.connect(zones_requested.emit)
	_menu.friends_requested.connect(friends_requested.emit)
	_menu.unstuck_requested.connect(request_unstuck)
	_menu.disconnect_requested.connect(request_disconnect)
	_menu.quit_requested.connect(request_quit)
	register_window(_menu, POLICY_WINDOW)
	# The shared dialog of the menu and of whatever else needs a yes/no. It is a window too: Esc cancels it.
	_quit_confirm = UIConfirmDialog.new()
	_quit_confirm.name = "QuitConfirm"
	get_layer(Layer.MODALS).add_child(_quit_confirm)
	_quit_confirm.confirmed.connect(func() -> void: quit_requested.emit())
	register_window(_quit_confirm, POLICY_WINDOW)
	_unstuck_bar = UnstuckBar.new()
	_unstuck_bar.name = "UnstuckBar"
	get_layer(Layer.ALERTS).add_child(_unstuck_bar)
	_unstuck_bar.bind(_unstuck)


# A window owns no Esc of its own while the stack runs one (a session); outside it (the title's settings) it keeps its own.
func _sync_cancel_meta(window: Node) -> void:
	var owned: bool = _session_active and (policy_of(window) & CLOSES_ON_CANCEL) != 0
	if owned:
		window.set_meta(CANCEL_META, true)
	elif window.has_meta(CANCEL_META):
		window.remove_meta(CANCEL_META)


func _sync_all_cancel_meta() -> void:
	for key: int in _policies.keys():
		var window: Node = instance_from_id(key) as Node
		if window != null:
			_sync_cancel_meta(window)


func _on_menu_settings() -> void:
	if _settings_menu == null or not is_instance_valid(_settings_menu):
		return
	_menu.close()
	_settings_menu.open()


func _is_open(window: Node) -> bool:
	return window.has_method(&"is_open") and bool(window.call(&"is_open"))


# Closes [param window] the way its owner expects: a dialog cancels (so its [code]canceled[/code] signal fires).
func _close_window(window: Node) -> void:
	if window.has_method(&"cancel"):
		window.call(&"cancel")
	elif window.has_method(&"close"):
		window.call(&"close")


func _on_window_opened(window: Node) -> void:
	if not is_instance_valid(window):
		return
	_stack.erase(window)
	_stack.append(window)
	_apply(window, true)
	stack_changed.emit()


func _on_window_closed(window: Node) -> void:
	if not is_instance_valid(window):
		return
	_stack.erase(window)
	_apply(window, false)
	stack_changed.emit()


func _on_window_exiting(window: Node) -> void:
	_forget(window)


func _forget(window: Node) -> void:
	var was_open: bool = _stack.has(window)
	_stack.erase(window)
	if is_instance_valid(window):
		_apply(window, false)
		_policies.erase(window.get_instance_id())
	if was_open:
		stack_changed.emit()


func _prune() -> void:
	var live: Array[Node] = []
	for window: Node in _stack:
		if is_instance_valid(window) and _is_open(window):
			live.append(window)
	_stack = live


# Gives or takes what the policy of [param window] holds: the cursor and the game's input. The holder is the window itself.
func _apply(window: Node, on: bool) -> void:
	var policy: int = policy_of(window)
	if (policy & CURSOR) != 0 and is_instance_valid(_rig):
		_rig.set_ui_cursor_release(on, window)
	if (policy & BLOCK) != 0 and is_instance_valid(_controller):
		_controller.set_input_blocked(on, window)
