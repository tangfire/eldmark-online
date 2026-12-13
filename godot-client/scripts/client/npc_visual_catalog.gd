class_name NpcVisualCatalog
extends RefCounted
## What an NPC variant looks like (ART-77, docs/npcs.md section 9, client only): its [member NpcDefinition.visual_id] points
## to a [Spec] that says whether it is a humanoid (the Quaternius body with a recolor, scale and weapon of its own, through
## an [NpcVisualProfile]) or a creature (the model of ART-78 driven by a [CreatureVisualDriver] when the spec has one, and
## a provisional [CreatureMarker] otherwise). The rank adds a little size (an elite is taller than a normal). The server
## never loads this: the SPAWN only carries the definition number, and the client looks the rest up here.
## [br][br]
## A definition without [code]visual_id[/code] (the five NPCs of Vado Gris) has no spec: it keeps the look its combat weapon
## gives it ([NpcVisualProfile.for_weapon]).

enum Kind { HUMANOID, CREATURE }

## Scale a rank adds to the model, by [enum NpcDefinition.Rank] (0 passive, 1 normal ... 7 world boss).
const RANK_SCALE: Array[float] = [1.0, 1.0, 1.04, 1.08, 1.1, 1.18, 1.3, 1.45]

## The look of one visual id.
class Spec:
	extends RefCounted

	var id: StringName = &""
	var kind: int = Kind.HUMANOID
	## Scale of the whole model (already includes the rank when it comes from [method NpcVisualCatalog.spec_for]).
	var scale: float = 1.0
	## Humanoid: the profile applied to the body (tint, saturation, glow, shield, weapon size, stance).
	var profile: NpcVisualProfile = null
	## Creature: fur and accent colors, and the size of the box body in meters.
	var color: Color = Color.GRAY
	var accent: Color = Color.WHITE
	var body_length: float = 1.2
	var body_width: float = 0.5
	var body_height: float = 0.55
	var leg_height: float = 0.4
	## Creature with a model (ART-78): the scene that draws it instead of the marker, its fur variant and the
	## scale applied to it (the model is authored at its natural size; this keeps the footprint of the marker).
	var scene_path: String = ""
	var variant: StringName = &"gray"
	var scene_scale: float = 1.0
	## Creature extra: [code]tusks[/code], [code]antlers[/code], [code]mane[/code] or empty.
	var feature: StringName = &""
	## Creature size class, as the body of docs/npcs.md section 8.1: small or large.
	var large: bool = false

	func is_creature() -> bool:
		return kind == Kind.CREATURE


static var _specs: Dictionary[StringName, Spec] = {}


## The visual ids the catalog knows.
static func ids() -> Array[StringName]:
	_ensure()
	var found: Array[StringName] = []
	found.assign(_specs.keys())
	found.sort()
	return found


## The spec of [param visual_id] at its base size, or null if there is none.
static func get_spec(visual_id: StringName) -> Spec:
	_ensure()
	return _specs.get(visual_id)


## The spec of variant [param definition] with the size its rank gives, or null if it has no [code]visual_id[/code] or it is
## unknown (the caller keeps the look of its weapon).
static func spec_for(definition: NpcDefinition) -> Spec:
	if definition == null or definition.visual_id.is_empty():
		return null
	var base: Spec = get_spec(definition.visual_id)
	if base == null:
		return null
	var spec := Spec.new()
	spec.id = base.id
	spec.kind = base.kind
	spec.profile = base.profile
	spec.color = base.color
	spec.accent = base.accent
	spec.body_length = base.body_length
	spec.body_width = base.body_width
	spec.body_height = base.body_height
	spec.leg_height = base.leg_height
	spec.scene_path = base.scene_path
	spec.variant = base.variant
	spec.scene_scale = base.scene_scale
	spec.feature = base.feature
	spec.large = base.large
	spec.scale = base.scale * RANK_SCALE[clampi(definition.rank, 0, RANK_SCALE.size() - 1)]
	if base.profile != null and spec.scale != base.profile.scale:
		# The profile carries the size of a humanoid: a copy with the rank's.
		var sized: NpcVisualProfile = _copy_profile(base.profile)
		sized.scale = spec.scale
		spec.profile = sized
	return spec


## The spec of the NPC with catalog number [param npc_def_id] (the SPAWN's), or null.
static func spec_for_number(npc_def_id: int) -> Spec:
	return spec_for(NpcCatalog.get_by_number(npc_def_id)) if npc_def_id > 0 else null


## Gives the [param body] the look of [param spec]: a humanoid gets the body with its profile, a creature its model
## driven by a [CreatureVisualDriver] when it has one and its [CreatureMarker] otherwise (and the humanoid placeholder
## goes away). Returns the node that draws it (a [HumanoidVisual], a [CreatureVisualDriver] or a [CreatureMarker]) or
## null if there is nothing to install.
static func install(body: PlayerCharacter, spec: Spec) -> Node3D:
	if body == null or spec == null:
		return null
	if spec.is_creature():
		var visual_root: Node = body.get_node_or_null(^"Visual")
		if visual_root == null:
			visual_root = Node3D.new()
			visual_root.name = "Visual"
			body.add_child(visual_root)
		for child: Node in visual_root.get_children():
			if child is MeshInstance3D:
				visual_root.remove_child(child)
				child.queue_free()
		var driver: CreatureVisualDriver = _install_model(visual_root, spec, body)
		if driver != null:
			return driver
		var marker: CreatureMarker = CreatureMarker.create(spec)
		visual_root.add_child(marker)
		marker.bind(body)
		return marker
	var visual: HumanoidVisual = HumanoidVisual.install_replacing_placeholder(body)
	if visual == null:
		return null
	visual.profile_override = spec.profile
	visual.apply_profile(spec.profile)
	return visual


## Installs the model of [param spec] (when it has one) under [param visual_root] and binds it to [param body]; null
## if the spec has no scene or it cannot be loaded, so that the caller falls back to the marker.
static func _install_model(visual_root: Node, spec: Spec, body: PlayerCharacter) -> CreatureVisualDriver:
	if spec.scene_path.is_empty() or not ResourceLoader.exists(spec.scene_path):
		return null
	var scene: PackedScene = load(spec.scene_path) as PackedScene
	var model: CreatureVisual = scene.instantiate() as CreatureVisual if scene != null else null
	if model == null:
		return null
	model.name = "CreatureVisual"
	model.variant = spec.variant
	model.scale = Vector3.ONE * spec.scale * spec.scene_scale
	var driver: CreatureVisualDriver = CreatureVisualDriver.create(model)
	visual_root.add_child(driver)
	driver.bind(body)
	return driver


static func _copy_profile(source: NpcVisualProfile) -> NpcVisualProfile:
	var copy := NpcVisualProfile.new()
	copy.id = source.id
	copy.scale = source.scale
	copy.tint = source.tint
	copy.saturation = source.saturation
	copy.eye_glow = source.eye_glow
	copy.eye_energy = source.eye_energy
	copy.shield = source.shield
	copy.weapon_scale = source.weapon_scale
	copy.stance = source.stance
	return copy


static func _ensure() -> void:
	if not _specs.is_empty():
		return
	# Humanoids: bandits, the Hollow and the Forsworn.
	_humanoid(&"bandit_swordsman", {&"tint": Color(1.1, 0.95, 0.8), &"saturation": 0.8})
	_humanoid(&"bandit_archer", {&"tint": Color(0.85, 1.0, 0.75), &"saturation": 0.8, &"scale": 0.97, &"shield": false})
	_humanoid(&"bandit_brute", {&"tint": Color(1.25, 0.8, 0.7), &"saturation": 0.85, &"scale": 1.12, &"shield": false,
			&"weapon_scale": 1.25})
	_humanoid(&"bandit_healer", {&"tint": Color(0.8, 1.1, 1.0), &"saturation": 0.75, &"scale": 0.95, &"shield": false})
	_humanoid(&"bandit_lieutenant", {&"tint": Color(0.9, 0.9, 1.2), &"saturation": 0.7, &"scale": 1.05, &"weapon_scale": 1.1})
	_humanoid(&"bandit_chief", {&"tint": Color(1.4, 0.75, 0.6), &"saturation": 0.6, &"scale": 1.12, &"shield": false,
			&"weapon_scale": 1.3})
	_humanoid(&"hollow", {&"tint": Color(1.95, 1.97, 1.82), &"saturation": 0.15, &"shield": false, &"stance": &"zombie",
			&"eye_glow": Color(0.45, 1.0, 0.78), &"eye_energy": 3.5})
	_humanoid(&"forsworn_zealot", {&"tint": Color(1.35, 0.8, 0.6), &"saturation": 0.7, &"eye_glow": Color(1.0, 0.55, 0.2),
			&"eye_energy": 2.0})
	_humanoid(&"forsworn_emberbinder", {&"tint": Color(1.5, 0.7, 0.5), &"saturation": 0.8, &"scale": 0.97, &"shield": false,
			&"eye_glow": Color(1.0, 0.7, 0.25), &"eye_energy": 3.5})
	_humanoid(&"forsworn_warden", {&"tint": Color(1.25, 0.85, 0.7), &"saturation": 0.6, &"scale": 1.06, &"weapon_scale": 1.15,
			&"eye_glow": Color(1.0, 0.5, 0.2), &"eye_energy": 1.5})
	# Creatures: the quadrupeds of tier 1. The wolves have a model (ART-78, scenes/creatures/wolf_visual.tscn) and
	# keep the marker's footprint through its scene_scale; the boar and the deer keep the provisional marker.
	_creature(&"wolf", {&"color": Color(0.5, 0.5, 0.54), &"accent": Color(0.95, 0.85, 0.35), &"length": 1.15, &"width": 0.42,
			&"height": 0.48, &"leg": 0.42, &"scene": "res://scenes/creatures/wolf_visual.tscn", &"variant": &"gray",
			&"scene_scale": 0.75})
	_creature(&"wolf_alpha", {&"color": Color(0.27, 0.27, 0.33), &"accent": Color(1.0, 0.45, 0.2), &"length": 1.25,
			&"width": 0.48, &"height": 0.54, &"leg": 0.46, &"scale": 1.2, &"feature": &"mane",
			&"scene": "res://scenes/creatures/wolf_visual.tscn", &"variant": &"ash", &"scene_scale": 0.75})
	_creature(&"boar", {&"color": Color(0.4, 0.27, 0.19), &"accent": Color(0.93, 0.9, 0.78), &"length": 1.05, &"width": 0.58,
			&"height": 0.58, &"leg": 0.3, &"feature": &"tusks"})
	_creature(&"deer", {&"color": Color(0.66, 0.5, 0.31), &"accent": Color(0.82, 0.74, 0.58), &"length": 1.25, &"width": 0.42,
			&"height": 0.55, &"leg": 0.75, &"feature": &"antlers", &"large": true})


static func _humanoid(id: StringName, fields: Dictionary) -> void:
	var spec := Spec.new()
	spec.id = id
	spec.kind = Kind.HUMANOID
	var profile := NpcVisualProfile.new()
	profile.id = id
	profile.scale = float(fields.get(&"scale", 1.0))
	profile.tint = fields.get(&"tint", Color.WHITE)
	profile.saturation = float(fields.get(&"saturation", 1.0))
	profile.eye_glow = fields.get(&"eye_glow", Color.WHITE)
	profile.eye_energy = float(fields.get(&"eye_energy", 0.0))
	profile.shield = bool(fields.get(&"shield", true))
	profile.weapon_scale = float(fields.get(&"weapon_scale", 1.0))
	profile.stance = fields.get(&"stance", &"shield")
	spec.profile = profile
	spec.scale = profile.scale
	_specs[id] = spec


static func _creature(id: StringName, fields: Dictionary) -> void:
	var spec := Spec.new()
	spec.id = id
	spec.kind = Kind.CREATURE
	spec.color = fields[&"color"]
	spec.accent = fields[&"accent"]
	spec.body_length = float(fields[&"length"])
	spec.body_width = float(fields[&"width"])
	spec.body_height = float(fields[&"height"])
	spec.leg_height = float(fields[&"leg"])
	spec.scale = float(fields.get(&"scale", 1.0))
	spec.feature = fields.get(&"feature", &"")
	spec.large = bool(fields.get(&"large", false))
	spec.scene_path = String(fields.get(&"scene", ""))
	spec.variant = fields.get(&"variant", &"gray")
	spec.scene_scale = float(fields.get(&"scene_scale", 1.0))
	_specs[id] = spec
