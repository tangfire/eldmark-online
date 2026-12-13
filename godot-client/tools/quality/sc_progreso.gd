extends RefCounted
## Quality capture bench (TEC-50), progreso step of the interfaz area (UI-71, UI-72, SOC-09).
##
## Progress made visible and party mates on the compass, minimap and map: the XP bar, the gains of a Hollow kill
## and of a capture, the own level up and an ally's, the personal battle report after a capture and a party mate
## 240 m away. It needs the second client of [code]sc_progreso_ayudante.gd[/code] (run.py launches it): the party
## mate, who also levels up in front of the capture client.
## [br][br]
## Captures ([code]progreso/[/code]): [code]hud_barra_xp[/code], [code]hud_ganancia_hueco[/code],
## [code]hud_ganancia_captura[/code], [code]subida_nivel_propia_NN[/code], [code]subida_nivel_aliado_NN[/code],
## [code]informe_batalla_captura[/code], [code]subida_nivel_captura_NN[/code] (own level up with the capture panel in its tall state), [code]brujula_companeros[/code], [code]minimapa_companero_borde[/code] and
## [code]mapa_m_companeros[/code]. The same file names before and after the feature, so that
## compare_before_after.py pairs them.

const Spar = preload("res://tools/quality/spar.gd")

const HELPER_NAME: String = "Aliado"
## Open spots of the courtyard to start the fight (the same as sc_combate).
const FIGHT_SPOTS: Array = [Vector2(-12.0, -6.0), Vector2(-12.0, 6.0), Vector2(-14.0, 0.0), Vector2(8.0, -14.0),
		Vector2(8.0, 14.0), Vector2(14.0, 0.0)]
## Where the party mate goes to be about 240 m from the camp (outside the minimap and nearly at the zone's edge).
const FAR_SPOT: Vector2 = Vector2(140.0, 60.0)
const CAMP: Vector2 = Vector2(0.0, -134.0)
## Centre of the capture circle of Vado Gris (data/routes/vado_gris.tres, radius 5 m).
const CIRCLE: Vector2 = Vector2(-8.5, 0.0)
const STRIP_FRAMES: int = 8
const STRIP_GAP_S: float = 0.16

var d: Variant
## Last gains seen: [{ms, kind, gained/source or delta/reason}].
var _gains: Array = []
var _war: Array = []
var _order: int = 0
var _spar: Variant


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	_spar = Spar.new(d, 7)
	_spar.look_offset_deg = 0.0
	d.client.progress_updated.connect(func(u: ProgressMessages.ProgressUpdate) -> void:
		_gains.append({"ms": Time.get_ticks_msec(), "kind": "xp", "gained": u.gained, "source": u.source}))
	d.client.wallet_updated.connect(func(u: ProgressMessages.WalletUpdate) -> void:
		_gains.append({"ms": Time.get_ticks_msec(), "kind": "wallet", "delta": u.delta, "reason": u.reason}))
	d.client.war_event.connect(func(e: NetMessages.EntityEvent) -> void:
		_war.append({"ms": Time.get_ticks_msec(), "event": e.war_event}))
	await d.wait(2.0)
	await d.shot("progreso/hud_barra_xp.png", "HUD en reposo en el campamento: el bloque inferior con la barra de XP (si existe)",
			"online_driver + sc_progreso: sin tocar nada tras entrar")
	# The Hollow first: the siege bots of the player's realm have not reached the fort yet, so the garrison is still there.
	await _hollow()
	await _party()
	await _companions()
	await _level_up_own()
	await _level_up_ally()
	await _capture()
	_helper("stop")
	await d.wait(1.0)


# --- Party --------------------------------------------------------------------------------------

func _party() -> void:
	var party: PartyState = d.client.get_party()
	var end: int = Time.get_ticks_msec() + 200000
	var next_invite: int = 0
	while Time.get_ticks_msec() < end and party.get_member_count() < 2:
		d.heal()
		if Time.get_ticks_msec() >= next_invite:
			d.client.send_party_invite(HELPER_NAME)
			next_invite = Time.get_ticks_msec() + 4000
		await d.wait(0.5)
	if party.get_member_count() < 2:
		d.note("el compañero no entró en el grupo")
	else:
		# Next to the camp, so that the party mate is in sight for a moment.
		await _helper_tp(CAMP.x + 4.0, CAMP.y + 6.0)
		await d.wait(1.0)


func _companions() -> void:
	# The party mate 240 m away; the camera looks toward them, then away.
	await _helper_tp(FAR_SPOT.x, FAR_SPOT.y)
	await d.tp(CAMP.x, CAMP.y, 0.0, 4.0, NAN, 1.0)
	var p: Vector3 = d.pos()
	var yaw: float = d.yaw_to(p.x, p.z, FAR_SPOT.x, FAR_SPOT.y)
	d.look(yaw, 4.0)
	await d.wait(2.5)
	await d.shot("progreso/brujula_companeros.png", "party mate 240 m away on the compass (screen)", "ayudante en (140, 60), cámara hacia él")
	await d.crop("progreso/brujula_companeros_recorte.png", Rect2i(d.hud.get_war_hud().get_compass().get_global_rect().grow(8.0)),
			"compass crop with the party mate", "recorte de la brújula", 2.0)
	var minimap: Control = d.hud.get_war_hud().get_minimap()
	d.look(yaw + 150.0, 4.0)
	await d.wait(1.5)
	await d.shot("progreso/minimapa_companero_borde.png", "party mate out of the minimap range (screen)", "cámara de espaldas")
	if minimap != null:
		await d.crop("progreso/minimapa_companero_borde_recorte.png", Rect2i(minimap.get_global_rect().grow(10.0)),
				"minimap crop with the party mate", "recorte del minimapa", 3.0)
	d.look(yaw, 4.0)
	await d.key(KEY_M)
	await d.wait(1.0)
	await d.shot("progreso/mapa_m_companeros.png", "map M with the party mate 240 m away", "tecla M")
	await d.key(KEY_M)
	await d.wait(0.4)
	await _helper_tp(CAMP.x + 5.0, CAMP.y + 7.0)


# --- Gains --------------------------------------------------------------------------------------

func _hollow() -> void:
	# An organic cycle: no fort command, because what a forced cycle causes pays nobody.
	await d.ensure_alive()
	d.release_all()
	await d.wait(1.0)
	# The Hollow farthest from the Captain (who stands in the middle), approached from the side of the wall.
	var target: Dictionary = {}
	var far: float = -1.0
	for r: Dictionary in d.remotes():
		if int(r["kind"]) == NetProtocol.EntityKind.NPC and String(r["name"]) == "Hueco":
			var from_middle: float = Vector2(r["pos"].x, r["pos"].z).length()
			if from_middle > far:
				far = from_middle
				target = r
	var spot: Vector2 = Vector2(14.0, -14.0)
	var face: Vector2 = Vector2.ZERO
	if not target.is_empty():
		var tp_pos: Vector3 = target["pos"]
		# Towards the middle of the courtyard: the other way is the palisade, and the walkway above it.
		var inward: Vector2 = -Vector2(tp_pos.x, tp_pos.z).normalized()
		var side: Vector2 = Vector2(inward.y, -inward.x)
		var base: Vector2 = Vector2(tp_pos.x, tp_pos.z)
		face = base
		spot = d.open_spot([base + inward * 3.0, base + inward * 2.5 + side * 2.0, base + inward * 2.5 - side * 2.0, base + inward * 4.0], 4.0)
	else:
		d.note("no se vio ningún Hueco al empezar")
	await d.tp(spot.x, spot.y, d.yaw_to(spot.x, spot.y, face.x, face.y), 5.0, NAN, 0.5)
	var mark: int = _gains.size()
	var end: int = Time.get_ticks_msec() + 200000
	_spar.set_mode("fight")
	var got: bool = false
	while Time.get_ticks_msec() < end and not got:
		d.heal()
		if d.client.is_dead() or d.client.is_downed():
			await d.ensure_alive()
		var enemy: Dictionary = _nearest_hollow(25.0)
		if not enemy.is_empty():
			_spar.step(enemy["pos"])
		for i: int in range(mark, _gains.size()):
			if _gains[i]["kind"] == "xp" and int(_gains[i]["source"]) == ProgressMessages.XpSource.NPC:
				got = true
		await d.step()
	_spar.stop()
	d.release_all()
	if not got:
		d.note("no se llegó a matar un Hueco (muerto: %s, derribado: %s, huecos a la vista: %d, cerca: %s)" % [
				d.client.is_dead(), d.client.is_downed(), _hollows_in_view(), _nearest_hollow(60.0).get("dist", -1.0)])
		await d.shot("progreso/_fallo_hueco.png", "debug: no Hollow kill", "fallo del paso")
		return
	await d.shot("progreso/hud_ganancia_hueco.png", "the frame where the Hollow kill XP arrives", "captura en el fotograma del PROGRESS_UPDATE de un Hueco")
	await d.wait(1.0)
	await d.shot("progreso/hud_ganancia_hueco_b.png", "a second after the Hollow kill", "un segundo después")


func _level_up_own() -> void:
	await d.ensure_alive()
	await d.tp(CAMP.x, CAMP.y, 180.0, 4.0, NAN, 1.0)
	var progress: ClientProgress = d.client.get_progress()
	var need: int = progress.get_xp_to_next() - progress.get_xp_in_level() + 5
	d.cmd(NetProtocol.DEBUG_XP_ADD, _u32(need))
	await _strip("progreso/subida_nivel_propia", "own level up")


func _level_up_ally() -> void:
	await d.ensure_alive()
	await d.tp(CAMP.x, CAMP.y, 180.0, 4.0, NAN, 1.0)
	# The party mate in front of the camera.
	await _helper_tp(CAMP.x + 4.0, CAMP.y + 8.0)
	d.look(180.0, 4.0)
	await d.wait(1.2)
	_helper("xp 100000")
	await _strip("progreso/subida_nivel_aliado", "ally level up")


func _capture() -> void:
	# The siege bots of the player's realm take the fort for real (no forced command, so it pays); the capture client
	# fights in the courtyard and stays alive inside the circle until the reward arrives.
	await d.ensure_alive()
	d.release_all()
	d.cmd(NetProtocol.DEBUG_FORT_RESET)
	await d.wait_healing(3.0)
	var mark: int = _gains.size()
	var war_mark: int = _war.size()
	await d.tp(CIRCLE.x, CIRCLE.y, -90.0, 6.0, NAN, 0.8)
	var end: int = Time.get_ticks_msec() + 300000
	var paid: bool = false
	var level_shot: bool = false
	var capture_panel: CapturePanel = d.hud.get_war_hud().get_capture_panel()
	_spar.set_mode("fight")
	while Time.get_ticks_msec() < end and not paid:
		d.heal()
		if d.client.is_dead() or d.client.is_downed():
			await d.ensure_alive()
			await d.tp(CIRCLE.x, CIRCLE.y, -90.0, 6.0, NAN, 0.5)
		# The reward goes only to those standing in the circle on the capture tick: the fight must not drag the client out.
		var here: Vector3 = d.pos()
		if Vector2(here.x, here.z).distance_to(CIRCLE) > 3.0:
			_spar.stop()
			await d.tp(CIRCLE.x, CIRCLE.y, -90.0, 6.0, NAN, 0.3)
		var enemy: Dictionary = d.nearest_enemy(4.5)
		if not enemy.is_empty():
			_spar.step(enemy["pos"])
		else:
			_spar.stop()
		# A level up while the capture panel is in its tall state (progress bar, present row and gate): the title must clear it.
		if not level_shot and capture_panel != null and capture_panel.is_progress_shown() and capture_panel.is_presence_shown() 				and Vector2(here.x, here.z).distance_to(CIRCLE) <= 3.0:
			level_shot = true
			_spar.stop()
			var progress: ClientProgress = d.client.get_progress()
			d.cmd(NetProtocol.DEBUG_XP_ADD, _u32(progress.get_xp_to_next() - progress.get_xp_in_level() + 5))
			await _strip("progreso/subida_nivel_captura", "own level up while capturing", 4)
		for i: int in range(mark, _gains.size()):
			if _gains[i]["kind"] == "xp" and int(_gains[i]["source"]) == ProgressMessages.XpSource.CAPTURE 					and int(_gains[i]["gained"]) >= 300:
				paid = true
		await d.step()
	_spar.stop()
	d.release_all()
	if not paid:
		d.note("la captura no llegó a pagarse")
		await d.shot("progreso/_fallo_captura.png", "debug: capture not paid", "fallo del paso")
	else:
		await d.shot("progreso/hud_ganancia_captura.png", "the frame where the capture reward arrives", "captura en el PROGRESS_UPDATE de la captura")
		await d.wait(1.0)
	# The personal report comes about 4 s after the fort changes hands.
	var captured: bool = false
	for i: int in range(war_mark, _war.size()):
		if int(_war[i]["event"]) == WarEvents.FORT_CAPTURED:
			captured = true
	if not captured:
		d.note("no se vio el aviso de fuerte capturado")
	await d.wait_healing(4.5)
	await d.shot("progreso/informe_batalla_captura.png", "personal battle report after the capture", "unos 4 s después del aviso de captura")
	await d.wait_healing(2.0)


func _hollows_in_view() -> int:
	var n: int = 0
	for r: Dictionary in d.remotes():
		if int(r["kind"]) == NetProtocol.EntityKind.NPC and String(r["name"]) == "Hueco":
			n += 1
	return n


# The nearest Hollow (a neutral NPC called "Hueco") within [param max_dist] m, or {}.
func _nearest_hollow(max_dist: float) -> Dictionary:
	for r: Dictionary in d.remotes():
		if float(r["dist"]) > max_dist:
			break
		if int(r["kind"]) == NetProtocol.EntityKind.NPC and String(r["name"]) == "Hueco":
			return r
	return {}


# --- Helpers ------------------------------------------------------------------------------------

func _strip(prefix: String, what: String, frames: int = STRIP_FRAMES) -> void:
	for i: int in frames:
		d.heal()
		await d.wait(STRIP_GAP_S)
		await d.shot("%s_%02d.png" % [prefix, i + 1], "%s, frame %d" % [what, i + 1], "tira tras el comando")


static func _u32(value: int) -> PackedByteArray:
	var payload := PackedByteArray([0, 0, 0, 0])
	payload.encode_u32(0, value)
	return payload


# Sends an order to the party mate (the id is its position in the file).
func _helper(order: String) -> void:
	_order += 1
	var path: String = d.out_dir.path_join("ayudante_ordenes.txt")
	var text: String = FileAccess.get_file_as_string(path) if FileAccess.file_exists(path) else ""
	var file: FileAccess = FileAccess.open(path, FileAccess.WRITE)
	file.store_string(text + "%d %s\n" % [_order, order])
	file.close()


func _helper_tp(x: float, z: float) -> void:
	_helper("tp %f %f" % [x, z])
	var done_path: String = d.out_dir.path_join("ayudante_hecho.txt")
	var end: int = Time.get_ticks_msec() + 25000
	while Time.get_ticks_msec() < end:
		d.heal()
		var text: String = FileAccess.get_file_as_string(done_path) if FileAccess.file_exists(done_path) else "0"
		if int(text) >= _order:
			return
		await d.wait(0.3)
	d.note("el ayudante no confirmó el teletransporte")
