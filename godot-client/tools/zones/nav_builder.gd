class_name ZoneNavBuilder
extends RefCounted
## Navigation of a zone in tiles (MUN-45, docs/world.md 8.6): the ground of [Terrain3D] baked with Recast into one
## [NavigationMesh] per 256 m tile, with the trunks and rocks of the scatter and the deep water cut out of it. The
## tiles are what validator B ([ZoneNavValidator]) walks, and what the NPCs of the zone will use (MUN-19, MUN-22).
## Output is generated data: [code]nav/tile_<x>_<z>.res[/code] in the output folder of the build.

const TILE_M: int = 256
const CELL_M: float = 0.5
const CELL_HEIGHT_M: float = 0.2
const AGENT_RADIUS_M: float = 0.5
const AGENT_HEIGHT_M: float = 1.8
const AGENT_CLIMB_M: float = 0.4
const AGENT_SLOPE_DEG: float = 40.0
## Deeper than this (m) the river is not walkable and is cut out of the tiles.
const DEEP_WATER_M: float = 1.0
const WATER_STEP_M: float = 4.0
## Sides of the polygon that stands for a trunk.
const TRUNK_SIDES: int = 8
## Extra ground (m) given to the baker around each tile so that the edges of neighbors agree.
const SOURCE_MARGIN_M: float = 6.0
## Non-navigable border (m) that Recast builds around each tile and crops again, so that the edges of two
## neighbors meet; it has to be at least the agent radius.
const BORDER_M: float = 2.0
## Width (m) of the band cut out of the tiles along the invisible limits that [ZoneMarkerBuilder] puts around the
## playable rectangle. The wall itself is 2 m thick; the band has the same inner edge and is wider so that the 2 m grid
## of the validator cannot step over it.
const LIMIT_WALL_M: float = 6.0
const MAX_SEARCH_POLYGONS: int = 4000000
const MAX_Y_M: float = 400.0
const MIN_Y_M: float = -50.0


class Tile extends RefCounted:
	var coord: Vector2i = Vector2i.ZERO
	var mesh: NavigationMesh


## Bakes every tile of [param terrain]. [param stats] receives the time and the polygon count.
## [param seal_limits] cuts the invisible limits of the zone out of the tiles, as the game has them.
static func bake(terrain: Terrain3D, field: ZoneHeightField, scatter: ZoneScatterData, stats: Dictionary = {},
		seal_limits: bool = true) -> Array[Tile]:
	var started: int = Time.get_ticks_msec()
	var tiles: Array[Tile] = []
	# Tiles follow the region grid of Terrain3D (multiples of 256 m from the world origin), which is what its
	# geometry is cut by; a terrain whose corner is not on that grid still gets whole tiles.
	var first := Vector2i(int(floorf(field.origin.x / TILE_M)), int(floorf(field.origin.y / TILE_M)))
	var last := Vector2i(int(ceilf((field.origin.x + field.size) / TILE_M)), int(ceilf((field.origin.y + field.size) / TILE_M)))
	var colliders: Array[Vector3] = []
	if scatter != null:
		colliders = scatter.colliders()
	var polygons: int = 0
	for tz: int in range(first.y, last.y):
		for tx: int in range(first.x, last.x):
			var tile := Tile.new()
			tile.coord = Vector2i(tx - first.x, tz - first.y)
			tile.mesh = bake_tile(terrain, field, colliders, Vector2(tx * TILE_M, tz * TILE_M), seal_limits)
			if tile.mesh != null and tile.mesh.get_polygon_count() > 0:
				polygons += tile.mesh.get_polygon_count()
				tiles.append(tile)
	stats["nav_tiles"] = tiles.size()
	stats["nav_polygons"] = polygons
	stats["nav_bake_s"] = snappedf((Time.get_ticks_msec() - started) / 1000.0, 0.01)
	return tiles


## Bakes the tile whose corner is [param low] (x, z).
static func bake_tile(terrain: Terrain3D, field: ZoneHeightField, colliders: Array[Vector3], low: Vector2,
		seal_limits: bool = true) -> NavigationMesh:
	var navmesh := NavigationMesh.new()
	navmesh.cell_size = CELL_M
	navmesh.cell_height = CELL_HEIGHT_M
	navmesh.agent_radius = AGENT_RADIUS_M
	navmesh.agent_height = AGENT_HEIGHT_M
	navmesh.agent_max_climb = AGENT_CLIMB_M
	navmesh.agent_max_slope = AGENT_SLOPE_DEG
	navmesh.region_min_size = 4.0
	navmesh.geometry_parsed_geometry_type = NavigationMesh.PARSED_GEOMETRY_STATIC_COLLIDERS
	navmesh.border_size = BORDER_M
	var aabb := AABB(Vector3(low.x, MIN_Y_M, low.y), Vector3(TILE_M, MAX_Y_M - MIN_Y_M, TILE_M))
	# Recast crops BORDER_M off every side of the box it is given, so it is given a box that much larger.
	navmesh.filter_baking_aabb = aabb.grow(BORDER_M)
	var source := NavigationMeshSourceGeometryData3D.new()
	var wide: AABB = aabb.grow(SOURCE_MARGIN_M)
	var faces: PackedVector3Array = terrain.generate_nav_mesh_source_geometry(wide, false)
	if faces.is_empty():
		return null
	source.add_faces(faces, Transform3D.IDENTITY)
	var reach := Rect2(low - Vector2(SOURCE_MARGIN_M, SOURCE_MARGIN_M), Vector2(TILE_M + 2.0 * SOURCE_MARGIN_M, TILE_M + 2.0 * SOURCE_MARGIN_M))
	for collider: Vector3 in colliders:
		if reach.grow(collider.z).has_point(Vector2(collider.x, collider.y)):
			var ground: float = field.height_at(collider.x, collider.y)
			source.add_projected_obstruction(_ring(Vector2(collider.x, collider.y), collider.z), ground - 1.0, 6.0, true)
	var half: float = WATER_STEP_M * 0.5
	var x0: float = reach.position.x
	var z0: float = reach.position.y
	for iz: int in int(reach.size.y / WATER_STEP_M):
		for ix: int in int(reach.size.x / WATER_STEP_M):
			var cx: float = x0 + (ix + 0.5) * WATER_STEP_M
			var cz: float = z0 + (iz + 0.5) * WATER_STEP_M
			if field.is_deep_water(cx, cz, DEEP_WATER_M):
				var ground: float = field.height_at(cx, cz)
				source.add_projected_obstruction(PackedVector3Array([Vector3(cx - half, 0.0, cz - half), Vector3(cx + half, 0.0, cz - half),
						Vector3(cx + half, 0.0, cz + half), Vector3(cx - half, 0.0, cz + half)]), ground - 2.0, 6.0, true)
	if seal_limits:
		for wall: PackedVector3Array in _limit_walls(field.layout.playable_rect):
			source.add_projected_obstruction(wall, MIN_Y_M, MAX_Y_M - MIN_Y_M, true)
	NavigationServer3D.bake_from_source_geometry_data(navmesh, source)
	return navmesh


## The four invisible walls of [ZoneMarkerBuilder] seen from above.
static func _limit_walls(rect: Rect2) -> Array[PackedVector3Array]:
	var out: Array[PackedVector3Array] = []
	var low: Vector2 = rect.position - Vector2(LIMIT_WALL_M, LIMIT_WALL_M)
	var high: Vector2 = rect.end + Vector2(LIMIT_WALL_M, LIMIT_WALL_M)
	out.append(_box(low.x, low.y, rect.position.x, high.y))
	out.append(_box(rect.end.x, low.y, high.x, high.y))
	out.append(_box(low.x, low.y, high.x, rect.position.y))
	out.append(_box(low.x, rect.end.y, high.x, high.y))
	return out


static func _box(x0: float, z0: float, x1: float, z1: float) -> PackedVector3Array:
	return PackedVector3Array([Vector3(x0, 0.0, z0), Vector3(x1, 0.0, z0), Vector3(x1, 0.0, z1), Vector3(x0, 0.0, z1)])


static func _ring(center: Vector2, radius: float) -> PackedVector3Array:
	var ring := PackedVector3Array()
	for i: int in TRUNK_SIDES:
		var angle: float = TAU * float(i) / float(TRUNK_SIDES)
		ring.append(Vector3(center.x + cos(angle) * radius, 0.0, center.y + sin(angle) * radius))
	return ring


static func tile_path(dir: String, coord: Vector2i) -> String:
	return dir.path_join("tile_%d_%d.res" % [coord.x, coord.y])


static func save_tiles(tiles: Array[Tile], dir: String) -> void:
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(dir))
	for file_name: String in DirAccess.get_files_at(dir):
		DirAccess.remove_absolute(dir.path_join(file_name))
	for tile: Tile in tiles:
		ResourceSaver.save(tile.mesh, tile_path(dir, tile.coord))


static func load_tiles(dir: String) -> Array[Tile]:
	var tiles: Array[Tile] = []
	for file_name: String in DirAccess.get_files_at(dir):
		if not file_name.begins_with("tile_") or file_name.get_extension() != "res":
			continue
		var parts: PackedStringArray = file_name.get_basename().trim_prefix("tile_").split("_")
		var tile := Tile.new()
		tile.coord = Vector2i(int(parts[0]), int(parts[1]))
		tile.mesh = ResourceLoader.load(dir.path_join(file_name), "", ResourceLoader.CACHE_MODE_IGNORE) as NavigationMesh
		if tile.mesh != null:
			tiles.append(tile)
	return tiles


## A navigation map with one region per tile (the caller frees it with [method NavigationServer3D.free_rid]).
## The map is synchronous, which it has to be to answer in a headless run; wait for it with [method wait_for_map].
static func create_map(tiles: Array[Tile]) -> RID:
	var map: RID = NavigationServer3D.map_create()
	NavigationServer3D.map_set_up(map, Vector3.UP)
	NavigationServer3D.map_set_cell_size(map, CELL_M)
	NavigationServer3D.map_set_cell_height(map, CELL_HEIGHT_M)
	NavigationServer3D.map_set_edge_connection_margin(map, CELL_M * 2.0)
	NavigationServer3D.map_set_use_async_iterations(map, false)
	NavigationServer3D.map_set_active(map, true)
	for tile: Tile in tiles:
		var region: RID = NavigationServer3D.region_create()
		NavigationServer3D.region_set_map(region, map)
		NavigationServer3D.region_set_navigation_mesh(region, tile.mesh)
		NavigationServer3D.region_set_transform(region, Transform3D.IDENTITY)
	return map


## Waits until the navigation server has built [param map] and every one of its regions (a few physics frames).
static func wait_for_map(tree: SceneTree, map: RID) -> void:
	for frame: int in 600:
		await tree.physics_frame
		if NavigationServer3D.map_get_iteration_id(map) == 0:
			continue
		var pending: bool = false
		for region: RID in NavigationServer3D.map_get_regions(map):
			if NavigationServer3D.region_get_iteration_id(region) == 0:
				pending = true
				break
		if not pending:
			return


## Path from [param from] to [param to] on [param map]. The default search of the server stops after 4096
## polygons, which a tile mesh of half a meter reaches in a few hundred meters, so the limit is lifted here.
static func find_path(map: RID, from: Vector3, to: Vector3) -> PackedVector3Array:
	var query := NavigationPathQueryParameters3D.new()
	query.map = map
	query.start_position = from
	query.target_position = to
	query.path_search_max_polygons = MAX_SEARCH_POLYGONS
	var result := NavigationPathQueryResult3D.new()
	NavigationServer3D.query_path(query, result)
	return result.path
