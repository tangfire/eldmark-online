class_name ZoneLayoutValidator
extends RefCounted
## Checks of a [ZoneLayout] and of the relief built from it (MUN-14). It is the part of "validator B" of
## docs/world.md 8.6 that needs no navigation mesh: ids, geometry inside the zone, a closed outline,
## road slopes, roads in water, placement of points of interest and reachability on a coarse grid of
## the ground. The navigation-based checks, the budget and the image are MUN-45.

const MAX_WALK_SLOPE_DEG: float = 38.0
const MAX_WATER_DEPTH_M: float = 1.0
const GRID_M: float = 8.0
## Minimum rise (m) of the edge ridge measured outward from the playable rectangle.
const MIN_RIDGE_RISE_M: float = 15.0
const OUTLINE_STEP_M: float = 8.0


## Problems of the layout alone (no relief needed).
static func check_layout(layout: ZoneLayout) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var id_text: String = String(layout.zone_id)
	if id_text.is_empty() or id_text.length() > 32 or not id_text.is_valid_ascii_identifier():
		problems.append("zone_id '%s' must be a non-empty ASCII identifier of at most 32 bytes" % id_text)
	if layout.terrain_size_m <= 0 or layout.terrain_size_m % 256 != 0:
		problems.append("terrain_size_m %d is not a multiple of 256" % layout.terrain_size_m)
	var terrain := Rect2(layout.terrain_origin(), Vector2(layout.terrain_size_m, layout.terrain_size_m))
	if not terrain.encloses(layout.playable_rect):
		problems.append("playable_rect is not inside the terrain")
	else:
		var margin: float = minf(minf(layout.playable_rect.position.x - terrain.position.x,
				layout.playable_rect.position.y - terrain.position.y),
				minf(terrain.end.x - layout.playable_rect.end.x, terrain.end.y - layout.playable_rect.end.y))
		if margin < layout.ridge_width_m * 0.5:
			problems.append("only %.0f m between the playable area and the edge of the terrain, the ridge needs %.0f"
					% [margin, layout.ridge_width_m * 0.5])
	_unique(problems, "poi", layout.pois.map(func(p: LayoutPoi) -> StringName: return p.id))
	_unique(problems, "pass", layout.passes.map(func(p: LayoutPass) -> StringName: return p.id))
	_unique(problems, "road", layout.roads.map(func(p: LayoutRoad) -> StringName: return p.id))
	_unique(problems, "river", layout.rivers.map(func(p: LayoutRiver) -> StringName: return p.id))
	_unique(problems, "place", layout.places.map(func(p: LayoutPlace) -> StringName: return p.id))
	_unique(problems, "scatter rule", layout.scatter_rules.map(func(p: LayoutScatterRule) -> StringName: return p.id))
	_unique(problems, "camera", layout.extra_cameras.map(func(p: LayoutCamera) -> StringName: return p.id))
	var arrival_ids: Array = layout.passes.filter(func(p: LayoutPass) -> bool: return p.arrival_id != &"") \
			.map(func(p: LayoutPass) -> StringName: return p.arrival_id)
	_unique(problems, "arrival", arrival_ids)
	for poi: LayoutPoi in layout.pois:
		if layout.distance_outside_playable(poi.position) > -poi.flatten_radius_m:
			problems.append("poi %s is not inside the playable area" % poi.id)
		if poi.hub != &"" and not layout.hub_order.has(String(poi.hub)):
			problems.append("poi %s belongs to hub %s, which is not in hub_order" % [poi.id, poi.hub])
	for hub: String in layout.hub_order:
		if layout.pois.filter(func(p: LayoutPoi) -> bool: return String(p.hub) == hub).is_empty():
			problems.append("hub %s of hub_order has no point of interest" % hub)
	for zone_pass: LayoutPass in layout.passes:
		if layout.distance_outside_playable(zone_pass.position) > 1.0:
			problems.append("pass %s is outside the playable area" % zone_pass.id)
	if not layout.passes.is_empty() and layout.default_arrival == &"":
		problems.append("default_arrival is empty")
	elif layout.default_arrival != &"" and layout.passes.filter(func(p: LayoutPass) -> bool:
			return p.id == layout.default_arrival or p.arrival_id == layout.default_arrival).is_empty():
		problems.append("default_arrival %s is not a pass or an arrival" % layout.default_arrival)
	for road: LayoutRoad in layout.roads:
		if road.points.size() < 2:
			problems.append("road %s has fewer than two points" % road.id)
	for river: LayoutRiver in layout.rivers:
		if river.points.size() < 2:
			problems.append("river %s has fewer than two points" % river.id)
	for area: LayoutArea in layout.areas:
		if area.polygon.size() < 3:
			problems.append("area %s has fewer than three points" % area.id)
	for place: LayoutPlace in layout.places:
		if place.polygon.size() < 3:
			problems.append("place %s has fewer than three points" % place.id)
	for area: LayoutArea in layout.areas:
		if area.scatter_rule != &"" and layout.get_scatter_rule(area.scatter_rule) == null:
			problems.append("area %s names the scatter rule %s, which does not exist" % [area.id, area.scatter_rule])
	for rule: LayoutScatterRule in layout.scatter_rules:
		if rule.variants.is_empty():
			problems.append("scatter rule %s has no meshes" % rule.id)
		if rule.spacing_m < 1.0:
			problems.append("scatter rule %s has a spacing under 1 m" % rule.id)
		for variant: String in rule.variants:
			if not ResourceLoader.exists(ZoneScatterBuilder.MESH_DIR + variant):
				problems.append("scatter rule %s uses %s, which is not in %s" % [rule.id, variant, ZoneScatterBuilder.MESH_DIR])
	return problems


## Problems of the relief: closed outline, roads, points of interest and reachability.
static func check_field(field: ZoneHeightField) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	problems.append_array(_check_outline(field))
	problems.append_array(_check_roads(field))
	problems.append_array(ZonePoiPlacer.check(field))
	problems.append_array(_check_reach(field))
	return problems


## Cross-check of a layout with the [ZoneDefinition] of the same zone.
static func check_against_definition(layout: ZoneLayout, definition: ZoneDefinition) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var layout_passes: Array[StringName] = []
	for zone_pass: LayoutPass in layout.passes:
		layout_passes.append(zone_pass.id)
	for zone_pass: ZonePass in definition.passes:
		if not layout_passes.has(zone_pass.id):
			problems.append("pass %s of the definition has no place in the layout" % zone_pass.id)
	var layout_arrivals: Array[StringName] = []
	for zone_pass: LayoutPass in layout.passes:
		if zone_pass.arrival_id != &"":
			layout_arrivals.append(zone_pass.arrival_id)
	for arrival: String in definition.arrivals:
		if not layout_arrivals.has(StringName(arrival)):
			problems.append("arrival %s of the definition has no marker in the layout" % arrival)
	return problems


static func _unique(problems: PackedStringArray, what: String, ids: Array) -> void:
	var seen: Dictionary = {}
	for id: Variant in ids:
		if String(id).is_empty():
			problems.append("a %s has no id" % what)
		elif seen.has(id):
			problems.append("duplicated %s id %s" % [what, id])
		seen[id] = true


static func _check_outline(field: ZoneHeightField) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var rect: Rect2 = field.layout.playable_rect
	var reach: float = field.layout.ridge_width_m * 0.9
	var ring: PackedVector2Array = PackedVector2Array([rect.position, Vector2(rect.end.x, rect.position.y), rect.end,
			Vector2(rect.position.x, rect.end.y), rect.position])
	var worst: float = INF
	var worst_at: Vector2 = Vector2.ZERO
	for i: int in 4:
		var a: Vector2 = ring[i]
		var b: Vector2 = ring[i + 1]
		var steps: int = int(a.distance_to(b) / OUTLINE_STEP_M)
		for s: int in steps + 1:
			var p: Vector2 = a.lerp(b, float(s) / float(maxi(steps, 1)))
			var normal: Vector2 = _side_normal(i)
			var rise: float = field.height_at(p.x + normal.x * reach, p.y + normal.y * reach) - field.height_at(p.x, p.y)
			if rise < worst:
				worst = rise
				worst_at = p
	if worst < MIN_RIDGE_RISE_M:
		problems.append("the outline is open near (%.0f, %.0f): the ridge rises only %.1f m (needs %.0f)"
				% [worst_at.x, worst_at.y, worst, MIN_RIDGE_RISE_M])
	return problems


static func _side_normal(side: int) -> Vector2:
	match side:
		0:
			return Vector2(0.0, -1.0)
		1:
			return Vector2(1.0, 0.0)
		2:
			return Vector2(0.0, 1.0)
	return Vector2(-1.0, 0.0)


static func _check_roads(field: ZoneHeightField) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	for road: LayoutRoad in field.layout.roads:
		if road.points.size() < 2:
			continue
		var slope: float = field.max_slope_along(road.points)
		if slope > road.get_max_slope_deg():
			problems.append("road %s climbs %.1f degrees (limit %.0f)" % [road.id, slope, road.get_max_slope_deg()])
		for point: Vector3 in ZoneRoadBuilder.centerline(field, road, 4.0):
			var p := Vector2(point.x, point.z)
			if field.river_edge[field.index_of(p.x, p.y)] < 0.0:
				var crossing_ok: bool = false
				for river: LayoutRiver in field.layout.rivers:
					if field.is_ford(river, p):
						crossing_ok = true
				if not crossing_ok:
					problems.append("road %s goes through deep water near (%.0f, %.0f)" % [road.id, p.x, p.y])
					break
	return problems


## Reachability by land from the default arrival over a coarse grid of the ground.
static func _check_reach(field: ZoneHeightField) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var layout: ZoneLayout = field.layout
	if layout.passes.is_empty():
		return problems
	var start: Vector2 = Vector2.ZERO
	for zone_pass: LayoutPass in layout.passes:
		if zone_pass.id == layout.default_arrival or zone_pass.arrival_id == layout.default_arrival:
			start = zone_pass.position
	var reached: Dictionary = reach_map(field, start)
	for poi: LayoutPoi in layout.pois:
		if not reached.has(_cell(poi.position)):
			problems.append("poi %s cannot be reached on foot from the arrival" % poi.id)
	for zone_pass: LayoutPass in layout.passes:
		if not reached.has(_cell(zone_pass.position)):
			problems.append("pass %s cannot be reached on foot from the arrival" % zone_pass.id)
	return problems


static func _cell(p: Vector2) -> Vector2i:
	return Vector2i(int(floorf(p.x / GRID_M)), int(floorf(p.y / GRID_M)))


static func _walkable(field: ZoneHeightField, cell: Vector2i) -> bool:
	var p := Vector2((float(cell.x) + 0.5) * GRID_M, (float(cell.y) + 0.5) * GRID_M)
	if field.layout.distance_outside_playable(p) > 0.0:
		return false
	if field.slope_at(p.x, p.y) > MAX_WALK_SLOPE_DEG:
		return false
	var idx: int = field.index_of(p.x, p.y)
	if field.river_edge[idx] < 0.0 and field.water_level[idx] - field.heights[idx] > MAX_WATER_DEPTH_M:
		return false
	return true


## Cells (a [Dictionary] used as a set of [Vector2i]) that can be walked to from [param start].
static func reach_map(field: ZoneHeightField, start: Vector2) -> Dictionary:
	var reached: Dictionary = {}
	var queue: Array[Vector2i] = [_cell(start)]
	reached[queue[0]] = true
	var head: int = 0
	while head < queue.size():
		var cell: Vector2i = queue[head]
		head += 1
		for offset: Vector2i in [Vector2i(1, 0), Vector2i(-1, 0), Vector2i(0, 1), Vector2i(0, -1)]:
			var next: Vector2i = cell + offset
			if reached.has(next) or not _walkable(field, next):
				continue
			reached[next] = true
			queue.append(next)
	return reached
