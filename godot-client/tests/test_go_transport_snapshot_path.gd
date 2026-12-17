extends TestCase
## M6-1C §2 — the REAL transport receive path with ENCODED bytes: packets
## are injected at _handle_datagram (the same function _read_packets lands
## on after pulling off the socket), so header decode, type dispatch,
## GoProtocol decoding and the assembler all run — handlers called directly
## would bypass exactly the assembly under test.
##
## Scenarios (the audit's list): sharded tick100 part0 -> whole102 ->
## late100 part1 applies ONLY102; a full shard104 followed by an old whole
##102 applies ONLY104; duplicates, missing parts, reorder and a uint32
## wrap are tolerated with the documented counters; records map the
## Eldmark grounded flag bit onto the client wire bit.

const HEADER: int = GoProtocol.HEADER_SIZE
const ENTITY_BYTES: int = GoProtocol.ENTITY_RECORD_BYTES


class Spy extends GoZoneTransport:
	## Every _apply_snapshot argument, in application order.
	var applied: Array = []
	## EVENT_ACK payloads seen on the way out (seq).
	var acked: Array = []
	## packet_received emissions (the application boundary), with payloads.
	var emitted: int = 0
	var emitted_packets: Array = []

	func _apply_snapshot(d: Dictionary) -> void:
		applied.append(d)
		super(d)

	func _send_our(out: PackedByteArray, is_auth: bool) -> void:
		if not is_auth and out.size() >= HEADER + 4 \
				and out.decode_u8(3) == GoProtocol.MSG_EVENT_ACK:
			acked.append(out.decode_u32(HEADER))
		super(out, is_auth)


func _connect_spy() -> Spy:
	var spy := Spy.new()
	spy._state = GoZoneTransport.St.CONNECTED
	spy._session_id = 7
	spy.packet_received.connect(
		func(_peer: int, bytes: PackedByteArray) -> void:
			spy.emitted += 1
			spy.emitted_packets.append(bytes))
	return spy


## One20 B entity record: net_id, x/y/z, yaw, health, flags, action.
func _record(net_id: int, flags: int) -> PackedByteArray:
	var out := PackedByteArray()
	out.resize(ENTITY_BYTES)
	out.encode_u16(0, net_id)
	out.encode_float(2, 10.2)
	out.encode_float(6, 0.0)
	out.encode_float(10, float(net_id))
	out.encode_u16(14, 0)
	out.encode_u16(16, 100)
	out.encode_u8(18, flags)
	out.encode_u8(19, 0)
	return out


## The snapshot fixed block the decoders read (mirror of _decode_snapshot_fixed).
func _fixed(tick: int, ack: int) -> PackedByteArray:
	var out := PackedByteArray()
	var at := 0
	#12 B preamble +45 B OwnState (the decoder consumes off +=45).
	out.resize(4 + 4 + 1 + 2 + 1 + 45)
	out.encode_u32(at, tick)
	out.encode_u32(at + 4, ack)
	out.encode_s8(at + 8, 0)
	out.encode_u16(at + 9, 0)
	out.encode_u8(at + 11, 0)
	# OwnState: zeros are fine — the tests assert tick/entities/ack.
	return out


func _packet(msg_type: int, fixed: PackedByteArray, tail: PackedByteArray) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, msg_type, 7, 1, 0)
	out.append_array(fixed)
	out.append_array(tail)
	return out


func _whole(tick: int, ack: int, records: Array) -> PackedByteArray:
	var tail := PackedByteArray()
	tail.append(records.size())
	for r: PackedByteArray in records:
		tail.append_array(r)
	return _packet(GoProtocol.MSG_SNAPSHOT, _fixed(tick, ack), tail)


func _part(tick: int, ack: int, idx: int, count: int, records: Array) -> PackedByteArray:
	var mid := PackedByteArray()
	mid.append(idx)
	mid.append(count)
	mid.append(records.size())
	for r: PackedByteArray in records:
		mid.append_array(r)
	return _packet(GoProtocol.MSG_SNAPSHOT_PART, _fixed(tick, ack), mid)


func _ids(d: Dictionary) -> Array:
	var out: Array = []
	for e: Dictionary in d["entities"]:
		out.append(int(e["net_id"]))
	out.sort()
	return out


## The audit's headline scenario: part0 of a sharded frame100 arrives, then
## a whole frame102, then the late part1 of100 — only102 may be applied.
func test_shard_then_whole_then_late_part_applies_whole_only() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_part(100, 99, 0, 2, [_record(11, 0), _record(12, 0)]))
	assert_eq(spy.applied.size(), 0, "half of frame100 must not apply")
	spy._handle_datagram(_whole(102, 101, [_record(11, 0), _record(13, 0)]))
	assert_eq(spy.applied.size(), 1, "whole102 applies")
	spy._handle_datagram(_part(100, 99, 1, 2, [_record(14, 0)]))
	assert_eq(spy.applied.size(), 1, "late part of a superseded frame must not apply")
	assert_eq(int(spy.applied[0]["server_tick"]), 102, "final tick is102")
	assert_eq(int(spy.applied[0]["input_ack_tick"]), 101, "input ack rides the applied frame")
	assert_eq(_ids(spy.applied[0]), [11, 13], "entity set comes from102")
	assert_eq(spy.emitted, 1, "one application, one emission")
	assert_eq(spy._snapshot_asm.stale_drops, 1, "the late part is counted stale")


## A completed sharded frame104 followed by an OLD whole102: only104.
func test_full_shard_then_old_whole_applies_shard_only() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_part(104, 103, 0, 2, [_record(21, 0), _record(22, 0)]))
	spy._handle_datagram(_part(104, 103, 1, 2, [_record(23, 0)]))
	assert_eq(spy.applied.size(), 1, "frame104 completes")
	spy._handle_datagram(_whole(102, 101, [_record(24, 0)]))
	assert_eq(spy.applied.size(), 1, "the old whole102 must be dropped")
	assert_eq(int(spy.applied[0]["server_tick"]), 104, "final tick is104")
	assert_eq(_ids(spy.applied[0]), [21, 22, 23], "entity set comes from104")
	assert_eq(spy._snapshot_asm.stale_drops, 1, "the old whole is counted stale")


## Duplicate parts are idempotent: one application, duplicates counted.
func test_duplicate_parts_idempotent() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_part(110, 109, 0, 2, [_record(31, 0), _record(32, 0)]))
	spy._handle_datagram(_part(110, 109, 0, 2, [_record(31, 0), _record(32, 0)]))
	assert_eq(spy.applied.size(), 0, "still half after a duplicate")
	spy._handle_datagram(_part(110, 109, 1, 2, [_record(33, 0)]))
	assert_eq(spy.applied.size(), 1, "completes exactly once")
	assert_eq(spy._snapshot_asm.duplicate_parts, 1, "the duplicate is counted")
	assert_eq(_ids(spy.applied[0]), [31, 32, 33], "no duplicated records")


## A missing part never applies; the next complete frame recovers.
func test_missing_part_then_recovery() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_part(112, 111, 0, 2, [_record(41, 0), _record(42, 0)]))
	assert_eq(spy.applied.size(), 0, "no application while a part is missing")
	spy._handle_datagram(_part(114, 113, 0, 2, [_record(41, 0), _record(43, 0)]))
	spy._handle_datagram(_part(114, 113, 1, 2, [_record(44, 0)]))
	assert_eq(spy.applied.size(), 1, "the next complete frame applies")
	assert_eq(int(spy.applied[0]["server_tick"]), 114, "recovered at114")
	assert_eq(spy._snapshot_asm.evicted_frames, 1, "the broken frame is evicted")
	assert_eq(spy._snapshot_asm.missing_parts, 1, "its missing part is counted")


## Arrival order inside a frame does not matter (reordered parts).
func test_reordered_parts_complete_once() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_part(116, 115, 1, 2, [_record(53, 0)]))
	assert_eq(spy.applied.size(), 0, "part1 alone does not complete")
	spy._handle_datagram(_part(116, 115, 0, 2, [_record(51, 0), _record(52, 0)]))
	assert_eq(spy.applied.size(), 1, "part0 completes the frame")
	assert_eq(_ids(spy.applied[0]), [51, 52, 53], "index-order concatenation")


## uint32 wraparound: a frame completed near MaxUint32, then tick1 after the
## wrap applies (signed distance), and a late part of the old frame is stale.
func test_uint32_wrap_frame_boundary() -> void:
	var spy := _connect_spy()
	var old_tick := 0xFFFFFFFE
	spy._handle_datagram(_part(old_tick, old_tick - 1, 0, 2, [_record(61, 0), _record(62, 0)]))
	spy._handle_datagram(_part(old_tick, old_tick - 1, 1, 2, [_record(63, 0)]))
	assert_eq(spy.applied.size(), 1, "the pre-wrap frame completes")
	spy._handle_datagram(_whole(1, 0, [_record(61, 0), _record(64, 0)]))
	assert_eq(spy.applied.size(), 2, "tick1 after the wrap is newer")
	assert_eq(int(spy.applied[1]["server_tick"]), 1, "the post-wrap frame applied")
	spy._handle_datagram(_part(old_tick, old_tick - 1, 1, 2, [_record(63, 0)]))
	assert_eq(spy.applied.size(), 2, "the pre-wrap straggler stays stale")
	assert_eq(spy._snapshot_asm.stale_drops, 1, "counted stale across the wrap")


## The grounded flag mapping: Eldmark's ENT_FLAG_GROUNDED (bit2) becomes the
## client wire FLAG_GROUNDED (bit0); without it the record is0 — no more
## hardcoded standing state (M6-1C §2, paired with the Go-side
## TestEntityRecordGroundedFlag).
func test_grounded_flag_mapping() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_whole(120, 119, [
		_record(71, GoProtocol.ENT_FLAG_GROUNDED),
		_record(72, GoProtocol.ENT_FLAG_DEAD),
		_record(73, 0),
	]))
	assert_eq(spy.applied.size(), 1, "applied")
	assert_eq(spy.emitted, 1, "one emission at the application boundary")
	# Decode the EMITTED original-protocol snapshot: this is exactly what the
	# rest of the client consumes, so the flag mapping is asserted on it.
	var snap: NetMessages.Snapshot = NetMessages.Snapshot.decode(spy.emitted_packets[0])
	var by_id := {}
	for record: EntityRecord in snap.records:
		by_id[record.net_id] = record.flags
	assert_eq(int(by_id[71]) & EntityRecord.FLAG_GROUNDED != 0, true,
		"ENT_FLAG_GROUNDED (bit2) maps to the wire FLAG_GROUNDED (bit0)")
	assert_eq(int(by_id[72]), 0, "dead does not imply grounded (was the hardcoded state)")
	assert_eq(int(by_id[73]), 0, "airborne record carries no bits")
	assert_eq(GoProtocol.ENT_FLAG_GROUNDED, 4, "bit2 (bits0-1 are dead/player)")
