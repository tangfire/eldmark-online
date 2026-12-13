class_name WeaponVisualDefinition
extends Resource
## What a weapon looks like in the character's hands (ART-65, docs/art.md section 6.2): one resource per
## weapon family in [code]data/visual/weapons/<family>.tres[/code]. [WeaponProps] reads it instead of
## keeping constants per weapon. Client only: the server never loads it.

## Folder of the definitions.
const DIR: String = "res://data/visual/weapons"
## Family shown for any weapon with no definition of its own (the NPCs' weapons, for one).
const FALLBACK: StringName = &"sword_shield"
## Props a hand can carry.
const PROP_NONE: StringName = &""
const PROP_SWORD: StringName = &"sword"
const PROP_SHIELD: StringName = &"shield"
const PROP_BOW: StringName = &"bow"

## Weapon id of the combat catalog this definition belongs to.
@export var weapon_id: StringName
## What the right hand holds ([constant PROP_SWORD] or [constant PROP_NONE]) and the left one
## ([constant PROP_SHIELD], [constant PROP_BOW] or [constant PROP_NONE]).
@export var main_hand_prop: StringName = PROP_NONE
@export var off_hand_prop: StringName = PROP_NONE
## Bones the two props hang from (the hand sockets of the skeleton).
@export var main_hand_socket: StringName = &"RightHand"
@export var off_hand_socket: StringName = &"LeftHand"
## Model variants of the main-hand prop: variant (the base one and one per realm) to GLB path.
@export var models: Dictionary = {}
## Variant shown until a realm is chosen.
@export var base_variant: StringName = &"base"
## Grip in hand space: rotation (degrees) and offset (m) that bring the model's grip to the palm, and
## the roll (degrees) about the model's own axis.
@export var grip_rotation_deg: Vector3 = Vector3.ZERO
@export var grip_offset: Vector3 = Vector3.ZERO
@export var roll_deg: float = 0.0
## Empty markers of the model that the swing trail follows (start of the edge and tip).
@export var trail_base_marker: StringName = &"TrailBase"
@export var trail_tip_marker: StringName = &"TrailTip"
## Names of the two meshes of the model, and the distance (m) and margin where the detailed one gives way.
@export var lod0_name: StringName = &"Sword_LOD0"
@export var lod1_name: StringName = &"Sword_LOD1"
@export var lod_distance_m: float = 14.0
@export var lod_margin_m: float = 1.5

static var _cache: Dictionary[StringName, WeaponVisualDefinition] = {}


## The definition of weapon [param id], or the one of [constant FALLBACK] if it has none. Null only if
## even the fallback is missing.
static func for_weapon(id: StringName) -> WeaponVisualDefinition:
	if _cache.has(id):
		return _cache[id]
	var found: WeaponVisualDefinition = _load(id)
	if found == null and id != FALLBACK:
		found = for_weapon(FALLBACK)
	_cache[id] = found
	return found


## true if [param id] has a definition of its own.
static func has_definition(id: StringName) -> bool:
	return ResourceLoader.exists("%s/%s.tres" % [DIR, id])


## Forgets the loaded definitions (tests).
static func clear_cache() -> void:
	_cache.clear()


## Path of the model of [param variant], or the base one if there is no such variant.
func model_path(variant: StringName) -> String:
	if models.has(variant):
		return String(models[variant])
	return String(models.get(base_variant, ""))


## true if [param variant] is one of this weapon's variants.
func has_variant(variant: StringName) -> bool:
	return models.has(variant)


static func _load(id: StringName) -> WeaponVisualDefinition:
	var path: String = "%s/%s.tres" % [DIR, id]
	if not ResourceLoader.exists(path):
		return null
	return ResourceLoader.load(path) as WeaponVisualDefinition
