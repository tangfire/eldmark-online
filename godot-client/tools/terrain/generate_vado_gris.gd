extends "res://tools/zones/build_zone.gd"
## Vado Gris generator: kept as the documented entry point. The zone is built by the zone kit
## (tools/zones/build_zone.gd, profile tools/zones/profiles/vado_gris_profile.gd); the options of
## build_zone.gd after [code]--[/code] work here too.
##
## [codeblock]
## godot --headless --path . -s res://tools/terrain/generate_vado_gris.gd
## [/codeblock]


func _initialize() -> void:
	_run("vado_gris")
