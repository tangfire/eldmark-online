class_name ZoneMarkerBuilder
extends RefCounted
## Gameplay markers of a [ZoneLayout] (MUN-14): arrivals and passes, spawn points, centers of points of
## interest, and the invisible boundary of the playable rectangle. Everything here is the gameplay
## layer: the server loads it and the client too.

const ARRIVALS_GROUP: StringName = &"zone_arrivals"
const PASSES_GROUP: StringName = &"zone_passes"
const POIS_GROUP: StringName = &"zone_pois"
const SPAWN_GROUP: StringName = &"spawn_points"
const SPAWN_SPREAD_M: float = 2.5


## Arrivals, passes, spawn points and the boundary under [param parent]. [param ground_fn] is
## [code]func(x, z) -> float[/code].
static func build_markers(parent: Node3D, layout: ZoneLayout, ground_fn: Callable) -> void:
	var passes := Node3D.new()
	passes.name = "Passes"
	parent.add_child(passes)
	var arrivals := Node3D.new()
	arrivals.name = "Arrivals"
	parent.add_child(arrivals)
	for zone_pass: LayoutPass in layout.passes:
		var marker: Marker3D = _marker(zone_pass.id, zone_pass.position, zone_pass.facing_deg, ground_fn)
		marker.set_meta(&"radius", zone_pass.radius_m)
		marker.add_to_group(PASSES_GROUP, true)
		passes.add_child(marker)
		if zone_pass.arrival_id != &"":
			var arrival: Marker3D = _marker(zone_pass.arrival_id, zone_pass.position, zone_pass.facing_deg, ground_fn)
			arrival.add_to_group(ARRIVALS_GROUP, true)
			arrivals.add_child(arrival)
	var spawns := Node3D.new()
	spawns.name = "SpawnPoints"
	parent.add_child(spawns)
	var spawn_pass: LayoutPass = _default_pass(layout)
	if spawn_pass != null:
		var facing: Vector2 = Vector2.from_angle(deg_to_rad(spawn_pass.facing_deg))
		var side: Vector2 = Vector2(-facing.y, facing.x)
		for i: int in 4:
			var offset: float = (float(i) - 1.5) * SPAWN_SPREAD_M
			var spawn: Marker3D = _marker(StringName("Spawn%d" % (i + 1)),
					spawn_pass.position + facing * 6.0 + side * offset, spawn_pass.facing_deg, ground_fn)
			spawn.add_to_group(SPAWN_GROUP, true)
			spawns.add_child(spawn)
	_add_boundaries(parent, layout)


## Centers of the points of interest under [param parent].
static func build_pois(parent: Node3D, layout: ZoneLayout, ground_fn: Callable) -> void:
	var pois := Node3D.new()
	pois.name = "PointsOfInterest"
	parent.add_child(pois)
	for poi: LayoutPoi in layout.pois:
		var marker: Marker3D = _marker(poi.id, poi.position, poi.rotation_deg, ground_fn)
		marker.set_meta(&"template", poi.template)
		marker.set_meta(&"level", poi.level)
		marker.set_meta(&"hub", poi.hub)
		marker.add_to_group(POIS_GROUP, true)
		pois.add_child(marker)


static func _default_pass(layout: ZoneLayout) -> LayoutPass:
	for zone_pass: LayoutPass in layout.passes:
		if zone_pass.id == layout.default_arrival or zone_pass.arrival_id == layout.default_arrival:
			return zone_pass
	return layout.passes[0] if not layout.passes.is_empty() else null


static func _marker(marker_name: StringName, position: Vector2, facing_deg: float, ground_fn: Callable) -> Marker3D:
	var marker := Marker3D.new()
	marker.name = marker_name
	var y: float = ground_fn.call(position.x, position.y)
	var basis := Basis(Vector3.UP, -deg_to_rad(facing_deg) - PI * 0.5)
	marker.transform = Transform3D(basis, Vector3(position.x, y, position.y))
	return marker


static func _add_boundaries(parent: Node3D, layout: ZoneLayout) -> void:
	var group := Node3D.new()
	group.name = "Limits"
	parent.add_child(group)
	var body := StaticBody3D.new()
	body.name = "InvisibleLimits"
	body.collision_layer = PlayerCharacter.PLAYER_BLOCKER_LAYER
	body.collision_mask = 0
	group.add_child(body)
	var rect: Rect2 = layout.playable_rect
	var center: Vector2 = rect.get_center()
	var half: Vector2 = rect.size * 0.5
	var wall: float = 2.0
	var height: float = 200.0
	_box(body, "West", Vector3(wall, height, rect.size.y + 8.0), Vector3(center.x - half.x - wall * 0.5, 0.0, center.y))
	_box(body, "East", Vector3(wall, height, rect.size.y + 8.0), Vector3(center.x + half.x + wall * 0.5, 0.0, center.y))
	_box(body, "North", Vector3(rect.size.x + 8.0, height, wall), Vector3(center.x, 0.0, center.y - half.y - wall * 0.5))
	_box(body, "South", Vector3(rect.size.x + 8.0, height, wall), Vector3(center.x, 0.0, center.y + half.y + wall * 0.5))


static func _box(body: StaticBody3D, box_name: String, size: Vector3, center: Vector3) -> void:
	var shape := CollisionShape3D.new()
	shape.name = box_name
	var box := BoxShape3D.new()
	box.size = size
	shape.shape = box
	shape.position = center
	body.add_child(shape)
