class_name LayoutArea
extends Resource
## A polygon with a ground type and a density for the paint (and, from MUN-45, the scatter rule).

@export var id: StringName
@export var polygon: PackedVector2Array = PackedVector2Array()
## Terrain texture slot ([constant ZoneTerrainBuilder.T_FOREST] and the like).
@export var ground: int = 9
## 0 to 1: how much of the area is covered by [member ground] over the base paint.
@export_range(0.0, 1.0) var density: float = 0.8
## Name of the scatter rule of the biome (used by MUN-45; the gray model ignores it).
@export var scatter_rule: StringName = &""
