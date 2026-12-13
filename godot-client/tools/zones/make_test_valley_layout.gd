extends SceneTree
## Writes [code]data/zones/test_valley/layout.tres[/code]: the 1.5 km test valley of the zone kit
## (MUN-14). A valley with a river, a main road that fords it, two trails, forests and rock, six points of
## interest, two passes and a closed ridge. It is the zone the kit is measured on (generation time, MB
## per region, load time) and the one the validator and the capture bench are tested with; nothing in the
## game refers to it. After the first run the .tres is the source and can be edited by hand.
##
## godot --headless --path . -s res://tools/zones/make_test_valley_layout.gd

const OUT: String = "res://data/zones/test_valley/layout.tres"


func _initialize() -> void:
	var layout := ZoneLayout.new()
	layout.zone_id = &"test_valley"
	layout.rng_seed = 20261205
	layout.terrain_size_m = 1536
	layout.playable_rect = Rect2(-640.0, -640.0, 1280.0, 1280.0)
	layout.base_height = 12.0
	layout.ridge_width_m = 90.0
	layout.noise_layers = [_noise(11, 0.0035, 3, 22.0, 0.8), _noise(23, 0.012, 3, 7.0, 0.7), _noise(37, 0.04, 2, 1.2, 0.8)]
	layout.strokes = [
		_stroke(&"north_hill", PackedVector2Array([Vector2(-300, -330), Vector2(-120, -420), Vector2(60, -470)]),
				14.0, 70.0, 140.0, LayoutStroke.Mode.ADD),
		_stroke(&"south_rise", PackedVector2Array([Vector2(120, 380), Vector2(300, 470), Vector2(480, 420)]),
				10.0, 60.0, 120.0, LayoutStroke.Mode.ADD),
	]

	var river := LayoutRiver.new()
	river.id = &"grey_water"
	river.points = PackedVector2Array([Vector2(-640, -420), Vector2(-480, -340), Vector2(-300, -290), Vector2(-120, -190),
			Vector2(60, -120), Vector2(220, -50), Vector2(380, 70), Vector2(520, 200), Vector2(640, 270)])
	river.width_m = 16.0
	river.depth_m = 1.8
	var main_road := _road(&"valley_road", LayoutRoad.Kind.MAIN, PackedVector2Array([Vector2(-620, 420), Vector2(-440, 340),
			Vector2(-250, 230), Vector2(-60, 90), Vector2(110, -30), Vector2(300, 70), Vector2(480, 90), Vector2(620, 60)]))
	var north_trail := _road(&"north_trail", LayoutRoad.Kind.TRAIL, PackedVector2Array([Vector2(-60, 90), Vector2(-120, -120),
			Vector2(-200, -250), Vector2(-260, -420)]))
	var south_trail := _road(&"south_trail", LayoutRoad.Kind.TRAIL, PackedVector2Array([Vector2(300, 70), Vector2(330, 250),
			Vector2(260, 420), Vector2(300, 560)]))
	layout.roads = [main_road, north_trail, south_trail]
	# The roads ford the river where they cross it.
	var road_lines: Array[PackedVector2Array] = [main_road.points, north_trail.points, south_trail.points]
	river.ford_ranges = _ford_ranges(river.points, road_lines)
	layout.rivers = [river]

	layout.areas = [
		_area(&"east_wood", ZoneTerrainBuilder.T_LUSH, 0.9, [Vector2(330, -420), Vector2(560, -380), Vector2(590, -150),
				Vector2(430, -90), Vector2(300, -230)]),
		_area(&"south_wood", ZoneTerrainBuilder.T_LUSH, 0.85, [Vector2(-420, 520), Vector2(-200, 560), Vector2(-120, 470),
				Vector2(-300, 400)]),
		_area(&"stone_field", ZoneTerrainBuilder.T_GRAVEL, 0.8, [Vector2(-560, -120), Vector2(-420, -160), Vector2(-380, 0),
				Vector2(-520, 40)]),
	]
	layout.pois = [
		_poi(&"hamlet", &"village", Vector2(-330, 280), 20.0, &"valley"),
		_poi(&"farm", &"farm", Vector2(-100, 150), 14.0, &"valley"),
		_poi(&"ford_camp", &"camp", Vector2(250, 110), 12.0, &"ford"),
		_poi(&"watchtower", &"tower", Vector2(440, -250), 14.0, &"heights"),
		_poi(&"old_shrine", &"shrine", Vector2(-160, -300), 10.0, &"heights"),
		_poi(&"south_ruin", &"ruins", Vector2(300, 480), 16.0, &"ford"),
	]
	layout.hub_order = PackedStringArray(["valley", "ford", "heights"])
	layout.passes = [
		_pass(&"west_gate", &"west_arrival", Vector2(-615, 415), 25.0),
		_pass(&"east_gate", &"east_arrival", Vector2(610, 62), 190.0),
	]
	layout.default_arrival = &"west_arrival"
	layout.places = [
		_place(&"hamlet_green", "Hamlet Green", Vector2(-330, 280), 55.0),
		_place(&"grey_ford", "The Grey Ford", Vector2(150, -50), 60.0),
	]
	var error: Error = ResourceSaver.save(layout, OUT)
	print("%s: %s" % [OUT, error_string(error)])
	quit(0 if error == OK else 1)


func _noise(noise_seed: int, frequency: float, octaves: int, amplitude: float, weight: float) -> LayoutNoise:
	var layer := LayoutNoise.new()
	layer.noise_seed = noise_seed
	layer.frequency = frequency
	layer.octaves = octaves
	layer.amplitude = amplitude
	layer.playable_weight = weight
	return layer


func _stroke(id: StringName, points: PackedVector2Array, height: float, width: float, falloff: float,
		mode: LayoutStroke.Mode) -> LayoutStroke:
	var stroke := LayoutStroke.new()
	stroke.id = id
	stroke.points = points
	stroke.height = height
	stroke.width_m = width
	stroke.falloff_m = falloff
	stroke.mode = mode
	return stroke


func _road(id: StringName, kind: LayoutRoad.Kind, points: PackedVector2Array) -> LayoutRoad:
	var road := LayoutRoad.new()
	road.id = id
	road.kind = kind
	road.points = points
	return road


func _area(id: StringName, ground: int, density: float, polygon: Array[Vector2]) -> LayoutArea:
	var area := LayoutArea.new()
	area.id = id
	area.ground = ground
	area.density = density
	area.polygon = PackedVector2Array(polygon)
	return area


func _poi(id: StringName, template: StringName, at: Vector2, flat: float, hub: StringName) -> LayoutPoi:
	var poi := LayoutPoi.new()
	poi.id = id
	poi.template = template
	poi.position = at
	poi.flatten_radius_m = flat
	poi.hub = hub
	poi.level = 5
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
	for i: int in 10:
		place.polygon.append(center + Vector2.from_angle(TAU * float(i) / 10.0) * radius)
	return place


## Stretches (from, to) of the river polyline, as distance along it, around each crossing with the road.
func _ford_ranges(river: PackedVector2Array, roads: Array[PackedVector2Array]) -> PackedVector2Array:
	var ranges: PackedVector2Array = PackedVector2Array()
	for road: PackedVector2Array in roads:
		var travelled: float = 0.0
		for i: int in river.size() - 1:
			for j: int in road.size() - 1:
				var hit: Variant = Geometry2D.segment_intersects_segment(river[i], river[i + 1], road[j], road[j + 1])
				if hit != null:
					var along: float = travelled + river[i].distance_to(hit as Vector2)
					ranges.append(Vector2(along - 30.0, along + 30.0))
			travelled += river[i].distance_to(river[i + 1])
	return ranges
