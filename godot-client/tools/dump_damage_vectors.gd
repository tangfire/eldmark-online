extends SceneTree
## M6-4 §D: golden vectors of the original DamageFormula.compute for the Go
## port (testdata/damage_formula_vectors.json).

func _initialize() -> void:
	var out_path := ""
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--out="):
			out_path = arg.substr(6)
	if out_path == "":
		out_path = "res://../go-zone-server/internal/game/testdata/damage_formula_vectors.json"
	# base, charge, cmin, cmax, cscale, crit, blocked, mitigation, stam_per, stam, armor, critmul, scale, penalty, armor_ref, resistance
	var cases := [
		[90, 0, 21, 72, 1.7, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 21, 72, 1.7, false, false, 0.0, 0.0, 0, 393, 1.5, 1.0, 0.0, 393, 0],
		[180, 21, 21, 72, 1.7, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 0],
		[180, 72, 21, 72, 1.7, false, false, 0.0, 0.0, 0, 393, 1.5, 1.0, 0.0, 393, 0],
		[180, 42, 21, 72, 1.7, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, true, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, true, false, 0.0, 0.0, 0, 393, 1.5, 1.0, 0.0, 393, 0],
		[90, 0, 0, 0, 1.0, false, true, 1.0, 1.0, 1000, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, false, true, 0.9, 1.0, 1000, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, false, true, 0.9, 1.0, 40, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, false, true, 1.0, 1.0, 50, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, true, true, 1.0, 1.0, 500, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 500, 1.5, 1.0, 0.0, 393, 0],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 393, 1.5, 1.0, 0.0, 393, 0],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 1000, 1.5, 1.0, 0.0, 393, 0],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 300],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 1000],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 1500],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 0, 1.5, 1.25, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, false, true, 0.9, 1.0, 1000, 0, 1.5, 1.0, 0.15, 0, 0],
		[90, 0, 0, 0, 1.0, false, true, 0.9, 1.0, 1000, 0, 1.5, 1.0, 1.2, 0, 0],
		[60, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 347, 1.5, 1.0, 0.0, 347, 0],
		[60, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 200, 1.5, 1.0, 0.0, 347, 0],
		[300, 22, 21, 30, 1.0, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 0],
		[1, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 1000, 1.5, 1.0, 0.0, 0, 0],
		[1, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 0, 1.5, 1.0, 0.0, 0, 1000],
		[90, 0, 0, 0, 1.0, true, false, 0.0, 0.0, 0, 500, 1.5, 1.0, 0.0, 393, 300],
		[180, 72, 21, 72, 1.7, true, false, 0.0, 0.0, 0, 500, 1.5, 1.0, 0.0, 393, 0],
		[90, 0, 0, 0, 1.0, false, true, 0.0, 1.0, 1000, 0, 1.5, 1.0, 0.0, 0, 0],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, -50, 1.5, 1.0, 0.0, 0, -100],
		[90, 0, 0, 0, 1.0, false, false, 0.0, 0.0, 0, 0, 1.5, 0.0, 0.0, 0, 0],
	]
	var rows: Array = []
	for c in cases:
		var r: DamageFormula.Result = DamageFormula.compute(int(c[0]), int(c[1]), int(c[2]), int(c[3]), float(c[4]),
			bool(c[5]), bool(c[6]), float(c[7]), float(c[8]), int(c[9]), int(c[10]),
			float(c[11]), float(c[12]), float(c[13]), int(c[14]), int(c[15]))
		rows.append({
			"base": c[0], "charge": c[1], "charge_min": c[2], "charge_max": c[3], "charge_scale": c[4],
			"critical": c[5], "blocked": c[6], "block_mitigation": c[7], "block_stamina_per_damage": c[8],
			"defender_stamina": c[9], "armor": c[10], "crit_multiplier": c[11], "damage_scale": c[12],
			"mitigation_penalty": c[13], "armor_ref": c[14], "resistance": c[15],
			"damage": r.damage, "absorbed": r.absorbed, "stamina_cost": r.stamina_cost,
			"result_critical": r.critical, "guard_break": r.guard_break,
		})
	var f := FileAccess.open(out_path, FileAccess.WRITE)
	if f == null:
		push_error("cannot write " + out_path)
		quit(1)
		return
	f.store_string(JSON.stringify({"vectors": rows}, "  "))
	f.close()
	print("wrote ", out_path, " vectors=", rows.size())
	quit(0)
