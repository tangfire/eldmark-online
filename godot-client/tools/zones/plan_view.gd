class_name ZonePlanView
extends RefCounted
## Plan view of a [ZoneLayout] (MUN-14): a PNG, drawn in a few seconds without a window, with the relief
## shaded, rivers, roads, areas, places, points of interest and passes. It is the first capture of
## every zone (docs/world.md 8.4). The names are not drawn into the image: [method describe] gives the
## position of each mark in pixels so that the capture bench can write them on top.

const WATER_COLOR: Color = Color(0.25, 0.45, 0.75)
const ROAD_COLORS: Array[Color] = [Color(0.85, 0.7, 0.4), Color(0.7, 0.55, 0.35), Color(0.8, 0.8, 0.85)]
const AREA_COLORS: Dictionary = {
	ZoneTerrainBuilder.T_FOREST: Color(0.1, 0.35, 0.15, 0.45),
	ZoneTerrainBuilder.T_ROCK: Color(0.45, 0.45, 0.5, 0.5),
	ZoneTerrainBuilder.T_MUD: Color(0.4, 0.3, 0.2, 0.45),
	ZoneTerrainBuilder.T_SNOW: Color(1.0, 1.0, 1.0, 0.45),
}
const POI_COLOR: Color = Color(0.95, 0.2, 0.15)
const PASS_COLOR: Color = Color(0.95, 0.85, 0.1)
const PLAYABLE_COLOR: Color = Color(1.0, 1.0, 1.0, 0.9)


## The image of the zone. [param height_fn] is [code]func(x, z) -> float[/code] and shades the relief.
## [param px_per_m] is the scale (1 gives one pixel per meter of the terrain).
static func render(layout: ZoneLayout, height_fn: Callable, px_per_m: float = 1.0) -> Image:
	var size: int = int(layout.terrain_size_m * px_per_m)
	var origin: Vector2 = layout.terrain_origin()
	var image: Image = Image.create_empty(size, size, false, Image.FORMAT_RGB8)
	var lows: float = INF
	var highs: float = -INF
	var heights: PackedFloat32Array = PackedFloat32Array()
	heights.resize(size * size)
	for py: int in size:
		for px: int in size:
			var h: float = height_fn.call(origin.x + px / px_per_m, origin.y + py / px_per_m)
			heights[py * size + px] = h
			lows = minf(lows, h)
			highs = maxf(highs, h)
	var span: float = maxf(highs - lows, 1.0)
	var step: float = 1.0 / px_per_m
	for py: int in size:
		for px: int in size:
			var h: float = heights[py * size + px]
			var east: float = heights[py * size + mini(px + 1, size - 1)]
			var south: float = heights[mini(py + 1, size - 1) * size + px]
			# Shade with the light from the north-west and tint by height.
			var shade: float = clampf(0.75 + ((h - east) + (h - south)) / step * 0.18, 0.35, 1.15)
			var t: float = (h - lows) / span
			var base: Color = Color(0.32, 0.45, 0.25).lerp(Color(0.62, 0.58, 0.5), smoothstep(0.15, 0.6, t)) \
					.lerp(Color(0.95, 0.95, 0.97), smoothstep(0.7, 1.0, t))
			image.set_pixel(px, py, Color(clampf(base.r * shade, 0.0, 1.0), clampf(base.g * shade, 0.0, 1.0),
					clampf(base.b * shade, 0.0, 1.0)))
	for area: LayoutArea in layout.areas:
		_fill_polygon(image, layout, area.polygon, AREA_COLORS.get(area.ground, Color(0.9, 0.9, 0.2, 0.35)), px_per_m)
	for place: LayoutPlace in layout.places:
		_outline(image, layout, place.polygon, Color(1.0, 1.0, 1.0, 0.6), px_per_m, true)
	for river: LayoutRiver in layout.rivers:
		_polyline(image, layout, river.points, river.width_m, WATER_COLOR, px_per_m)
	for road: LayoutRoad in layout.roads:
		_polyline(image, layout, road.points, maxf(road.get_width(), 3.0), ROAD_COLORS[road.kind], px_per_m)
	var rect: Rect2 = layout.playable_rect
	var corners: PackedVector2Array = PackedVector2Array([rect.position, Vector2(rect.end.x, rect.position.y), rect.end,
			Vector2(rect.position.x, rect.end.y)])
	_outline(image, layout, corners, PLAYABLE_COLOR, px_per_m, true)
	for poi: LayoutPoi in layout.pois:
		_disc(image, _to_pixel(layout, poi.position, px_per_m), maxf(poi.flatten_radius_m * px_per_m * 0.5, 4.0), POI_COLOR)
	for zone_pass: LayoutPass in layout.passes:
		_square(image, _to_pixel(layout, zone_pass.position, px_per_m), 6, PASS_COLOR)
	return image


## Marks of the plan: [code]{"scale": px per m, "size": px, "marks": [{"id", "kind", "x", "y"}]}[/code].
static func describe(layout: ZoneLayout, px_per_m: float = 1.0) -> Dictionary:
	var marks: Array[Dictionary] = []
	for poi: LayoutPoi in layout.pois:
		var p: Vector2 = _to_pixel(layout, poi.position, px_per_m)
		marks.append({"id": String(poi.id), "kind": "poi", "x": p.x, "y": p.y})
	for zone_pass: LayoutPass in layout.passes:
		var p: Vector2 = _to_pixel(layout, zone_pass.position, px_per_m)
		marks.append({"id": String(zone_pass.id), "kind": "pass", "x": p.x, "y": p.y})
	for place: LayoutPlace in layout.places:
		if place.polygon.is_empty():
			continue
		var sum: Vector2 = Vector2.ZERO
		for point: Vector2 in place.polygon:
			sum += point
		var p: Vector2 = _to_pixel(layout, sum / float(place.polygon.size()), px_per_m)
		marks.append({"id": String(place.id), "kind": "place", "x": p.x, "y": p.y})
	return {"zone": String(layout.zone_id), "scale": px_per_m, "size": int(layout.terrain_size_m * px_per_m), "marks": marks}


static func _to_pixel(layout: ZoneLayout, point: Vector2, px_per_m: float) -> Vector2:
	return (point - layout.terrain_origin()) * px_per_m


static func _blend(image: Image, x: int, y: int, color: Color) -> void:
	if x < 0 or y < 0 or x >= image.get_width() or y >= image.get_height():
		return
	if color.a >= 0.999:
		image.set_pixel(x, y, Color(color.r, color.g, color.b))
		return
	var under: Color = image.get_pixel(x, y)
	image.set_pixel(x, y, under.lerp(Color(color.r, color.g, color.b), color.a))


static func _disc(image: Image, center: Vector2, radius: float, color: Color) -> void:
	var r: int = int(ceilf(radius))
	for dy: int in range(-r, r + 1):
		for dx: int in range(-r, r + 1):
			if float(dx * dx + dy * dy) <= radius * radius:
				_blend(image, int(center.x) + dx, int(center.y) + dy, color)


static func _square(image: Image, center: Vector2, half: int, color: Color) -> void:
	for dy: int in range(-half, half + 1):
		for dx: int in range(-half, half + 1):
			_blend(image, int(center.x) + dx, int(center.y) + dy, color)


static func _polyline(image: Image, layout: ZoneLayout, points: PackedVector2Array, width_m: float, color: Color,
		px_per_m: float) -> void:
	for i: int in points.size() - 1:
		var a: Vector2 = _to_pixel(layout, points[i], px_per_m)
		var b: Vector2 = _to_pixel(layout, points[i + 1], px_per_m)
		var steps: int = maxi(int(a.distance_to(b)), 1)
		for s: int in steps + 1:
			_disc(image, a.lerp(b, float(s) / float(steps)), maxf(width_m * px_per_m * 0.5, 1.0), color)


static func _outline(image: Image, layout: ZoneLayout, polygon: PackedVector2Array, color: Color, px_per_m: float,
		closed: bool) -> void:
	var points: PackedVector2Array = polygon.duplicate()
	if closed and not points.is_empty():
		points.append(points[0])
	_polyline(image, layout, points, 1.0 / px_per_m * 1.5, color, px_per_m)


static func _fill_polygon(image: Image, layout: ZoneLayout, polygon: PackedVector2Array, color: Color, px_per_m: float) -> void:
	if polygon.size() < 3:
		return
	var pixels: PackedVector2Array = PackedVector2Array()
	for point: Vector2 in polygon:
		pixels.append(_to_pixel(layout, point, px_per_m))
	var min_p: Vector2 = pixels[0]
	var max_p: Vector2 = pixels[0]
	for point: Vector2 in pixels:
		min_p = min_p.min(point)
		max_p = max_p.max(point)
	for y: int in range(maxi(int(min_p.y), 0), mini(int(max_p.y) + 1, image.get_height())):
		for x: int in range(maxi(int(min_p.x), 0), mini(int(max_p.x) + 1, image.get_width())):
			if Geometry2D.is_point_in_polygon(Vector2(x, y), pixels):
				_blend(image, x, y, color)
