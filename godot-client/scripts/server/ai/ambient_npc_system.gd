class_name AmbientNpcSystem
extends RefCounted
## The ambient NPCs of a zone on the server (docs/npcs.md section 7.2, MUN-19): the civilians that walk their routes. An ambient NPC
## has no character, no [Combatant] and no [NetEntity]: it cannot be damaged, it is outside the lag-compensation history and
## nothing about it travels in a snapshot. Its position and activity are pure functions of the tick ([AmbientNpcSim]), which the
## clients compute too, so two clients see it walk the same way without a jump.
## [br][br]
## What the server keeps is the knowledge: where each one is and what it is doing, refreshed by a brain that runs at 2 Hz
## (each NPC on its own tick of the half-second, so the cost is spread). Services that need an ambient NPC (a civilian's line,
## a guard asked for directions) read it from here.
## [br][br]
## Plain [RefCounted], owned by the [ZoneServer].

## Ticks between two runs of the brain of one NPC (2 Hz at 60 ticks per second).
const BRAIN_INTERVAL_TICKS: int = 30

var _sims: Array[AmbientNpcSim] = []
var _positions: PackedVector3Array = PackedVector3Array()
var _activities: PackedInt32Array = PackedInt32Array()
var _by_id: Dictionary[StringName, int] = {}
## Brain runs since the start (the report and the cost test).
var brain_runs: int = 0


## Builds the simulations of every [AmbientNpcMarker] under [param world]. Returns how many there are.
func setup(world: Node) -> int:
	_sims.clear()
	_by_id.clear()
	for node: Node in world.find_children("*", "AmbientNpcMarker", true, false):
		add(( node as AmbientNpcMarker).to_sim())
	return _sims.size()


## Adds one simulation (tests and tools).
func add(sim: AmbientNpcSim) -> void:
	_by_id[sim.id] = _sims.size()
	_sims.append(sim)
	_positions.append(sim.position_at(0))
	_activities.append(sim.activity_at(0))


func count() -> int:
	return _sims.size()


func get_sim(id: StringName) -> AmbientNpcSim:
	return _sims[_by_id[id]] if _by_id.has(id) else null


## Where the ambient NPC [param id] was at its last brain run (about half a second old at most).
func position_of(id: StringName) -> Vector3:
	return _positions[_by_id[id]] if _by_id.has(id) else Vector3.ZERO


func activity_of(id: StringName) -> int:
	return _activities[_by_id[id]] if _by_id.has(id) else AmbientNpcSim.Activity.IDLE


## One tick: the NPCs whose turn it is run their brain.
func step(tick: int) -> void:
	var slot: int = tick % BRAIN_INTERVAL_TICKS
	var i: int = slot
	var total: int = _sims.size()
	# NPC i runs on tick i modulo the interval, so each tick touches about total/30 of them.
	while i < total:
		var sim: AmbientNpcSim = _sims[i]
		_positions[i] = sim.position_at(tick)
		_activities[i] = sim.activity_at(tick)
		brain_runs += 1
		i += BRAIN_INTERVAL_TICKS
