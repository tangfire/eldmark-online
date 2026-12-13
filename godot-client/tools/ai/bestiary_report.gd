extends SceneTree
## Bestiary report (docs/npcs.md section 9, MUN-49): the table of health, damage scale, XP and theoretical time to kill
## of every variant of [NpcCatalog] at the ends of its level range, and the reference check that a normal dies in the
## same time at every level. For review in a PR; the numbers come from [NpcStats] and [NpcScalingRules].
## Run: [code]godot --headless --path . -s res://tools/ai/bestiary_report.gd[/code]
## Optional: [code]-- --out=build/bestiary_report.md[/code] also writes the text to a file.

const REFERENCE_LEVELS: Array[int] = [1, 10, 20, 30, 40, 50, 60]


func _init() -> void:
	var out := PackedStringArray()
	var rules: NpcScalingRules = NpcScalingRules.default_rules()
	var errors: PackedStringArray = NpcCatalog.get_errors()
	out.append("# Bestiary report")
	out.append("")
	out.append("Reference DPS %.0f against health %d; TTK = health / (DPS x O(L)) in seconds, for one player at their level."
			% [rules.reference_dps, rules.reference_health])
	out.append("")
	out.append("## Time to kill of a normal by level")
	out.append("")
	out.append("| Level | O(L) | D(L) | Health | TTK (s) | XP |")
	out.append("|---|---|---|---|---|---|")
	var normal := NpcDefinition.new()
	normal.rank = NpcDefinition.Rank.NORMAL
	for level: int in REFERENCE_LEVELS:
		out.append("| %d | %.3f | %.3f | %d | %.1f | %d |" % [level, rules.offense_at(level), rules.defense_at(level),
				NpcStats.max_health(normal, level), NpcStats.ttk_s(normal, level),
				NpcStats.xp_reward(normal, level)])
	out.append("")
	out.append("## Variants")
	out.append("")
	out.append("| id | family | rank | levels | health (min / max level) | damage scale | TTK (s) | XP (min / max) | group |")
	out.append("|---|---|---|---|---|---|---|---|---|")
	for id: StringName in NpcCatalog.ids():
		var definition: NpcDefinition = NpcCatalog.get_definition(id)
		var low: int = definition.level_min
		var high: int = definition.level_max
		var rank_name: String = NpcDefinition.Rank.keys()[definition.rank]
		if definition.scales_with_level:
			out.append("| `%s` | %s | %s | %d-%d | %d / %d | %.2f / %.2f | %.1f | %d / %d | %d-%d |" % [id,
					definition.family, rank_name, low, high, NpcStats.max_health(definition, low),
					NpcStats.max_health(definition, high), NpcStats.output_scale(definition, low),
					NpcStats.output_scale(definition, high), NpcStats.ttk_s(definition, low),
					NpcStats.xp_reward(definition, low), NpcStats.xp_reward(definition, high),
					definition.group_size.x, definition.group_size.y])
		else:
			out.append("| `%s` | %s | %s | literal | %d | 1.00 | %.1f | %d | - |" % [id, definition.family, rank_name,
					definition.max_health, NpcStats.ttk_s(definition, 1), definition.xp_reward])
	out.append("")
	out.append("Catalog errors: %d" % errors.size())
	for message: String in errors:
		out.append("- %s" % message)
	var text: String = "\n".join(out)
	print(text)
	for argument: String in OS.get_cmdline_user_args():
		if argument.begins_with("--out="):
			var path: String = argument.trim_prefix("--out=")
			var file: FileAccess = FileAccess.open(path, FileAccess.WRITE)
			if file != null:
				file.store_string(text + "\n")
	quit(1 if not errors.is_empty() else 0)
