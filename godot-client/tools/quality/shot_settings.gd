extends SceneTree
## Offline capture of the settings window on one tab (C14 light effects option).
## Usage: godot -s res://tools/quality/shot_settings.gd -- <locale en|es> <tab> <out.png>


func _initialize() -> void:
	var args: PackedStringArray = OS.get_cmdline_user_args()
	var locale: String = args[0] if args.size() > 0 else "en"
	var tab: StringName = StringName(args[1]) if args.size() > 1 else ClientSettings.TAB_GRAPHICS
	var out: String = args[2] if args.size() > 2 else "user://settings.png"
	L10n.set_language(locale)
	var settings: ClientSettings = ClientSettings.load_from("user://shot_settings_unused.cfg")
	ClientSettings.set_current(settings)
	var layer := CanvasLayer.new()
	root.add_child(layer)
	var menu := SettingsMenu.new()
	layer.add_child(menu)
	menu.setup(settings, null)
	menu.open()
	menu.show_tab(tab)
	await create_timer(1.0).timeout
	await process_frame
	root.get_texture().get_image().save_png(out)
	quit()
