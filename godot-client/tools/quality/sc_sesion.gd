extends RefCounted
## Quality capture bench, session flow (UI-03, UI-06, UI-47, GUE-41, MUN-41): scenario of online_driver.gd.
##
## Loading phases, the game menu, a movement strip that opens a window with W held, leaving in combat, the
## "stuck" channel and a killed server. The captures are named after ids, not after titles, so the Spanish and
## English runs line up. Pass [code]--kill-pid=N[/code] (the server process) to capture only the killed-server
## screen. Pass [code]--kill-loading-pid=N[/code] to kill the server while the zone is loading and capture what is left.
## The steps that need a feature check for it, so the same file captures the "before" of a tree that
## does not have it yet.

var d: Variant
var _kill_pid: int = 0
var _kill_loading_pid: int = 0
var _phases_seen: Array[String] = []


func run(drv: Variant) -> void:
	d = drv
	for a: String in OS.get_cmdline_user_args():
		if a.begins_with("--kill-pid="):
			_kill_pid = int(a.trim_prefix("--kill-pid="))
		elif a.begins_with("--kill-loading-pid="):
			_kill_loading_pid = int(a.trim_prefix("--kill-loading-pid="))
	await _loading()
	if _kill_loading_pid > 0:
		await _server_down_while_loading()
		return
	if not await d.enter_world():
		return
	await d.wait(2.5)
	if _kill_pid > 0:
		await _server_down()
		return
	await d.shot("sesion/hud_reposo.png", "HUD at rest in the Vado Gris camp", "before touching anything")
	await _menu()
	await _movement_strip()
	if _has_ui_root():
		await _unstuck()
		await _leave_in_combat()


func _has_ui_root() -> bool:
	return d.main.has_method("get_ui_root")


# The phase of the loading screen as text, for the old overlay and the new screen alike.
func _phase_key() -> String:
	if d.main.has_method("get_loading_screen"):
		var screen: Variant = d.main.get_loading_screen()
		return String(screen.get_phase_name()) if screen != null else ""
	var layer: Node = d.main.get_node_or_null(^"Overlay")
	var label: Label = layer.get_node_or_null(^"Centro/VBoxContainer/Mensaje") as Label if layer != null else null
	if label == null:
		for node: Node in layer.find_children("Mensaje", "Label", true, false) if layer != null else []:
			label = node as Label
	var text: String = label.text if label != null and layer.visible else ""
	return text.get_slice(" ", 0).trim_suffix("…")


func _loading() -> void:
	var n: int = 0
	var end: int = Time.get_ticks_msec() + 60000
	while Time.get_ticks_msec() < end and n < 3:
		await d.frames(1)
		var client: Variant = d.main.get_client()
		if client != null and client.get_state() == NetClient.State.IN_WORLD and d.main.get_hud() != null:
			break
		var key: String = _phase_key()
		if key.is_empty() or _phases_seen.has(key):
			continue
		_phases_seen.append(key)
		n += 1
		if _kill_loading_pid > 0 and key == "loading":
			return
		# The loading phase waits a few frames so that its progress has moved; the others are over in a few frames, so they
		# are photographed in the very frame in which they start.
		if key == "loading":
			await d.frames(6)
		await d.shot("sesion/carga_%02d.png" % n, "loading screen, phase %d (%s)" % [n, key], "captured when the phase changes")
		var at_shot: String = _phase_key()
		d.note("carga_%02d: fase %s al pedir la captura, %s al hacerla" % [n, key, at_shot])


func _menu() -> void:
	await d.key(KEY_ESCAPE)
	await d.wait(0.6)
	await d.shot("sesion/menu_juego.png", "what Esc does in the world (game menu after UI-06)", "Esc key")
	await d.key(KEY_ESCAPE)
	await d.wait(0.4)
	if _has_ui_root():
		var ui: Variant = d.main.get_ui_root()
		ui.open_game_menu()
		await d.wait(0.5)
		await d.shot("sesion/menu_juego_ping.png", "game menu with the ping indicator", "UIRoot.open_game_menu()")
		ui.close_game_menu()
		await d.wait(0.3)


# W held, F10 opened: three frames to show whether the character keeps walking (UI-47).
func _movement_strip() -> void:
	var tag: String = "sesion/f10_con_w"
	d.hold(&"move_forward")
	await d.wait(1.2)
	var start: Vector3 = d.pos()
	await d.key(KEY_F10, 3)
	var positions: Array[Vector3] = []
	for i: int in 3:
		await d.wait(0.45)
		positions.append(d.pos())
		await d.shot("%s_%d.png" % [tag, i + 1], "frame %d of the strip: F10 open with W held" % (i + 1), "hold move_forward, then F10")
	d.note("strip F10 con W: avance tras abrir %.2f m (de %.2f a %.2f)" % [
			Vector2(positions[2].x - positions[0].x, positions[2].z - positions[0].z).length(), start.z, positions[2].z])
	d.release(&"move_forward")
	await d.key(KEY_F10, 3)
	await d.wait(0.5)


func _unstuck() -> void:
	var ui: Variant = d.main.get_ui_root()
	ui.open_game_menu()
	await d.wait(0.4)
	d.client.send_unstuck()
	await d.wait(0.8)
	ui.close_game_menu()
	await d.wait(3.0)
	await d.shot("sesion/atascado_canalizando.png", "the stuck channel bar running (10 s)", "UIRoot menu, Stuck")
	await d.wait(2.0)
	ui.open_game_menu()
	await d.wait(0.5)
	await d.shot("sesion/atascado_menu.png", "game menu while stuck is channelling", "menu during the channel")
	ui.close_game_menu()
	await d.wait(8.0)
	ui.open_game_menu()
	await d.wait(0.5)
	await d.shot("sesion/atascado_enfriamiento.png", "game menu with the stuck cooldown visible", "after the teleport")
	ui.close_game_menu()


func _leave_in_combat() -> void:
	# Hit by an NPC: the debug command that damages the player is not enough to start the in-combat state, so the
	# player is taken to the courtyard where the Hollow attack.
	await d.tp(-12.0, -6.0, -60.0, 4.0, NAN, 1.0)
	var end: int = Time.get_ticks_msec() + 20000
	while Time.get_ticks_msec() < end and not d.client.is_in_combat():
		var enemy: Dictionary = d.nearest_enemy(40.0)
		if not enemy.is_empty():
			var p: Vector3 = d.pos()
			var q: Vector3 = enemy["pos"]
			d.look(d.yaw_to(p.x, p.z, q.x, q.z), 2.0)
			if Vector2(q.x - p.x, q.z - p.z).length() > 2.3:
				d.hold(&"move_forward")
			else:
				d.release(&"move_forward")
				d.tap(&"primary_attack", 3)
		d.heal()
		await d.frames(2)
	d.release_all()
	var ui: Variant = d.main.get_ui_root()
	ui.open_game_menu()
	await d.wait(0.5)
	d.note("en combate: %s" % d.client.is_in_combat())
	ui.request_disconnect()
	await d.wait(2.0)
	await d.shot("sesion/desconectar_en_combate_cuenta_atras.png", "leaving while in combat: the 15 s countdown", "menu, Disconnect")


# The server goes away after the WELCOME, while the zone is still loading: the notice must be the only thing on screen.
func _server_down_while_loading() -> void:
	OS.kill(_kill_loading_pid)
	var t0: int = Time.get_ticks_msec()
	while Time.get_ticks_msec() - t0 < 9000:
		await d.step()
		var notice: Variant = d.main.get_connection_notice() if d.main.has_method("get_connection_notice") else null
		if notice != null and notice.is_showing() and Time.get_ticks_msec() - t0 > 1500:
			break
	await d.wait(1.0)
	var screen: Variant = d.main.get_loading_screen()
	d.note("carga con servidor caido: aviso=%s pantalla de carga=%s tras %.1f s" % [
			d.main.get_connection_notice().is_showing(), screen.is_showing(), float(Time.get_ticks_msec() - t0) / 1000.0])
	await d.shot("sesion/carga_servidor_caido.png", "server killed while the zone loads: only the notice is left", "OS.kill of the server")


func _server_down() -> void:
	if not is_instance_valid(d.main) or d.main.get_client() == null or d.main.get_client().get_state() != NetClient.State.IN_WORLD:
		return
	OS.kill(_kill_pid)
	var t0: int = Time.get_ticks_msec()
	var marks: Array[float] = [1.0, 3.0, 5.5, 9.0]
	var shown: int = 0
	for mark: float in marks:
		while float(Time.get_ticks_msec() - t0) / 1000.0 < mark:
			await d.step()
		shown += 1
		await d.shot("sesion/desconexion_servidor_caido_%02d.png" % shown,
				"server process killed, %.0f s later" % mark, "OS.kill of the server")
	d.note("servidor caido: pantalla tras %.1f s" % (float(Time.get_ticks_msec() - t0) / 1000.0))
