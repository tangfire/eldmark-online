extends RefCounted
## Quality capture bench (ART-17), capture area: a siege of the Vado Gris fort by bots, seen without reading the HUD.
##
## The client stands back from the gate while the siege bots of both realms (GUE-15) hit it, then the fort is reset (the gate is
## repaired), the captain is killed and the capture is watched until the fort changes owner. The client only watches the replicated
## state ([FortressView]) and never touches the gate. What is shown is seen through three fixed cameras (the game camera follows the
## character, which would hide the gate behind it): [code]puerta[/code] (the gate from outside, at an angle), [code]patio[/code] (the
## courtyard, with the ring on the ground and the keep) and [code]torre[/code] (the keep's banners). The HUD is hidden in all of them.
## [br][br]
## Stills (always the same camera for each group):
## [br]- [code]captura/puerta_pct100.png[/code], [code]puerta_pct066.png[/code], [code]puerta_pct033.png[/code], [code]puerta_pct000.png[/code]:
## the gate when its health first falls into each band, plus [code]puerta_golpe_NN.png[/code] a moment after some hits and
## [code]puerta_reparada.png[/code] after the reset;
## [br]- [code]captura/anillo_vacio.png[/code], [code]anillo_llenando_NN.png[/code] and [code]anillo_disputado_NN.png[/code]: the ring empty,
## filling and contested;
## [br]- [code]captura/hud_capturando.png[/code] and [code]hud_capturado.png[/code]: the same moments with the game camera and the interface on (for
## the Spanish and English comparisons);
## [br]- [code]captura/estandarte_bajando_NN_<camera>.png[/code] and [code]estandarte_subiendo_NN_<camera>.png[/code]: the banners after the
## capture starts and after the fort changes owner.
## [br][br]
## With [code]--video[/code] no still is saved: the engine records the video (see [code]run.py captura[/code]) and the script switches between
## the cameras by what is happening: the gate while it holds, then (with no reset: the captain dies after the gate has fallen and the bots
## come in through the broken gate) the courtyard during the whole capture, contested stretch included, and the keep for a few seconds when
## the fort changes owner. Each still also records the frame's draw calls (the cost of the effects in a real online client) in the
## capture's [code]draw_calls[/code] field of meta.json.

## Where the character waits (far enough from the gate not to be shot at) and what the cameras look at.
const WAIT_SPOT: Vector2 = Vector2(-44.0, -10.0)
const YARD_SPOT: Vector2 = Vector2(-16.0, 12.0)
## Inside the capture circle (center (-8.5, 0), radius 5), where the client steps in to contest the capture.
const CONTEST_SPOT: Vector2 = Vector2(-9.5, 2.5)
## Cameras: name -> [position, target, field of view]. Heights are above the ground at the gate (the fort stands on a plateau).
const CAMERAS: Dictionary = {
	"puerta": [Vector3(-27.5, 2.2, 4.6), Vector3(-20.0, 2.3, 0.0), 54.0],
	"patio": [Vector3(-18.5, 6.4, 12.5), Vector3(-8.5, 1.4, 0.0), 60.0],
	"torre": [Vector3(-15.5, 3.2, 6.5), Vector3(-3.2, 10.5, 0.0), 62.0],
}
const GATE_WAIT_S: float = 240.0
const CAPTURE_WAIT_S: float = 150.0
const AFTER_CAPTURE_S: float = 9.0
## Capture speed factor. The video does not reset the fort, so the bots of the two realms that come through the broken gate contest each
## other and a capture at the real speed decays before it completes; at 2 it still takes about 15 s of a readable filling.
const CAPTURE_SPEED: int = 2
const VIDEO_CAPTURE_SPEED: int = 2
## Seconds the video stays on the keep after the fort changes owner before it goes back to the courtyard.
const KEEP_CUT_S: float = 3.2
## Bands of the gate's health for the strip, in the order they happen.
const GATE_STEPS: Array[String] = ["100", "066", "033", "000"]
## Seconds after the capture starts and after the owner changes at which the banners are shot.
const DOWN_SHOTS: Array[float] = [0.4, 0.9, 1.5]
const UP_SHOTS: Array[float] = [0.3, 0.9, 1.6, 2.6]

var d: Variant
var _view: FortressView = null
var _id: int = 0
var _video: bool = false
var _cams: Dictionary = {}
var _rig_camera: Camera3D = null
var _gate_done: Dictionary = {}
var _hits: int = 0
var _last_health: int = -1
var _last_shot_ms: int = 0
var _last_trace_ms: int = 0
var _max_draw_calls: int = 0
var _rings: Dictionary = {"vacio": 0, "llenando": 0, "disputado": 0}


func run(drv: Variant) -> void:
	d = drv
	_video = OS.get_cmdline_user_args().has("--video")
	if not await d.enter_world():
		return
	_view = d.client.get_fortress_view()
	_make_cameras()
	d.cmd(NetProtocol.DEBUG_FORT_RESET)
	await d.wait_healing(2.5)
	_id = _view.get_primary_id()
	if _id == 0:
		d.note("captura: no hay fuerte")
		return
	await d.tp(WAIT_SPOT.x, WAIT_SPOT.y, d.yaw_to(WAIT_SPOT.x, WAIT_SPOT.y, -20.0, 0.0), 4.0, NAN, 1.0)
	d.set_hud_visible(false)
	_use_camera("puerta")
	d.note("captura: a la puerta (%s)" % ("vídeo" if _video else "capturas"))
	await _watch_gate()
	await _courtyard()
	_use_camera("")
	d.release_all()
	d.set_hud_visible(true)
	d.note("captura: draw calls máximos en un fotograma de las capturas fijas: %d" % _max_draw_calls)


# --- Cameras ----------------------------------------------------------------------------------

func _make_cameras() -> void:
	_rig_camera = d.rig.get_camera()
	var base := Vector3(0.0, d.ground_y(-24.0, 0.0), 0.0)
	for camera_name: String in CAMERAS:
		var spec: Array = CAMERAS[camera_name]
		var cam := Camera3D.new()
		cam.name = "Captura_" + camera_name
		cam.fov = float(spec[2])
		cam.near = 0.1
		cam.far = 500.0
		d.root.add_child(cam)
		cam.look_at_from_position(spec[0] + base, spec[1] + base)
		_cams[camera_name] = cam


# Makes the camera [param camera_name] the current one ("" gives the game camera back).
func _use_camera(camera_name: String) -> void:
	var cam: Camera3D = _cams.get(camera_name) as Camera3D
	if cam != null:
		cam.make_current()
	elif is_instance_valid(_rig_camera):
		_rig_camera.make_current()


func _still(camera_name: String, rel: String, desc: String) -> void:
	if _video:
		return
	_use_camera(camera_name)
	await d.frames(4)
	await d.shot(rel, desc, "cámara fija «%s», sin interfaz" % camera_name)
	_record_draw_calls()


# A shot with the game camera and the interface on (what a player sees), for the Spanish and English comparisons.
func _still_hud(rel: String, desc: String) -> void:
	if _video:
		return
	_use_camera("")
	d.set_hud_visible(true)
	await d.frames(5)
	await d.shot(rel, desc, "cámara del juego, con interfaz")
	_record_draw_calls()
	d.set_hud_visible(false)


# Stores the draw calls of the frame just shot in the last record of the driver (ART-17: fewer than 2000 in a real online client).
func _record_draw_calls() -> void:
	if d.records.is_empty():
		return
	var calls: int = int(Performance.get_monitor(Performance.RENDER_TOTAL_DRAW_CALLS_IN_FRAME))
	d.records[d.records.size() - 1]["draw_calls"] = calls
	_max_draw_calls = maxi(_max_draw_calls, calls)


# Steps into the capture circle (the client is of the opposite realm to the bots that capture) until the capture is contested,
# shoots the blinking ring and goes back to the courtyard corner.
func _contest() -> void:
	await d.tp(CONTEST_SPOT.x, CONTEST_SPOT.y, d.yaw_to(CONTEST_SPOT.x, CONTEST_SPOT.y, -8.5, 0.0), 4.0, NAN, 0.3)
	var end: int = Time.get_ticks_msec() + 7000
	while Time.get_ticks_msec() < end and _rings["disputado"] < 2:
		d.heal()
		var state: FortressState = _state()
		if state != null and state.contested and state.phase == FortressState.Phase.CAPTURING:
			await d.wait(0.35)
			_rings["disputado"] += 1
			await _still("patio", "captura/anillo_disputado_%02d.png" % _rings["disputado"], "captura disputada (el anillo parpadea)")
			await d.wait(0.28)
		await d.step()
	await d.tp(YARD_SPOT.x, YARD_SPOT.y, d.yaw_to(YARD_SPOT.x, YARD_SPOT.y, -8.5, 0.0), 4.0, NAN, 0.3)


func _state() -> FortressState:
	return _view.get_displayed_state(_id)


func _health_fraction(state: FortressState) -> float:
	return float(state.gate_health) / float(maxi(state.gate_max, 1))


# Keeps the character alive and where it waits.
func _keep_alive(spot: Vector2) -> void:
	d.heal()
	if d.client.is_dead() or d.client.is_downed():
		await d.ensure_alive()
		await d.tp(spot.x, spot.y, d.yaw_to(spot.x, spot.y, -20.0, 0.0), 4.0, NAN, 0.6)


# --- The gate ---------------------------------------------------------------------------------

# Waits outside and shoots the gate when its health first falls into each band (100, up to 66 %, up to 33 % and fallen).
func _watch_gate() -> void:
	var end: int = Time.get_ticks_msec() + int(GATE_WAIT_S * 1000.0)
	while Time.get_ticks_msec() < end:
		var now: int = Time.get_ticks_msec()
		await _keep_alive(WAIT_SPOT)
		var state: FortressState = _state()
		if state == null:
			await d.step()
			continue
		var fraction: float = _health_fraction(state)
		if now - _last_trace_ms > 2000:
			_last_trace_ms = now
			d.note("captura: puerta %d / %d (%.0f %%)" % [state.gate_health, state.gate_max, fraction * 100.0])
		for key: String in GATE_STEPS:
			if _gate_done.has(key):
				continue
			var reached: bool = false
			match key:
				"100": reached = fraction >= 0.999
				"066": reached = fraction <= 0.66 and fraction > 0.33
				"033": reached = fraction <= 0.33 and state.gate_health > 0
				_: reached = state.gate_health <= 0
			if reached:
				_gate_done[key] = true
				var what: String = "la puerta caída" if key == "000" else "la puerta del fuerte al %s %% de su salud (banda)" % key
				await _still("puerta", "captura/puerta_pct%s.png" % key, what)
				break
		if state.gate_health < _last_health and _hits < 6 and now - _last_shot_ms > 3500 and state.gate_health > 0 \
				and _gate_done.has("100"):
			_hits += 1
			_last_shot_ms = now
			await d.wait(0.1)
			await _still("puerta", "captura/puerta_golpe_%02d.png" % _hits, "la puerta justo después de un golpe de los bots")
		_last_health = state.gate_health
		if state.gate_health <= 0 and _gate_done.has("000"):
			await d.wait(3.0 if not _video else 7.0)
			return
		await d.step()
	d.note("captura: la puerta no cayó en %d s" % int(GATE_WAIT_S))


# --- The capture ------------------------------------------------------------------------------

# The fort is reset (the gate comes back whole), the captain is killed so that the circle is active and the capture is
# watched until the fort changes owner.
func _courtyard() -> void:
	if not _video:
		d.cmd(NetProtocol.DEBUG_FORT_RESET)
		await d.wait_healing(1.6)
		await _still("puerta", "captura/puerta_reparada.png", "la puerta repuesta tras el reinicio del fuerte")
	await d.tp(YARD_SPOT.x, YARD_SPOT.y, d.yaw_to(YARD_SPOT.x, YARD_SPOT.y, -8.5, 0.0), 4.0, NAN, 0.8)
	if _video:
		# No reset in the video: the gate stays broken and the bots walk in through it to take the circle.
		_use_camera("patio")
	d.cmd(NetProtocol.DEBUG_FORT_CAPTURE_SPEED, PackedByteArray([VIDEO_CAPTURE_SPEED if _video else CAPTURE_SPEED]))
	d.cmd(NetProtocol.DEBUG_FORT_KILL_CAPTAIN)
	var start_owner: int = _state().owner if _state() != null else 0
	var end: int = Time.get_ticks_msec() + int(CAPTURE_WAIT_S * 1000.0)
	var capture_at: int = 0
	var changed_at: int = 0
	var down_done: int = 0
	var up_done: int = 0
	var next_fill: float = 0.12
	var contest_done: bool = false
	var hud_ring_done: bool = false
	var hud_captured_done: bool = false
	while Time.get_ticks_msec() < end:
		var now: int = Time.get_ticks_msec()
		await _keep_alive(YARD_SPOT)
		var state: FortressState = _state()
		if state == null:
			await d.step()
			continue
		var progress: float = _view.get_progress_fraction_now(_id)
		var circle_on: bool = state.phase == FortressState.Phase.VULNERABLE or state.phase == FortressState.Phase.CAPTURING
		if circle_on and _rings["vacio"] == 0 and progress < 0.08:
			# The first moments of the active circle: the ring has faded in and is still empty.
			_rings["vacio"] = 1
			await d.wait(0.5)
			await _still("patio", "captura/anillo_vacio.png", "círculo de captura recién activo, todavía vacío")
		if state.phase == FortressState.Phase.CAPTURING and capture_at == 0:
			capture_at = now
		if state.phase == FortressState.Phase.CAPTURING and progress >= next_fill:
			_rings["llenando"] += 1
			next_fill += 0.26
			await _still("patio", "captura/anillo_llenando_%02d.png" % _rings["llenando"], "círculo llenándose (%d %%)" % int(progress * 100.0))
		if state.phase == FortressState.Phase.CAPTURING and progress >= 0.5 and not hud_ring_done:
			hud_ring_done = true
			await _still_hud("captura/hud_capturando.png", "interfaz durante la captura (anillo y panel del fuerte)")
		if state.phase == FortressState.Phase.CAPTURING and progress >= 0.3 and progress < 0.8 and not contest_done and not _video:
			# The client belongs to the other realm than the bots that capture first: it steps into the circle to contest it.
			contest_done = true
			await _contest()
		if state.contested and _rings["disputado"] < 2 and state.phase == FortressState.Phase.CAPTURING:
			_rings["disputado"] += 1
			await _still("patio", "captura/anillo_disputado_%02d.png" % _rings["disputado"], "captura disputada")
		if capture_at > 0 and changed_at == 0:
			var since_start: float = float(Time.get_ticks_msec() - capture_at) / 1000.0
			if down_done < DOWN_SHOTS.size() and since_start >= DOWN_SHOTS[down_done]:
				down_done += 1
				for cam_name: String in ["puerta", "torre"]:
					await _still(cam_name, "captura/estandarte_bajando_%02d_%s.png" % [down_done, cam_name],
							"estandartes %.1f s después de empezar la captura" % since_start)
		if state.owner != start_owner and changed_at == 0:
			changed_at = now
			d.note("captura: el fuerte cambia de dueño (%d -> %d)" % [start_owner, state.owner])
			if _video:
				_use_camera("torre")
		if changed_at > 0:
			var since: float = float(Time.get_ticks_msec() - changed_at) / 1000.0
			if up_done < UP_SHOTS.size() and since >= UP_SHOTS[up_done]:
				up_done += 1
				for cam_name: String in ["puerta", "torre"]:
					await _still(cam_name, "captura/estandarte_subiendo_%02d_%s.png" % [up_done, cam_name],
							"estandartes %.1f s después del cambio de dueño" % since)
			if since >= 1.2 and not hud_captured_done:
				hud_captured_done = true
				await _still_hud("captura/hud_capturado.png", "interfaz justo tras la captura (aviso y panel)")
			if _video and since > KEEP_CUT_S:
				_use_camera("patio")
			if since >= AFTER_CAPTURE_S:
				return
		await d.step()
	d.note("captura: la captura no terminó en %d s" % int(CAPTURE_WAIT_S))
