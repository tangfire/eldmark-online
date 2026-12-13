class_name PieceLod
extends Node3D
## Visibility ranges of a hand-made piece (ART-22): the glb carries nodes named `<Piece>_LOD0`, `_LOD1`, ...
## and this script sets their ranges, as `fort_keep_preview.gd` does for the keep. Level 0 is drawn up to
## `lod0_range` meters, level 1 from there up to `lod1_range` (0 means no limit), both with a fade.

@export var lod0_range: float = 60.0
@export var lod1_range: float = 0.0
@export var fade_margin: float = 8.0


func _ready() -> void:
	apply(self)


## Sets the ranges on every `*_LODn` mesh below `root`. Returns how many nodes it touched.
func apply(root: Node) -> int:
	var touched: int = 0
	for node: Node in root.find_children("*_LOD?", "GeometryInstance3D", true, false):
		var geometry: GeometryInstance3D = node as GeometryInstance3D
		var level: int = int(String(node.name).right(1))
		geometry.visibility_range_fade_mode = GeometryInstance3D.VISIBILITY_RANGE_FADE_SELF
		if level == 0:
			geometry.visibility_range_begin = 0.0
			geometry.visibility_range_end = lod0_range
			geometry.visibility_range_end_margin = fade_margin
		else:
			geometry.visibility_range_begin = lod0_range
			geometry.visibility_range_begin_margin = fade_margin
			geometry.visibility_range_end = lod1_range
		touched += 1
	return touched
