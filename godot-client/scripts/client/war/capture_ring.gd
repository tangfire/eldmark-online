class_name CaptureRing
extends Node3D
## Ring on the ground at a fort's capture circle (ART-17, client only): it makes a capture readable without looking at the
## interface. It sits at the center and radius [FortressView] gives ([method FortressView.get_circle_center] and
## [method FortressView.get_circle_radius]); a band along the edge fills clockwise with the color of the realm that is capturing
## according to the progress fraction ([method FortressView.get_progress_fraction_now]) and the disc inside fills from the center
## out. With the capture contested (also while the fort is only vulnerable) it blinks; outside the VULNERABLE and CAPTURING phases
## it is hidden: it fades out with the values it had (a completed capture fades out full, in the new owner's color).
## [br][br]
## The drawing is a flat plane with the shader [code]vfx_capture_ring.gdshader[/code], driven by uniforms, so the state it shows is
## exactly [member get_fill] and the rest of the getters. It is NOT in the [code]light_effects[/code] group on purpose: it is game
## information (who is capturing and whether it is contested), so the option that turns the light effects off must not hide it.

## Material of the ring (a copy per ring: its state is driven by uniforms).
const RING_MATERIAL: ShaderMaterial = preload("res://scenes/vfx/materials/capture_ring.tres")
## How high above the circle marker the plane floats (m), and the margin around the circle (m).
const LIFT: float = 0.07
const MARGIN: float = 0.7
## Seconds of the fade in and out.
const FADE_SECONDS: float = 0.35

var _view: FortressView = null
var _net_id: int = 0
var _mesh: MeshInstance3D = null
var _material: ShaderMaterial = null
var _placed: bool = false
var _wanted: bool = false
var _alpha: float = 0.0
var _fill: float = 0.0
var _contested: bool = false
var _color: Color = Color.WHITE


func _init() -> void:
	name = "CaptureRing"
	top_level = true


func _ready() -> void:
	_ensure_mesh()
	set_process(true)


## True if the ring is drawn in [param phase] (a [enum FortressState.Phase]): the circle is active only when the fort is
## vulnerable or being captured.
static func is_active_phase(phase: int) -> bool:
	return phase == FortressState.Phase.VULNERABLE or phase == FortressState.Phase.CAPTURING


## Fraction of the ring that is filled for [param state], given the capture progress [param progress_fraction] (0 to 1): the
## progress while capturing, 0 while the fort is only vulnerable.
static func fill_for(state: FortressState, progress_fraction: float) -> float:
	if state == null or state.phase != FortressState.Phase.CAPTURING:
		return 0.0
	return clampf(progress_fraction, 0.0, 1.0)


## Color of the fill: that of the realm that captures (the neutral gray while nobody does).
static func color_for(state: FortressState) -> Color:
	if state == null or state.capture_realm == 0:
		return UIPalette.faction_color_of_code(RealmCatalog.NEUTRAL_CODE)
	return UIPalette.faction_color_of_code(state.capture_realm)


## Follows the fort [param net_id] of [param view]: from now on it takes its center, radius and state every frame.
func bind(view: FortressView, net_id: int) -> void:
	_view = view
	_net_id = net_id
	_placed = false
	_ensure_mesh()
	_place()


## Sets what the ring shows from [param state] and the progress fraction. [param immediate] skips the fade (tests and the
## first frame).
func apply_state(state: FortressState, progress_fraction: float, immediate: bool = false) -> void:
	if state == null:
		_wanted = false
		return
	var was_wanted: bool = _wanted
	_wanted = is_active_phase(state.phase)
	if _wanted:
		_fill = fill_for(state, progress_fraction)
		_contested = state.contested
		_color = color_for(state)
	elif immediate:
		_fill = 0.0
		_contested = false
		_color = color_for(state)
	elif was_wanted and state.owner != RealmCatalog.NEUTRAL_CODE and state.phase == FortressState.Phase.CONSOLIDATING:
		# The capture just completed: the ring fades out full and in the new owner's color (the state no longer names a
		# capturing realm and its progress is back to 0). Whatever else ends it fades with the last values it had.
		_fill = 1.0
		_color = UIPalette.faction_color_of_code(state.owner)
		_contested = false
	if immediate:
		_alpha = 1.0 if _wanted else 0.0
	_push()


## true if the ring should be on screen (the phase asks for it), even if the fade has not finished.
func is_ring_visible() -> bool:
	return _wanted


## Fraction filled, from 0 to 1.
func get_fill() -> float:
	return _fill


## true if the ring blinks because the capture is contested.
func is_contested() -> bool:
	return _contested


## Color the ring fills with.
func get_fill_color() -> Color:
	return _color


## Radius of the circle that was drawn (0 if it has not been placed).
func get_ring_radius() -> float:
	return float(_material.get_shader_parameter(&"radius")) if _material != null and _placed else 0.0


## Opacity right now (0 hidden, 1 fully on).
func get_alpha() -> float:
	return _alpha


func _process(delta: float) -> void:
	if not is_instance_valid(_view):
		return
	if not _placed:
		_place()
	var state: FortressState = _view.get_displayed_state(_net_id)
	apply_state(state, _view.get_progress_fraction_now(_net_id))
	var step: float = delta / FADE_SECONDS
	_alpha = move_toward(_alpha, 1.0 if _wanted else 0.0, step)
	_push()


# Creates the plane and its material once.
func _ensure_mesh() -> void:
	if _mesh != null:
		return
	_material = RING_MATERIAL.duplicate() as ShaderMaterial
	_mesh = MeshInstance3D.new()
	_mesh.name = "Disc"
	_mesh.material_override = _material
	_mesh.cast_shadow = GeometryInstance3D.SHADOW_CASTING_SETTING_OFF
	_mesh.visible = false
	add_child(_mesh)


# Puts the plane at the circle of the fort, sized to its radius.
func _place() -> void:
	if not is_instance_valid(_view) or _material == null:
		return
	var center: Vector3 = _view.get_circle_center(_net_id)
	var radius: float = _view.get_circle_radius(_net_id)
	if center == Vector3.INF or radius <= 0.0:
		return
	var plane := PlaneMesh.new()
	plane.size = Vector2.ONE * (radius + MARGIN) * 2.0
	_mesh.mesh = plane
	_material.set_shader_parameter(&"radius", radius)
	global_position = center + Vector3(0.0, LIFT, 0.0)
	_placed = true


func _push() -> void:
	if _material == null:
		return
	_material.set_shader_parameter(&"fill", _fill)
	_material.set_shader_parameter(&"fill_color", _color)
	_material.set_shader_parameter(&"contested", 1.0 if _contested else 0.0)
	_material.set_shader_parameter(&"alpha", _alpha)
	if _mesh != null:
		_mesh.visible = _alpha > 0.005 and _placed
