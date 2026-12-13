extends RefCounted
## Quality capture bench (TEC-50), estados step of the interfaz area (CMB-46).
##
## The six server-side status effects of CMB-46 on the status row of the HUD, put on the character with the debug
## command apply_status (14): the server applies them and sends STATUS, the client draws them. None of the six stacks
## (they keep the strongest or refresh), so each is applied once.
## [br][br]
## Captures ([code]estados/[/code]): [code]hud_estados_nuevos.png[/code] (the HUD with the six) and
## [code]fila_estados.png[/code] (x3 crop of the row; it shows the first letter of each title, not the tooltips,
## which test_l10n_texts covers in English and Spanish).

const NAMES: Array[StringName] = [&"fortified", &"vulnerable", &"weakened", &"wounded", &"lifesteal", &"unstoppable"]
## Times each one is applied (the debug command applies once per call): each one once.
const TIMES: Array[int] = [1, 1, 1, 1, 1, 1]
const LONG_TICKS: int = 1500

var d: Variant


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	await d.ensure_alive()
	await d.tp(0.0, -134.0, 180.0, 4.0, NAN, 1.0)
	await d.wait(1.0)
	for index: int in NAMES.size():
		var status_id: int = CombatCatalog.status_id(NAMES[index])
		for _n: int in TIMES[index]:
			d.cmd(NetProtocol.DEBUG_APPLY_STATUS, _payload(status_id, LONG_TICKS))
			await d.wait(0.45)
	await d.wait(1.0)
	await d.shot("estados/hud_estados_nuevos.png", "HUD with the six CMB-46 effects on the character (one of each)",
			"debug command apply_status once per application")
	var row: Control = d.hud.get_status_row()
	if row != null:
		await d.crop("estados/fila_estados.png", Rect2i(row.get_global_rect().grow(14.0)),
				"x3 crop of the status row", "recorte de la fila de estados", 3.0)
	d.cmd(NetProtocol.DEBUG_APPLY_STATUS, _payload(CombatCatalog.status_id(&"fortified"), 2))
	await d.wait(1.0)


static func _payload(status_id: int, ticks: int) -> PackedByteArray:
	var payload := PackedByteArray()
	payload.resize(NetMessages.DebugCommand.APPLY_STATUS_PAYLOAD_SIZE)
	payload.encode_u8(0, status_id)
	payload.encode_u16(1, ticks)
	return payload
