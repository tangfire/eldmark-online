class_name InteractionRules
extends RefCounted
## The rules of interaction with world objects (docs/npcs.md section 5.2, MUN-16): which object the player means (the
## client's prompt) and whether a request is within reach (the server's validation). Both use the same numbers.
## [br][br]
## Shared and pure: positions in, a decision out. Line of sight is a [Callable] the caller supplies (the server and the
## client ray-cast in their own physics worlds).

## What the server answers to INTERACT_REQUEST. The numbers go on the wire (INTERACT_RESULT [code]code[/code]): never
## reordered or reused.
enum Result {
	## It took effect (an instant interaction or the end of a channel).
	OK = 0,
	OUT_OF_RANGE = 1,
	## Somebody else is using it, or the player is busy with another channel.
	BUSY = 2,
	IN_COMBAT = 3,
	## Level or key missing.
	REQUIREMENT = 4,
	DEPLETED = 5,
	## A personal object that this player already used.
	ALREADY_OPENED = 6,
	## No line of sight.
	NO_SIGHT = 7,
	## A channel began.
	STARTED = 8,
	## A channel was cut (damage, an attack or moving).
	CANCELED = 9,
	## The bag has no room for the content.
	NO_ROOM = 10,
	## The player is dead or knocked down.
	NOT_ALLOWED = 11,
}

## Highest code a result can carry.
const MAX_RESULT: int = 11
## Half-angle (degrees) of the cone around the aimed direction.
const CONE_DEGREES: float = 35.0
## Weight of each metre in the score; the angle weighs 1 per degree.
const DISTANCE_WEIGHT: float = 10.0
## Inside this distance (m) the angle no longer counts: the player stands on the object.
const POINT_BLANK_M: float = 0.8


## The object the player means, or null. [param chest] is the player's chest position, [param aimed_dir] the
## direction of the camera's aim (not necessarily normalized) and [param candidates] the objects near them. An object
## qualifies if it is within its own radius, inside the cone of [constant CONE_DEGREES] and (if [param sight] is valid)
## visible: [code]sight.call(chest, object_position) -> bool[/code]. The lowest score wins:
## [code]angle in degrees + 10 · distance in metres[/code]. With a knocked-down ally in reach
## ([param downed_ally_in_reach]) it returns null: the INTERACT button belongs to reviving them.
static func pick(chest: Vector3, aimed_dir: Vector3, candidates: Array[Interactable],
		sight: Callable = Callable(), downed_ally_in_reach: bool = false) -> Interactable:
	if downed_ally_in_reach or aimed_dir.length_squared() < 0.000001:
		return null
	var dir: Vector3 = aimed_dir.normalized()
	var best: Interactable = null
	var best_score: float = INF
	for candidate: Interactable in candidates:
		var score: float = score_of(chest, dir, candidate)
		if score < 0.0 or score >= best_score:
			continue
		if sight.is_valid() and not sight.call(chest, candidate.position):
			continue
		best = candidate
		best_score = score
	return best


## The score of [param candidate], or -1 if it is out of reach or out of the cone. [param dir] is normalized.
static func score_of(chest: Vector3, dir: Vector3, candidate: Interactable) -> float:
	var to_object: Vector3 = candidate.position - chest
	var distance: float = to_object.length()
	if distance > candidate.radius:
		return -1.0
	var angle: float = 0.0
	if distance > POINT_BLANK_M:
		angle = rad_to_deg(dir.angle_to(to_object / distance))
		if angle > CONE_DEGREES:
			return -1.0
	return angle + DISTANCE_WEIGHT * distance


## true if [param origin] (the player's chest) is within the object's radius plus the server's tolerance.
static func in_server_reach(origin: Vector3, candidate: Interactable) -> bool:
	return origin.distance_to(candidate.position) <= candidate.radius + Interactable.SERVER_TOLERANCE_M
