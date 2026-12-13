class_name ZoneLayout
extends Resource
## The geometry of a zone as data (MUN-14): the text a person or an agent edits and reviews, and the
## single input of the terrain, water, road, marker and camera builders (docs/world.md 8.4).
##
## It lives in [code]data/zones/<id>/layout.tres[/code]. It is tools-only: nothing under
## [code]scripts/[/code] depends on it. Coordinates are meters with the origin at the center of the
## zone and north at -Z, like the zone scenes.

## Zone id (matches the [ZoneDefinition] when the zone is registered).
@export var zone_id: StringName
## Seed of every noise and random choice of the build.
@export var rng_seed: int = 1
## Side of the square terrain, a multiple of 256 (the Terrain3D region size).
@export var terrain_size_m: int = 1536
## Playable rectangle (zone coordinates). The edge ridge rises right outside it.
@export var playable_rect: Rect2 = Rect2(-650.0, -650.0, 1300.0, 1300.0)
## Biome profile name (ART-24 and later pick the vegetation and the sky from it).
@export var biome: StringName = &"frontier"
## Height of the valley floor before noise, strokes, rivers and roads.
@export var base_height: float = 8.0
@export var noise_layers: Array[LayoutNoise] = []
## Edge ridge that closes the outline: height range (meters above the floor) and width of the rise.
@export var ridge_min_m: float = 25.0
@export var ridge_max_m: float = 60.0
@export var ridge_width_m: float = 90.0
@export var strokes: Array[LayoutStroke] = []
@export var rivers: Array[LayoutRiver] = []
@export var roads: Array[LayoutRoad] = []
@export var areas: Array[LayoutArea] = []
## Scatter rules that the areas name in their [code]scatter_rule[/code] (MUN-45).
@export var scatter_rules: Array[LayoutScatterRule] = []
@export var pois: Array[LayoutPoi] = []
@export var passes: Array[LayoutPass] = []
@export var places: Array[LayoutPlace] = []
## Cameras added by hand to the automatic ones (and the only ones when [member auto_cameras] is off).
@export var extra_cameras: Array[LayoutCamera] = []
## Generate the review cameras of docs/world.md section 10 on top of [member extra_cameras].
@export var auto_cameras: bool = true
## Order of the hubs for the main chain of quests.
@export var hub_order: PackedStringArray = PackedStringArray()
## Where players appear when they enter the zone without a pass (an id of [member passes]).
@export var default_arrival: StringName = &""


## Corner (x, z) of the square terrain.
func terrain_origin() -> Vector2:
	var half: float = float(terrain_size_m) * 0.5
	return Vector2(-half, -half)


## Distance (m) from [param point] to the playable rectangle: negative inside, positive outside.
func distance_outside_playable(point: Vector2) -> float:
	var center: Vector2 = playable_rect.get_center()
	var half: Vector2 = playable_rect.size * 0.5
	var q: Vector2 = (point - center).abs() - half
	return Vector2(maxf(q.x, 0.0), maxf(q.y, 0.0)).length() + minf(maxf(q.x, q.y), 0.0)


func get_poi(poi_id: StringName) -> LayoutPoi:
	for poi: LayoutPoi in pois:
		if poi.id == poi_id:
			return poi
	return null


func get_scatter_rule(rule_id: StringName) -> LayoutScatterRule:
	for rule: LayoutScatterRule in scatter_rules:
		if rule.id == rule_id:
			return rule
	return null
