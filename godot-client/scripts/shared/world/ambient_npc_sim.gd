class_name AmbientNpcSim
extends RefCounted
## The movement and the routine of one ambient NPC (docs/npcs.md section 7.2, MUN-19). An ambient NPC is a civilian that walks
## a route and lives a day: it has no character, no combat state and no rewind, so nothing about it needs to travel in a snapshot.
## Its position, heading and activity are pure functions of the tick: the server and every client compute the same values, so two
## clients see the NPC walk the same way without a jump, and a client that arrives late sees it exactly where it belongs.
## [br][br]
## [b]Route[/b]: a polyline walked back and forth at [constant WALK_SPEED] m/s, pausing [member pause_ticks] at each end. The
## closed form is one modulo and a segment search, a few microseconds per NPC, so a plaza of 40 costs a fraction of a millisecond.
## [br][br]
## [b]Routine[/b]: a fixed schedule of (minute of the day, activity) pairs. While the activity is WALK the NPC follows the route; in
## any other it stands at the first point of the route doing it (sitting, working, sweeping...). When the schedule changes the NPC
## "jumps to schedule": it appears where it belongs.
## [br][br]
## Shared; no clock, no randomness (the phase comes from the NPC's seed).

## What an ambient NPC is doing. The client turns it into an animation or a pose.
enum Activity { IDLE, WALK, TALK, SIT, WORK, SWEEP, SLEEP }

const WALK_SPEED: float = 1.4

## (from minute of day, activity) pairs, ascending. The first applies from midnight until the first minute listed after it.
const SCHEDULE_VILLAGER: Array = [
	[0, Activity.SLEEP], [6 * 60 + 30, Activity.IDLE], [7 * 60, Activity.WALK], [12 * 60, Activity.TALK],
	[13 * 60, Activity.WALK], [18 * 60, Activity.SIT], [21 * 60, Activity.SLEEP],
]
const SCHEDULE_WORKER: Array = [
	[0, Activity.SLEEP], [6 * 60, Activity.WORK], [12 * 60, Activity.SIT], [13 * 60, Activity.WORK], [19 * 60, Activity.SLEEP],
]
const SCHEDULE_SWEEPER: Array = [
	[0, Activity.SLEEP], [6 * 60, Activity.SWEEP], [11 * 60, Activity.WALK], [12 * 60, Activity.SWEEP], [18 * 60, Activity.SLEEP],
]

var id: StringName = &""
var points: PackedVector3Array = PackedVector3Array()
var schedule: Array = SCHEDULE_VILLAGER
## Ticks the NPC stands still at each end of its route.
var pause_ticks: int = 360
## Offset in ticks into its walking cycle, so that NPCs on the same route do not walk in step.
var phase_ticks: int = 0

var _lengths: PackedFloat32Array = PackedFloat32Array()
var _total: float = 0.0
var _cycle_ticks: int = 1


## Fixes the route; call it again after changing [member points] or [member pause_ticks].
func setup() -> void:
	_lengths.resize(maxi(points.size() - 1, 0))
	_total = 0.0
	for i: int in _lengths.size():
		_lengths[i] = points[i].distance_to(points[i + 1])
		_total += _lengths[i]
	var walk_ticks: int = ceili(_total / WALK_SPEED * 60.0)
	_cycle_ticks = maxi(2 * (walk_ticks + pause_ticks), 1)


## The activity at [param tick].
func activity_at(tick: int) -> int:
	var current: int = _scheduled(tick)
	if current == Activity.WALK and not _is_walking(tick):
		return Activity.IDLE
	return current


## Where the NPC stands at [param tick].
func position_at(tick: int) -> Vector3:
	if points.is_empty():
		return Vector3.ZERO
	if points.size() == 1 or _total <= 0.0 or _scheduled(tick) != Activity.WALK:
		return points[0]
	return _on_route(_distance_at(tick))[0]


## The heading (radians around Y, 0 looks at -Z) at [param tick]: the direction it walks, or that of its first leg standing.
func yaw_at(tick: int) -> float:
	if points.size() < 2 or _total <= 0.0:
		return 0.0
	var forward: bool = true
	var segment: int = 0
	if _scheduled(tick) == Activity.WALK:
		segment = int(_on_route(_distance_at(tick))[1])
		forward = _leg(tick) == 0
	var direction: Vector3 = points[segment + 1] - points[segment]
	if not forward:
		direction = -direction
	return atan2(-direction.x, -direction.z)


# The activity the schedule asks for, before the pauses at the ends of the route.
func _scheduled(tick: int) -> int:
	var minute: int = AmbientClock.minute_of_day(tick)
	var current: int = Activity.IDLE
	for entry: Array in schedule:
		if int(entry[0]) > minute:
			break
		current = int(entry[1])
	return current


# true while the NPC is moving along the route and not pausing at an end.
func _is_walking(tick: int) -> bool:
	if _scheduled(tick) != Activity.WALK or _total <= 0.0:
		return false
	var phase: int = posmod(tick + phase_ticks, _cycle_ticks)
	var half: int = _cycle_ticks / 2
	var in_half: int = phase % half
	return in_half < half - pause_ticks


# Metres along the route (0 to the length of the route, going out and back) at [param tick].
func _distance_at(tick: int) -> float:
	var phase: int = posmod(tick + phase_ticks, _cycle_ticks)
	var half: int = _cycle_ticks / 2
	var leg: int = _leg(tick)
	var ticks: int = mini(phase % half, half - pause_ticks)
	var metres: float = minf(float(ticks) / 60.0 * WALK_SPEED, _total)
	return metres if leg == 0 else _total - metres


# 0 while the NPC goes out along the route, 1 while it comes back.
func _leg(tick: int) -> int:
	return posmod(tick + phase_ticks, _cycle_ticks) / (_cycle_ticks / 2)


# [position, segment index] of the point [param metres] along the polyline.
func _on_route(metres: float) -> Array:
	var left: float = clampf(metres, 0.0, _total)
	for i: int in _lengths.size():
		if left <= _lengths[i] or i == _lengths.size() - 1:
			var t: float = left / maxf(_lengths[i], 0.0001)
			return [points[i].lerp(points[i + 1], clampf(t, 0.0, 1.0)), i]
		left -= _lengths[i]
	return [points[points.size() - 1], maxi(points.size() - 2, 0)]
