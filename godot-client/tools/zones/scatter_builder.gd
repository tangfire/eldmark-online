class_name ZoneScatterBuilder
extends RefCounted
## Seeded scattering of trees and rocks by cells (MUN-45, docs/world.md 12.3). For every [LayoutArea] that names a
## [LayoutScatterRule] it walks a jittered grid of candidates with a random generator seeded from the zone seed, the
## area and the rule, and keeps the ones that respect the rule: inside the area and the playable rectangle, not too
## steep, away from roads, water, points of interest and passes, and not on top of another instance. The result is a
## [ZoneScatterData]; the same seed gives the same data.

const MESH_DIR: String = "res://assets/models/environment/nature/"
## Margin (m) kept free inside the playable rectangle, so that no trunk touches the invisible limit.
const EDGE_MARGIN_M: float = 6.0
## Share of the spacing that two instances must keep between them.
const MIN_SEPARATION: float = 0.55
const HASH_CELL_M: float = 8.0


## Scatters [param field]'s layout. [param stats] receives, per rule id, the number of instances placed.
static func build(field: ZoneHeightField, stats: Dictionary = {}) -> ZoneScatterData:
	var layout: ZoneLayout = field.layout
	var data := ZoneScatterData.new()
	var placed: Dictionary = {}
	for area_index: int in layout.areas.size():
		var area: LayoutArea = layout.areas[area_index]
		var rule: LayoutScatterRule = layout.get_scatter_rule(area.scatter_rule)
		if rule == null or rule.variants.is_empty():
			continue
		var count: int = _scatter_area(field, area_index, area, rule, data, placed)
		stats[String(rule.id)] = int(stats.get(String(rule.id), 0)) + count
	data.seal()
	return data


static func _scatter_area(field: ZoneHeightField, area_index: int, area: LayoutArea, rule: LayoutScatterRule,
		data: ZoneScatterData, placed: Dictionary) -> int:
	var layout: ZoneLayout = field.layout
	var rng := RandomNumberGenerator.new()
	rng.seed = ("%d/%s/%s" % [layout.rng_seed, area.id, rule.id]).hash()
	var variant_ids: Array[int] = []
	for variant: String in rule.variants:
		variant_ids.append(data.variant_index(MESH_DIR + variant, rule.visible_range_m))
	var low: Vector2 = area.polygon[0]
	var high: Vector2 = area.polygon[0]
	for point: Vector2 in area.polygon:
		low = Vector2(minf(low.x, point.x), minf(low.y, point.y))
		high = Vector2(maxf(high.x, point.x), maxf(high.y, point.y))
	var separation: float = rule.spacing_m * MIN_SEPARATION
	var count: int = 0
	var gz: float = floorf(low.y / rule.spacing_m) * rule.spacing_m
	while gz < high.y:
		var gx: float = floorf(low.x / rule.spacing_m) * rule.spacing_m
		while gx < high.x:
			# The random numbers are drawn for every candidate, kept or not, so a change in one place
			# does not shift the rest of the area.
			var x: float = gx + rng.randf() * rule.spacing_m
			var z: float = gz + rng.randf() * rule.spacing_m
			var keep: float = rng.randf()
			var yaw: float = rng.randf() * TAU
			var scale: float = rng.randf_range(rule.scale_min, rule.scale_max)
			var variant: int = variant_ids[rng.randi() % variant_ids.size()]
			gx += rule.spacing_m
			if keep > rule.density:
				continue
			if not accepts(field, area_index, rule, x, z):
				continue
			if _too_close(placed, x, z, separation):
				continue
			var y: float = field.height_at(x, z) - rule.sink_m
			data.add_instance(variant, Vector3(x, y, z), yaw, scale, rule.collider_radius_m * scale,
					rule.collider_height_m * scale if rule.collider_radius_m > 0.0 else 0.0)
			_remember(placed, x, z)
			count += 1
		gz += rule.spacing_m
	return count


## True if an instance of [param rule] may stand at (x, z) of the area [param area_index].
static func accepts(field: ZoneHeightField, area_index: int, rule: LayoutScatterRule, x: float, z: float) -> bool:
	var layout: ZoneLayout = field.layout
	if layout.distance_outside_playable(Vector2(x, z)) > -EDGE_MARGIN_M:
		return false
	var idx: int = field.index_of(x, z)
	if field.area_index[idx] != area_index:
		return false
	if field.slope_at(x, z) > rule.max_slope_deg:
		return false
	if field.road_edge[idx] < rule.road_clear_m:
		return false
	var river: float = field.river_edge[idx]
	if river < rule.water_clear_m and not is_nan(field.water_level[idx]):
		return false
	var p := Vector2(x, z)
	for poi: LayoutPoi in layout.pois:
		if p.distance_to(poi.position) < poi.flatten_radius_m + rule.poi_clear_m:
			return false
	for zone_pass: LayoutPass in layout.passes:
		if p.distance_to(zone_pass.position) < zone_pass.radius_m + 4.0 + rule.poi_clear_m:
			return false
	return true


static func _key(x: float, z: float) -> Vector2i:
	return Vector2i(int(floorf(x / HASH_CELL_M)), int(floorf(z / HASH_CELL_M)))


static func _remember(placed: Dictionary, x: float, z: float) -> void:
	var key: Vector2i = _key(x, z)
	if not placed.has(key):
		placed[key] = PackedVector2Array()
	placed[key].append(Vector2(x, z))


static func _too_close(placed: Dictionary, x: float, z: float, separation: float) -> bool:
	var reach: int = int(ceilf(separation / HASH_CELL_M))
	var key: Vector2i = _key(x, z)
	var here := Vector2(x, z)
	for dz: int in range(-reach, reach + 1):
		for dx: int in range(-reach, reach + 1):
			var points: PackedVector2Array = placed.get(key + Vector2i(dx, dz), PackedVector2Array())
			for other: Vector2 in points:
				if other.distance_squared_to(here) < separation * separation:
					return true
	return false
