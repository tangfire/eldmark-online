class_name BestiaryGallery
extends Node3D
## Bestiary gallery (ART-77): every NPC variant of the catalog in a row of its family, with its body from the
## [NpcVisualCatalog] and the real [Nameplate] over its head, and under it its name in English and in Spanish. It is
## the review tool of the bestiary: a variant that has no look, a name without translation or two variants that cannot be told apart
## show up here. Scene: [code]scenes/tests/bestiary_gallery.tscn[/code]; captured by [code]tools/quality/sc_bestiario.gd[/code]
## (area [code]bestiario[/code]).
## [br][br]
## Options after [code]--[/code]: [code]--tier=1[/code] (levels 1 to 10, the default; [code]0[/code] = every variant),
## [code]--player-level=5[/code] (the reference of the difficulty colors of the plates).

const PLAYER_SCENE: PackedScene = preload("res://scenes/characters/player_character.tscn")
## Order of the rows. The small creatures (wolves, boars and passive fauna) share one.
const ROW_ORDER: Array[StringName] = [&"creatures", &"bandits", &"forsworn", &"hollow"]
const CREATURE_FAMILIES: Array[StringName] = [&"wolves", &"boars", &"fauna"]
## Meters between two variants of a row, and between rows.
const COLUMN_SPACING: float = 3.8
const ROW_SPACING: float = 6.0
const HEAD_HEIGHT: float = 2.25
## Last level of tier 1 (docs/npcs.md section 3.2).
const TIER_ONE_MAX_LEVEL: int = 10

## One variant on the stage.
class Entry:
	extends RefCounted

	var definition: NpcDefinition = null
	var body: PlayerCharacter = null
	var look: Node3D = null
	var spec: NpcVisualCatalog.Spec = null
	var plate: Nameplate = null
	var caption: Label = null
	var name_en: String = ""
	var name_es: String = ""
	var row: int = 0
	var column: int = 0

var entries: Array[Entry] = []
var player_level: int = 5
var camera: Camera3D = null
var _plates_layer: CanvasLayer = null
var _rows: Array[StringName] = []
var _row_width: Dictionary[StringName, int] = {}


func _ready() -> void:
	var tier: int = 1
	for argument: String in OS.get_cmdline_user_args():
		if argument.begins_with("--tier="):
			tier = int(argument.get_slice("=", 1))
		elif argument.begins_with("--player-level="):
			player_level = int(argument.get_slice("=", 1))
	_build_stage()
	build(tier)
	frame_all()


func _process(_delta: float) -> void:
	# The camera projects nothing until the viewport has drawn its first frame.
	if Engine.get_process_frames() > 2:
		update_overlays()


## The variants shown for [param tier] (1 = levels 1 to 10; 0 = all the bestiary): those that scale with level, sorted by the
## order of the rows and then by rank and name.
static func variants_of_tier(tier: int) -> Array[NpcDefinition]:
	var found: Array[NpcDefinition] = []
	for id: StringName in NpcCatalog.ids():
		var definition: NpcDefinition = NpcCatalog.get_definition(id)
		if definition == null or not definition.scales_with_level:
			continue
		if tier == 1 and definition.level_min > TIER_ONE_MAX_LEVEL:
			continue
		found.append(definition)
	found.sort_custom(func(a: NpcDefinition, b: NpcDefinition) -> bool:
		var fa: int = ROW_ORDER.find(row_of(a))
		var fb: int = ROW_ORDER.find(row_of(b))
		if fa != fb:
			return fa < fb
		if a.rank != b.rank:
			return a.rank < b.rank
		return String(a.id) < String(b.id))
	return found


## The row a variant stands in.
static func row_of(definition: NpcDefinition) -> StringName:
	return &"creatures" if CREATURE_FAMILIES.has(definition.family) else definition.family


## Places the variants of [param tier] and their plates.
func build(tier: int = 1) -> void:
	clear()
	var names_en: Dictionary = _names_in("en")
	var names_es: Dictionary = _names_in("es")
	for definition: NpcDefinition in variants_of_tier(tier):
		var entry := Entry.new()
		entry.definition = definition
		var row_name: StringName = row_of(definition)
		var row: int = _rows.find(row_name)
		if row < 0:
			_rows.append(row_name)
			row = _rows.size() - 1
		entry.row = row
		entry.column = int(_row_width.get(row_name, 0))
		_row_width[row_name] = entry.column + 1
		entry.name_en = names_en[definition.id]
		entry.name_es = names_es[definition.id]
		entries.append(entry)
	for entry: Entry in entries:
		_place(entry)


## Removes everything that [method build] placed.
func clear() -> void:
	for entry: Entry in entries:
		if is_instance_valid(entry.body):
			entry.body.queue_free()
		if is_instance_valid(entry.plate):
			entry.plate.queue_free()
		if is_instance_valid(entry.caption):
			entry.caption.queue_free()
	entries.clear()
	_rows.clear()
	_row_width.clear()


## The entry of variant [param id], or null.
func get_entry(id: StringName) -> Entry:
	for entry: Entry in entries:
		if entry.definition.id == id:
			return entry
	return null


## The row families, in order.
func get_rows() -> Array[StringName]:
	return _rows.duplicate()


## Position of the variant on the stage.
func slot_position(row: int, column: int, columns: int) -> Vector3:
	return Vector3((float(column) - float(columns - 1) * 0.5) * COLUMN_SPACING, 0.0, float(row) * ROW_SPACING)


## Camera over the whole stage, with every row visible and only the plates (no captions).
func frame_all() -> void:
	_show_rows(&"", false)
	var widest: int = 1
	for family: StringName in _row_width:
		widest = maxi(widest, int(_row_width[family]))
	var depth: float = float(maxi(_rows.size() - 1, 0)) * ROW_SPACING
	var width: float = float(widest) * COLUMN_SPACING
	var center := Vector3(0.0, 0.9, depth * 0.5)
	var distance: float = maxf(width * 0.62, depth * 1.2) + 4.0
	_aim(center + Vector3(0.0, distance * 0.62, distance * 0.78), center)


## Camera in front of row [param family], with the others hidden and the captions on: its variants at the size of a portrait.
func frame_row(family: StringName) -> void:
	var row: int = _rows.find(family)
	if row < 0:
		return
	_show_rows(family, true)
	var columns: int = int(_row_width[family])
	var center := Vector3(0.0, 1.1, float(row) * ROW_SPACING)
	var distance: float = maxf(float(columns) * COLUMN_SPACING * 0.85, 7.5)
	_aim(center + Vector3(0.0, 1.4, distance), center)


## Shows only the row [param only] (all of them if it is empty) and the captions if [param captions].
func _show_rows(only: StringName, captions: bool) -> void:
	for entry: Entry in entries:
		var shown: bool = only == &"" or row_of(entry.definition) == only
		entry.body.visible = shown
		entry.plate.modulate.a = 1.0 if shown else 0.0
		entry.caption.modulate.a = 1.0 if shown and captions else 0.0


## Moves the plates and captions over their bodies (call it after moving the camera).
func update_overlays() -> void:
	if camera == null or not camera.is_inside_tree():
		return
	for entry: Entry in entries:
		if not is_instance_valid(entry.plate) or not is_instance_valid(entry.body):
			continue
		var head: Vector3 = entry.body.global_position + Vector3(0.0, _head_height(entry), 0.0)
		entry.plate.visible = not camera.is_position_behind(head)
		entry.plate.place(camera.unproject_position(head))
		var foot: Vector2 = camera.unproject_position(entry.body.global_position)
		entry.caption.position = foot + Vector2(-entry.caption.size.x * 0.5, 6.0)


# Height over the feet at which the plate floats: a creature's back, a humanoid's head.
func _head_height(entry: Entry) -> float:
	var spec: NpcVisualCatalog.Spec = entry.spec
	if spec == null:
		return HEAD_HEIGHT
	if spec.is_creature():
		return (spec.leg_height + spec.body_height * 1.6) * spec.scale + 0.35
	return HEAD_HEIGHT * spec.scale


func _aim(from: Vector3, target: Vector3) -> void:
	camera.global_position = from
	camera.look_at(target, Vector3.UP)


func _place(entry: Entry) -> void:
	var definition: NpcDefinition = entry.definition
	var columns: int = int(_row_width.get(row_of(definition), 1))
	var body: PlayerCharacter = PLAYER_SCENE.instantiate() as PlayerCharacter
	body.name = "Variant_%s" % definition.id
	add_child(body)
	body.collision_layer = 0
	body.collision_mask = 0
	body.set_physics_process(false)
	body.position = slot_position(entry.row, entry.column, maxi(columns, 1))
	body.yaw = PI
	body.grounded = true
	entry.body = body
	entry.spec = NpcVisualCatalog.spec_for(definition)
	var weapon_id: int = CombatCatalog.weapon_id(definition.weapon_id)
	body.combat.weapon_id = weapon_id
	if entry.spec != null:
		entry.look = NpcVisualCatalog.install(body, entry.spec)
	else:
		entry.look = HumanoidVisual.install_replacing_placeholder(body)
	var humanoid: HumanoidVisual = entry.look as HumanoidVisual
	if humanoid != null:
		humanoid.get_animator().set_remote_source(Callable(self, "_idle_action"), func() -> int: return weapon_id)
	var plate := Nameplate.new()
	_plates_layer.add_child(plate)
	var level: int = NpcStats.level_for(definition, 0)
	plate.configure(definition.id.hash(), entry.name_en if L10n.language() == "en" else entry.name_es,
			Color(0.85, 0.85, 0.85), true, true, 1.0, false, 1.0)
	var subtitle: String = NpcText.title_of(NpcCatalog.number_of(definition.id))
	if subtitle.is_empty():
		subtitle = NpcText.rank_label(definition.rank)
	plate.set_npc(level, definition.rank, player_level, subtitle)
	entry.plate = plate
	var caption := Label.new()
	caption.text = "%s\n%s\nLv %d-%d  %s" % [entry.name_en, entry.name_es, definition.level_min, definition.level_max,
			String(definition.visual_id)]
	caption.add_theme_font_size_override("font_size", 14)
	caption.add_theme_color_override("font_color", Color(0.96, 0.96, 0.9))
	caption.add_theme_color_override("font_outline_color", Color(0.0, 0.0, 0.0))
	caption.add_theme_constant_override("outline_size", 6)
	caption.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	_plates_layer.add_child(caption)
	entry.caption = caption


func _idle_action() -> int:
	return 0


# Translated names of every variant in [param code], leaving the language as it was.
static func _names_in(code: String) -> Dictionary:
	var previous: String = L10n.forced()
	L10n.force(code)
	var names: Dictionary = {}
	for id: StringName in NpcCatalog.ids():
		var definition: NpcDefinition = NpcCatalog.get_definition(id)
		if definition != null:
			names[id] = NpcText.name_of(NpcCatalog.number_of(id), definition.display_name)
	L10n.force(previous)
	return names


func _build_stage() -> void:
	var environment_resource: Environment = load("res://assets/environments/vado_gris_frontier.tres") as Environment
	var world_environment := WorldEnvironment.new()
	world_environment.environment = environment_resource
	add_child(world_environment)
	var sun := DirectionalLight3D.new()
	sun.rotation_degrees = Vector3(-48.0, -28.0, 0.0)
	sun.shadow_enabled = true
	add_child(sun)
	var floor_mesh := MeshInstance3D.new()
	var plane := BoxMesh.new()
	plane.size = Vector3(80.0, 0.2, 60.0)
	var floor_material := StandardMaterial3D.new()
	floor_material.albedo_color = Color(0.36, 0.4, 0.3)
	floor_material.roughness = 0.95
	plane.material = floor_material
	floor_mesh.mesh = plane
	floor_mesh.position = Vector3(0.0, -0.1, 12.0)
	add_child(floor_mesh)
	camera = Camera3D.new()
	camera.fov = 45.0
	camera.far = 200.0
	add_child(camera)
	camera.current = true
	_plates_layer = CanvasLayer.new()
	add_child(_plates_layer)
