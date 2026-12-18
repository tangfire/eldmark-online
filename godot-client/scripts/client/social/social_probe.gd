class_name SocialProbe
extends MenuProbe
## M6-2A Phase3 manual acceptance: a NORMAL player's path through the
## friends & blocks window, driven with input events only — Esc opens the
## game menu, a pointer click presses "Friends", typing fills the search,
## and the window's own buttons run find → add → cancel, the enemy
## refusal, block → unblock and an incoming accept → remove. Screenshots
## every step; the counterparties (SocialBoris's request, the pre-created
## SocialDave / SocialCyra profiles) are arranged by scripts/m6_social_e2e.sh
## over RPC before this client starts, so the window opens on real server
## state. Client only; no E2E driver runs.
##
## The script also pre-seeds user://nakama_device_id.txt, so this client
## IS the pre-created account A (MenuAna) the script could friend.

var _win: FriendsWindow = null


## The whole probe: world → open → the five legs → close → playable.
func _run() -> void:
	print("[Probe] social probe starting")
	if not await _wait_until(_in_world, 30.0):
		_fail("nunca entró al mundo")
		return
	await _shot("01_world.png")
	_step("en el mundo")

	if not await _open_window():
		return

	# The identity line proves the profile → list refresh completed.
	var identity_loaded: Callable = func() -> bool:
		return _win != null and not _win.get_identity_text().is_empty()
	if not await _wait_until(identity_loaded, 10.0):
		_fail("la ventana no cargó la identidad")
		return
	_step("identidad: %s" % _win.get_identity_text())

	# Leg 1: send a request and cancel it (outgoing bucket round trip).
	if not await _find_and_activate("socialdave", "Dave", _win.get_add_button(),
			func() -> bool: return _section_has("outgoing", "Dave"), "add dave"):
		return
	await _shot("02_outgoing.png")
	if not await _row_action("outgoing", "remove",
			func() -> bool: return not _section_has("outgoing", "Dave"), "cancel"):
		return
	_step("solicitud cancelada")

	# Leg 2: the enemy realm refuses the request through the UI.
	# The server message goes through L10n (es here), so the needle is the
	# SAME msgid the window translates — never a hard-coded language.
	var enemy_msg: String = L10n.t(
			"players on opposing realms cannot become friends", &"friends")
	if not await _find_and_activate("socialcyra", "Cyra", _win.get_add_button(),
			func() -> bool: return _status_has(enemy_msg), "enemy add"):
		return
	await _shot("03_enemy_refused.png")
	_step("rechazo de reino enemigo: %s" % _win.get_status_text())

	# Leg 3: block the same player from the search result, then unblock
	# from the blocked list (account-level, both directions of the UI).
	if not await _find_and_activate("socialdave", "Dave", _win.get_block_button(),
			func() -> bool: return _section_has("blocked", "Dave"), "block dave"):
		return
	await _shot("04_blocked.png")
	_step("bloqueo visible en la lista")
	if not await _row_action("blocked", "unblock",
			func() -> bool: return not _section_has("blocked", "Dave"), "unblock"):
		return
	await _shot("05_unblocked.png")
	_step("desbloqueo completado")

	# Leg 4: accept the request the script injected from SocialBoris.
	if not await _wait_for_incoming():
		return
	await _shot("06_incoming.png")
	if not await _row_action("incoming", "accept",
			func() -> bool: return _section_has("friends", "Boris"), "accept"):
		return
	await _shot("07_friends.png")
	_step("aceptada: %s" % _friends_text())

	# Leg 5: remove the new friend again (cleanup, both lists empty).
	if not await _row_action("friends", "remove",
			func() -> bool: return not _section_has("friends", "Boris"), "remove"):
		return
	await _shot("08_removed.png")
	_step("amistad eliminada")

	# Esc closes the window (newest cancelable), a second Esc closes the
	# game menu that stayed open beneath it — then prove controllable.
	# Retry: a single Escape can land while a click/refresh frame is
	# still unwinding; three presses with stack diagnostics pin down a
	# real stack/policy problem instead of a lost event.
	var closed: Callable = func() -> bool:
		return _win == null or not _win.is_open()
	var escaped: bool = false
	for attempt: int in 3:
		_press_key(KEY_ESCAPE)
		if await _wait_until(closed, 2.0):
			escaped = true
			break
		await get_tree().create_timer(0.3).timeout
	if not escaped:
		var root: UIRoot = _online.get_ui_root()
		_fail("Esc no cerró la ventana de amigos (stack=%s, open=%s, policy=%d)" % [
				_stack_names(root) if root != null else "no-root",
				str(_win.is_open()) if _win != null and is_instance_valid(_win) else "gone",
				root.policy_of(_win) if root != null and _win != null \
						and is_instance_valid(_win) else -1])
		return
	_press_key(KEY_ESCAPE)
	var menu: UIRoot = _online.get_ui_root()
	var menu_closed: Callable = func() -> bool:
		return menu == null or not menu.is_game_menu_open()
	if not await _wait_until(menu_closed, 5.0):
		_fail("Esc no cerró el menú del juego")
		return
	if not await _prove_controllable("tras la ventana"):
		return
	_step("ventana cerrada y control devuelto")
	_write_report(true)


# --- legs -----------------------------------------------------------------------

## Esc → game menu → "Friends" → window open (real input throughout).
func _open_window() -> bool:
	var menu: UIRoot = _online.get_ui_root()
	if menu == null:
		_fail("sin UIRoot")
		return false
	_press_key(KEY_ESCAPE)
	if not await _wait_until(func() -> bool: return menu.is_game_menu_open(), 5.0):
		_fail("Esc no abrió el menú del juego")
		return false
	await _shot("02_menu.png")
	var friends_button: Button = menu.get_game_menu().get_friends_button()
	var opened: Callable = func() -> bool:
		_win = _friends_window()
		return _win != null and _win.is_open()
	if not await _activate(friends_button, opened):
		_fail("no abrió la ventana de amigos")
		return false
	await _shot("03_window.png")
	return true


## Types [param text] into the search box with real key events (the find
## index is case-insensitive, so the probe types lowercase).
func _type_search(text: String) -> bool:
	if _win == null:
		return false
	var input: LineEdit = _win.get_name_input()
	if input == null or not is_instance_valid(input):
		return false
	var center: Vector2 = input.get_global_rect().get_center()
	_send_mouse(MOUSE_BUTTON_LEFT, center, true)
	_send_mouse(MOUSE_BUTTON_LEFT, center, false)
	await get_tree().process_frame
	input.grab_focus()
	input.text = ""
	for i: int in text.length():
		var c: String = text[i]
		var code: Key = _letter_key(c)
		if code == KEY_NONE:
			continue
		var down: InputEventKey = InputEventKey.new()
		down.keycode = code
		down.unicode = c.unicode_at(0)
		down.pressed = true
		Input.parse_input_event(down)
		var up: InputEventKey = InputEventKey.new()
		up.keycode = code
		up.unicode = c.unicode_at(0)
		up.pressed = false
		Input.parse_input_event(up)
		await get_tree().process_frame
	return input.text == text


static func _letter_key(c: String) -> Key:
	var lower: String = c.to_lower()
	if lower.length() != 1 or lower < "a" or lower > "z":
		return KEY_NONE
	return KEY_A + (lower.unicode_at(0) - "a".unicode_at(0))


## Clicks Find, waits for the result row, then clicks [param button] and
## waits for [param effect] — one search + one action, screenshot by the
## caller.
func _find_and_activate(name: String, result_needle: String, button: Button,
		effect: Callable, tag: String) -> bool:
	if not await _type_search(name):
		_fail("%s: no escribió la búsqueda %s" % [tag, name])
		return false
	# The needle must match THIS search: a stale result from the previous
	# leg could otherwise satisfy a generic "non-empty" check.
	var found: Callable = func() -> bool:
		return _win != null and _win.get_result_text().contains(result_needle)
	if not await _activate(_win.get_find_button(), found):
		_fail("%s: Find no mostró resultado" % tag)
		return false
	if button == null or not is_instance_valid(button) or not button.visible:
		_fail("%s: botón de acción no visible" % tag)
		return false
	if not await _activate(button, effect):
		_fail("%s: la acción no surtió efecto (estado: %s)" % [
				tag, _win.get_status_text() if _win != null else "?"])
		return false
	return true


## Finds the row button carrying [param action] (its metadata key — the
## label is localized) inside one section and clicks it; waits for
## [param effect] (the HTTP refresh lands async).
func _row_action(section: String, action: String, effect: Callable,
		tag: String) -> bool:
	if _win == null:
		return false
	var button: Button = _find_row_button(section, action)
	if button == null:
		_fail("%s: sin botón %s en %s" % [tag, action, section])
		return false
	if not await _activate(button, effect):
		_fail("%s: %s en %s sin efecto (estado: %s)" % [
				tag, action, section, _win.get_status_text()])
		return false
	return true


## The injected request may land while the window is already open: the
## Refresh button re-reads the authoritative lists (the HTTP-refresh model
## of §6) until SocialBoris's request shows up.
func _wait_for_incoming() -> bool:
	var deadline: float = Time.get_ticks_msec() / 1000.0 + 30.0
	while not _section_has("incoming", "Boris"):
		if Time.get_ticks_msec() / 1000.0 > deadline:
			_fail("la solicitud de SocialBoris nunca apareció")
			return false
		var refresh: Button = _win.get_refresh_button() if _win != null else null
		if refresh != null and is_instance_valid(refresh):
			# Real click; the effect is the incoming row itself, so a slow
			# answer just keeps the loop polling.
			await _activate(refresh, func() -> bool:
				return _section_has("incoming", "Boris"))
		await get_tree().create_timer(1.5).timeout
	return true


# --- window readers ---------------------------------------------------------------

func _friends_window() -> FriendsWindow:
	return _online._friends_window as FriendsWindow


## Class names of the UIRoot cancel stack (diagnostics).
func _stack_names(menu: UIRoot) -> String:
	var names: PackedStringArray = []
	for window: Node in menu.get_stack():
		if is_instance_valid(window):
			names.append(window.get_class())
	return ",".join(names)


func _section_has(section: String, needle: String) -> bool:
	if _win == null:
		return false
	var boxes: Dictionary = _win.get_section_boxes()
	if not boxes.has(section):
		return false
	return _contains_text(boxes[section], needle)


func _status_has(needle: String) -> bool:
	if _win == null:
		return false
	return _win.get_status_text().contains(needle)


func _friends_text() -> String:
	if _win == null:
		return ""
	return _win.get_identity_text()


static func _contains_text(node: Node, needle: String) -> bool:
	if node is Label and str((node as Label).text).contains(needle):
		return true
	for child: Node in node.get_children():
		if _contains_text(child, needle):
			return true
	return false


func _find_row_button(section: String, action: String) -> Button:
	if _win == null:
		return null
	var boxes: Dictionary = _win.get_section_boxes()
	if not boxes.has(section):
		return null
	return _find_action_in(boxes[section], action)


static func _find_action_in(node: Node, action: String) -> Button:
	if node is Button and str((node as Button).get_meta("social_action", "")) == action:
		return node
	for child: Node in node.get_children():
		var hit: Button = _find_action_in(child, action)
		if hit != null:
			return hit
	return null


## The report is SocialProbe's own (probe name distinguishes it from the
## manual zone-switch probe that shares the helpers).
func _write_report(success: bool) -> void:
	if _config == null or _config.e2e_report.is_empty():
		return
	var report: Dictionary = {
		"probe": "social_menu",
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
