class_name ZoneReviewCameras
extends RefCounted
## Review cameras of a zone (MUN-14, MUN-60): the views that every increment of a zone is captured
## from, so that captures before and after are comparable (docs/world.md section 10).
##
## Automatic ones: two per point of interest (approach at 1.7 m and three-quarter aerial), one per
## pass, four corner aerials and an overhead, and one every 300 m at player height along the main
## road; the ones written by hand in [member ZoneLayout.extra_cameras] come first. A camera is a
## [code]Marker3D[/code] of the group [code]screenshot_points[/code] with the [code]fov[/code] metadata,
## which [code]tools/render/render_screenshot_points.gd[/code] reads.

const GROUP: StringName = &"screenshot_points"
const EYE_HEIGHT_M: float = 1.7
const ROUTE_STEP_M: float = 300.0


## Cameras as [code]{"name", "from", "target", "fov"}[/code]. The y of [code]from[/code] and
## [code]target[/code] is meters above the ground.
static func collect(layout: ZoneLayout, field: ZoneHeightField = null) -> Array[Dictionary]:
	var cameras: Array[Dictionary] = []
	for camera: LayoutCamera in layout.extra_cameras:
		cameras.append({"name": String(camera.id), "from": camera.position, "target": camera.target, "fov": camera.fov})
	if layout.auto_cameras:
		cameras.append_array(_automatic(layout, field))
	return cameras


static func _automatic(layout: ZoneLayout, field: ZoneHeightField) -> Array[Dictionary]:
	var cameras: Array[Dictionary] = []
	var center: Vector2 = layout.playable_rect.get_center()
	for poi: LayoutPoi in layout.pois:
		var toward: Vector2 = _approach_direction(layout, poi)
		var base: Vector2 = poi.position
		cameras.append(_camera("auto_%s_approach" % poi.id, _flat(base - toward * 16.0, EYE_HEIGHT_M),
				_flat(base, 2.0), 70.0))
		var diagonal: Vector2 = toward.rotated(deg_to_rad(40.0))
		cameras.append(_camera("auto_%s_aerial" % poi.id, _flat(base - diagonal * 34.0, 30.0),
				_flat(base, 1.0), 55.0))
	for zone_pass: LayoutPass in layout.passes:
		var facing: Vector2 = Vector2.from_angle(deg_to_rad(zone_pass.facing_deg))
		cameras.append(_camera("auto_%s_pass" % zone_pass.id, _flat(zone_pass.position - facing * 14.0, EYE_HEIGHT_M),
				_flat(zone_pass.position, 2.5), 65.0))
	var half: Vector2 = layout.playable_rect.size * 0.5
	var corners: Array[String] = ["nw", "ne", "se", "sw"]
	var signs: Array[Vector2] = [Vector2(-1, -1), Vector2(1, -1), Vector2(1, 1), Vector2(-1, 1)]
	for i: int in 4:
		var corner: Vector2 = center + half * signs[i] * 0.96
		cameras.append(_camera("auto_corner_%s" % corners[i], _flat(corner, 150.0), _flat(center, 0.0), 55.0))
	var span: float = maxf(layout.playable_rect.size.x, layout.playable_rect.size.y)
	cameras.append(_camera("auto_overhead", _flat(center, span * 0.75), _flat(center, 0.0), 70.0))
	var main: LayoutRoad = _longest_main_road(layout)
	if main != null and field != null:
		var line: PackedVector3Array = ZoneRoadBuilder.centerline(field, main, 4.0)
		var travelled: float = 0.0
		var next_at: float = 0.0
		var index: int = 0
		for i: int in line.size() - 1:
			if travelled >= next_at:
				var ahead: Vector3 = line[mini(i + 6, line.size() - 1)]
				var here: Vector3 = line[i]
				if Vector2(ahead.x, ahead.z).distance_to(Vector2(here.x, here.z)) > 1.0:
					cameras.append(_camera("auto_route_%02d" % index, Vector3(here.x, EYE_HEIGHT_M, here.z),
							Vector3(ahead.x, EYE_HEIGHT_M, ahead.z), 70.0))
					index += 1
				next_at += ROUTE_STEP_M
			travelled += Vector2(line[i].x, line[i].z).distance_to(Vector2(line[i + 1].x, line[i + 1].z))
	return cameras


static func _camera(camera_name: String, from: Vector3, target: Vector3, fov: float) -> Dictionary:
	return {"name": camera_name, "from": from, "target": target, "fov": fov}


static func _flat(point: Vector2, above_ground: float) -> Vector3:
	return Vector3(point.x, above_ground, point.y)


## Direction (unit) from which someone reaches [param poi]: from the nearest pass, or from the south.
static func _approach_direction(layout: ZoneLayout, poi: LayoutPoi) -> Vector2:
	var best: Vector2 = Vector2.ZERO
	var best_d: float = INF
	for zone_pass: LayoutPass in layout.passes:
		var d: float = zone_pass.position.distance_to(poi.position)
		if d < best_d and d > 1.0:
			best_d = d
			best = (poi.position - zone_pass.position).normalized()
	return best if best != Vector2.ZERO else Vector2(0.0, -1.0)


static func _longest_main_road(layout: ZoneLayout) -> LayoutRoad:
	var best: LayoutRoad = null
	var best_length: float = 0.0
	for road: LayoutRoad in layout.roads:
		if road.kind == LayoutRoad.Kind.MAIN and ZoneRoadBuilder.length_of(road) > best_length:
			best = road
			best_length = ZoneRoadBuilder.length_of(road)
	return best


## Adds a camera marker for each entry of [param cameras] under [param parent] (a node named
## ScreenshotPoints is reused). [param ground_fn] is [code]func(x, z) -> float[/code].
static func add_markers(parent: Node3D, cameras: Array[Dictionary], ground_fn: Callable) -> void:
	var group: Node3D = parent.get_node_or_null(^"ScreenshotPoints") as Node3D
	if group == null:
		group = Node3D.new()
		group.name = "ScreenshotPoints"
		parent.add_child(group)
	for spec: Dictionary in cameras:
		var marker := Marker3D.new()
		marker.name = spec["name"]
		var from: Vector3 = spec["from"]
		var target: Vector3 = spec["target"]
		from.y += float(ground_fn.call(from.x, from.z))
		target.y += float(ground_fn.call(target.x, target.z))
		var direction: Vector3 = target - from
		var up: Vector3 = Vector3.UP if absf(direction.normalized().dot(Vector3.UP)) < 0.99 else Vector3.FORWARD
		marker.transform = Transform3D(Basis.looking_at(direction, up), from)
		marker.set_meta(&"fov", spec["fov"])
		marker.add_to_group(GROUP, true)
		group.add_child(marker)
