class_name LevelUpBurst
extends Node3D
## The golden flash over a character that levels up (UI-71): a ring of light that climbs the body from the feet to above
## the head, a column of sparks rising with it and a brief warm light on the ground around.
## [br][br]
## It is a child of the character that levels up, so it follows them: of the local [PlayerCharacter] for the player's own
## level up and of the [member RemotePlayerView.get_body] of an ally for the ones the server shows to their realm (the
## LEVEL_UP event reaches only the owner and their realm: an enemy never gets it, so an enemy never sees the flash).
## [method spawn_on] creates it and it frees itself when its [constant LIFETIME] ends.
## [br][br]
## [b]Light effects.[/b] The whole effect (the emissive ring, the glowing sparks and the light) hangs from this node, which is in
## the node group [constant GROUP]: the option that turns the light effects off ([code]get_nodes_in_group[/code]) switches
## it off by hiding that node, and [method spawn_on] does not create it while the option is off
## ([member enabled]). Time is driven by [method advance] (tests call it with exact steps). Client only.

## Group of the nodes that are light effects (the "light effects" option hides them).
const GROUP: StringName = &"light_effects"
const LIFETIME: float = 1.8
const RING_RISE_SECONDS: float = 1.1
const RING_RADIUS: float = 0.75
## Heights (m) the ring climbs between.
const RING_FROM: float = 0.05
const RING_TO: float = 2.2
const FLASH_ENERGY: float = 2.6
const FLASH_SECONDS: float = 0.9
const GOLD: Color = Color(1.0, 0.8, 0.3, 1.0)
const SPARK_COUNT: int = 48

## false: no effect is created (the option to turn light effects off; set by whoever applies the settings).
static var enabled: bool = true

var _age: float = 0.0
var _ring: MeshInstance3D = null
var _ring_material: StandardMaterial3D = null
var _sparks: CPUParticles3D = null
var _light: OmniLight3D = null


## Creates the flash as a child of [param parent] (a character) and returns it; null if [member enabled] is false or
## [param parent] is not valid.
static func spawn_on(parent: Node3D) -> LevelUpBurst:
	if not enabled or not is_instance_valid(parent):
		return null
	var burst := LevelUpBurst.new()
	parent.add_child(burst)
	return burst


func _init() -> void:
	name = "LevelUpBurst"
	add_to_group(GROUP)
	_ring_material = StandardMaterial3D.new()
	_ring_material.shading_mode = BaseMaterial3D.SHADING_MODE_UNSHADED
	_ring_material.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	_ring_material.blend_mode = BaseMaterial3D.BLEND_MODE_ADD
	_ring_material.albedo_color = GOLD
	_ring_material.emission_enabled = true
	_ring_material.emission = GOLD
	_ring_material.emission_energy_multiplier = 2.0
	_ring_material.cull_mode = BaseMaterial3D.CULL_DISABLED
	var torus := TorusMesh.new()
	torus.inner_radius = RING_RADIUS - 0.045
	torus.outer_radius = RING_RADIUS
	torus.rings = 40
	torus.ring_segments = 8
	_ring = MeshInstance3D.new()
	_ring.mesh = torus
	_ring.material_override = _ring_material
	_ring.cast_shadow = GeometryInstance3D.SHADOW_CASTING_SETTING_OFF
	add_child(_ring)
	_sparks = _make_sparks()
	add_child(_sparks)
	_light = OmniLight3D.new()
	_light.light_color = GOLD
	_light.light_energy = FLASH_ENERGY
	_light.omni_range = 7.0
	_light.shadow_enabled = false
	_light.position = Vector3(0.0, 1.0, 0.0)
	add_child(_light)


func _ready() -> void:
	_sparks.emitting = true
	_apply()


func _process(delta: float) -> void:
	advance(delta)


## Advances the animation by [param delta] seconds; at the end of its life it frees itself.
func advance(delta: float) -> void:
	_age += delta
	if _age >= LIFETIME:
		if is_inside_tree():
			queue_free()
		return
	_apply()


## Seconds since it started.
func get_age() -> float:
	return _age


## true once its life is over.
func is_finished() -> bool:
	return _age >= LIFETIME


## Height (m) of the ring now.
func get_ring_height() -> float:
	return lerpf(RING_FROM, RING_TO, clampf(_age / RING_RISE_SECONDS, 0.0, 1.0))


func get_light() -> OmniLight3D:
	return _light


func get_ring() -> MeshInstance3D:
	return _ring


func get_sparks() -> CPUParticles3D:
	return _sparks


func _apply() -> void:
	var rise: float = clampf(_age / RING_RISE_SECONDS, 0.0, 1.0)
	_ring.position = Vector3(0.0, get_ring_height(), 0.0)
	# The ring opens a little as it climbs and fades out toward the top.
	var spread: float = lerpf(0.85, 1.25, rise)
	_ring.scale = Vector3(spread, 1.0, spread)
	_ring_material.albedo_color.a = clampf(1.0 - rise * rise, 0.0, 1.0)
	_ring_material.emission_energy_multiplier = lerpf(2.4, 0.4, rise)
	_ring.visible = rise < 1.0
	_light.light_energy = FLASH_ENERGY * clampf(1.0 - _age / FLASH_SECONDS, 0.0, 1.0)
	_light.visible = _light.light_energy > 0.01


func _make_sparks() -> CPUParticles3D:
	var sparks := CPUParticles3D.new()
	sparks.amount = SPARK_COUNT
	sparks.lifetime = 1.3
	sparks.one_shot = true
	sparks.explosiveness = 0.35
	sparks.emitting = false
	sparks.local_coords = false
	sparks.emission_shape = CPUParticles3D.EMISSION_SHAPE_SPHERE_SURFACE
	sparks.emission_sphere_radius = 0.55
	sparks.direction = Vector3.UP
	sparks.spread = 18.0
	sparks.gravity = Vector3(0.0, 0.6, 0.0)
	sparks.initial_velocity_min = 1.2
	sparks.initial_velocity_max = 2.6
	sparks.scale_amount_min = 0.5
	sparks.scale_amount_max = 1.0
	sparks.position = Vector3(0.0, 0.2, 0.0)
	var quad := QuadMesh.new()
	quad.size = Vector2(0.07, 0.07)
	var material := StandardMaterial3D.new()
	material.shading_mode = BaseMaterial3D.SHADING_MODE_UNSHADED
	material.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	material.blend_mode = BaseMaterial3D.BLEND_MODE_ADD
	material.billboard_mode = BaseMaterial3D.BILLBOARD_ENABLED
	material.vertex_color_use_as_albedo = true
	material.albedo_color = GOLD
	material.emission_enabled = true
	material.emission = GOLD
	material.emission_energy_multiplier = 2.0
	quad.material = material
	sparks.mesh = quad
	var fade := Gradient.new()
	fade.set_color(0, Color(1.0, 0.95, 0.7, 1.0))
	fade.set_color(1, Color(1.0, 0.6, 0.15, 0.0))
	sparks.color_ramp = fade
	sparks.cast_shadow = GeometryInstance3D.SHADOW_CASTING_SETTING_OFF
	return sparks
