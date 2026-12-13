extends SceneTree
## One-off exporter: writes [code]data/zones/vado_gris/layout.tres[/code] from the hand-written
## Vado Gris layout (tools/terrain/vado_gris_layout.gd) and the review cameras of the profile.
## After running it the .tres is the source of truth of what it describes (cameras, passes, places,
## points of interest, the plan view); the height function and the scene stay code in the profile.
##
## godot --headless --path . -s res://tools/zones/make_vado_gris_layout.gd

const Layout = preload("res://tools/terrain/vado_gris_layout.gd")
const OUT: String = "res://data/zones/vado_gris/layout.tres"

## [name, from (y above ground), target (y above ground), fov].
const CAMERAS: Array[Array] = [
	["vista_desde_puerta_vardheim", Vector3(-6, 15, -140), Vector3(0, 2, -10), 62.0],
	["vista_desde_puerta_solmarch", Vector3(6, 15, 140), Vector3(0, 2, 10), 62.0],
	["fuerte_de_cerca", Vector3(-40, 17, -36), Vector3(-2, -1, 2), 55.0],
	["puente_norte", Vector3(17, 3.0, -86), Vector3(-1, 1.5, -60), 60.0],
	["vado", Vector3(-104, 5.5, -30), Vector3(-58, 0.5, 2), 60.0],
	["ruinas_aldea", Vector3(-138, 3.2, 9), Vector3(-108, 1.2, -8), 60.0],
	["muralla_vardheim", Vector3(36, 4, -106), Vector3(0, 9, -150), 62.0],
	["campamento_solmarch", Vector3(28, 3.0, 112), Vector3(-2, 2, 136), 62.0],
	["vista_aerea", Vector3(150, 120, 150), Vector3(-10, -6, 0), 55.0],
	["puerta_del_fuerte", Vector3(-34, 3.0, -7), Vector3(-19, 2.2, 0), 60.0],
]


func _initialize() -> void:
	var layout := ZoneLayout.new()
	layout.zone_id = &"vado_gris"
	layout.rng_seed = 20261028
	layout.terrain_size_m = Layout.MAP_SIZE
	layout.playable_rect = Rect2(-Layout.PLAY_HALF, -Layout.PLAY_HALF, Layout.PLAY_HALF * 2.0, Layout.PLAY_HALF * 2.0)
	layout.biome = &"frontier"
	layout.auto_cameras = false
	layout.default_arrival = &"vardheim_camp"

	var river := LayoutRiver.new()
	river.id = &"vado_river"
	river.points = Layout.river_polyline(8.0)
	river.width_m = Layout.WATER_HALF_WIDTH * 2.0
	river.depth_m = Layout.RIVER_DEPTH
	river.ford_depth_m = Layout.FORD_DEPTH
	layout.rivers = [river]

	var road_index: int = 0
	var names: Array[String] = ["north_road", "ford_branch", "village_street"]
	for polyline: PackedVector2Array in Layout.road_polylines():
		var road := LayoutRoad.new()
		road.id = StringName(names[road_index])
		road.points = polyline
		road.kind = LayoutRoad.Kind.MAIN if road_index == 0 else LayoutRoad.Kind.TRAIL
		layout.roads.append(road)
		road_index += 1
		if road_index < 3:
			var mirrored := LayoutRoad.new()
			mirrored.id = StringName(names[road_index - 1] + "_south")
			mirrored.kind = road.kind
			for point: Vector2 in polyline:
				mirrored.points.append(Vector2(point.x, -point.y))
			layout.roads.append(mirrored)

	layout.pois = [
		_poi(&"vado_fort", &"fortress", Layout.FORT_CENTER, 90.0, 24.0),
		_poi(&"camp_vardheim", &"camp", Layout.CAMP_CENTER_NORTH, 0.0, 22.0),
		_poi(&"camp_solmarch", &"camp", Vector2(Layout.CAMP_CENTER_NORTH.x, -Layout.CAMP_CENTER_NORTH.y), 180.0, 22.0),
		_poi(&"old_village", &"ruins", Layout.VILLAGE_CENTER, 0.0, 20.0),
		_poi(&"chapel", &"ruins", Layout.CHAPEL_CENTER, 0.0, 12.0),
	]
	layout.passes = [
		_pass(&"vado_pass_vardheim", &"vardheim_camp", Vector2(0.0, -Layout.WALL_Z + 4.0), 90.0),
		_pass(&"vado_pass_solmarch", &"", Vector2(0.0, Layout.WALL_Z - 4.0), -90.0),
	]
	layout.places = [
		_place(&"vardheim_camp", "Vardheim Camp", Layout.CAMP_CENTER_NORTH, Layout.CAMP_RADIUS),
		_place(&"solmarch_camp", "Solmarch Camp", Vector2(Layout.CAMP_CENTER_NORTH.x, -Layout.CAMP_CENTER_NORTH.y), Layout.CAMP_RADIUS),
		_place(&"old_village", "Old Eld Village", Layout.VILLAGE_CENTER, 22.0),
	]
	for spec: Array in CAMERAS:
		var camera := LayoutCamera.new()
		camera.id = StringName(spec[0])
		camera.position = spec[1]
		camera.target = spec[2]
		camera.fov = spec[3]
		layout.extra_cameras.append(camera)
	var error: Error = ResourceSaver.save(layout, OUT)
	print("%s: %s" % [OUT, error_string(error)])
	quit(0 if error == OK else 1)


func _poi(id: StringName, template: StringName, at: Vector2, rotation: float, flat: float) -> LayoutPoi:
	var poi := LayoutPoi.new()
	poi.id = id
	poi.template = template
	poi.position = at
	poi.rotation_deg = rotation
	poi.flatten_radius_m = flat
	return poi


func _pass(id: StringName, arrival: StringName, at: Vector2, facing: float) -> LayoutPass:
	var zone_pass := LayoutPass.new()
	zone_pass.id = id
	zone_pass.arrival_id = arrival
	zone_pass.position = at
	zone_pass.facing_deg = facing
	return zone_pass


func _place(id: StringName, msgid: String, center: Vector2, radius: float) -> LayoutPlace:
	var place := LayoutPlace.new()
	place.id = id
	place.name_msgid = msgid
	for i: int in 12:
		place.polygon.append(center + Vector2.from_angle(TAU * float(i) / 12.0) * radius)
	return place
