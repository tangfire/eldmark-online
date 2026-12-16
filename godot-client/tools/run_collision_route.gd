extends SceneTree
## Replays fixed movement routes through the REAL Godot physics
## (PlayerCharacter.simulate -> move_and_slide against the vado_gris scene
## collisions) and dumps one sample per tick, for the Go-side parity test
## (go-zone-server/internal/game/collision_route_parity_test.go).
##
## The routes are the audit's fixed coordinates (M6-1B-MOVEMENT-AUDIT.md);
## the dump embeds them, so the Go test replays exactly what ran here.
##
## Usage (from eldmark-online/):
## [codeblock]
## godot --headless --path godot-client -s res://tools/run_collision_route.gd -- \
##     --out=../go-zone-server/internal/game/testdata/godot_collision_routes.json
## [/codeblock]
## Exit code:0 on success,1 on any error.

const _DEFAULT_OUT: String = "res://tests/fixtures/godot_collision_routes_v1.json"
const _WORLD: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
const _CHARACTER: String = "res://scenes/characters/player_character.tscn"
const _DELTA: float =1.0 /60.0

## name -> [start xyz, yaw_u16, ticks] (yaw_u16 is the shared wire unit:
## look_yaw = yaw_u16 /65536 * TAU —0 north,32768 south,49152 east).
const _ROUTES: Dictionary = {
	"north_ramp": {"start": Vector3(7,10.2,-8), "yaw":0, "ticks":144},
	"south_ramp": {"start": Vector3(7,10.2,8), "yaw":32768, "ticks":144},
	"free_path": {"start": Vector3(10,10.2,-2), "yaw":0, "ticks":60},
	"east_wall": {"start": Vector3(16,10.2,5), "yaw":49152, "ticks":90},
	"crate": {"start": Vector3(-15,10.2,-9), "yaw":0, "ticks":60},
}


func _initialize() -> void:
	_run()


func _run() -> void:
	await process_frame
	var out_path: String = _DEFAULT_OUT
	for argument: String in OS.get_cmdline_user_args():
		if argument.begins_with("--out="):
			out_path = argument.trim_prefix("--out=")

	var world: PackedScene = load(_WORLD)
	var character_scene: PackedScene = load(_CHARACTER)
	if world == null or character_scene == null:
		printerr("No se pudo cargar escena/personaje")
		quit(1)
		return

	var routes: Array = []
	for route_name: String in _ROUTES:
		var spec: Dictionary = _ROUTES[route_name]
		var start: Vector3 = spec["start"]
		var yaw_u16: int = spec["yaw"]
		var ticks: int = spec["ticks"]
		var look: float = float(yaw_u16) /65536.0 * TAU

		var zone: Node = world.instantiate()
		root.add_child(zone)
		await physics_frame
		var character: PlayerCharacter = character_scene.instantiate()
		zone.add_child(character)
		character.global_position = start
		character.yaw = look
		await physics_frame

		var samples: Array = []
		for tick in ticks:
			await physics_frame
			var input := PlayerInput.new()
			input.move = Vector2(0,1) # forward
			input.look_yaw = look
			input.buttons =0
			character.simulate(input, _DELTA)
			var normal: Vector3 = character.get_floor_normal()
			samples.append({
				"tick": tick +1,
				"p": [roundf(character.global_position.x *10000) /10000.0,
					roundf(character.global_position.y *10000) /10000.0,
					roundf(character.global_position.z *10000) /10000.0],
				"v": [roundf(character.velocity.x *10000) /10000.0,
					roundf(character.velocity.y *10000) /10000.0,
					roundf(character.velocity.z *10000) /10000.0],
				"grounded": character.grounded,
				"n": [roundf(normal.x *10000) /10000.0,
					roundf(normal.y *10000) /10000.0,
					roundf(normal.z *10000) /10000.0],
			})
		var end: Dictionary = samples[samples.size() -1]
		print("%s: end p=%s grounded=%s" % [route_name, end["p"], end["grounded"]])
		routes.append({
			"name": route_name,
			"start": [start.x, start.y, start.z],
			"yaw_u16": yaw_u16,
			"ticks": ticks,
			"samples": samples,
		})
		character.free()
		zone.free()
		await physics_frame

	var document := {
		"format": "godot-collision-route",
		"version":1,
		"world": _WORLD,
		"delta": _DELTA,
		"routes": routes,
	}
	var file := FileAccess.open(out_path, FileAccess.WRITE)
	if file == null:
		printerr("No se pudo escribir %s (%s)" % [out_path,
				error_string(FileAccess.get_open_error())])
		quit(1)
		return
	file.store_string(JSON.stringify(document, "\t"))
	file.close()
	print("Rutas volcadas a %s (%d rutas)" % [out_path, routes.size()])
	quit(0)
