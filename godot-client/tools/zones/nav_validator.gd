class_name ZoneNavValidator
extends RefCounted
## Validator B of docs/world.md 8.6, the part that needs navigation (MUN-45): over the baked tiles of
## [ZoneNavBuilder] it checks that
## [br]- arrivals, passes and the centers of points of interest are reachable by navigation from the default arrival;
## [br]- the outline is closed: nothing reachable lies more than 10 m outside the playable rectangle;
## [br]- no tree or rock stands on a road;
## [br]- every walkable point is within 450 m of walking from a respawn shrine (a multi-source Dijkstra over a grid of
## the walkable ground, the Voronoi of the shrines);
## [br]- the estimated draw calls and triangles of the scatter, seen from any point, fit the zone budget.
## It fills [member report] and draws the layers image ([method save_image]). The slopes of roads and the
## placement of points of interest are checked earlier, by [ZoneLayoutValidator].

const GRID_M: float = 2.0
const BOUNDARY_MARGIN_M: float = 10.0
const SHRINE_REACH_M: float = 450.0
const SHRINE_TEMPLATE: StringName = &"shrine"
## Distance (m) within which a point of interest or a pass must have navigation near its center.
const TARGET_SNAP_M: float = 4.0
const OUTSIDE_RING_M: float = 48.0
## Horizontal field of view assumed for the budget estimate (degrees), with some margin over the camera.
const VIEW_ARC_DEG: float = 120.0
## (distance up to which, share of triangles drawn).
const LOD_BANDS: Array[Vector2] = [Vector2(48.0, 1.0), Vector2(110.0, 0.3), Vector2(200.0, 0.1), Vector2(10000.0, 0.04)]

var field: ZoneHeightField
var scatter: ZoneScatterData
var tiles: Array[ZoneNavBuilder.Tile]
var budget: ZoneBudget
var report: Dictionary = {}

var _map: RID
var _start: Vector3 = Vector3.ZERO
var _origin: Vector2
var _cols: int = 0
var _rows: int = 0
## Per grid cell: 0 not walkable, 1 walkable, 2 reachable from the arrival.
var _state: PackedByteArray = PackedByteArray()
## Per grid cell: walking distance (m) to the nearest shrine, or INF.
var _shrine_distance: PackedFloat32Array = PackedFloat32Array()
## Per 64 m cell: estimated draw calls and primitives seen from there.
var _view_calls: Dictionary = {}
var _over_budget: Array[Vector2i] = []
var _uncovered: Array[Vector2] = []


func _init(zone_field: ZoneHeightField, scatter_data: ZoneScatterData, nav_tiles: Array[ZoneNavBuilder.Tile], zone_budget: ZoneBudget) -> void:
	field = zone_field
	scatter = scatter_data
	tiles = nav_tiles
	budget = zone_budget if zone_budget != null else ZoneBudget.new()


## Budget of the zone in its [ZoneDefinition], or the default one if the zone is not registered.
static func budget_of(zone_id: StringName) -> ZoneBudget:
	var path: String = "res://data/zones/%s.tres" % zone_id
	if ResourceLoader.exists(path):
		var definition: ZoneDefinition = load(path) as ZoneDefinition
		if definition != null and definition.budget != null:
			return definition.budget
	return ZoneBudget.new()


func release() -> void:
	if _map.is_valid():
		for region: RID in NavigationServer3D.map_get_regions(_map):
			NavigationServer3D.free_rid(region)
		NavigationServer3D.free_rid(_map)
		_map = RID()


## All the checks (it waits for the navigation server, so it needs [code]await[/code]). Problems as text; the
## figures go to [member report].
func check(tree: SceneTree) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var layout: ZoneLayout = field.layout
	_map = ZoneNavBuilder.create_map(tiles)
	await ZoneNavBuilder.wait_for_map(tree, _map)
	var start_pass: LayoutPass = _default_pass(layout)
	if start_pass == null:
		report["note"] = "the zone has no pass: nothing to walk from"
		return problems
	_start = NavigationServer3D.map_get_closest_point(_map, _ground(start_pass.position))
	_build_grid()
	_flood_from(_start)
	problems.append_array(_check_targets(layout))
	problems.append_array(_check_boundary(layout))
	problems.append_array(_check_roads(layout))
	problems.append_array(_check_shrines(layout))
	problems.append_array(_check_budget())
	return problems


func _default_pass(layout: ZoneLayout) -> LayoutPass:
	for zone_pass: LayoutPass in layout.passes:
		if zone_pass.id == layout.default_arrival or zone_pass.arrival_id == layout.default_arrival:
			return zone_pass
	return layout.passes[0] if not layout.passes.is_empty() else null


func _ground(p: Vector2) -> Vector3:
	return Vector3(p.x, field.height_at(p.x, p.y), p.y)


# --- Walkable grid ----------------------------------------------------------------------------

func _build_grid() -> void:
	var rect: Rect2 = field.layout.playable_rect.grow(OUTSIDE_RING_M)
	_origin = rect.position
	_cols = int(ceilf(rect.size.x / GRID_M))
	_rows = int(ceilf(rect.size.y / GRID_M))
	_state.resize(_cols * _rows)
	_state.fill(0)
	# A cell is walkable if the center of the cell lies inside some polygon of the baked tiles.
	for tile: ZoneNavBuilder.Tile in tiles:
		var vertices: PackedVector3Array = tile.mesh.get_vertices()
		for i: int in tile.mesh.get_polygon_count():
			var indices: PackedInt32Array = tile.mesh.get_polygon(i)
			var points := PackedVector2Array()
			var low := Vector2(INF, INF)
			var high := Vector2(-INF, -INF)
			for index: int in indices:
				var v := Vector2(vertices[index].x, vertices[index].z)
				points.append(v)
				low = low.min(v)
				high = high.max(v)
			var c0: int = maxi(int(ceilf((low.x - _origin.x) / GRID_M - 0.5)), 0)
			var c1: int = mini(int(floorf((high.x - _origin.x) / GRID_M - 0.5)), _cols - 1)
			var r0: int = maxi(int(ceilf((low.y - _origin.y) / GRID_M - 0.5)), 0)
			var r1: int = mini(int(floorf((high.y - _origin.y) / GRID_M - 0.5)), _rows - 1)
			for row: int in range(r0, r1 + 1):
				for col: int in range(c0, c1 + 1):
					if Geometry2D.is_point_in_polygon(_center(col, row), points):
						_state[row * _cols + col] = 1
			# A polygon smaller than a cell can fall between centers: its middle still marks the cell.
			if c1 < c0 or r1 < r0:
				var middle: Vector2 = (low + high) * 0.5
				var cell: Vector2i = _cell_of(middle)
				if cell.x >= 0 and cell.y >= 0 and cell.x < _cols and cell.y < _rows and \
						middle.distance_to(_center(cell.x, cell.y)) <= GRID_M * 0.5:
					_state[cell.y * _cols + cell.x] = 1
	var walkable: int = 0
	for value: int in _state:
		if value == 1:
			walkable += 1
	report["walkable_cells"] = walkable
	report["grid_m"] = GRID_M


func _center(col: int, row: int) -> Vector2:
	return _origin + Vector2((col + 0.5) * GRID_M, (row + 0.5) * GRID_M)


func _cell_of(p: Vector2) -> Vector2i:
	return Vector2i(int(floorf((p.x - _origin.x) / GRID_M)), int(floorf((p.y - _origin.y) / GRID_M)))


func _flood_from(start: Vector3) -> void:
	var begin: int = _nearest_walkable(_cell_of(Vector2(start.x, start.z)))
	if begin < 0:
		report["reached_cells"] = 0
		return
	var queue: PackedInt32Array = PackedInt32Array([begin])
	_state[begin] = 2
	var head: int = 0
	while head < queue.size():
		var index: int = queue[head]
		head += 1
		var col: int = index % _cols
		var row: int = index / _cols
		for dz: int in range(-1, 2):
			for dx: int in range(-1, 2):
				var c: int = col + dx
				var r: int = row + dz
				if c < 0 or r < 0 or c >= _cols or r >= _rows:
					continue
				var next: int = r * _cols + c
				if _state[next] == 1:
					_state[next] = 2
					queue.append(next)
	report["reached_cells"] = queue.size()
	var isolated: int = 0
	for value: int in _state:
		if value == 1:
			isolated += 1
	report["isolated_cells"] = isolated


## Index of the walkable cell nearest to [param cell] (within a few cells), or -1.
func _nearest_walkable(cell: Vector2i) -> int:
	for radius: int in 12:
		for dz: int in range(-radius, radius + 1):
			for dx: int in range(-radius, radius + 1):
				var c: int = cell.x + dx
				var r: int = cell.y + dz
				if c >= 0 and r >= 0 and c < _cols and r < _rows and _state[r * _cols + c] != 0:
					return r * _cols + c
	return -1


# --- Targets and boundary ---------------------------------------------------------------------

func _check_targets(layout: ZoneLayout) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var lengths: Dictionary = {}
	var targets: Array = []
	for poi: LayoutPoi in layout.pois:
		targets.append(["poi", poi.id, poi.position])
	for zone_pass: LayoutPass in layout.passes:
		targets.append(["pass", zone_pass.id, zone_pass.position])
	for target: Array in targets:
		var at: Vector2 = target[2]
		var ground: Vector3 = _ground(at)
		var snapped: Vector3 = NavigationServer3D.map_get_closest_point(_map, ground)
		if Vector2(snapped.x, snapped.z).distance_to(at) > TARGET_SNAP_M:
			problems.append("%s %s has no navigation within %.0f m of its center" % [target[0], target[1], TARGET_SNAP_M])
			continue
		var path: PackedVector3Array = ZoneNavBuilder.find_path(_map, _start, snapped)
		if path.is_empty() or path[path.size() - 1].distance_to(snapped) > 1.5:
			problems.append("%s %s cannot be reached by navigation from the arrival" % [target[0], target[1]])
			continue
		lengths[String(target[1])] = snappedf(_length(path), 1.0)
	report["path_m"] = lengths
	return problems


static func _length(path: PackedVector3Array) -> float:
	var total: float = 0.0
	for i: int in path.size() - 1:
		total += path[i].distance_to(path[i + 1])
	return total


func _check_boundary(layout: ZoneLayout) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var worst: float = 0.0
	var worst_at: Vector2 = Vector2.ZERO
	for row: int in _rows:
		for col: int in _cols:
			if _state[row * _cols + col] != 2:
				continue
			var center: Vector2 = _center(col, row)
			var outside: float = layout.distance_outside_playable(center)
			if outside > worst:
				worst = outside
				worst_at = center
	report["outside_reach_m"] = snappedf(maxf(worst, 0.0), 0.1)
	if worst > BOUNDARY_MARGIN_M:
		problems.append("navigation leaves the playable area: it reaches %.0f m outside near (%.0f, %.0f) (limit %.0f)"
				% [worst, worst_at.x, worst_at.y, BOUNDARY_MARGIN_M])
	return problems


# --- Roads ------------------------------------------------------------------------------------

func _check_roads(layout: ZoneLayout) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	if scatter == null:
		return problems
	var colliders: Array[Vector3] = scatter.colliders()
	var hashed: Dictionary = {}
	for collider: Vector3 in colliders:
		var key := Vector2i(int(floorf(collider.x / 16.0)), int(floorf(collider.y / 16.0)))
		if not hashed.has(key):
			hashed[key] = []
		hashed[key].append(collider)
	var blocked: int = 0
	for road: LayoutRoad in layout.roads:
		var half: float = road.get_width() * 0.5
		var reported: bool = false
		for point: Vector3 in ZoneRoadBuilder.centerline(field, road, 2.0):
			var key := Vector2i(int(floorf(point.x / 16.0)), int(floorf(point.z / 16.0)))
			for dz: int in range(-1, 2):
				for dx: int in range(-1, 2):
					for collider: Vector3 in hashed.get(key + Vector2i(dx, dz), []):
						if Vector2(collider.x, collider.y).distance_to(Vector2(point.x, point.z)) < half + collider.z:
							blocked += 1
							if not reported:
								reported = true
								problems.append("road %s has a tree or rock on it near (%.0f, %.0f)" % [road.id, point.x, point.z])
	report["road_blockers"] = blocked
	return problems


# --- Respawn shrines --------------------------------------------------------------------------

func _check_shrines(layout: ZoneLayout) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var shrines: Array[LayoutPoi] = []
	for poi: LayoutPoi in layout.pois:
		if poi.template == SHRINE_TEMPLATE:
			shrines.append(poi)
	report["shrines"] = shrines.size()
	if shrines.is_empty():
		report["shrine_note"] = "the zone has no respawn shrine"
		return problems
	_shrine_distance.resize(_cols * _rows)
	_shrine_distance.fill(INF)
	# Dijkstra with two edge lengths (straight and diagonal) through buckets of half a cell: exact to the grid.
	var bucket_m: float = GRID_M * 0.5
	var frontier: Dictionary = {0: PackedInt32Array()}
	for shrine: LayoutPoi in shrines:
		var start: int = _nearest_walkable(_cell_of(shrine.position))
		if start >= 0:
			_shrine_distance[start] = 0.0
			frontier[0].append(start)
	var top: int = int(ceilf(SHRINE_REACH_M * 1.5 / bucket_m))
	for level: int in range(0, top + 1):
		if not frontier.has(level):
			continue
		var batch: PackedInt32Array = frontier[level]
		frontier.erase(level)
		for index: int in batch:
			var here: float = _shrine_distance[index]
			if int(roundf(here / bucket_m)) != level:
				continue
			var col: int = index % _cols
			var row: int = index / _cols
			for dz: int in range(-1, 2):
				for dx: int in range(-1, 2):
					var c: int = col + dx
					var r: int = row + dz
					if (dx == 0 and dz == 0) or c < 0 or r < 0 or c >= _cols or r >= _rows:
						continue
					var next: int = r * _cols + c
					if _state[next] == 0:
						continue
					var total: float = here + (GRID_M if dx == 0 or dz == 0 else GRID_M * 1.4142)
					if total < _shrine_distance[next]:
						_shrine_distance[next] = total
						var bucket: int = int(roundf(total / bucket_m))
						if not frontier.has(bucket):
							frontier[bucket] = PackedInt32Array()
						frontier[bucket].append(next)
	var worst: float = 0.0
	var worst_at: Vector2 = Vector2.ZERO
	for row: int in _rows:
		for col: int in _cols:
			if _state[row * _cols + col] != 2:
				continue
			var center: Vector2 = _center(col, row)
			if layout.distance_outside_playable(center) > 0.0:
				continue
			var distance: float = _shrine_distance[row * _cols + col]
			if distance > SHRINE_REACH_M:
				_uncovered.append(center)
			if distance > worst:
				worst = distance
				worst_at = center
	report["shrine_worst_m"] = snappedf(worst, 1.0) if not is_inf(worst) else 9999.0
	report["shrine_uncovered_cells"] = _uncovered.size()
	if not _uncovered.is_empty():
		problems.append("%d cells (%.0f m each side) are more than %.0f m of walking from a respawn shrine, the worst near (%.0f, %.0f)"
				% [_uncovered.size(), GRID_M, SHRINE_REACH_M, worst_at.x, worst_at.y])
	return problems


# --- Budget -----------------------------------------------------------------------------------

## What the camera would draw: the scatter cells in front of it, as MultiMeshes (a draw call per variant in a
## cell) and as triangles at the level of detail of their distance. The camera stands at the center of each 64 m
## cell and looks along each of eight directions with a field of [constant VIEW_ARC_DEG]; the worst direction counts.
func _check_budget() -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	if scatter == null or scatter.cell_count() == 0:
		return problems
	var triangles: PackedInt32Array = PackedInt32Array()
	var farthest: float = 0.0
	for i: int in scatter.variants.size():
		triangles.append(_triangles_of(CellScatterVisual.mesh_of(scatter.variants[i])))
		farthest = maxf(farthest, scatter.variant_range_m[i])
	var calls: Dictionary = {}
	var primitives: Dictionary = {}
	for index: int in scatter.cell_count():
		var records: PackedFloat32Array = scatter.cell_data[index]
		var variants_here: Dictionary = {}
		var prims: int = 0
		for n: int in records.size() / ZoneScatterData.STRIDE:
			var variant: int = int(records[n * ZoneScatterData.STRIDE + ZoneScatterData.F_VARIANT])
			variants_here[variant] = true
			prims += triangles[variant]
		calls[scatter.cell_at(index)] = variants_here.size()
		primitives[scatter.cell_at(index)] = prims
	var reach: int = int(ceilf(farthest / ZoneScatterData.CELL_M))
	var worst_calls: int = 0
	var worst_primitives: int = 0
	var worst_cell: Vector2i = Vector2i.ZERO
	var rect: Rect2 = field.layout.playable_rect
	var low: Vector2i = ZoneScatterData.cell_of(rect.position.x, rect.position.y)
	var high: Vector2i = ZoneScatterData.cell_of(rect.end.x, rect.end.y)
	var half_arc: float = deg_to_rad(VIEW_ARC_DEG * 0.5)
	for cz: int in range(low.y, high.y + 1):
		for cx: int in range(low.x, high.x + 1):
			var sector_calls: PackedInt32Array = PackedInt32Array([0, 0, 0, 0, 0, 0, 0, 0])
			var sector_prims: PackedFloat32Array = PackedFloat32Array([0, 0, 0, 0, 0, 0, 0, 0])
			for dz: int in range(-reach, reach + 1):
				for dx: int in range(-reach, reach + 1):
					var key := Vector2i(cx + dx, cz + dz)
					if not calls.has(key):
						continue
					var distance: float = Vector2(dx, dz).length() * ZoneScatterData.CELL_M
					if distance > farthest:
						continue
					var angle: float = atan2(dz, dx)
					for sector: int in 8:
						var facing: float = TAU * float(sector) / 8.0
						if distance == 0.0 or absf(angle_difference(facing, angle)) <= half_arc:
							sector_calls[sector] += calls[key]
							sector_prims[sector] += float(primitives[key]) * _lod_factor(distance)
			var view_calls: int = sector_calls[0]
			var view_prims: float = sector_prims[0]
			for sector: int in 8:
				view_calls = maxi(view_calls, sector_calls[sector])
				view_prims = maxf(view_prims, sector_prims[sector])
			_view_calls[Vector2i(cx, cz)] = view_calls
			if view_calls > budget.max_draw_calls or view_prims > budget.max_primitives:
				_over_budget.append(Vector2i(cx, cz))
			if view_calls > worst_calls:
				worst_calls = view_calls
				worst_cell = Vector2i(cx, cz)
			worst_primitives = maxi(worst_primitives, int(view_prims))
	report["budget"] = {
		"scatter_instances": scatter.instance_count(),
		"scatter_cells": scatter.cell_count(),
		"worst_view_draw_calls": worst_calls,
		"worst_view_primitives": worst_primitives,
		"worst_cell": [worst_cell.x, worst_cell.y],
		"max_draw_calls": budget.max_draw_calls,
		"max_primitives": budget.max_primitives,
		"cells_over_budget": _over_budget.size(),
	}
	if not _over_budget.is_empty():
		problems.append("%d cells draw more than the budget (%d calls or %d triangles) in some direction; worst %d calls and %d triangles"
				% [_over_budget.size(), budget.max_draw_calls, budget.max_primitives, worst_calls, worst_primitives])
	return problems


## Share of a mesh's triangles drawn at [param distance] meters (the automatic levels of detail of the import).
static func _lod_factor(distance: float) -> float:
	for band: Vector2 in LOD_BANDS:
		if distance <= band.x:
			return band.y
	return LOD_BANDS[LOD_BANDS.size() - 1].y


static func _triangles_of(mesh: Mesh) -> int:
	if mesh == null:
		return 0
	var total: int = 0
	for surface: int in mesh.get_surface_count():
		var arrays: Array = mesh.surface_get_arrays(surface)
		var indices: Variant = arrays[Mesh.ARRAY_INDEX]
		if indices is PackedInt32Array and not (indices as PackedInt32Array).is_empty():
			total += (indices as PackedInt32Array).size() / 3
		else:
			total += (arrays[Mesh.ARRAY_VERTEX] as PackedVector3Array).size() / 3
	return total


# --- Image ------------------------------------------------------------------------------------

## The plan view with the layers: reachable ground tinted by walking distance to the nearest shrine (green near,
## yellow at the limit), uncovered ground red, walkable ground the arrival cannot reach blue, cells over budget
## outlined in red, trees and rocks as dark dots and the shrines as white rings.
func save_image(path: String, px_per_m: float = 0.5) -> void:
	var layout: ZoneLayout = field.layout
	var image: Image = ZonePlanView.render(layout, field.height_at, px_per_m)
	var origin: Vector2 = layout.terrain_origin()
	for row: int in _rows:
		for col: int in _cols:
			var state: int = _state[row * _cols + col]
			if state == 0:
				continue
			var color: Color
			if state == 1:
				color = Color(0.2, 0.4, 1.0, 0.55)
			else:
				var distance: float = _shrine_distance[row * _cols + col] if _shrine_distance.size() > 0 else INF
				if distance > SHRINE_REACH_M:
					color = Color(1.0, 0.1, 0.1, 0.65)
				else:
					color = Color(0.25, 0.9, 0.3, 0.4).lerp(Color(1.0, 0.9, 0.2, 0.55), clampf(distance / SHRINE_REACH_M, 0.0, 1.0))
			_tint(image, origin, px_per_m, _center(col, row), GRID_M, color)
	if scatter != null:
		for index: int in scatter.cell_count():
			var records: PackedFloat32Array = scatter.cell_data[index]
			for n: int in records.size() / ZoneScatterData.STRIDE:
				var k: int = n * ZoneScatterData.STRIDE
				_tint(image, origin, px_per_m, Vector2(records[k + ZoneScatterData.F_X], records[k + ZoneScatterData.F_Z]),
						maxf(records[k + ZoneScatterData.F_RADIUS] * 2.0, 1.5), Color(0.05, 0.1, 0.05, 0.85))
	for cell: Vector2i in _over_budget:
		var corner: Vector2 = Vector2(cell.x, cell.y) * ZoneScatterData.CELL_M
		_frame(image, origin, px_per_m, corner, ZoneScatterData.CELL_M, Color(1.0, 0.0, 0.0, 1.0))
	for poi: LayoutPoi in layout.pois:
		if poi.template == SHRINE_TEMPLATE:
			_ring(image, origin, px_per_m, poi.position, 9.0, Color.WHITE)
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(path.get_base_dir()))
	image.save_png(path)


static func _tint(image: Image, origin: Vector2, scale: float, center: Vector2, size_m: float, color: Color) -> void:
	var half: float = maxf(size_m * 0.5 * scale, 0.5)
	var px: float = (center.x - origin.x) * scale
	var py: float = (center.y - origin.y) * scale
	for y: int in range(int(floorf(py - half)), int(ceilf(py + half))):
		for x: int in range(int(floorf(px - half)), int(ceilf(px + half))):
			if x >= 0 and y >= 0 and x < image.get_width() and y < image.get_height():
				var base: Color = image.get_pixel(x, y)
				image.set_pixel(x, y, base.lerp(Color(color.r, color.g, color.b), color.a))


static func _frame(image: Image, origin: Vector2, scale: float, corner: Vector2, size_m: float, color: Color) -> void:
	var x0: int = int((corner.x - origin.x) * scale)
	var y0: int = int((corner.y - origin.y) * scale)
	var side: int = int(size_m * scale)
	for i: int in side:
		for p: Vector2i in [Vector2i(x0 + i, y0), Vector2i(x0 + i, y0 + side), Vector2i(x0, y0 + i), Vector2i(x0 + side, y0 + i)]:
			if p.x >= 0 and p.y >= 0 and p.x < image.get_width() and p.y < image.get_height():
				image.set_pixelv(p, color)


static func _ring(image: Image, origin: Vector2, scale: float, center: Vector2, radius_m: float, color: Color) -> void:
	var steps: int = int(radius_m * scale * 8.0)
	for i: int in maxi(steps, 16):
		var angle: float = TAU * float(i) / float(maxi(steps, 16))
		var x: int = int((center.x - origin.x + cos(angle) * radius_m) * scale)
		var y: int = int((center.y - origin.y + sin(angle) * radius_m) * scale)
		if x >= 0 and y >= 0 and x < image.get_width() and y < image.get_height():
			image.set_pixel(x, y, color)
