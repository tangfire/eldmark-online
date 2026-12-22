extends SceneTree
## M6-4 §C: deterministic per-tick Go vs Godot action-machine parity trace.
## Runs the real Godot ActionMachine on a fixed wire-quantized input script
## (dodge, light combo, charged heavy, block, abilities, swap, substituted
## ticks, bow draw) and dumps the inputs and the resulting state/output every
## tick to JSON. Go's TestPlayerCombatTraceParity replays the same inputs
## through CombatState.Step and compares tick by tick.

const TICKS: int = 760

func _build_inputs() -> Array:
	var rows: Array = []
	for t in range(1, TICKS + 1):
		rows.append([0, 0, 0, 0]) # buttons, mx, my, yaw_q
	var put := func(t: int, buttons: int, mx: int = 0, my: int = 0, yaw_q: int = 0) -> void:
		rows[t - 1] = [buttons, mx, my, yaw_q]
	put.call(31, PlayerInput.DODGE, 127, 0, 0)
	put.call(61, PlayerInput.PRIMARY)
	put.call(81, PlayerInput.PRIMARY)
	for t in range(133, 171):
		put.call(t, PlayerInput.PRIMARY)
	for t in range(240, 271):
		put.call(t, PlayerInput.BLOCK)
	put.call(280, PlayerInput.ABILITY_1)
	put.call(330, PlayerInput.ABILITY_1)
	put.call(340, PlayerInput.SWAP_WEAPON)
	put.call(370, PlayerInput.ABILITY_1)
	put.call(420, PlayerInput.DODGE, -127, 0, 0)
	put.call(450, PlayerInput.PRIMARY)
	put.call(490, PlayerInput.ABILITY_3)
	for t in range(530, 601):
		put.call(t, PlayerInput.PRIMARY)
	put.call(620, PlayerInput.DODGE, 127, 0, 0)
	put.call(639, PlayerInput.PRIMARY)
	put.call(690, PlayerInput.ABILITY_2)
	return rows

func _initialize() -> void:
	var out_path := ""
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--out="):
			out_path = arg.substr(6)
	if out_path == "":
		out_path = "res://../go-zone-server/internal/game/testdata/player_combat_trace_v1.json"
	var rows: Array = _build_inputs()
	var c: CombatState = CombatState.initial(CombatCatalog.rules(),
		CombatCatalog.weapon_id(&"sword_shield"), CombatCatalog.weapon_id(&"bow"), 0)
	var trace: Array = []
	for i in rows.size():
		var t: int = i + 1
		var row: Array = rows[i]
		var sub: bool = (t >= 560 and t <= 575)
		var input := PlayerInput.new()
		input.tick = t
		input.buttons = int(row[0]) | (PlayerInput.SUBSTITUTED if sub else 0)
		input.move = Vector2(float(row[1]) / 127.0, float(row[2]) / 127.0)
		input.look_yaw = float(row[3]) / 65536.0 * TAU
		var out: ActionMachine.Output = ActionMachine.step(c, input, true)
		trace.append({
			"tick": t, "buttons": int(row[0]) | (PlayerInput.SUBSTITUTED if sub else 0),
			"mx": int(row[1]), "my": int(row[2]), "yaw_q": int(row[3]), "sub": sub,
			"action": c.action, "action_tick": c.action_tick, "action_id": c.action_id,
			"stamina": c.stamina, "combo_step": c.combo_step, "buffered": c.buffered,
			"primary_held": c.primary_held, "action_dir": c.action_dir,
			"cc_until_tick": c.cc_until_tick,
			"knockback": [c.knockback.x, c.knockback.y],
			"ability_ready": Array(c.ability_ready),
			"action_byte": ActionMachine.action_byte(c, t),
			"scaled": out.scaled_movement, "move_scale": out.move_scale,
			"lunge": out.lunge_speed, "turn_rate": out.turn_rate,
			"snap": out.snap_yaw, "forced": out.forced_velocity,
			"vx": out.velocity.x, "vz": out.velocity.z,
			"allow_jump": out.allow_jump, "allow_sprint": out.allow_sprint,
		})
	var f := FileAccess.open(out_path, FileAccess.WRITE)
	if f == null:
		push_error("cannot write " + out_path)
		quit(1)
		return
	f.store_string(JSON.stringify({"ticks": TICKS, "rows": trace}, "  "))
	f.close()
	print("wrote ", out_path, " rows=", trace.size())
	quit(0)
