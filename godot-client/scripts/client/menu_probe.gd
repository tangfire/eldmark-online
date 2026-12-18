class_name MenuProbe
extends Node
## M6-1A manual acceptance: a NORMAL player's path through the real menus,
## driven with input events only — Esc opens the game menu, a pointer click
## presses "Zone switch", a click on the target row runs the switch — twice
## (A→B→A), screenshotting every step. No E2E driver, no injected game
## state: this is what a person with a keyboard and mouse does, and it is
## the evidence that the player-facing entry works outside the test harness.
## [br][br]
## Added by [OnlineMain] when [member ClientConfig.menu_probe] is set. The
## report and screenshots reuse the --e2e-report / --e2e-shots paths (no
## --e2e role is set, so the driver never runs). Client only.

var _config: ClientConfig = null
var _online: Node = null
var _errors: Array = []
var _steps: Array = []
var _shots: Array = []


func begin(config: ClientConfig, online_main: Node) -> void:
	_config = config
	_online = online_main
	_run()


## The whole probe: world → menu → zone list → switch → back again.
func _run() -> void:
	print("[Probe] manual menu probe starting")
	if not await _wait_until(_in_world, 30.0):
		_fail("nunca entró al mundo")
		return
	var origin: String = str(_online._zone_id)
	await _shot("01_world.png")
	_step("en el mundo en %s" % origin)

	# Leg 1: A → B through the menus.
	var target: String = await _switch_through_menus("ida")
	if target.is_empty():
		return
	if str(_online._zone_id) != target:
		_fail("la zona no cambió: %s" % str(_online._zone_id))
		return
	if not await _prove_controllable("tras la ida"):
		return

	# Leg 2: B → A through the same menus (the round trip).
	var back: String = await _switch_through_menus("vuelta")
	if back.is_empty():
		return
	if str(_online._zone_id) != origin:
		_fail("no volvió a la zona de origen: %s" % str(_online._zone_id))
		return
	if not await _prove_controllable("tras la vuelta"):
		return
	_step("vuelta completa a %s" % origin)

	_write_report(true)


## One menu-driven switch: Esc → "Zone switch" → click the first switchable
## row → stage feedback → the window closes on success. Returns the target
## zone id, or "" after recording the failure.
func _switch_through_menus(tag: String) -> String:
	var menu: UIRoot = _online.get_ui_root()
	if menu == null:
		_fail("sin UIRoot")
		return ""
	# Esc opens the game menu (real key event through the input pipeline).
	_press_key(KEY_ESCAPE)
	if not await _wait_until(func() -> bool: return menu.is_game_menu_open(), 5.0):
		_fail("%s: Esc no abrió el menú" % tag)
		return ""
	await _shot("02_%s_menu.png" % tag)
	_step("%s: menú del juego abierto" % tag)

	var zones_button: Button = menu.get_game_menu().get_zones_button()
	var zone_opened: Callable = func() -> bool:
		return _zone_menu() != null and _zone_menu().is_open()
	if not await _activate(zones_button, zone_opened):
		_fail("%s: no abrió la lista de zonas" % tag)
		return ""
	await _shot("03_%s_zone_list.png" % tag)
	var zone_menu: ZoneMenu = _zone_menu()
	# The rows render after the registry answer lands: wait for them.
	var rows_ready: Callable = func() -> bool:
		return zone_menu.get_switch_buttons().size() > 0
	if not await _wait_until(rows_ready, 5.0):
		_fail("%s: la lista de zonas no cargó" % tag)
		return ""
	_step("%s: zonas visibles: %s" % [tag, ", ".join(PackedStringArray(
			zone_menu.get_zone_ids()))])

	# The first row that is not the current zone and not disabled.
	var buttons: Array[Button] = zone_menu.get_switch_buttons()
	var ids: Array = zone_menu.get_zone_ids()
	var index: int = -1
	for i: int in range(buttons.size()):
		if not buttons[i].disabled:
			index = i
			break
	if index < 0:
		_fail("%s: ninguna zona conmutable" % tag)
		return ""
	var target: String = str(ids[index])
	var switched: Callable = func() -> bool:
		return zone_menu.get_status_label().text != "" \
				or not zone_menu.is_open()
	if not await _activate(buttons[index], switched):
		_fail("%s: el botón de cambio no respondió" % tag)
		return ""
	# The stage feedback (saving/connecting/switching) must be visible.
	await _shot("04_%s_switching.png" % tag)
	_step("%s: estado: %s" % [tag, zone_menu.get_status_label().text])

	# Success closes the window; a failure would keep it open with the
	# reason (and possibly the recovery buttons) — both are recorded.
	var window_closed: Callable = func() -> bool:
		return not zone_menu.is_open()
	var closed: bool = await _wait_until(window_closed, 30.0)
	await _shot("05_%s_result.png" % tag)
	if not closed:
		_fail("%s: la conmutación no terminó: %s" % [
				tag, zone_menu.get_status_label().text])
		return ""
	_step("%s: cambio a %s completado" % [tag, target])
	return target


## Proves the session is really playable after the switch: the input ack
## advances while the forward key is held (the server processed our input).
func _prove_controllable(tag: String) -> bool:
	var client: NetClient = _online._client
	if client == null or not is_instance_valid(client):
		_fail("%s: sin cliente de red" % tag)
		return false
	var ack_before: int = int(client._input_ack_tick)
	Input.action_press("move_forward")
	await get_tree().create_timer(1.2).timeout
	Input.action_release("move_forward")
	if int(client._input_ack_tick) <= ack_before:
		_fail("%s: el input ack no avanzó (%d)" % [tag, ack_before])
		return false
	await _shot("06_%s_moved.png" % tag)
	_step("%s: input ack %d → %d" % [tag, ack_before,
			int(client._input_ack_tick)])
	return true


# --- input plumbing -----------------------------------------------------------

## A real key press/release through the input pipeline (Esc = ui_cancel).
## physical_keycode mirrors the shape tests/test_ui_root.gd uses — the
## action match must not depend on layout mapping.
func _press_key(code: Key) -> void:
	var down: InputEventKey = InputEventKey.new()
	down.keycode = code
	down.physical_keycode = code
	down.pressed = true
	Input.parse_input_event(down)
	var up: InputEventKey = InputEventKey.new()
	up.keycode = code
	up.physical_keycode = code
	up.pressed = false
	Input.parse_input_event(up)


## Presses [param control] like a pointer would (motion → press → release at
## its centre) and waits for [param effect]; a keyboard activation
## (focus + Enter, scale-independent) is the fallback, so a coordinate
## mismatch cannot silently fake a failure.
func _activate(control: Control, effect: Callable) -> bool:
	if control == null or not is_instance_valid(control) \
			or not control.is_visible_in_tree():
		return false
	if control is Button and (control as Button).disabled:
		return false
	var center: Vector2 = control.get_global_rect().get_center()
	var motion: InputEventMouseMotion = InputEventMouseMotion.new()
	motion.position = center
	motion.global_position = center
	Input.parse_input_event(motion)
	await get_tree().process_frame
	_send_mouse(MOUSE_BUTTON_LEFT, center, true)
	if await _wait_until(effect, 1.5):
		_send_mouse(MOUSE_BUTTON_LEFT, center, false)
		return true
	_send_mouse(MOUSE_BUTTON_LEFT, center, false)
	if is_instance_valid(control) and control is Button:
		(control as Button).grab_focus()
		_press_key(KEY_ENTER)
		if await _wait_until(effect, 1.5):
			return true
	return effect.call()


func _send_mouse(button: MouseButton, position: Vector2, pressed: bool) -> void:
	var event: InputEventMouseButton = InputEventMouseButton.new()
	event.button_index = button
	event.pressed = pressed
	event.position = position
	event.global_position = position
	Input.parse_input_event(event)


# --- helpers ------------------------------------------------------------------

func _in_world() -> bool:
	var client: NetClient = _online._client
	return client != null and is_instance_valid(client) \
			and client.get_state() == NetClient.State.IN_WORLD


func _zone_menu() -> ZoneMenu:
	return _online._zone_menu as ZoneMenu


func _wait_until(condition: Callable, timeout_s: float) -> bool:
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while not condition.call():
		if Time.get_ticks_msec() / 1000.0 > deadline:
			return false
		await get_tree().process_frame
	return true


func _step(text: String) -> void:
	_steps.append(text)
	print("[Probe] %s" % text)


func _fail(text: String) -> void:
	_errors.append(text)
	print("[Probe] FALLA: %s" % text)
	_write_report(false)


func _shot(name: String) -> void:
	if _config == null or _config.e2e_shots.is_empty():
		return
	await RenderingServer.frame_post_draw
	var image: Image = get_viewport().get_texture().get_image()
	var path: String = _config.e2e_shots.path_join(name)
	DirAccess.make_dir_recursive_absolute(_config.e2e_shots)
	var err: Error = image.save_png(path)
	if err != OK:
		_errors.append("screenshot %s: %s" % [name, error_string(err)])
	else:
		_shots.append(name)


func _write_report(success: bool) -> void:
	if _config == null or _config.e2e_report.is_empty():
		return
	var report: Dictionary = {
		"probe": "manual_menu_switch",
		"ok": success and _errors.is_empty(),
		"errors": _errors,
		"steps": _steps,
		"screenshots": _shots,
		"zone_final": str(_online._zone_id),
	}
	var file: FileAccess = FileAccess.open(_config.e2e_report,
			FileAccess.WRITE)
	if file == null:
		push_error("[Probe] no se pudo escribir %s" % _config.e2e_report)
		return
	file.store_string(JSON.stringify(report, "  "))
	file.close()
	print("[Probe] informe escrito: ok=%s" % str(report["ok"]))
	if not report["ok"]:
		get_tree().quit(1)
	else:
		get_tree().quit(0)
