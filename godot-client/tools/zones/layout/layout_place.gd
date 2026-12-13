class_name LayoutPlace
extends Resource
## A named place (docs/world.md 8.5): a polygon and the msgid of its name.

@export var id: StringName
@export var name_msgid: String = ""
@export var polygon: PackedVector2Array = PackedVector2Array()
