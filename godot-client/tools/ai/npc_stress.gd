extends SceneTree
## Stress scene of the AI activity LOD (MUN-51, docs/npcs.md section 8.2): 240 NPCs in 60 camps and 20 bots wandering a
## 1.5 km zone, run twice (LOD off and on) and measured per tick with [ServerMetrics]. The target is an NPC cost of
## p50 <= 3 ms and p99 <= 5 ms. The scene is in [code]tests/npc_stress.gd[/code].
## Run: [code]godot --headless --path . -s res://tools/ai/npc_stress.gd[/code]
## Optional: [code]-- --npcs=240 --bots=20 --ticks=1200 --out=build/npc_stress.md[/code]


func _init() -> void:
	var camps: int = 60
	var per_camp: int = 4
	var bots: int = 20
	var ticks: int = 1200
	var out_path: String = ""
	for argument: String in OS.get_cmdline_user_args():
		if argument.begins_with("--npcs="):
			var total: int = int(argument.get_slice("=", 1))
			per_camp = 4
			camps = maxi(ceili(float(total) / float(per_camp)), 1)
		elif argument.begins_with("--bots="):
			bots = int(argument.get_slice("=", 1))
		elif argument.begins_with("--ticks="):
			ticks = int(argument.get_slice("=", 1))
		elif argument.begins_with("--out="):
			out_path = argument.get_slice("=", 1)
	_run.call_deferred(camps, per_camp, bots, ticks, out_path)


func _run(camps: int, per_camp: int, bots: int, ticks: int, out_path: String) -> void:
	var lines := PackedStringArray()
	lines.append("| LOD | NPCs | bots | NPC p50 (ms) | NPC p99 (ms) | NPC max (ms) | tick p50 (ms) | tick p99 (ms) | asleep / near / combat |")
	lines.append("|---|---|---|---|---|---|---|---|---|")
	for lod: bool in [false, true]:
		var scene := NpcStress.new()
		var r: Dictionary = await scene.run(self, camps, per_camp, bots, ticks, lod)
		await scene.stop()
		_print_sections("lod=%s" % lod, r)
		lines.append("| %s | %d | %d | %.2f | %.2f | %.2f | %.2f | %.2f | %d / %d / %d |" % ["on" if lod else "off",
				r["npcs"], r["bots"], r["npc_p50_us"] / 1000.0, r["npc_p99_us"] / 1000.0, r["npc_max_us"] / 1000.0,
				r["tick_p50_us"] / 1000.0, r["tick_p99_us"] / 1000.0, r["asleep"], r["near"], r["combat"]])
	# Cost of the sleepers: the bots stand together in a corner, so almost every camp sleeps; against the same bots alone.
	lines.append("")
	lines.append("| Scene (bots clustered in a corner) | NPCs | NPC p50 (ms) | NPC p99 (ms) | tick p50 (ms) | tick p99 (ms) | asleep / near / combat |")
	lines.append("|---|---|---|---|---|---|---|")
	for with_npcs: bool in [false, true]:
		var scene := NpcStress.new()
		var r: Dictionary = await scene.run(self, camps if with_npcs else 0, per_camp, bots, ticks, true, 300, 7, true)
		await scene.stop()
		_print_sections("cluster npcs=%s" % with_npcs, r)
		lines.append("| %s | %d | %.3f | %.3f | %.2f | %.2f | %d / %d / %d |" % ["with the NPCs" if with_npcs else "no NPCs",
				r["npcs"], r["npc_p50_us"] / 1000.0, r["npc_p99_us"] / 1000.0, r["tick_p50_us"] / 1000.0,
				r["tick_p99_us"] / 1000.0, r["asleep"], r["near"], r["combat"]])
	var text: String = "\n".join(lines)
	print(text)
	if not out_path.is_empty():
		DirAccess.make_dir_recursive_absolute(out_path.get_base_dir())
		var file := FileAccess.open(out_path, FileAccess.WRITE)
		if file != null:
			file.store_string(text + "\n")
	quit(0)


# Prints the p50 / p99 / max (microseconds) of the main sections of a run, to see where the tick goes.
func _print_sections(label: String, r: Dictionary) -> void:
	print("  %s activity %s" % [label, r["activity"]])
	for section: String in ["npc_brains", "npc", "sim", "combat", "snapshot", "history", "net", "flush", "social", "war"]:
		if r["sections"].has(section):
			print("  %s %s p50=%d p99=%d max=%d" % [label, section, r["sections"][section]["p50"],
					r["sections"][section]["p99"], r["sections"][section]["max"]])
