class_name AmbientNpcView
extends Node
## Draws the ambient NPCs of the zone on the client (MUN-19): a civilian of its people standing, walking or resting where the
## shared simulation ([AmbientNpcSim]) says it is at the server's tick. The client sends and receives nothing for them: it reads
## the same scene as the server and the estimated server tick, so every client sees the same NPCs in the same places. Walking uses
## the animator of any character (it reads the velocity); the pose of sitting, working and sweeping waits for the civilian kit
## (ART-26), so those activities stand still for now and sleeping hides the NPC (it is indoors).
## [br][br]
## Client only.

## Largest step in metres a body may move in one frame before it is placed instead of walked (a schedule change).
const TELEPORT_M: float = 3.0

class Walker:
	extends RefCounted
	var sim: AmbientNpcSim = null
	var holder: Node3D = null
	var body: PlayerCharacter = null
	var last: Vector3 = Vector3.ZERO

var _walkers: Array[Walker] = []
var _tick_source: Callable = Callable()
var _last_tick: int = -1
var _sub_tick: float = 0.0


## Stands a body at every [AmbientNpcMarker] under [param world]. [param tick_source] is
## [code]call() -> int[/code], the estimated server tick.
func bind(world: Node, tick_source: Callable) -> void:
	_tick_source = tick_source
	for node: Node in world.find_children("*", "AmbientNpcMarker", true, false):
		var marker: AmbientNpcMarker = node as AmbientNpcMarker
		var walker := Walker.new()
		walker.sim = marker.to_sim()
		walker.holder = Node3D.new()
		walker.holder.name = "Ambient_%s" % marker.ambient_id
		world.add_child(walker.holder)
		var visual: HumanoidVisual = ServiceNpcBody.attach(walker.holder, marker.realm, false)
		if visual == null:
			walker.holder.queue_free()
			continue
		walker.body = walker.holder.get_node(ServiceNpcBody.NODE_NAME) as PlayerCharacter
		walker.holder.position = walker.sim.position_at(0)
		walker.last = walker.holder.position
		_walkers.append(walker)


func _exit_tree() -> void:
	for walker: Walker in _walkers:
		if is_instance_valid(walker.holder):
			walker.holder.queue_free()
	_walkers.clear()


func get_count() -> int:
	return _walkers.size()


## The holder of the ambient NPC [param id], or null (tests and captures).
func holder_of(id: StringName) -> Node3D:
	for walker: Walker in _walkers:
		if walker.sim.id == id:
			return walker.holder
	return null


func _process(delta: float) -> void:
	if not _tick_source.is_valid() or _walkers.is_empty():
		return
	var tick: int = int(_tick_source.call())
	if tick != _last_tick:
		_last_tick = tick
		_sub_tick = 0.0
	else:
		_sub_tick = minf(_sub_tick + delta * 60.0, 1.0)
	for walker: Walker in _walkers:
		_update(walker, tick, delta)


# Public for tests: places the walkers for [param tick] and [param sub] (the fraction of a tick).
func update_at(tick: int, sub: float = 0.0, delta: float = 1.0 / 60.0) -> void:
	for walker: Walker in _walkers:
		_update(walker, tick, delta, sub)


func _update(walker: Walker, tick: int, delta: float, sub: float = -1.0) -> void:
	var fraction: float = _sub_tick if sub < 0.0 else sub
	var here: Vector3 = walker.sim.position_at(tick).lerp(walker.sim.position_at(tick + 1), fraction)
	var activity: int = walker.sim.activity_at(tick)
	walker.holder.visible = activity != AmbientNpcSim.Activity.SLEEP
	var step: Vector3 = here - walker.last
	var moving: bool = activity == AmbientNpcSim.Activity.WALK and step.length() < TELEPORT_M
	walker.holder.position = here
	walker.last = here
	walker.holder.rotation.y = walker.sim.yaw_at(tick)
	if walker.body != null:
		walker.body.velocity = step / maxf(delta, 0.0001) if moving else Vector3.ZERO
