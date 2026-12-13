extends RefCounted
## Quality capture bench, interaction area (UI-27, MUN-16): the "Press E" prompt and what E does at the Vado Gris camp.
##
## The client stands in front of the camp's notice board (prompt, then the window it opens with E), then in front of the supply
## chest (prompt, the channel bar halfway through and the opened chest). Run it once per language
## ([code]python tools/quality/run.py interaccion --locale en[/code] and [code]--locale es[/code]).

var d: Variant

## Where the client stands for each object and where it looks (yaw in degrees: 180 looks along +z, towards the fort).
const BOARD_SPOT: Vector2 = Vector2(-11.6, -133.2)
const CHEST_SPOT: Vector2 = Vector2(10.6, -134.2)
## In front of the quartermaster (she stands at x -5, z -130 facing the camp): 3.9 m away and 25 degrees off the view axis, looking along +z, so the player's own back does not hide her.
const NPC_SPOT: Vector2 = Vector2(-6.7, -133.6)
## The camp as a whole, from behind the three service NPCs (Sigrun at x -8.5, Eira at -5 and Torvald at -1.5, z about -130).
const CAMP_SPOT: Vector2 = Vector2(-5.0, -139.0)
## In front of the merchant (x -1.5, z -131.5), 3.2 m away and a little off axis.
const MERCHANT_SPOT: Vector2 = Vector2(-0.2, -134.4)
const ARMORER_SPOT: Vector2 = Vector2(-9.8, -134.4)


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	await d.wait(2.0)
	await _board()
	await _chest()
	await _npc()
	await _camp()


func _board() -> void:
	await d.tp(BOARD_SPOT.x, BOARD_SPOT.y, 180.0, 4.0, NAN, 1.5)
	await d.wait(0.8)
	await d.shot("interaccion/prompt_tablon.png", "the Press E prompt in front of the camp notice board",
			"online_driver + sc_interaccion: at 2 m from the board, looking at it")
	d.tap(&"interact", 3)
	await d.wait(0.8)
	await d.shot("interaccion/ventana_inscripcion.png", "the window of the notice board after pressing E",
			"online_driver + sc_interaccion: E at the board")
	d.key(KEY_ESCAPE, 3)
	await d.wait(0.5)


func _chest() -> void:
	await d.tp(CHEST_SPOT.x, CHEST_SPOT.y, 180.0, -22.0, NAN, 1.5)
	await d.wait(0.8)
	await d.shot("interaccion/prompt_cofre.png", "the Press E prompt in front of the supply chest",
			"online_driver + sc_interaccion: at 2 m from the chest, looking at it")
	d.tap(&"interact", 3)
	await d.wait(0.7)
	await d.shot("interaccion/canal_cofre.png", "the channel bar while the chest opens",
			"online_driver + sc_interaccion: 0.7 s into the 1.5 s channel")
	await d.wait(1.4)
	await d.shot("interaccion/cofre_abierto.png", "the chest opened and its prompt gone",
			"online_driver + sc_interaccion: after the channel")


# MUN-18 and UI-28: the quartermaster of the camp talks. First meeting, then the ford, then back to the greeting.
func _npc() -> void:
	await d.tp(NPC_SPOT.x, NPC_SPOT.y, 180.0, 3.0, NAN, 1.5)
	await d.wait(1.0)
	await d.shot("interaccion/prompt_intendente.png", "the Talk prompt in front of the camp quartermaster",
			"online_driver + sc_interaccion: at 3.8 m from the quartermaster, looking at her")
	d.tap(&"interact", 3)
	await d.wait(1.0)
	await d.shot("interaccion/dialogo_primer_encuentro.png", "the dialogue window on her first line",
			"online_driver + sc_interaccion: E at the quartermaster")
	d.key(KEY_1, 3)
	await d.wait(0.8)
	await d.shot("interaccion/dialogo_el_vado.png", "the second line of the dialogue after answering option 1",
			"online_driver + sc_interaccion: key 1 at the first line")
	d.key(KEY_ESCAPE, 3)
	await d.wait(0.6)
	d.tap(&"interact", 3)
	await d.wait(1.0)
	await d.shot("interaccion/dialogo_de_vuelta.png", "the greeting when she has already met the player",
			"online_driver + sc_interaccion: second talk, the first-meeting flag is set")
	d.key(KEY_ESCAPE, 3)
	await d.wait(0.5)


# MUN-55 and MUN-19: the three service NPCs of the camp, the civilians who walk around them, and the provisional windows of the
# merchant and the armorer.
func _camp() -> void:
	await d.tp(CAMP_SPOT.x, CAMP_SPOT.y, 180.0, 4.0, NAN, 1.5)
	await d.wait(1.5)
	await d.shot("interaccion/campamento_pnj.png", "the camp with its service NPCs (named) and the civilians walking about",
			"online_driver + sc_interaccion: from behind the three service NPCs")
	await d.wait(6.0)
	await d.shot("interaccion/campamento_pnj_despues.png", "the same view six seconds later: the civilians have moved",
			"online_driver + sc_interaccion: six seconds after the first shot")
	await d.tp(MERCHANT_SPOT.x, MERCHANT_SPOT.y, 180.0, 3.0, NAN, 1.5)
	await d.wait(1.0)
	d.tap(&"interact", 3)
	await d.wait(1.0)
	await d.shot("interaccion/mercader_dialogo.png", "the merchant's dialogue",
			"online_driver + sc_interaccion: E at the merchant")
	d.key(KEY_1, 3)
	await d.wait(1.0)
	await d.shot("interaccion/mercader_ventana_provisional.png", "the provisional window of the shop (until the vendor service exists)",
			"online_driver + sc_interaccion: key 1 at the merchant, the wares")
	d.key(KEY_ESCAPE, 3)
	await d.wait(0.6)
	await d.tp(ARMORER_SPOT.x, ARMORER_SPOT.y, 180.0, 3.0, NAN, 1.5)
	await d.wait(1.0)
	d.tap(&"interact", 3)
	await d.wait(1.0)
	await d.shot("interaccion/armera_dialogo.png", "the armorer's dialogue with the shop and repair options",
			"online_driver + sc_interaccion: E at the armorer")
	d.key(KEY_ESCAPE, 3)
	await d.wait(0.5)
