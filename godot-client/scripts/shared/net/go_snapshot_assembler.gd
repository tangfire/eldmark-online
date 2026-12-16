class_name GoSnapshotAssembler
extends RefCounted
## Client-side reassembly of sharded snapshot frames (MSG_SNAPSHOT_PART).
##
## GDScript port of tickfire/protocol.SnapshotAssembler — the wire contract
## lives in tickfire docs/ARCHITECTURE_V1.md §6:
## - frames are keyed by server_tick and complete only when every part index
##   [0, part_count) arrived; the entity list is the concatenation of the
##   parts in index order with net_id dedup (never a partial application);
## - duplicate parts are idempotent, arrival order does not matter;
## - a tick not newer than the last completed frame is stale and dropped
##   (signed distance, uint32 wraparound safe);
## - an incomplete frame is evicted — counting its missing parts — when a
##   newer frame completes, when the pending map is full (oldest first), or
##   when a part arrival is more than SNAPSHOT_PART_TIMEOUT_TICKS newer
##   (arrival-based expiry: the transport has no separate server-tick
##   source, and a live stream always delivers the next frame's parts);
## - a whole MsgSnapshot (the <= MAX_SNAPSHOT_ENTITIES case) completes a
##   frame immediately and supersedes older pending parts.
## One assembler per connection, used from the receive loop (not
## thread-safe).

const MAX_PENDING: int =4
const TIMEOUT_TICKS: int = GoProtocol.SNAPSHOT_PART_TIMEOUT_TICKS

var _completed_tick: int =0
var have_completed: bool = false
var _pending: Dictionary = {} # server_tick(int) -> frame state

# Counters for tests and diagnostics (single-threaded use).
var completed_frames: int =0
var stale_drops: int =0
var duplicate_parts: int =0
var conflicting_parts: int =0
var evicted_frames: int =0
var missing_parts: int =0

func reset() -> void:
	_pending.clear()
	_completed_tick = 0
	have_completed = false
	completed_frames =0
	stale_drops =0
	duplicate_parts =0
	conflicting_parts =0
	evicted_frames =0
	missing_parts =0

## Pushes a whole (unsharded) snapshot; returns the completed frame dict
## (same shape as GoProtocol.decode_snapshot) when it is newer than the last
## completed one, {} otherwise.
func push_single(d: Dictionary) -> Dictionary:
	var tick: int = int(d["server_tick"])
	if _is_stale(tick):
		stale_drops +=1
		return {}
	_supersede(tick)
	_completed_tick = tick
	have_completed = true
	completed_frames +=1
	return d

## Pushes one part; returns the completed frame dict once every part of the
## frame has arrived, {} while incomplete or when the part is rejected.
func push_part(p: Dictionary) -> Dictionary:
	var tick: int = int(p["server_tick"])
	var part_count: int = int(p["part_count"])
	var part_index: int = int(p["part_index"])
	if part_count <2 or part_index >= part_count:
		conflicting_parts +=1
		return {}
	if _is_stale(tick):
		stale_drops +=1
		return {}
	_expire_older(tick)
	var frame: Dictionary
	if _pending.has(tick):
		frame = _pending[tick]
		if int(frame["part_count"]) != part_count:
			conflicting_parts +=1
			return {}
	else:
		while _pending.size() >= MAX_PENDING:
			_evict_oldest()
		frame = {
			"part_count": part_count, "received": 0,
			"parts": [], "fixed": p,
		}
		for i in part_count:
			frame["parts"].append(null)
		_pending[tick] = frame
	var parts: Array = frame["parts"]
	if parts[part_index] != null:
		duplicate_parts +=1
		return {}
	parts[part_index] = p["entities"]
	frame["parts"] = parts
	frame["received"] = int(frame["received"]) +1
	if int(frame["received"]) < part_count:
		return {}
	# Concatenate in index order (partition order), dedup by net_id.
	var entities: Array = []
	var seen: Dictionary = {}
	for chunk: Array in frame["parts"]:
		for entity: Dictionary in chunk:
			var net_id: int = int(entity["net_id"])
			if seen.has(net_id):
				continue
			seen[net_id] = true
			entities.append(entity)
	var out: Dictionary = (frame["fixed"] as Dictionary).duplicate()
	_pending.erase(tick)
	_supersede(tick)
	_completed_tick = tick
	have_completed = true
	completed_frames +=1
	out["entities"] = entities
	return out

## Pending (incomplete) frame count, for tests.
func pending_frames() -> int:
	return _pending.size()

func _is_stale(tick: int) -> bool:
	return have_completed and _delta(tick, _completed_tick) <=0

## Signed tick distance a-b across the uint32 wraparound.
func _delta(a: int, b: int) -> int:
	var d: int = (a - b) &0xFFFFFFFF
	if d >=0x80000000:
		d -=0x100000000
	return d

## Evicts every incomplete frame the tick is newer than or equal to.
func _supersede(tick: int) -> void:
	for old: int in _pending.keys().duplicate():
		if _delta(tick, old) >=0:
			_count_evicted(old)

## Arrival-based expiry: drop frames older than TIMEOUT_TICKS relative to
## the newest arriving tick.
func _expire_older(new_tick: int) -> void:
	for old: int in _pending.keys().duplicate():
		if _delta(new_tick, old) > TIMEOUT_TICKS:
			_count_evicted(old)

func _evict_oldest() -> void:
	var oldest: int =0
	var have: bool = false
	for tick: int in _pending.keys():
		if not have or _delta(tick, oldest) <0:
			oldest = tick
			have = true
	if have:
		_count_evicted(oldest)

func _count_evicted(tick: int) -> void:
	var frame: Dictionary = _pending[tick]
	if frame != null:
		missing_parts += int(frame["part_count"]) - int(frame["received"])
		evicted_frames +=1
	_pending.erase(tick)
