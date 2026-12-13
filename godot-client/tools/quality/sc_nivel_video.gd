extends RefCounted
## Quality capture bench, nivel_video step of the interfaz area (UI-71): a short video, with sound, of the player's own level up.
##
## Meant to be launched with [code]--write-movie <file.avi>[/code] (which [code]run.py interfaz --steps nivel_video[/code] does): the engine
## records each frame and mixes the audio itself, so the video carries the [code]level_up[/code] sound and the [code]xp_gain[/code] tick
## even when the window runs with the Dummy audio driver. Script: a couple of seconds standing at the camp, a debug XP grant that
## crosses a level (the title, the golden flash, the sound and the XP bar), and the seconds the title stays and fades.

const CAMP: Vector2 = Vector2(0.0, -134.0)
const LEAD_IN_S: float = 2.0
const AFTER_S: float = 6.0

var d: Variant


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	await d.ensure_alive()
	await d.tp(CAMP.x, CAMP.y, 180.0, 4.0, NAN, 1.0)
	await d.wait(LEAD_IN_S)
	var progress: ClientProgress = d.client.get_progress()
	var need: int = progress.get_xp_to_next() - progress.get_xp_in_level() + 5
	var payload := PackedByteArray([0, 0, 0, 0])
	payload.encode_u32(0, need)
	d.cmd(NetProtocol.DEBUG_XP_ADD, payload)
	var end: int = Time.get_ticks_msec() + int(AFTER_S * 1000.0)
	while Time.get_ticks_msec() < end:
		d.heal()
		await d.wait(0.25)
	d.note("video del nivel: fin del guion")
