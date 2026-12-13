class_name LayoutScatterRule
extends Resource
## A scatter rule of the biome (MUN-45, docs/world.md 8.4): which meshes, how dense, where they may not stand
## and what collides. A [LayoutArea] names one in its [code]scatter_rule[/code].

@export var id: StringName
## Scene files of the meshes, names inside [constant ZoneScatterBuilder.MESH_DIR].
@export var variants: PackedStringArray = PackedStringArray()
## Candidate spacing (m): one candidate per square of this side, at a random place inside it.
@export_range(1.0, 60.0) var spacing_m: float = 8.0
## Chance (0 to 1) that a candidate is kept.
@export_range(0.0, 1.0) var density: float = 0.7
@export var scale_min: float = 0.85
@export var scale_max: float = 1.2
## Collider cylinder at scale 1. A radius of 0 makes the instance purely visual.
@export var collider_radius_m: float = 0.4
@export var collider_height_m: float = 6.0
@export var max_slope_deg: float = 28.0
## Free distance (m) from the edge of a road, of the water and of a point of interest or a pass.
@export var road_clear_m: float = 3.0
@export var water_clear_m: float = 3.0
@export var poi_clear_m: float = 6.0
## Distance at which the mesh is no longer drawn.
@export var visible_range_m: float = 220.0
## How far the base sinks into the ground (m), to hide the join on a slope.
@export var sink_m: float = 0.15
