class_name CreatureVisualDriver
extends Node3D
## Drives a [CreatureVisual] from the body of an NPC (client only): the travel gait that fits the speed of the body
## and the death clip. The clips never move the animal (the shared simulation does that), exactly like the
## provisional [CreatureMarker]; the attack clips (Bite, Leap, Howl) are not driven yet.
## [br][br]
## It is the node [method NpcVisualCatalog.install] returns for a creature that has a model: the model is its child.

## Blend time (s) when the death clip starts.
const DEATH_BLEND: float = 0.1

var _visual: CreatureVisual = null
var _body: PlayerCharacter = null
var _dead: bool = false


## Builds the driver of [param visual] (which becomes its child) and returns it. It is not in the tree.
static func create(visual: CreatureVisual) -> CreatureVisualDriver:
	var driver := CreatureVisualDriver.new()
	driver.name = "CreatureVisualDriver"
	driver._visual = visual
	driver.add_child(visual)
	return driver


## Binds the driver to the body whose velocity drives the gait (the remote views write it every frame).
func bind(body: PlayerCharacter) -> void:
	_body = body


## The model this driver plays.
func get_visual() -> CreatureVisual:
	return _visual


func _process(_delta: float) -> void:
	if _visual == null or _body == null or not is_instance_valid(_body):
		return
	var dead: bool = _body.combat.action == CombatState.Action.DEAD
	if dead:
		if not _dead:
			_dead = true
			_visual.play_clip(&"Death", 1.0, DEATH_BLEND)
		return
	_dead = false
	var speed: float = Vector2(_body.velocity.x, _body.velocity.z).length()
	_visual.play_locomotion(speed)
