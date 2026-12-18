extends TestCase
## Tests for the v2 sharded-snapshot client path: GoProtocol's
## MSG_SNAPSHOT_PART decoder (wire layout mirrors tickfire/protocol) and
## GoSnapshotAssembler (the reassembly contract of tickfire
## docs/ARCHITECTURE_V1.md §6 — first screen, reorder, duplicates, loss
## supersede, stale ticks across uint32 wraparound, arrival-based timeout,
## oversized frames never degrading to an empty set).

const NET_COUNT: int =63


## Builds one sharded-frame part dict in the shape decode_snapshot_part
## returns (the assembler only reads these keys).
func _part(tick: int, index: int, count: int, net_ids: Array) -> Dictionary:
	var entities: Array = []
	for id: int in net_ids:
		entities.append({"net_id": id, "x": 0.0, "y": 10.2, "z": 0.0,
			"yaw": 0, "health": 100, "flags": 0, "action": 0})
	return {"server_tick": tick, "input_ack_tick": tick -1, "input_margin": 0,
		"substitutions": 0, "flags":0, "own": {}, "part_index": index,
		"part_count": count, "entities": entities}


## The deterministic partition of net_ids1..n into55-record chunks (mirror of
## protocol.PartitionEntities).
func _parts_for(tick: int, n: int) -> Array:
	var all: Array = []
	for i in range(1, n +1):
		all.append(i)
	var chunks: Array = []
	var start :=0
	while start < all.size():
		var end: int = mini(start + GoProtocol.MAX_SNAPSHOT_ENTITIES, all.size())
		chunks.append(all.slice(start, end))
		start = end
	var parts: Array = []
	for i in chunks.size():
		parts.append(_part(tick, i, chunks.size(), chunks[i]))
	return parts


func _push_all(asm: GoSnapshotAssembler, parts: Array) -> Dictionary:
	var frame := {}
	for p: Dictionary in parts:
		var out: Dictionary = asm.push_part(p)
		if not out.is_empty():
			frame = out
	return frame


func _net_ids(frame: Dictionary) -> Array:
	var out: Array = []
	for e: Dictionary in frame.get("entities", []):
		out.append(int(e["net_id"]))
	return out


func test_version_and_message_type_are_v3() -> void:
	# M6-2A: the wire went v2 -> v3 (SPAWN realm/self flag); the header
	# golden and the mutual rejection below pin the new version.
	assert_eq(GoProtocol.VERSION, 3, "the Go wire version is v3")
	assert_eq(GoProtocol.MSG_SNAPSHOT_PART, 0x14, "the part message type")
	assert_eq(GoProtocol.MAX_SNAPSHOT_ENTITIES, 55, "records per datagram")


func test_part_wire_roundtrip_and_meta_rejection() -> void:
	var b := _encode_part_for_test(1200,0,2,[1,2,3])
	var header: Dictionary = GoProtocol.read_header(b)
	assert_false(header.is_empty(), "header parses")
	assert_eq(int(header["type"]), GoProtocol.MSG_SNAPSHOT_PART, "header carries the part type")
	# Old headers must be rejected by the current codec (v1 and v2 both
	#互拒 v3 — PROTOCOL.md m6-2A note).
	var v1: PackedByteArray = b.duplicate()
	v1[2] = 1
	assert_true(GoProtocol.read_header(v1).is_empty(), "v1 header rejected by v3")
	var v2: PackedByteArray = b.duplicate()
	v2[2] = 2
	assert_true(GoProtocol.read_header(v2).is_empty(), "v2 header rejected by v3")
	var d: Dictionary = GoProtocol.decode_snapshot_part(b)
	assert_false(d.is_empty(), "part decodes")
	assert_eq(int(d["server_tick"]),1200, "tick")
	assert_eq(int(d["part_index"]),0, "part index")
	assert_eq(int(d["part_count"]),2, "part count")
	assert_eq((d["entities"] as Array).size(),3, "record count")
	assert_eq(int(d["entities"][2]["net_id"]),3, "last record")

	# part_count <2 belongs to MsgSnapshot, not a part: rejected.
	var bad_count := _encode_part_for_test(1200,0,1,[1])
	assert_true(GoProtocol.decode_snapshot_part(bad_count).is_empty(),
		"a single-part 'shard' is rejected")

	# Truncated record section: rejected (exact-size contract).
	var truncated: PackedByteArray = b.slice(0, b.size() -1)
	assert_true(GoProtocol.decode_snapshot_part(truncated).is_empty(),
		"a truncated part is rejected")


func test_first_screen_completes_in_order() -> void:
	var asm := GoSnapshotAssembler.new()
	var parts := _parts_for(1200, NET_COUNT)
	assert_eq(parts.size(),2, "63 records shard into2 parts")
	var frame := _push_all(asm, parts)
	assert_false(frame.is_empty(), "frame completed after all parts")
	var ids := _net_ids(frame)
	assert_eq(ids.size(), NET_COUNT, "first screen has every record")
	for i in NET_COUNT:
		assert_eq(int(ids[i]), i +1, "record order preserved")
	assert_eq(asm.completed_frames,1, "one completed frame")
	assert_eq(asm.evicted_frames,0, "nothing evicted")
	assert_eq(asm.missing_parts,0, "nothing missing")


func test_reordered_and_duplicate_parts() -> void:
	var asm := GoSnapshotAssembler.new()
	# Arrival order2,1,0 on a3-part frame (120 records =55+55+10).
	var parts := _parts_for(1200,120)
	assert_eq(parts.size(),3, "120 records shard into3 parts")
	var frame := {}
	frame = asm.push_part(parts[2])
	assert_true(frame.is_empty(), "not complete with one part")
	frame = asm.push_part(parts[0])
	assert_true(frame.is_empty(), "still incomplete")
	frame = asm.push_part(parts[0]) # duplicate
	assert_eq(asm.duplicate_parts,1, "duplicate counted")
	assert_true(frame.is_empty(), "duplicate does not complete")
	frame = asm.push_part(parts[1])
	assert_false(frame.is_empty(), "reordered completion")
	var ids := _net_ids(frame)
	assert_eq(ids.size(),120, "all records once")
	for i in 120:
		assert_eq(int(ids[i]), i +1, "index order despite arrival order")


func test_lost_part_superseded_by_newer_frame() -> void:
	var asm := GoSnapshotAssembler.new()
	var first := _parts_for(1200, NET_COUNT)
	# Push only part0: the frame must stay incomplete.
	var out: Dictionary = asm.push_part(first[0])
	assert_true(out.is_empty(), "missing part never completes the frame")
	assert_eq(asm.pending_frames(),1, "one incomplete frame buffered")
	# The next complete frame (tick +2) supersedes it.
	var second := _parts_for(1202, NET_COUNT)
	var frame := _push_all(asm, second)
	assert_false(frame.is_empty(), "superseding frame completes")
	assert_eq(asm.pending_frames(),0, "stale incomplete frame evicted")
	assert_eq(asm.evicted_frames,1, "one eviction counted")
	assert_eq(asm.missing_parts,1, "the lost part counted")
	assert_eq(asm.completed_frames,1, "only the complete frame applied")


func test_stale_tick_and_wraparound() -> void:
	var asm := GoSnapshotAssembler.new()
	_push_all(asm, _parts_for(1200,60))
	# A late part of the completed frame is stale.
	var out: Dictionary = asm.push_part(_parts_for(1200,60)[0])
	assert_true(out.is_empty(), "stale part dropped")
	assert_eq(asm.stale_drops,1, "stale counted")
	# Wraparound: completed just below MaxUint32, next frame wraps to1.
	asm.reset()
	var pre := _parts_for(4294967294,60) #0xFFFFFFFE
	_push_all(asm, pre)
	var post := _parts_for(1,60) # wraps past the uint32 range
	var frame := _push_all(asm, post)
	assert_false(frame.is_empty(), "wrapped tick accepted as newer")
	out = asm.push_part(pre[0])
	assert_true(out.is_empty(), "pre-wrap part stale after wrap completion")
	assert_eq(asm.stale_drops,1, "pre-wrap drop counted")


func test_arrival_based_timeout_counts_missing() -> void:
	var asm := GoSnapshotAssembler.new()
	var parts := _parts_for(1200,120) #3 parts (55+55+10)
	assert_true(asm.push_part(parts[0]).is_empty(), "one of three")
	assert_true(asm.push_part(parts[1]).is_empty(), "two of three")
	assert_eq(asm.pending_frames(),1, "buffered")
	# A part arriving more than SNAPSHOT_PART_TIMEOUT_TICKS later expires the
	# frame (arrival-based expiry: the transport has no server-tick clock).
	var late := _parts_for(1200 + GoProtocol.SNAPSHOT_PART_TIMEOUT_TICKS +1,120)
	var out: Dictionary = asm.push_part(late[0])
	assert_true(out.is_empty(), "late part does not complete the old frame")
	assert_eq(asm.pending_frames(),1, "old frame expired, new one buffered")
	assert_eq(asm.evicted_frames,1, "expired frame counted")
	assert_eq(asm.missing_parts,1, "its one missing part counted")
	assert_eq(asm.completed_frames,0, "expired frame never applied")


func test_oversized_frame_never_empty() -> void:
	var asm := GoSnapshotAssembler.new()
	var frame := _push_all(asm, _parts_for(5000,120))
	assert_false(frame.is_empty(), "120 records complete across3 parts")
	assert_eq(_net_ids(frame).size(),120, "never degrade to an empty set")


func test_single_snapshot_supersedes_and_goes_stale() -> void:
	var asm := GoSnapshotAssembler.new()
	var parts := _parts_for(1200,65) #2 parts; push only the first
	assert_true(asm.push_part(parts[0]).is_empty(), "incomplete frame buffered")
	var whole := _part(1202,0,1,[7,8])
	whole.erase("part_index")
	whole.erase("part_count")
	var frame: Dictionary = asm.push_single(whole)
	assert_false(frame.is_empty(), "whole snapshot completes immediately")
	assert_eq(asm.pending_frames(),0, "incomplete frame superseded")
	assert_eq(asm.evicted_frames,1, "supersede counted")
	assert_eq(asm.missing_parts,1, "the one missing part reported")
	# Replaying the same whole snapshot is stale.
	assert_true(asm.push_single(whole).is_empty(), "stale whole snapshot dropped")
	assert_eq(asm.stale_drops,1, "stale whole counted")


## Hand-builds a MSG_SNAPSHOT_PART datagram:26 B header + fixed block (11 +1
## +45) + part meta (2) + count (1) + n*20 records, little-endian, v2.
func _encode_part_for_test(tick: int, index: int, count: int, net_ids: Array) -> PackedByteArray:
	var b := PackedByteArray()
	# Header.
	_append_u16(b, GoProtocol.MAGIC)
	b.append(GoProtocol.VERSION)
	b.append(GoProtocol.MSG_SNAPSHOT_PART)
	_append_u16(b,0) # flags
	_append_u64(b,7) # session
	_append_u32(b,42) # seq
	_append_u32(b,41) # ack
	_append_u32(b,0) # ackBits
	# Fixed block.
	_append_u32(b, tick) # server_tick
	_append_u32(b, tick -1) # input_ack_tick
	b.append(0) # input_margin (s8)
	_append_u16(b,0) # substitutions
	b.append(0) # flags
	for i in 45:
		b.append(0) # own state (zeros; own["health"] etc. stay0)
	# Part meta + records.
	b.append(index)
	b.append(count)
	b.append(net_ids.size())
	for id: int in net_ids:
		_append_u16(b, id) # net_id
		for i in 12:
			b.append(0) # x,y,z f32
		_append_u16(b,0) # yaw
		_append_u16(b,100) # health
		b.append(0) # flags
		b.append(0) # action
	return b


func _append_u16(b: PackedByteArray, v: int) -> void:
	var i := b.size()
	b.resize(i +2)
	b.encode_u16(i, v)


func _append_u32(b: PackedByteArray, v: int) -> void:
	var i := b.size()
	b.resize(i +4)
	b.encode_u32(i, v)


func _append_u64(b: PackedByteArray, v: int) -> void:
	var i := b.size()
	b.resize(i +8)
	b.encode_u64(i, v)
