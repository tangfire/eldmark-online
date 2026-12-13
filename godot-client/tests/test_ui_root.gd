extends TestCase
## Tests of the interface manager ([UIRoot], UI-03) and of what it decides for the windows (UI-47): the order of Esc, the
## mouse mode when each kind of registered window opens and closes, which windows stop the character, and the neutral
## input of a text field.

const CAMERA_RIG_SCENE: String = "res://scenes/client/camera_rig.tscn"
const CHARACTER_SCENE: String = "res://scenes/characters/player_character.tscn"

var _nodes: Array[Node] = []
var _rig: CameraRig = null
var _controller: LocalPlayerController = null
var _ui: UIRoot = null


func before_each() -> void:
	InputBindings.ensure_defaults()
	UISounds.reset()
	_rig = (load(CAMERA_RIG_SCENE) as PackedScene).instantiate() as CameraRig
	_add(_rig)
	_controller = LocalPlayerController.new()
	_controller.auto_step = false
	_add(_controller)
	_controller.setup(null, _rig)
	_ui = UIRoot.new()
	_add(_ui)
	_ui.begin_session(_rig, _controller)


func after_each() -> void:
	Input.action_release(&"move_forward")
	for index: int in range(_nodes.size() - 1, -1, -1):
		var node: Node = _nodes[index]
		if is_instance_valid(node):
			if node.get_parent() != null:
				node.get_parent().remove_child(node)
			node.free()
	_nodes.clear()
	UISounds.reset()
	await wait_process_frames(2)


func _add(node: Node, parent: Node = null) -> Node:
	(parent if parent != null else tree.root).add_child(node)
	_nodes.append(node)
	return node


func _window(policy: int = UIRoot.POLICY_WINDOW) -> UIWindow:
	var window: UIWindow = UIWindow.new()
	_add(window, _ui.get_layer(UIRoot.Layer.WINDOWS))
	_ui.register_window(window, policy)
	return window


func _press_escape() -> void:
	var event: InputEventKey = InputEventKey.new()
	event.keycode = KEY_ESCAPE
	event.physical_keycode = KEY_ESCAPE
	event.pressed = true
	tree.root.push_input(event)


# --- Layers -----------------------------------------------------------------------------------

func test_the_manager_has_a_canvas_layer_per_kind_in_order() -> void:
	var previous: int = 0
	for layer: int in [UIRoot.Layer.WINDOWS, UIRoot.Layer.MODALS, UIRoot.Layer.ALERTS, UIRoot.Layer.LOADING]:
		var canvas: CanvasLayer = _ui.get_layer(layer)
		if not assert_not_null(canvas, "layer %d exists" % layer):
			return
		assert_true(canvas.layer > previous, "layers go from windows to loading")
		previous = canvas.layer
	assert_null(_ui.get_layer(UIRoot.Layer.HUD), "the HUD is its own layer")
	assert_true(UIRoot.layer_index(UIRoot.Layer.WINDOWS) < UITooltip.LAYER, "the tooltip draws over the windows")
	assert_true(UIRoot.layer_index(UIRoot.Layer.LOADING) > UITooltip.LAYER, "and under the loading screen")
	assert_eq(UIRoot.find(_ui), _ui, "it is found from anywhere in the tree")


# --- Esc ----------------------------------------------------------------------------------------

func test_esc_closes_the_top_window_then_opens_the_menu_and_then_closes_it() -> void:
	var first: UIWindow = _window()
	var second: UIWindow = _window()
	first.open()
	second.open()
	assert_eq(_ui.get_top_window(), second, "the newest is on top")
	_press_escape()
	assert_false(second.is_open(), "Esc closes the window on top")
	assert_true(first.is_open(), "and only that one")
	assert_false(_ui.is_game_menu_open())
	_press_escape()
	assert_false(first.is_open(), "the next Esc closes the one below")
	assert_false(_ui.is_game_menu_open(), "still no menu: there was a window")
	assert_false(_rig.is_ui_holding_cursor(), "the cursor is back with the game")
	_press_escape()
	assert_true(_ui.is_game_menu_open(), "with nothing open, Esc opens the menu")
	assert_true(_rig.is_ui_holding_cursor(), "and frees the cursor")
	_press_escape()
	assert_false(_ui.is_game_menu_open(), "Esc closes the menu")
	assert_false(_rig.is_ui_holding_cursor(), "and recaptures the cursor")
	assert_false(_controller.is_input_blocked(), "and the character moves again")


func test_esc_does_nothing_outside_a_session_and_the_camera_keeps_its_own_toggle() -> void:
	_ui.end_session()
	_press_escape()
	assert_false(_ui.is_game_menu_open(), "no menu without a session")
	# The camera frees the cursor with Esc when there is no manager (the offline tools and the title).
	assert_true(_rig.is_cursor_free(), "the camera's own Esc toggle works")


func test_a_screen_that_does_not_close_on_cancel_lets_the_menu_open_over_it() -> void:
	var screen: UIWindow = _window(UIRoot.POLICY_SCREEN)
	screen.close_on_cancel = false
	screen.open()
	_press_escape()
	assert_true(screen.is_open(), "Esc does not close the death-like screen")
	assert_true(_ui.is_game_menu_open(), "it opens the menu over it (a way out when dead)")
	_press_escape()
	assert_false(_ui.is_game_menu_open())
	assert_true(screen.is_open())
	assert_true(_rig.is_ui_holding_cursor(), "the screen still holds the cursor after the menu closes")


func test_a_dialog_over_a_window_is_the_one_that_esc_closes() -> void:
	var window: UIWindow = _window()
	var dialog: UIConfirmDialog = UIConfirmDialog.new()
	_add(dialog, _ui.get_layer(UIRoot.Layer.MODALS))
	_ui.register_window(dialog, UIRoot.POLICY_WINDOW)
	var canceled: Array[bool] = [false]
	dialog.canceled.connect(func() -> void: canceled[0] = true)
	window.open()
	dialog.open("Title", "Message")
	_press_escape()
	assert_false(dialog.is_open(), "the dialog on top closes")
	assert_true(canceled[0], "and it is a cancel, so its owner hears it")
	assert_true(window.is_open(), "the window under it stays")
	assert_true(_rig.is_ui_holding_cursor(), "the window still holds the cursor")


func test_a_registered_window_never_handles_esc_by_itself() -> void:
	var window: UIWindow = _window()
	assert_true(UIRoot.owns_cancel(window), "the stack owns its Esc during a session")
	_ui.end_session()
	assert_false(UIRoot.owns_cancel(window), "and gives it back when the session ends")


# --- Cursor and input per window --------------------------------------------------------------

func test_every_kind_of_registered_window_holds_the_cursor_when_open_and_returns_it() -> void:
	var settings: SettingsMenu = SettingsMenu.new()
	_add(settings, _ui.get_layer(UIRoot.Layer.WINDOWS))
	settings.setup(ClientSettings.load_from("user://test_ui_root.cfg"), null)
	var death: DeathScreen = DeathScreen.new()
	_add(death)
	var scoreboard: ScoreboardPanel = ScoreboardPanel.new()
	_add(scoreboard)
	var confirm: UIConfirmDialog = UIConfirmDialog.new()
	_add(confirm)
	var split: SplitDialog = SplitDialog.new()
	_add(split)
	var map: WorldMap = WorldMap.new()
	_add(map)
	var chat: ChatBox = ChatBox.new()
	_add(chat)
	var cases: Array[Dictionary] = [
		{"name": "settings", "node": settings, "policy": UIRoot.POLICY_WINDOW,
				"open": func() -> void: settings.open(), "close": func() -> void: settings.close()},
		{"name": "game menu", "node": _ui.get_game_menu(), "policy": UIRoot.POLICY_WINDOW,
				"open": func() -> void: _ui.open_game_menu(), "close": func() -> void: _ui.close_game_menu()},
		{"name": "confirm dialog", "node": confirm, "policy": UIRoot.POLICY_WINDOW,
				"open": func() -> void: confirm.open("T", "M"), "close": func() -> void: confirm.cancel()},
		{"name": "split dialog", "node": split, "policy": UIRoot.POLICY_WINDOW,
				"open": func() -> void: split.open("Item", 10), "close": func() -> void: split.cancel()},
		{"name": "chat line", "node": chat, "policy": UIRoot.POLICY_WINDOW,
				"open": func() -> void: chat.open(), "close": func() -> void: chat.close()},
		{"name": "world map", "node": map, "policy": UIRoot.POLICY_VIEW,
				"open": func() -> void: map.open(), "close": func() -> void: map.close()},
		{"name": "death screen", "node": death, "policy": UIRoot.POLICY_SCREEN,
				"open": func() -> void: death.open("Cause", 0, PackedStringArray(["Camp"])),
				"close": func() -> void: death.close()},
		{"name": "scoreboard", "node": scoreboard, "policy": UIRoot.POLICY_PASSIVE,
				"open": func() -> void: scoreboard.open(), "close": func() -> void: scoreboard.close()},
	]
	for case: Dictionary in cases:
		var node: Node = case["node"] as Node
		var policy: int = int(case["policy"])
		var label: String = String(case["name"])
		if node != _ui.get_game_menu():
			_ui.register_window(node, policy)
		assert_false(_rig.is_ui_holding_cursor(), "%s: the cursor is the game's before opening" % label)
		(case["open"] as Callable).call()
		var holds: bool = (policy & UIRoot.CURSOR) != 0
		assert_eq(_rig.is_ui_holding_cursor(), holds, "%s: the cursor while open" % label)
		assert_eq(_rig.is_cursor_free(), holds, "%s: the mouse mode while open" % label)
		assert_eq(_controller.is_input_blocked(), (policy & UIRoot.BLOCK) != 0, "%s: the character's input" % label)
		assert_eq(_ui.get_top_window(), node, "%s: it is on the stack" % label)
		(case["close"] as Callable).call()
		assert_false(_rig.is_ui_holding_cursor(), "%s: the cursor goes back when it closes" % label)
		assert_false(_rig.is_cursor_free(), "%s: and the mouse is recaptured" % label)
		assert_false(_controller.is_input_blocked(), "%s: and the character is free" % label)
		assert_false(_ui.has_open_window(), "%s: the stack is empty again" % label)


func test_the_last_window_to_close_gives_the_cursor_back() -> void:
	var first: UIWindow = _window()
	var second: UIWindow = _window()
	first.open()
	second.open()
	second.close()
	assert_true(_rig.is_ui_holding_cursor(), "one window still holds it")
	assert_true(_controller.is_input_blocked())
	first.close()
	assert_false(_rig.is_ui_holding_cursor(), "the last one gives it back")
	assert_false(_controller.is_input_blocked())


func test_a_window_freed_while_open_gives_everything_back() -> void:
	var window: UIWindow = _window()
	window.open()
	assert_true(_rig.is_ui_holding_cursor())
	window.get_parent().remove_child(window)
	window.free()
	assert_false(_rig.is_ui_holding_cursor(), "the cursor is returned")
	assert_false(_controller.is_input_blocked(), "and so is the input")
	assert_false(_ui.has_open_window(), "and it leaves the stack")


func test_a_window_opened_before_the_session_catches_up_when_it_begins() -> void:
	_ui.end_session()
	var window: UIWindow = _window()
	window.open()
	assert_false(_rig.is_ui_holding_cursor(), "no session, nothing held")
	_ui.begin_session(_rig, _controller)
	assert_true(_rig.is_ui_holding_cursor(), "the session applies what was already open")
	assert_true(_controller.is_input_blocked())
	_ui.end_session()
	assert_false(_rig.is_ui_holding_cursor(), "and ending it gives it back")


# --- UI-47: which windows stop the character ----------------------------------------------------

func test_the_policy_table_blocks_windows_but_not_the_map_or_the_scoreboard() -> void:
	assert_true((UIRoot.POLICY_WINDOW & UIRoot.BLOCK) != 0, "settings, menu, dialogs, inventory, character, social, chat")
	assert_true((UIRoot.POLICY_VIEW & UIRoot.BLOCK) == 0, "the map does not")
	assert_true((UIRoot.POLICY_VIEW & UIRoot.CURSOR) != 0, "but it frees the cursor")
	assert_true((UIRoot.POLICY_PASSIVE & (UIRoot.BLOCK | UIRoot.CURSOR)) == 0, "the scoreboard takes nothing")


func test_with_w_held_opening_a_window_stops_the_character_and_the_map_does_not() -> void:
	var world: Node3D = Node3D.new()
	_add(world)
	var floor_body: StaticBody3D = StaticBody3D.new()
	var shape: CollisionShape3D = CollisionShape3D.new()
	var box: BoxShape3D = BoxShape3D.new()
	box.size = Vector3(400.0, 1.0, 400.0)
	shape.shape = box
	floor_body.add_child(shape)
	floor_body.position = Vector3(0.0, -0.5, 0.0)
	_add(floor_body, world)
	var character: PlayerCharacter = (load(CHARACTER_SCENE) as PackedScene).instantiate() as PlayerCharacter
	_add(character, world)
	var walker: LocalPlayerController = LocalPlayerController.new()
	_add(walker)
	walker.setup(character, _rig)
	_ui.begin_session(_rig, walker)
	var settings: UIWindow = _window()
	var map: UIWindow = _window(UIRoot.POLICY_VIEW)
	Input.action_press(&"move_forward")
	await wait_physics_frames(40)
	assert_true(character.get_horizontal_speed() > 1.0, "walking with W held (%.2f m/s)" % character.get_horizontal_speed())
	map.open()
	await wait_physics_frames(10)
	assert_true(character.get_horizontal_speed() > 1.0, "the map does not stop it (%.2f m/s)" % character.get_horizontal_speed())
	map.close()
	settings.open()
	var input: PlayerInput = walker.build_input(walker.get_tick() + 1)
	assert_eq(input.move, Vector2.ZERO, "the next tick's input is neutral even with W held")
	await wait_physics_frames(12)
	assert_true(character.get_horizontal_speed() < 0.05,
			"the character stands still with the window open (%.2f m/s)" % character.get_horizontal_speed())
	settings.close()
	await wait_physics_frames(20)
	assert_true(character.get_horizontal_speed() > 1.0, "and walks again when it closes (W is still held)")


func test_the_services_settings_window_stops_the_character_with_f10() -> void:
	_ui.end_session()
	var services: ClientServices = ClientServices.new()
	_add(services)
	var ui: UIRoot = services.get_ui_root()
	ui.begin_session(_rig, _controller)
	var event: InputEventKey = InputEventKey.new()
	event.keycode = KEY_F10
	event.physical_keycode = KEY_F10
	event.pressed = true
	tree.root.push_input(event)
	assert_true(services.get_settings_menu().is_open(), "F10 opens the settings")
	assert_true(_controller.is_input_blocked(), "which stop the character")
	assert_true(_rig.is_ui_holding_cursor(), "and free the cursor")
	_press_escape()
	assert_false(services.get_settings_menu().is_open(), "Esc closes them through the stack")
	assert_false(_controller.is_input_blocked())
	assert_false(ui.is_game_menu_open(), "and does not also open the menu")


# --- Text fields ----------------------------------------------------------------------------------

func test_with_a_text_field_focused_the_input_is_neutral() -> void:
	Input.action_press(&"move_forward")
	var input: PlayerInput = _controller.build_input(1)
	assert_true(input.move.length() > 0.5, "W moves when nothing has focus")
	var field: LineEdit = LineEdit.new()
	_add(field)
	field.grab_focus()
	await wait_process_frames(1)
	assert_true(_controller.is_text_input_focused(), "the controller sees the focused field")
	input = _controller.build_input(2)
	assert_eq(input.move, Vector2.ZERO, "no movement while typing")
	assert_eq(input.buttons & ~PlayerInput.AIM_LEFT, 0, "and no buttons")
	field.release_focus()
	await wait_process_frames(1)
	assert_false(_controller.is_text_input_focused())
	input = _controller.build_input(3)
	assert_true(input.move.length() > 0.5, "movement is back when the field loses focus")


# --- Game menu through the manager ----------------------------------------------------------------

func test_the_menu_buttons_continue_settings_and_quit() -> void:
	var settings: UIWindow = _window()
	_ui.set_settings_menu(settings)
	var quits: Array[int] = [0]
	_ui.quit_requested.connect(func() -> void: quits[0] += 1)
	_ui.open_game_menu()
	var menu: GameMenu = _ui.get_game_menu()
	menu.get_continue_button().pressed.emit()
	assert_false(menu.is_open(), "Continue closes the menu")
	_ui.open_game_menu()
	menu.get_settings_button().pressed.emit()
	assert_false(menu.is_open(), "Settings closes the menu")
	assert_true(settings.is_open(), "and opens the settings window")
	settings.close()
	_ui.open_game_menu()
	menu.get_quit_button().pressed.emit()
	assert_eq(quits[0], 0, "Quit asks first")
	var dialog: UIConfirmDialog = _ui.get_layer(UIRoot.Layer.MODALS).get_node("QuitConfirm") as UIConfirmDialog
	assert_true(dialog.is_open(), "with a dialog")
	dialog.cancel()
	assert_eq(quits[0], 0, "cancelling quits nothing")
	menu.get_quit_button().pressed.emit()
	dialog.confirm()
	assert_eq(quits[0], 1, "confirming asks the owner to quit")


func test_the_offline_menu_offers_no_stuck_or_disconnect() -> void:
	_ui.open_game_menu()
	var menu: GameMenu = _ui.get_game_menu()
	assert_false(menu.get_stuck_button().visible, "no server, no stuck")
	assert_false(menu.get_disconnect_button().visible, "and nothing to disconnect from")
	assert_false(menu.get_ping_label().visible, "nor a ping")
	assert_true(menu.get_continue_button().visible)
	assert_true(menu.get_quit_button().visible)


func test_disconnect_is_a_request_to_the_owner_of_the_session() -> void:
	var requests: Array[int] = [0]
	_ui.leave_requested.connect(func() -> void: requests[0] += 1)
	_ui.open_game_menu()
	_ui.get_game_menu().get_disconnect_button().pressed.emit()
	assert_eq(requests[0], 1, "Disconnect asks to leave")
	assert_false(_ui.is_game_menu_open(), "and the menu closes")
	assert_false(_ui.is_leave_delayed(), "with no client, leaving is never delayed")
