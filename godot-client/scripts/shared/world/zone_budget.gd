class_name ZoneBudget
extends Resource
## Performance budget of a zone (docs/world.md section 11). Starting figures: the first measurement of
## each zone type fixes them. 0 in a limit means "not budgeted" (it is never read as "none allowed",
## except [member max_hostile_npcs], where 0 is a real zero).

@export var max_draw_calls: int = 1500
@export var max_primitives: int = 2000000
@export var max_load_s: float = 5.0
@export var max_server_rss_mb: int = 400
@export var max_hostile_npcs: int = 0
@export var max_awake_npcs: int = 0
@export var max_generated_mb: int = 80
