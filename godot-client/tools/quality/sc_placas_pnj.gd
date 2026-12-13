extends RefCounted
## Quality capture bench, UI-73: the nameplates of a camp of standing NPCs of mixed level and rank (the server option
## [code]--demo-camp[/code]) seen from 12 m, with the character at level 10, so that every difficulty color shows: gray, green, white, orange, red and the
## skull. The shots are with the game's interface: [code]placas/campamento.png[/code], and [code]placas/campamento_apuntando.png[/code] with the
## crosshair on the elite, which brings its health bar and frame.

const PLAYER_LEVEL: int = 10
const SPOT: Vector2 = Vector2(-44.0, -20.0)

var d: Variant


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	# A real level 10 (the debug command grants the XP), so the HUD and the plates agree.
	d.cmd(NetProtocol.DEBUG_XP_ADD, NetMessages.DebugCommand.xp_add(LevelCurve.shared().total_to(PLAYER_LEVEL)).payload)
	var waited: float = 0.0
	while d.client.get_progress().get_level() < PLAYER_LEVEL and waited < 10.0:
		await d.wait(0.5)
		waited += 0.5
	await d.tp(SPOT.x, SPOT.y, 0.0, 6.0, NAN, 2.0)
	d.set_hud_visible(true)
	await d.frames(30)
	var names: PackedStringArray = PackedStringArray()
	for remote: Dictionary in d.remotes():
		if int(remote["kind"]) == NetProtocol.EntityKind.NPC:
			names.append(String(remote["name"]))
	d.note("placas: %d PNJ a la vista: %s" % [names.size(), names])
	await d.shot("placas/campamento.png", "Campamento de PNJ de niveles y rangos mezclados con sus placas (jugador de nivel %d)" % PLAYER_LEVEL,
			"cámara del juego, con interfaz")
	await d.crop("placas/campamento_recorte.png", Rect2i(260, 380, 1000, 260), "Recorte ampliado de las placas del campamento", "recorte x2", 2.0)
	# The crosshair on the elite lieutenant: its bar and frame.
	var target: Dictionary = {}
	for remote: Dictionary in d.remotes():
		if int(remote["kind"]) == NetProtocol.EntityKind.NPC and NpcCatalog.get_by_number(remote["view"].get_npc_def_id()).id == &"bandit_lieutenant":
			target = remote
	if not target.is_empty():
		var at: Vector3 = target["pos"]
		await d.tp(SPOT.x, SPOT.y, d.yaw_to(SPOT.x, SPOT.y, at.x, at.z), 1.0, NAN, 1.0)
		await d.frames(20)
		await d.shot("placas/campamento_apuntando.png", "El teniente (élite) bajo la mira: barra de vida y marco dorado", "cámara del juego, con interfaz")
