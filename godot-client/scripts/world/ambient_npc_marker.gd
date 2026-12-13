class_name AmbientNpcMarker
extends Node3D
## An ambient NPC of a zone scene (docs/npcs.md section 7.2, MUN-19): a civilian that walks a route and lives a day. The route is
## the marker's [Marker3D] children in order (the first is where it rests); the routine is one of the fixed schedules of
## [AmbientNpcSim] until the world clock arrives. The server and the clients build the same [AmbientNpcSim] from the same
## scene, so they agree on where every ambient NPC is at every tick without a single message.
## [br][br]
## Scene data: it names nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

## The routines of [AmbientNpcSim].
enum Routine { VILLAGER, WORKER, SWEEPER }

const GROUP: StringName = &"ambient_npcs"

## Unique in the zone.
@export var ambient_id: StringName = &""
## The people of the NPC ([code]&"vardheim"[/code]): the client stands a character of that realm at the marker.
@export var realm: StringName = &""
@export var routine: Routine = Routine.VILLAGER
## Seconds it stands still at each end of its route.
@export_range(0.0, 30.0, 0.5) var pause_seconds: float = 6.0
## Seconds of offset into its walking cycle, so that neighbours do not walk in step.
@export_range(0.0, 600.0, 1.0) var phase_seconds: float = 0.0


func _ready() -> void:
	add_to_group(GROUP)


## The simulation of this NPC.
func to_sim() -> AmbientNpcSim:
	var sim := AmbientNpcSim.new()
	sim.id = ambient_id
	var route := PackedVector3Array()
	var origin: Vector3 = global_position if is_inside_tree() else position
	route.append(origin)
	for child: Node in get_children():
		if child is Marker3D:
			var marker: Marker3D = child as Marker3D
			route.append(marker.global_position if marker.is_inside_tree() else origin + marker.position)
	sim.points = route
	sim.schedule = [AmbientNpcSim.SCHEDULE_VILLAGER, AmbientNpcSim.SCHEDULE_WORKER, AmbientNpcSim.SCHEDULE_SWEEPER][routine]
	sim.pause_ticks = roundi(pause_seconds * 60.0)
	sim.phase_ticks = roundi(phase_seconds * 60.0)
	sim.setup()
	return sim
