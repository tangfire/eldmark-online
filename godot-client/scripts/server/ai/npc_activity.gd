class_name NpcActivity
extends RefCounted
## AI activity LOD of the PvE zones (MUN-51, docs/npcs.md section 8.1): which camps think, which only look around and
## which do not exist for the server until a player comes near.
## [br][br]
## [b]Levels[/b], per NPC:
## [br]· [constant Level.COMBAT]: it is not calm (alert, fighting, returning) or a player is within
## [constant COMBAT_RADIUS]. Its brain thinks every 6 ticks (10 Hz) and the body is simulated every tick.
## [br]· [constant Level.NEAR]: its camp is awake but nobody is close. The brain thinks every 30 ticks (2 Hz) and the
## body is only simulated while it moves or acts ([method PlayerCharacter.is_at_rest] false).
## [br]· [constant Level.ASLEEP]: no player within [constant SLEEP_RADIUS] of the camp's post. Neither the brain nor the
## body runs: it costs a dictionary lookup per tick. It sleeps back at its post.
## [br][br]
## [b]Camps[/b] are the spawner posts ([NpcSpawnerSystem.Slot]). They are evaluated from the post every
## [constant EVALUATION_TICKS] ticks with hysteresis: they fall asleep beyond [constant SLEEP_RADIUS] (140 m) and wake
## inside [constant WAKE_RADIUS] (120 m). A camp with any NPC that is not calm never sleeps. If more than
## [member awake_cap] NPCs are awake, the camps farthest from any player are put to sleep first.
## [br][br]
## Only NPCs of [member NpcDefinition.scales_with_level] take part (the bestiary): the fort garrisons and the guardians
## of Vado Gris always think at full rate. Respawn timers live in the spawner system in absolute ticks and do not depend
## on this.

enum Level { ASLEEP, NEAR, COMBAT }

## Ticks between evaluations of the camps (0.5 s at 60 Hz).
const EVALUATION_TICKS: int = 30
## A camp wakes when a player is closer than this (m, horizontal, from its post).
const WAKE_RADIUS: float = 120.0
## An awake calm camp falls asleep when every player is farther than this (m).
const SLEEP_RADIUS: float = 140.0
## An NPC with a player closer than this (m) thinks at the combat rate.
const COMBAT_RADIUS: float = 50.0
## Default cap on awake NPCs (docs/npcs.md 8.2: PvE 1.5 km zone).
const DEFAULT_AWAKE_CAP: int = 90

## Switch: when false every NPC is awake at the combat rate (the behavior before MUN-51).
var enabled: bool = true
## Most NPCs allowed to be awake at the same time.
var awake_cap: int = DEFAULT_AWAKE_CAP

# net_id -> true for the NPCs asleep.
var _asleep: Dictionary[int, bool] = {}
# net_id -> true for the NPCs that, this tick, neither push an input nor are simulated (they are at rest).
var _resting: Dictionary[int, bool] = {}
# Camp (Slot) -> what is known of it.
var _camps: Dictionary[NpcSpawnerSystem.Slot, Camp] = {}
var _stats: Dictionary = {"asleep": 0, "near": 0, "combat": 0, "evaluations": 0, "cap_trimmed": 0,
		"slept_total": 0, "woke_total": 0, "skipped_inputs": 0}
var _teleporter: Callable = Callable()


## [param teleporter] is [code](net_id: int, position: Vector3) -> void[/code]: moves an NPC that goes to sleep away from
## its post back to it.
func _init(teleporter: Callable = Callable()) -> void:
	_teleporter = teleporter


## true if [param net_id] is asleep: the server skips it entirely this tick.
func is_asleep(net_id: int) -> bool:
	return _asleep.has(net_id)


## true if the NPC is not run this tick: asleep, or at rest ([method plan_tick]).
func skips(net_id: int) -> bool:
	return _asleep.has(net_id) or _resting.has(net_id)


## true if the NPC does nothing this tick (at rest, see [method plan_tick]): no input is pushed and it is not simulated.
func is_resting(net_id: int) -> bool:
	return _resting.has(net_id)


## Summary for the server report: how many NPCs are asleep, near and in combat, and the work saved.
func get_stats() -> Dictionary:
	return _stats.duplicate()


## Start of the NPC step of a tick: forgets the NPCs that rested in the previous one.
func begin_tick() -> void:
	_resting.clear()


## Decides whether the managed NPC of [param brain] / [param character] is skipped on tick [param tick] because it is at
## rest: its brain's plan is to stand still and its body would not change. Called after the brain has had its turn
## to think. Returns true if it is resting.
func plan_tick(brain: HfsmBrain, character: PlayerCharacter, tick: int) -> bool:
	if not enabled or brain.definition == null or not brain.definition.scales_with_level:
		return false
	if brain.calm_interval == HfsmBrain.THINK_INTERVAL_TICKS:
		return false
	if not brain.is_calm() or not brain.is_plan_idle(tick) or not character.is_at_rest():
		return false
	_resting[brain.get_net_id()] = true
	_stats["skipped_inputs"] += 1
	return true


## What the LOD knows about a camp, refreshed every [constant EVALUATION_TICKS] ticks.
class Camp:
	extends RefCounted

	var distance: float = INF
	var size: int = 0
	var calm: bool = true
	## The camp's own verdict (hysteresis): true while a player is within the wake radius or it has not yet moved beyond
	## the sleep radius. The cap may keep it asleep anyway.
	var wants_awake: bool = true
	var asleep: bool = false


## Evaluates the camps of [param slots] (an [Array] of [NpcSpawnerSystem.Slot]) against
## the positions [code]players_provider.call() -> PackedVector3Array[/code] on tick [param tick]. Call it every tick: each camp is refreshed when [code](tick + index) %
## EVALUATION_TICKS == 0], so the work is spread over the 30 ticks instead of landing on one; on the tick that closes the
## cycle the cap on awake NPCs is applied and the camps are put to sleep or woken.
func evaluate(tick: int, slots: Array, players_provider: Callable) -> void:
	if not enabled:
		if not _asleep.is_empty() or not _camps.is_empty():
			_wake_all()
		return
	var players := PackedVector3Array()
	var have_players: bool = false
	for slot: NpcSpawnerSystem.Slot in slots:
		if (tick + slot.index) % EVALUATION_TICKS == 0:
			if not have_players:
				players = players_provider.call()
				have_players = true
			_refresh_camp(slot, tick, players)
	if tick % EVALUATION_TICKS == 0:
		_stats["evaluations"] += 1
		_apply(slots, tick)


# Refreshes distance, size and calm of one camp, its hysteresis verdict and (awake) the think interval of its members.
func _refresh_camp(slot: NpcSpawnerSystem.Slot, tick: int, players: PackedVector3Array) -> void:
	var camp: Camp = _camps.get(slot)
	var size: int = 0
	var calm: bool = true
	for member: NpcSpawnerSystem.Member in slot.members:
		if member.death_tick >= 0 or member.definition == null or not member.definition.scales_with_level:
			continue
		size += 1
		if not member.brain.is_calm():
			calm = false
	if size == 0:
		_camps.erase(slot)
		return
	if camp == null:
		camp = Camp.new()
		_camps[slot] = camp
	camp.size = size
	camp.calm = calm
	camp.distance = _nearest_player(slot.marker.global_position, players)
	if camp.distance < WAKE_RADIUS or not calm:
		camp.wants_awake = true
	elif camp.distance > SLEEP_RADIUS:
		camp.wants_awake = false
	for member: NpcSpawnerSystem.Member in slot.members:
		if member.death_tick >= 0 or member.definition == null or not member.definition.scales_with_level:
			continue
		if camp.asleep:
			_sleep_member(member, tick)
		else:
			_set_interval(member, players)


# The end of the cycle: applies the cap and moves the camps whose state changed.
func _apply(slots: Array, tick: int) -> void:
	var wanted: Array[NpcSpawnerSystem.Slot] = []
	var awake_npcs: int = 0
	for slot: NpcSpawnerSystem.Slot in slots:
		var camp: Camp = _camps.get(slot)
		if camp != null and camp.wants_awake:
			wanted.append(slot)
			awake_npcs += camp.size
	var capped: Dictionary[NpcSpawnerSystem.Slot, bool] = {}
	if awake_npcs > awake_cap:
		wanted.sort_custom(func(a: NpcSpawnerSystem.Slot, b: NpcSpawnerSystem.Slot) -> bool:
			var da: float = _camps[a].distance
			var db: float = _camps[b].distance
			return da > db if da != db else a.index < b.index)
		for slot: NpcSpawnerSystem.Slot in wanted:
			if awake_npcs <= awake_cap:
				break
			var camp: Camp = _camps[slot]
			if not camp.calm:
				continue
			capped[slot] = true
			awake_npcs -= camp.size
			_stats["cap_trimmed"] += camp.size
	var asleep_count: int = 0
	var near_count: int = 0
	var combat_count: int = 0
	for slot: NpcSpawnerSystem.Slot in slots:
		var camp: Camp = _camps.get(slot)
		if camp == null:
			continue
		var should_sleep: bool = not camp.wants_awake or capped.has(slot)
		if should_sleep and not camp.asleep:
			camp.asleep = true
			for member: NpcSpawnerSystem.Member in slot.members:
				if member.death_tick < 0 and member.definition != null and member.definition.scales_with_level:
					_sleep_member(member, tick)
		elif not should_sleep and camp.asleep:
			camp.asleep = false
			for member: NpcSpawnerSystem.Member in slot.members:
				if _asleep.erase(member.net_id):
					member.entity.set_dormant(false)
					_stats["woke_total"] += 1
		if camp.asleep:
			asleep_count += camp.size
		else:
			for member: NpcSpawnerSystem.Member in slot.members:
				if member.death_tick < 0 and member.definition != null and member.definition.scales_with_level:
					if member.brain.calm_interval == HfsmBrain.THINK_INTERVAL_TICKS:
						combat_count += 1
					else:
						near_count += 1
	_stats["asleep"] = asleep_count
	_stats["near"] = near_count
	_stats["combat"] = combat_count


## Everything awake at the combat rate (the switch turned off).
func _wake_all() -> void:
	for camp_slot: NpcSpawnerSystem.Slot in _camps:
		for member: NpcSpawnerSystem.Member in camp_slot.members:
			member.entity.set_dormant(false)
	_asleep.clear()
	_resting.clear()
	_camps.clear()
	_stats["asleep"] = 0


func _sleep_member(member: NpcSpawnerSystem.Member, tick: int) -> void:
	if _asleep.has(member.net_id):
		return
	var brain: HfsmBrain = member.brain
	if not brain.is_calm():
		return
	brain.sleep(tick)
	if _teleporter.is_valid() and brain.get_position().distance_to(brain.get_home()) > 0.01:
		_teleporter.call(member.net_id, brain.get_home())
	_asleep[member.net_id] = true
	_resting.erase(member.net_id)
	member.entity.set_dormant(true)
	_stats["slept_total"] += 1


# Sets the think interval of an awake member: the combat rate if it is not calm or a player is within COMBAT_RADIUS.
func _set_interval(member: NpcSpawnerSystem.Member, players: PackedVector3Array) -> void:
	var brain: HfsmBrain = member.brain
	var combat: bool = not brain.is_calm() or _nearest_player(brain.get_position(), players) <= COMBAT_RADIUS
	brain.calm_interval = HfsmBrain.THINK_INTERVAL_TICKS if combat else HfsmBrain.NEAR_THINK_INTERVAL_TICKS


## Forgets [param net_id] (the NPC was removed).
func forget(net_id: int) -> void:
	_asleep.erase(net_id)
	_resting.erase(net_id)


static func _nearest_player(center: Vector3, players: PackedVector3Array) -> float:
	var best: float = INF
	for position: Vector3 in players:
		var dx: float = position.x - center.x
		var dz: float = position.z - center.z
		best = minf(best, dx * dx + dz * dz)
	return sqrt(best) if best != INF else INF
