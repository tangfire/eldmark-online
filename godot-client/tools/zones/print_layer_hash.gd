extends SceneTree
## Prints the gameplay-layer hash of a zone scene.
## godot --headless --path . -s res://tools/zones/print_layer_hash.gd -- --scene=res://....tscn [--lines=out.txt]

func _initialize() -> void:
	var scene_path: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
	var lines_path: String = ""
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--scene="):
			scene_path = arg.trim_prefix("--scene=")
		elif arg.begins_with("--lines="):
			lines_path = arg.trim_prefix("--lines=")
	var scene: PackedScene = load(scene_path) as PackedScene
	if scene == null:
		printerr("Cannot load %s" % scene_path)
		quit(1)
		return
	var node: Node = scene.instantiate()
	root.add_child(node)
	await process_frame
	var lines: PackedStringArray = ZoneLayerHash.describe(node)
	if not lines_path.is_empty():
		var file: FileAccess = FileAccess.open(lines_path, FileAccess.WRITE)
		file.store_string("\n".join(lines))
		file.close()
	print("gameplay_layer_hash=%s nodes=%d" % [ZoneLayerHash.compute(node), lines.size()])
	quit(0)
