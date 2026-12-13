class_name CreatureMarker
extends Node3D
## Provisional quadruped (ART-77, client only): a body of boxes with four legs that swing with the speed of its
## [PlayerCharacter], so that a wolf, a boar or a deer reads as one at 20 m until the own quadruped rigs of ART-78 arrive. It
## is built in code from a [NpcVisualCatalog.Spec] (size, fur color, accent), has no skeleton and no clips, and costs a few
## nodes. The front of the animal is -Z, like the humanoid's.
## [br][br]
## The capsule of the body and the hit boxes do not change (docs/npcs.md section 8.1: small 0.45 x 0.9, large 0.8 x 2.2);
## the marker only draws. A creature that dies lies on its side.

## Radians per second of the leg swing at one meter per second.
const SWING_RATE: float = 2.6
## Largest swing angle (radians).
const MAX_SWING: float = 0.7

var _spec: NpcVisualCatalog.Spec = null
var _legs: Array[Node3D] = []
var _phase: float = 0.0
var _body: PlayerCharacter = null
var _lying: bool = false


## Builds the creature of [param spec] and returns it. It is not in the tree.
static func create(spec: NpcVisualCatalog.Spec) -> CreatureMarker:
	var marker := CreatureMarker.new()
	marker.name = "CreatureMarker"
	marker._spec = spec
	marker._build()
	return marker


## The legs, front-left, front-right, back-left, back-right.
func get_legs() -> Array[Node3D]:
	return _legs


func get_spec() -> NpcVisualCatalog.Spec:
	return _spec


## Binds the marker to the body whose velocity drives the gait (the remote views write it every frame).
func bind(body: PlayerCharacter) -> void:
	_body = body


func _process(delta: float) -> void:
	if _body == null or not is_instance_valid(_body):
		return
	var dead: bool = _body.combat.action == CombatState.Action.DEAD
	if dead != _lying:
		_lying = dead
		rotation.z = deg_to_rad(90.0) if dead else 0.0
		position.y = _spec.body_height * 0.35 if dead else 0.0
	var speed: float = Vector2(_body.velocity.x, _body.velocity.z).length()
	if speed < 0.05 or dead:
		_phase = 0.0
		for leg: Node3D in _legs:
			leg.rotation.x = 0.0
		return
	_phase += delta * speed * SWING_RATE
	var amplitude: float = minf(speed * 0.18, MAX_SWING)
	for index: int in _legs.size():
		# Diagonal pairs move together.
		var sign_value: float = 1.0 if index == 0 or index == 3 else -1.0
		_legs[index].rotation.x = sin(_phase) * amplitude * sign_value


func _build() -> void:
	var fur: StandardMaterial3D = _material(_spec.color)
	var dark: StandardMaterial3D = _material(_spec.color.darkened(0.35))
	var accent: StandardMaterial3D = _material(_spec.accent)
	var length: float = _spec.body_length
	var height: float = _spec.body_height
	var width: float = _spec.body_width
	var leg_height: float = _spec.leg_height
	var torso_y: float = leg_height + height * 0.5
	_add_box(self, "Torso", Vector3(width, height, length), Vector3(0.0, torso_y, 0.0), fur)
	# Head, snout and ears at the front (-Z).
	var head_size: float = height * 0.8
	var head_at := Vector3(0.0, torso_y + height * 0.25, -length * 0.5 - head_size * 0.35)
	_add_box(self, "Head", Vector3(width * 0.8, head_size, head_size), head_at, fur)
	_add_box(self, "Snout", Vector3(width * 0.45, head_size * 0.45, head_size * 0.6),
			head_at + Vector3(0.0, -head_size * 0.15, -head_size * 0.6), dark)
	for side: float in [-1.0, 1.0]:
		_add_box(self, "Ear", Vector3(width * 0.12, head_size * 0.4, head_size * 0.18),
				head_at + Vector3(side * width * 0.28, head_size * 0.6, head_size * 0.1), dark)
		_add_box(self, "Eye", Vector3(width * 0.1, head_size * 0.1, head_size * 0.08),
				head_at + Vector3(side * width * 0.25, head_size * 0.12, -head_size * 0.5), accent)
	# Tail at the back.
	_add_box(self, "Tail", Vector3(width * 0.2, width * 0.2, length * 0.35),
			Vector3(0.0, torso_y + height * 0.2, length * 0.5 + length * 0.12), dark).rotation.x = deg_to_rad(-25.0)
	# Four legs, each on a pivot at the hip so that it swings.
	var leg_width: float = width * 0.28
	for index: int in 4:
		var front: bool = index < 2
		var left: bool = index % 2 == 0
		var pivot := Node3D.new()
		pivot.name = "Leg%d" % index
		pivot.position = Vector3((-1.0 if left else 1.0) * (width * 0.5 - leg_width * 0.5), leg_height,
				(-1.0 if front else 1.0) * length * 0.36)
		add_child(pivot)
		_add_box(pivot, "Shank", Vector3(leg_width, leg_height, leg_width), Vector3(0.0, -leg_height * 0.5, 0.0), dark)
		_legs.append(pivot)
	match _spec.feature:
		&"tusks":
			for side: float in [-1.0, 1.0]:
				_add_box(self, "Tusk", Vector3(width * 0.07, width * 0.07, head_size * 0.4),
						head_at + Vector3(side * width * 0.22, -head_size * 0.3, -head_size * 0.75), accent).rotation.x = deg_to_rad(-20.0)
		&"antlers":
			for side: float in [-1.0, 1.0]:
				var base: Vector3 = head_at + Vector3(side * width * 0.22, head_size * 0.8, head_size * 0.05)
				_add_box(self, "Antler", Vector3(width * 0.06, head_size * 1.1, width * 0.06), base + Vector3(side * 0.08, head_size * 0.4, 0.0), accent).rotation.z = deg_to_rad(-side * 18.0)
				_add_box(self, "Tine", Vector3(width * 0.05, head_size * 0.5, width * 0.05), base + Vector3(side * 0.18, head_size * 0.55, -0.06), accent).rotation.z = deg_to_rad(-side * 50.0)
		&"mane":
			_add_box(self, "Mane", Vector3(width * 1.1, height * 1.15, length * 0.28),
					Vector3(0.0, torso_y + height * 0.08, -length * 0.3), dark)
	scale = Vector3.ONE * _spec.scale


static func _add_box(parent: Node3D, node_name: String, size: Vector3, at: Vector3, material: Material) -> MeshInstance3D:
	var mesh := BoxMesh.new()
	mesh.size = size
	mesh.material = material
	var instance := MeshInstance3D.new()
	instance.name = node_name
	instance.mesh = mesh
	instance.position = at
	parent.add_child(instance)
	return instance


static func _material(color: Color) -> StandardMaterial3D:
	var material := StandardMaterial3D.new()
	material.albedo_color = color
	material.roughness = 0.9
	return material
