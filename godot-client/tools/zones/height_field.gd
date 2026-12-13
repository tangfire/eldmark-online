class_name ZoneHeightField
extends RefCounted
## The relief of a [ZoneLayout] as arrays: heights at 1 m, distance to rivers and roads, water level
## and the area under each meter. Terrain, paint, water, validator and cameras all read the same field,
## so they agree on the ground (docs/world.md 8.4).
##
## Order of the build: noise layers, edge ridge, strokes, rivers (channel cut under a smoothed water
## level), the flat ground of points of interest and passes, and last the roads (ground flattened
## across and slope limited along, so that they follow what is already flat). Deterministic from [member ZoneLayout.rng_seed].

const NO_DISTANCE: float = 100000.0
const ROAD_SHOULDER_M: float = 6.0
const RIVER_BANK_M: float = 12.0
const SAMPLE_STEP_M: float = 4.0
## Share of the maximum slope that the road profile is built with, to leave room for the cross slope.
const ROAD_SLOPE_MARGIN: float = 0.8

var layout: ZoneLayout
var size: int = 0
var origin: Vector2 = Vector2.ZERO
var heights: PackedFloat32Array = PackedFloat32Array()
## Distance to the edge of the water of the nearest river (negative inside the channel).
var river_edge: PackedFloat32Array = PackedFloat32Array()
## Water level of the nearest river where [member river_edge] is under [constant RIVER_BANK_M].
var water_level: PackedFloat32Array = PackedFloat32Array()
## Distance to the edge of the nearest road (negative on the road).
var road_edge: PackedFloat32Array = PackedFloat32Array()
## Index in [member ZoneLayout.areas] of the area that covers each meter, or 255.
var area_index: PackedByteArray = PackedByteArray()
## Per river: [member ZoneLayout.rivers] index to the array of water levels at each sample (every [constant SAMPLE_STEP_M]).
var river_levels: Array[PackedFloat32Array] = []
## Per road: ground profile at each sample.
var road_profiles: Array[PackedFloat32Array] = []

var _ridge_noise: FastNoiseLite


func _init(zone_layout: ZoneLayout) -> void:
	layout = zone_layout
	size = zone_layout.terrain_size_m
	origin = zone_layout.terrain_origin()


## Computes everything. Takes seconds for a 1.5 km zone.
func build() -> void:
	var count: int = size * size
	heights.resize(count)
	river_edge.resize(count)
	river_edge.fill(NO_DISTANCE)
	water_level.resize(count)
	water_level.fill(NAN)
	road_edge.resize(count)
	road_edge.fill(NO_DISTANCE)
	area_index.resize(count)
	area_index.fill(255)
	_ridge_noise = FastNoiseLite.new()
	_ridge_noise.seed = layout.rng_seed + 991
	_ridge_noise.frequency = 0.008
	_ridge_noise.fractal_type = FastNoiseLite.FRACTAL_RIDGED
	_ridge_noise.fractal_octaves = 3
	_build_relief()
	for stroke: LayoutStroke in layout.strokes:
		_apply_stroke(stroke)
	river_levels.clear()
	for river: LayoutRiver in layout.rivers:
		_apply_river(river)
	for poi: LayoutPoi in layout.pois:
		_flatten(poi.position, poi.flatten_radius_m)
	for zone_pass: LayoutPass in layout.passes:
		_flatten(zone_pass.position, zone_pass.radius_m + 4.0)
	road_profiles.clear()
	for road: LayoutRoad in layout.roads:
		_apply_road(road)
	_rasterize_areas()


# --- Reading ----------------------------------------------------------------------------------

func index_of(x: float, z: float) -> int:
	var px: int = clampi(int(floorf(x - origin.x)), 0, size - 1)
	var pz: int = clampi(int(floorf(z - origin.y)), 0, size - 1)
	return pz * size + px


## Bilinear height at a point (the field samples are at the integer meters of the map).
func height_at(x: float, z: float) -> float:
	var fx: float = clampf(x - origin.x, 0.0, float(size - 1))
	var fz: float = clampf(z - origin.y, 0.0, float(size - 1))
	var x0: int = mini(int(fx), size - 2)
	var z0: int = mini(int(fz), size - 2)
	var tx: float = fx - float(x0)
	var tz: float = fz - float(z0)
	var h00: float = heights[z0 * size + x0]
	var h10: float = heights[z0 * size + x0 + 1]
	var h01: float = heights[(z0 + 1) * size + x0]
	var h11: float = heights[(z0 + 1) * size + x0 + 1]
	return lerpf(lerpf(h00, h10, tx), lerpf(h01, h11, tx), tz)


## Slope in degrees at a point, central differences over 2 m.
func slope_at(x: float, z: float) -> float:
	var dx: float = (height_at(x + 1.0, z) - height_at(x - 1.0, z)) * 0.5
	var dz: float = (height_at(x, z + 1.0) - height_at(x, z - 1.0)) * 0.5
	return rad_to_deg(atan(sqrt(dx * dx + dz * dz)))


func is_water(x: float, z: float) -> bool:
	return river_edge[index_of(x, z)] < 0.0


## True where a river holds more than [param depth] meters of water over the ground.
func is_deep_water(x: float, z: float, depth: float) -> bool:
	var idx: int = index_of(x, z)
	return river_edge[idx] < 0.0 and water_level[idx] - heights[idx] > depth


func is_road(x: float, z: float) -> bool:
	return road_edge[index_of(x, z)] < 0.0


# --- Building ---------------------------------------------------------------------------------

func _build_relief() -> void:
	var noises: Array[FastNoiseLite] = []
	for layer: LayoutNoise in layout.noise_layers:
		noises.append(layer.make_noise())
	var ridge_span: float = layout.ridge_max_m - layout.ridge_min_m
	for pz: int in size:
		var z: float = origin.y + pz
		for px: int in size:
			var x: float = origin.x + px
			var outside: float = layout.distance_outside_playable(Vector2(x, z))
			var inner: float = smoothstep(-20.0, 40.0, outside)
			var h: float = layout.base_height
			for i: int in noises.size():
				var layer: LayoutNoise = layout.noise_layers[i]
				h += noises[i].get_noise_2d(x, z) * layer.amplitude * lerpf(layer.playable_weight, 1.0, inner)
			if outside > 0.0:
				var rise: float = smoothstep(0.0, layout.ridge_width_m, outside)
				var ridge_n: float = clampf(_ridge_noise.get_noise_2d(x, z) * 0.5 + 0.5, 0.0, 1.0)
				h += rise * (layout.ridge_min_m + ridge_span * ridge_n)
			heights[pz * size + px] = h


## Stamps a polyline into a local window. Returns the window (x0, z0, w, h in pixels) and, for each
## of its pixels, the distance to the polyline and the distance along it at the closest point.
func _stamp(points: PackedVector2Array, reach: float) -> Dictionary:
	var min_p: Vector2 = points[0]
	var max_p: Vector2 = points[0]
	for point: Vector2 in points:
		min_p = min_p.min(point)
		max_p = max_p.max(point)
	var x0: int = clampi(int(floorf(min_p.x - reach - origin.x)), 0, size - 1)
	var z0: int = clampi(int(floorf(min_p.y - reach - origin.y)), 0, size - 1)
	var x1: int = clampi(int(ceilf(max_p.x + reach - origin.x)), 0, size - 1)
	var z1: int = clampi(int(ceilf(max_p.y + reach - origin.y)), 0, size - 1)
	var w: int = x1 - x0 + 1
	var h: int = z1 - z0 + 1
	var dist: PackedFloat32Array = PackedFloat32Array()
	dist.resize(w * h)
	dist.fill(NO_DISTANCE)
	var along: PackedFloat32Array = PackedFloat32Array()
	along.resize(w * h)
	var travelled: float = 0.0
	for i: int in points.size() - 1:
		var a: Vector2 = points[i]
		var b: Vector2 = points[i + 1]
		var length: float = a.distance_to(b)
		var sx0: int = maxi(int(floorf(minf(a.x, b.x) - reach - origin.x)), x0)
		var sz0: int = maxi(int(floorf(minf(a.y, b.y) - reach - origin.y)), z0)
		var sx1: int = mini(int(ceilf(maxf(a.x, b.x) + reach - origin.x)), x1)
		var sz1: int = mini(int(ceilf(maxf(a.y, b.y) + reach - origin.y)), z1)
		var ab: Vector2 = b - a
		var len_sq: float = maxf(ab.length_squared(), 0.0001)
		for pz: int in range(sz0, sz1 + 1):
			var z: float = origin.y + pz
			for px: int in range(sx0, sx1 + 1):
				var p := Vector2(origin.x + px, z)
				var t: float = clampf((p - a).dot(ab) / len_sq, 0.0, 1.0)
				var d: float = p.distance_to(a + ab * t)
				var idx: int = (pz - z0) * w + (px - x0)
				if d < dist[idx]:
					dist[idx] = d
					along[idx] = travelled + t * length
		travelled += length
	return {"x0": x0, "z0": z0, "w": w, "h": h, "dist": dist, "along": along, "length": travelled}


func _apply_stroke(stroke: LayoutStroke) -> void:
	if stroke.points.size() < 2:
		return
	var half: float = stroke.width_m * 0.5
	var reach: float = half + stroke.falloff_m
	var stamp: Dictionary = _stamp(stroke.points, reach)
	var x0: int = stamp["x0"]
	var z0: int = stamp["z0"]
	var w: int = stamp["w"]
	var dist: PackedFloat32Array = stamp["dist"]
	for i: int in dist.size():
		var d: float = dist[i]
		if d >= reach:
			continue
		var weight: float = 1.0 - smoothstep(half, reach, d)
		var idx: int = (z0 + i / w) * size + (x0 + i % w)
		var h: float = heights[idx]
		match stroke.mode:
			LayoutStroke.Mode.SET:
				h = lerpf(h, stroke.height, weight)
			LayoutStroke.Mode.ADD:
				h += stroke.height * weight
			LayoutStroke.Mode.MAX:
				h = maxf(h, lerpf(h, stroke.height, weight))
			LayoutStroke.Mode.MIN:
				h = minf(h, lerpf(h, stroke.height, weight))
		heights[idx] = h


## Points of a polyline every [constant SAMPLE_STEP_M] (and the arc length it covers).
func _resample(points: PackedVector2Array) -> PackedVector2Array:
	var out: PackedVector2Array = PackedVector2Array()
	out.append(points[0])
	var carry: float = 0.0
	for i: int in points.size() - 1:
		var a: Vector2 = points[i]
		var b: Vector2 = points[i + 1]
		var length: float = a.distance_to(b)
		var at: float = SAMPLE_STEP_M - carry
		while at <= length:
			out.append(a.lerp(b, at / length))
			at += SAMPLE_STEP_M
		carry = length - (at - SAMPLE_STEP_M)
	if out[out.size() - 1].distance_to(points[points.size() - 1]) > 0.01:
		out.append(points[points.size() - 1])
	return out


static func _smooth(values: PackedFloat32Array, radius: int) -> PackedFloat32Array:
	var out: PackedFloat32Array = values.duplicate()
	for i: int in values.size():
		var sum: float = 0.0
		var n: int = 0
		for j: int in range(maxi(i - radius, 0), mini(i + radius, values.size() - 1) + 1):
			sum += values[j]
			n += 1
		out[i] = sum / float(n)
	return out


static func _value_along(values: PackedFloat32Array, distance: float) -> float:
	var f: float = clampf(distance / SAMPLE_STEP_M, 0.0, float(values.size() - 1))
	var i: int = mini(int(f), values.size() - 2)
	if values.size() < 2:
		return values[0]
	return lerpf(values[i], values[i + 1], f - float(i))


func _apply_river(river: LayoutRiver) -> void:
	if river.points.size() < 2:
		river_levels.append(PackedFloat32Array())
		return
	var samples: PackedVector2Array = _resample(river.points)
	var ground: PackedFloat32Array = PackedFloat32Array()
	for point: Vector2 in samples:
		ground.append(height_at(point.x, point.y))
	var levels: PackedFloat32Array = _smooth(ground, 8)
	# The water never climbs downstream.
	for i: int in range(1, levels.size()):
		levels[i] = minf(levels[i], levels[i - 1])
	for i: int in levels.size():
		levels[i] -= 0.3
	river_levels.append(levels)
	var half: float = river.width_m * 0.5
	var reach: float = half + RIVER_BANK_M
	var stamp: Dictionary = _stamp(river.points, reach)
	var x0: int = stamp["x0"]
	var z0: int = stamp["z0"]
	var w: int = stamp["w"]
	var dist: PackedFloat32Array = stamp["dist"]
	var along: PackedFloat32Array = stamp["along"]
	for i: int in dist.size():
		var d: float = dist[i]
		if d >= reach:
			continue
		var idx: int = (z0 + i / w) * size + (x0 + i % w)
		var level: float = _value_along(levels, along[i])
		var ford: float = _ford_factor(river, along[i])
		var depth: float = lerpf(river.depth_m, river.ford_depth_m, ford)
		var profile: float
		if d < half:
			profile = level - 0.1 - (depth - 0.1) * smoothstep(half, half * 0.45, d)
		else:
			profile = level - 0.1 + (d - half) / RIVER_BANK_M * 1.2
		heights[idx] = lerpf(profile, heights[idx], smoothstep(half, reach, d))
		var edge: float = d - half
		if edge < river_edge[idx]:
			river_edge[idx] = edge
			water_level[idx] = level


## Distance along [param points] at the point of the polyline closest to [param p].
static func along_of(points: PackedVector2Array, p: Vector2) -> float:
	var best_d: float = INF
	var best_along: float = 0.0
	var travelled: float = 0.0
	for i: int in points.size() - 1:
		var a: Vector2 = points[i]
		var b: Vector2 = points[i + 1]
		var q: Vector2 = Geometry2D.get_closest_point_to_segment(p, a, b)
		var d: float = p.distance_to(q)
		if d < best_d:
			best_d = d
			best_along = travelled + a.distance_to(q)
		travelled += a.distance_to(b)
	return best_along


func is_ford(river: LayoutRiver, p: Vector2) -> bool:
	return _ford_factor(river, along_of(river.points, p)) >= 0.5


func _ford_factor(river: LayoutRiver, along: float) -> float:
	var best: float = 0.0
	for i: int in range(0, river.ford_ranges.size()):
		var range_m: Vector2 = river.ford_ranges[i]
		var inside: float = smoothstep(range_m.x - 8.0, range_m.x + 4.0, along) \
				* (1.0 - smoothstep(range_m.y - 4.0, range_m.y + 8.0, along))
		best = maxf(best, inside)
	return best


func _apply_road(road: LayoutRoad) -> void:
	if road.points.size() < 2:
		road_profiles.append(PackedFloat32Array())
		return
	var samples: PackedVector2Array = _resample(road.points)
	var profile: PackedFloat32Array = PackedFloat32Array()
	for point: Vector2 in samples:
		profile.append(height_at(point.x, point.y))
	var first: float = profile[0]
	var last: float = profile[profile.size() - 1]
	profile = _smooth(profile, 3)
	# The ends keep the ground they start from, so that a road that leaves another one meets it at its height.
	profile[0] = first
	profile[profile.size() - 1] = last
	var max_step: float = tan(deg_to_rad(road.get_max_slope_deg() * ROAD_SLOPE_MARGIN)) * SAMPLE_STEP_M
	# Slope limit: forward and backward passes pull each sample toward its neighbours, never past
	# the allowed step. The two ends stay where they are.
	for _pass: int in 4:
		for i: int in range(1, profile.size() - 1):
			profile[i] = clampf(profile[i], profile[i - 1] - max_step, profile[i - 1] + max_step)
		for i: int in range(profile.size() - 2, 0, -1):
			profile[i] = clampf(profile[i], profile[i + 1] - max_step, profile[i + 1] + max_step)
	road_profiles.append(profile)
	var half: float = road.get_width() * 0.5
	var reach: float = half + ROAD_SHOULDER_M
	var stamp: Dictionary = _stamp(road.points, reach)
	var x0: int = stamp["x0"]
	var z0: int = stamp["z0"]
	var w: int = stamp["w"]
	var dist: PackedFloat32Array = stamp["dist"]
	var along: PackedFloat32Array = stamp["along"]
	for i: int in dist.size():
		var d: float = dist[i]
		if d >= reach:
			continue
		var idx: int = (z0 + i / w) * size + (x0 + i % w)
		var target: float = _value_along(profile, along[i])
		heights[idx] = lerpf(target, heights[idx], smoothstep(half, reach, d))
		if d - half < road_edge[idx]:
			road_edge[idx] = d - half


func _flatten(center: Vector2, radius: float) -> void:
	var target: float = height_at(center.x, center.y)
	var reach: float = radius * 1.8
	var x0: int = clampi(int(floorf(center.x - reach - origin.x)), 0, size - 1)
	var x1: int = clampi(int(ceilf(center.x + reach - origin.x)), 0, size - 1)
	var z0: int = clampi(int(floorf(center.y - reach - origin.y)), 0, size - 1)
	var z1: int = clampi(int(ceilf(center.y + reach - origin.y)), 0, size - 1)
	for pz: int in range(z0, z1 + 1):
		for px: int in range(x0, x1 + 1):
			var d: float = Vector2(origin.x + px, origin.y + pz).distance_to(center)
			if d < reach:
				var idx: int = pz * size + px
				heights[idx] = lerpf(target, heights[idx], smoothstep(radius, reach, d))


func _rasterize_areas() -> void:
	for i: int in layout.areas.size():
		var area: LayoutArea = layout.areas[i]
		if area.polygon.size() < 3:
			continue
		var min_p: Vector2 = area.polygon[0]
		var max_p: Vector2 = area.polygon[0]
		for point: Vector2 in area.polygon:
			min_p = min_p.min(point)
			max_p = max_p.max(point)
		var x0: int = clampi(int(floorf(min_p.x - origin.x)), 0, size - 1)
		var x1: int = clampi(int(ceilf(max_p.x - origin.x)), 0, size - 1)
		var z0: int = clampi(int(floorf(min_p.y - origin.y)), 0, size - 1)
		var z1: int = clampi(int(ceilf(max_p.y - origin.y)), 0, size - 1)
		for pz: int in range(z0, z1 + 1):
			for px: int in range(x0, x1 + 1):
				if Geometry2D.is_point_in_polygon(Vector2(origin.x + px, origin.y + pz), area.polygon):
					area_index[pz * size + px] = i


# --- Measuring --------------------------------------------------------------------------------

## Steepest slope (degrees) found along a polyline sampled every [param step] meters, measured
## between consecutive samples (what someone walking it feels).
func max_slope_along(points: PackedVector2Array, step: float = SAMPLE_STEP_M) -> float:
	var worst: float = 0.0
	var previous: Vector2 = points[0]
	var carry: float = 0.0
	for i: int in points.size() - 1:
		var a: Vector2 = points[i]
		var b: Vector2 = points[i + 1]
		var length: float = a.distance_to(b)
		var at: float = step - carry
		while at <= length:
			var p: Vector2 = a.lerp(b, at / length)
			var rise: float = absf(height_at(p.x, p.y) - height_at(previous.x, previous.y))
			worst = maxf(worst, rad_to_deg(atan(rise / maxf(previous.distance_to(p), 0.001))))
			previous = p
			at += step
		carry = length - (at - step)
	return worst
