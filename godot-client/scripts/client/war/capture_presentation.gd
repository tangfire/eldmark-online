class_name CapturePresentation
extends Node
## The capture of a fort as an event you can follow without reading the interface (ART-17, client only). It listens to the
## fortress view ([signal FortressView.state_changed], which fires at the draw tick) and puts together four things:
## [br]- the [GateDamageView]: the gate goes through three damage states, throws splinters and dust at each hit and falls;
## [br]- the [CaptureRing] on the ground at the capture circle: it fills with the capturing realm's color, blinks if contested
## and is hidden outside the VULNERABLE and CAPTURING phases;
## [br]- the [b]banners[/b] (their cloth only): they go down when the capture starts and come back up with the new color (the one
## [FortressView] paints at the change of owner) when it ends, with an ease in and out;
## [br]- the [b]horn[/b] ([method horn_group]): exactly one per client at each change of owner, with no position, through
## the [AudioDirector]. The realm that captures hears its [code]horn_fort_won[/code], the one that loses hears its
## [code]horn_fort_lost[/code] and the rest hear the [code]won[/code] of the realm that captured, to recognize its timbre. On a
## reset to neutral only the previous owner hears its [code]lost[/code].
## [br][br]
## Mounted by [WarHud]. The option [constant DISABLE_ARG] (a user argument) turns the whole thing off, to record "before" captures
## in the quality bench. It does not touch the simulation or the shared scenes.

## User argument that disables the presentation (the quality bench's "before" captures).
const DISABLE_ARG: String = "--no-capture-presentation"
## Seconds the banners take to go down or up, the travel (m) of a mast's cloth and the least height (m) its lower edge keeps above
## the foot of the mast.
const BANNER_SECONDS: float = 1.1
const BANNER_TRAVEL: float = 2.0
const GROUND_CLEARANCE: float = 0.3
## Name of the nodes that are cloth (the masts' wood is named differently and does not move).
const CLOTH_NODE: StringName = &"Estandarte"
## Instance parameter of the keep's cloth shader that slides its hangings, and the property that reads it.
const LOWERING_PARAMETER: StringName = &"lowering"
const LOWERING_PROPERTY: String = "instance_shader_parameters/lowering"
## Priority bonus (m) so that the horn never loses its voice.
const HORN_PRIORITY: float = 1000.0

## The horn of group [param group] was played (one per change of owner).
signal horn_played(group: StringName)

var _view: FortressView = null
var _own_realm: int = NetProtocol.Realm.NONE
var _gate_damage: GateDamageView = null
var _rings: Dictionary[int, CaptureRing] = {}
var _horns: int = 0
# Per fort: server tick of the last change of owner that got its horn.
var _horn_tick: Dictionary[int, int] = {}
# Banners: current lowering (0 up, 1 down) and where it is heading, per fortress.
var _lowering: Dictionary[int, float] = {}
var _lowering_target: Dictionary[int, float] = {}
# Base local position and drop (local vector) of each banner mesh, by instance id.
var _banner_base: Dictionary[int, Vector3] = {}
var _banner_drop: Dictionary[int, Vector3] = {}


func _init() -> void:
	name = "CapturePresentation"


func _process(delta: float) -> void:
	_advance_banners(delta)


func _exit_tree() -> void:
	if is_instance_valid(_view) and _view.state_changed.is_connected(_on_state_changed):
		_view.state_changed.disconnect(_on_state_changed)


## Connects to [param view] and starts presenting. [param own_realm] is the realm code of this client (it decides which horn it
## hears). Returns false (and does nothing) if the presentation is turned off with [constant DISABLE_ARG].
func bind(view: FortressView, own_realm: int) -> bool:
	if OS.get_cmdline_user_args().has(DISABLE_ARG):
		return false
	_view = view
	_own_realm = own_realm
	_gate_damage = GateDamageView.new()
	add_child(_gate_damage)
	_gate_damage.bind(view)
	view.state_changed.connect(_on_state_changed)
	view.fortress_added.connect(_on_fortress_added)
	for net_id: int in view.get_fortress_ids():
		_on_fortress_added(net_id)
	return true


## Name of the horn sound group that a client of realm [param own_realm] hears when a fort goes from owner
## [param previous_owner] to [param new_owner] (realm codes, 0 = neutral), or an empty name if it hears none:
## [br]- the realm that captures (it is the new owner): its [code]horn_fort_won_<realm>[/code];
## [br]- the realm that loses it: its [code]horn_fort_lost_<realm>[/code];
## [br]- everyone else: the [code]horn_fort_won[/code] of the realm that captured;
## [br]- a reset to neutral: only the previous owner, its [code]lost[/code].
static func horn_group(own_realm: int, previous_owner: int, new_owner: int) -> StringName:
	if new_owner == previous_owner:
		return &""
	if new_owner == RealmCatalog.NEUTRAL_CODE:
		if previous_owner != RealmCatalog.NEUTRAL_CODE and own_realm == previous_owner and RealmCatalog.is_realm_code(own_realm):
			return StringName("horn_fort_lost_%s" % RealmCatalog.id_of_code(own_realm))
		return &""
	if not RealmCatalog.is_realm_code(new_owner):
		return &""
	if previous_owner != RealmCatalog.NEUTRAL_CODE and own_realm == previous_owner and own_realm != new_owner \
			and RealmCatalog.is_realm_code(own_realm):
		return StringName("horn_fort_lost_%s" % RealmCatalog.id_of_code(own_realm))
	return StringName("horn_fort_won_%s" % RealmCatalog.id_of_code(new_owner))


## Horns this client has played.
func get_horn_count() -> int:
	return _horns


func get_gate_damage() -> GateDamageView:
	return _gate_damage


## Ring of the fort [param net_id] (null if it has none yet).
func get_ring(net_id: int) -> CaptureRing:
	return _rings.get(net_id)


## Banner lowering of the fort (0 all the way up, 1 all the way down).
func get_lowering(net_id: int) -> float:
	return _lowering.get(net_id, 0.0)


## Where the banners are heading (0 up, 1 down).
func get_lowering_target(net_id: int) -> float:
	return _lowering_target.get(net_id, 0.0)


## Sets the banner lowering by hand, without the tween (tests and the first frame of a capture already under way).
func set_lowering(net_id: int, amount: float) -> void:
	_lowering[net_id] = clampf(amount, 0.0, 1.0)
	_lowering_target[net_id] = _lowering[net_id]
	_apply_lowering(net_id)


func _on_fortress_added(net_id: int) -> void:
	if _rings.has(net_id):
		return
	var ring := CaptureRing.new()
	add_child(ring)
	ring.bind(_view, net_id)
	_rings[net_id] = ring


func _on_state_changed(net_id: int, state: FortressState, previous: FortressState) -> void:
	_on_fortress_added(net_id)
	var ring: CaptureRing = _rings[net_id]
	ring.apply_state(state, _view.get_progress_fraction_now(net_id), previous == null)
	var capturing: bool = state.phase == FortressState.Phase.CAPTURING
	if previous == null:
		# First state seen (the client just arrived): banners go straight to where they belong.
		set_lowering(net_id, 1.0 if capturing else 0.0)
		return
	if capturing:
		_lowering_target[net_id] = 1.0
	else:
		_lowering_target[net_id] = 0.0
	if state.owner != previous.owner:
		# A draw tick that jumps back across a change of owner shows the old state again and then the new one again: only a
		# change newer than the last one that sounded gets its horn.
		var change_tick: int = _view.get_displayed_tick(net_id)
		if change_tick > _horn_tick.get(net_id, -1) or change_tick < 0:
			_horn_tick[net_id] = maxi(change_tick, _horn_tick.get(net_id, -1))
			_play_horn(horn_group(_own_realm, previous.owner, state.owner))


func _play_horn(group: StringName) -> void:
	if group == &"":
		return
	_horns += 1
	var director: AudioDirector = AudioDirector.get_instance()
	var stream: AudioStream = CombatSoundBank.stream_of(group)
	if director != null and stream != null:
		director.play_ui(stream, CombatSoundBank.volume_db_of(group), 1.0, HORN_PRIORITY)
	horn_played.emit(group)


func _advance_banners(delta: float) -> void:
	for net_id: int in _lowering_target:
		var target: float = _lowering_target[net_id]
		var current: float = _lowering.get(net_id, 0.0)
		if is_equal_approx(current, target):
			continue
		_lowering[net_id] = move_toward(current, target, delta / BANNER_SECONDS)
		_apply_lowering(net_id)


# Puts the banners of a fort at the lowering it has now (eased). Only the cloths move: the wooden masts (they also carry the
# faction color, so the fort view links them) and the pennant on the keep's roof stay where they are. The keep's cloth is a
# single mesh with the hangings and the pennant, so its shader slides the hangings (instance parameter [code]lowering[/code]);
# the cloth of a mast is a mesh of its own and moves as a node, a fixed travel capped so its lower edge stays above the ground.
func _apply_lowering(net_id: int) -> void:
	if not is_instance_valid(_view):
		return
	var amount: float = smoothstep(0.0, 1.0, _lowering.get(net_id, 0.0))
	for mesh: MeshInstance3D in cloths_in(_view.get_banners(net_id)):
		if mesh.get(LOWERING_PROPERTY) != null:
			mesh.set_instance_shader_parameter(LOWERING_PARAMETER, amount)
			continue
		var key: int = mesh.get_instance_id()
		if not _banner_base.has(key):
			_banner_base[key] = mesh.position
			_banner_drop[key] = drop_for(mesh)
		mesh.position = _banner_base[key] + _banner_drop[key] * amount


## The meshes of [param meshes] that are cloth. The fort view links every banner mesh that carries the faction color, and a mast's
## wooden material declares it too, so the masts are filtered out by name here.
static func cloths_in(meshes: Array[MeshInstance3D]) -> Array[MeshInstance3D]:
	var cloths: Array[MeshInstance3D] = []
	for mesh: MeshInstance3D in meshes:
		if is_instance_valid(mesh) and mesh.name == CLOTH_NODE:
			cloths.append(mesh)
	return cloths


## Local vector that takes the cloth mesh [param mesh] down: [constant BANNER_TRAVEL] metres, capped so that its lower edge ends
## [constant GROUND_CLEARANCE] above the base of what it hangs from (the parent's origin, the foot of the mast).
static func drop_for(mesh: MeshInstance3D) -> Vector3:
	var inside: bool = mesh.is_inside_tree()
	var box: AABB = (mesh.global_transform * mesh.get_aabb()) if inside else mesh.get_aabb()
	var parent: Node3D = mesh.get_parent() as Node3D
	var floor_y: float = parent.global_position.y if parent != null and parent.is_inside_tree() else 0.0
	var travel: float = clampf(box.position.y - floor_y - GROUND_CLEARANCE, 0.0, BANNER_TRAVEL)
	var world_drop := Vector3(0.0, -travel, 0.0)
	if parent != null and parent.is_inside_tree():
		return parent.global_transform.basis.inverse() * world_drop
	return world_drop
