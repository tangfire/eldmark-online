extends RefCounted
## Quality capture bench, desbloqueos step of the interfaz area (PRG-47): the level-up notice with what the level opens, and
## the character window of a level 25 character after an XP grant.
## [br][br]
## Captures ([code]progreso/[/code]): [code]desbloqueo_nivel_03[/code], [code]desbloqueo_nivel_10[/code] (title and list while the
## banner is fully on screen), [code]ventana_personaje_nivel_25[/code] and [code]ventana_personaje_atributos[/code] (UI-74: six
## attribute points spent through the window). Run it once per language ([code]--locale en[/code] and [code]--locale es[/code]).

const CAMP: Vector2 = Vector2(0.0, -134.0)
## Seconds after the level up at which the banner is fully shown (the pop is over and the fade has not started).
const BANNER_AT_S: float = 0.9

var d: Variant


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	await d.ensure_alive()
	await d.tp(CAMP.x, CAMP.y, 180.0, 4.0, NAN, 1.0)
	await d.wait(2.0)
	await _grant_to(3, "progreso/desbloqueo_nivel_03.png", "El aviso de subir al nivel 3: abre el hueco de habilidad 2")
	await _grant_to(10, "progreso/desbloqueo_nivel_10.png",
			"El aviso de subir al nivel 10: especialización, definitiva y lugares nuevos")
	await _grant_to(25, "", "")
	await d.wait(4.5)
	d.hud.toggle_character_window()
	await d.wait(1.2)
	await d.shot("progreso/ventana_personaje_nivel_25.png", "La ventana de personaje de un nivel 25 tras un xp_add",
			"sc_desbloqueos: level_set 24 y xp_add hasta el 25, ventana de personaje abierta")
	# UI-74: six points spent through the window (three in STR, one in DEX and two in CON) and the server's BUILD_STATE.
	var window: CharacterWindow = d.hud.get_character_window()
	for index: int in [0, 0, 0, 1, 4, 4]:
		window.add_attribute_point(index)
	window.get_apply_button().pressed.emit()
	await d.wait(1.0)
	await d.shot("progreso/ventana_personaje_atributos.png", "La ventana de personaje tras gastar 6 puntos de atributo",
			"sc_desbloqueos: BUILD_REQUEST con 3 STR, 1 DEX y 2 CON, y el BUILD_STATE del servidor")
	d.hud.toggle_character_window()
	await d.wait(0.5)


## Puts the character one level below [param level] and grants the XP that finishes it, so the level up is a real one
## (an XP grant on the server, not a level set).
func _grant_to(level: int, rel: String, desc: String) -> void:
	var payload := PackedByteArray([level - 1])
	d.cmd(NetProtocol.DEBUG_LEVEL_SET, payload)
	await d.wait(1.5)
	d.heal()
	var progress: ClientProgress = d.client.get_progress()
	var need: int = progress.get_xp_to_next() - progress.get_xp_in_level() + 5
	var xp := PackedByteArray([0, 0, 0, 0])
	xp.encode_u32(0, need)
	d.cmd(NetProtocol.DEBUG_XP_ADD, xp)
	await d.wait(BANNER_AT_S)
	if not rel.is_empty():
		await d.shot(rel, desc, "sc_desbloqueos: xp_add que cruza al nivel %d" % level)
	d.note("nivel %d: %s" % [progress.get_level(), ", ".join(d.hud.get_progress_hud().get_level_banner().get_unlock_lines())])
