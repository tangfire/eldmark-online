extends TestCase
## M6-1C §3 — directed event ordering at the REAL transport entry: events
## are injected as ENCODED bytes (header + payload) through
## _handle_datagram in a forced order, and the test asserts what each layer
## guarantees:
## - per-event ACK: every arrival (first copy AND retransmit) is acked;
## - dedup: one delivery per seq no matter how often it arrives;
## - business ORDER: spawn/hit/despawn reach the application in SERVER SEQ
##   order even when the network delivers seq2 before seq1 — the original
##   stack consumed ENet's reliable ordered channel, and a despawn applied
##   before its spawn would leave a phantom entity alive.
## A reorders=0 run would prove nothing; these tests FORCE the reordering.


const HEADER: int = GoProtocol.HEADER_SIZE


class Spy extends GoZoneTransport:
	## Decoded events in DELIVERY order (the ordered playout's output).
	var delivered: Array = []
	## packet_received emissions (each delivery also reaches the app boundary).
	var emitted: int = 0
	## EVENT_ACK payloads seen on the way out (seq), in send order.
	var acked: Array = []

	func _deliver_event_dict(d: Dictionary) -> void:
		delivered.append(d)
		super(d)

	func _send_our(out: PackedByteArray, is_auth: bool) -> void:
		if not is_auth and out.size() >= HEADER + 4 \
				and out.decode_u8(3) == GoProtocol.MSG_EVENT_ACK:
			acked.append(out.decode_u32(HEADER))
		super(out, is_auth)


func _connect_spy() -> Spy:
	var spy := Spy.new()
	spy._state = GoZoneTransport.St.CONNECTED
	spy._session_id = 9
	spy.packet_received.connect(
		func(_peer: int, _bytes: PackedByteArray) -> void: spy.emitted += 1)
	return spy


func _app_u32(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 4)
	out.encode_u32(at, v)


func _app_u16(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 2)
	out.encode_u16(at, v)


func _app_u8(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 1)
	out.encode_u8(at, v)


## EVENT_SPAWN: target u16, name_len u16, name, x/y/z/yaw f32, max_health u16.
func _spawn_event(seq: int, target: int, name: String) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, 100)
	_app_u8(out, GoProtocol.EVENT_SPAWN)
	_app_u16(out, target)
	_app_u16(out, name.length())
	out.append_array(name.to_utf8_buffer())
	var at := out.size()
	out.resize(at + 16)
	out.encode_float(at, 0.0)
	out.encode_float(at + 4, 10.2)
	out.encode_float(at + 8, 0.0)
	out.encode_float(at + 12, 0.0)
	_app_u16(out, 100)
	# v3 (M6-2A): realm u8 + flags u8 trail the SPAWN payload.
	_app_u8(out, 1)
	_app_u8(out, 0)
	return out


## EVENT_HIT: attacker u16, target u16, amount u16, damage_type u8,
## hit_flags u8, attack_id u32.
func _hit_event(seq: int, attacker: int, target: int) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, 101)
	_app_u8(out, GoProtocol.EVENT_HIT)
	_app_u16(out, attacker)
	_app_u16(out, target)
	_app_u16(out, 90)
	_app_u8(out, 1)
	_app_u8(out, 0)
	_app_u32(out, 1)
	return out


## EVENT_DESPAWN: target u16, reason u8.
func _despawn_event(seq: int, target: int) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, 102)
	_app_u8(out, GoProtocol.EVENT_DESPAWN)
	_app_u16(out, target)
	_app_u8(out, 0)
	return out


func _kinds(spy: Spy) -> Array:
	var out: Array = []
	for d: Dictionary in spy.delivered:
		out.append([int(d["seq"]), int(d["kind"])])
	return out


## The headline dependency: seq2 (HIT) arrives BEFORE seq1 (SPAWN). The
## application must still see SPAWN first — a hit applied to an entity that
## does not exist yet is exactly what ordered delivery used to prevent.
func test_hit_before_spawn_applies_in_seq_order() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_hit_event(2, 1, 42))
	assert_eq(spy.delivered.size(), 0, "seq2 must wait for seq1 (no reorder)")
	spy._handle_datagram(_spawn_event(1, 42, "Target"))
	assert_eq(spy.delivered.size(), 2, "both delivered once the gap fills")
	assert_eq(_kinds(spy), [[1, GoProtocol.EVENT_SPAWN], [2, GoProtocol.EVENT_HIT]],
		"delivery order is server seq order despite network order2,1")
	assert_eq(spy.acked, [2, 1], "both arrivals acked (per-event, arrival order)")
	assert_eq(spy.emitted, 2, "both reached the application boundary")
	assert_eq(spy.event_apply_gaps, 0, "nothing skipped")


## The phantom-entity dependency: DESPAWN(seq2) before SPAWN(seq1) of the
## same body. In-order application ends with the body GONE; arrival-order
## application would ignore the unknown despawn, apply the spawn and leave a
## phantom alive forever (snapshots never remove entities).
func test_despawn_before_spawn_ends_gone() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_despawn_event(2, 77))
	assert_eq(spy.delivered.size(), 0, "despawn waits for the spawn")
	spy._handle_datagram(_spawn_event(1, 77, "Ghost"))
	assert_eq(_kinds(spy), [[1, GoProtocol.EVENT_SPAWN], [2, GoProtocol.EVENT_DESPAWN]],
		"spawn then despawn: the body ends gone")
	assert_eq(spy.event_apply_gaps, 0, "nothing skipped")


## Dedup: a retransmitted arrival is re-acked but never delivered twice.
func test_duplicate_arrival_reacked_not_redelivered() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_spawn_event(1, 5, "Once"))
	spy._handle_datagram(_spawn_event(1, 5, "Once"))
	spy._handle_datagram(_spawn_event(1, 5, "Once"))
	assert_eq(spy.delivered.size(), 1, "delivered exactly once")
	assert_eq(spy.acked, [1, 1, 1], "EVERY arrival is acked (lost-ack recovery)")
	assert_eq(spy.emitted, 1, "one application-boundary emission")


## The skip rule: a seq the server dropped after its retransmission bound
## must not stall the lane forever. With the wait shortened for the test,
## the buffered successor is delivered and the gap is counted.
func test_dropped_head_skips_after_bound() -> void:
	var spy := _connect_spy()
	spy.event_skip_wait_us =100000
	spy._handle_datagram(_hit_event(3, 1, 9)) # seq1 never arrives
	assert_eq(spy.delivered.size(), 0, "waiting for the missing head")
	OS.delay_msec(150)
	spy._handle_datagram(_spawn_event(4, 9, "Late")) # another arrival runs the check
	assert_eq(spy.delivered.size(), 2, "the gap is skipped, the lane keeps flowing")
	assert_eq(_kinds(spy), [[3, GoProtocol.EVENT_HIT], [4, GoProtocol.EVENT_SPAWN]],
		"delivery resumes at the buffered seq")
	assert_eq(spy.event_apply_gaps, 2, "seq1 and seq2 counted as skipped")
	# A straggler of the skipped run arrives late: it is behind the cursor —
	# re-acked, never delivered out of order.
	spy._handle_datagram(_spawn_event(1, 1, "Straggler"))
	assert_eq(spy.delivered.size(), 2, "the straggler is not delivered")
	assert_eq(spy.acked.size(), 3, "but it is still acked (3 arrivals, 3 acks)")


## uint32 wraparound of the playout cursor: ...FE, FF, then1 (seq0 is
## reserved and skipped, matching the server), and a pre-wrap duplicate is
## only re-acked.
func test_playout_cursor_wraps_uint32() -> void:
	var spy := _connect_spy()
	spy._next_event_seq = 0xFFFFFFFE
	spy._handle_datagram(_hit_event(0xFFFFFFFE, 1, 1))
	spy._handle_datagram(_spawn_event(0xFFFFFFFF, 2, "PreWrap"))
	spy._handle_datagram(_spawn_event(1, 3, "PostWrap"))
	assert_eq(spy.delivered.size(), 3, "all three delivered across the wrap")
	assert_eq(int(spy.delivered[0]["seq"]), 0xFFFFFFFE, "pre-wrap first")
	assert_eq(int(spy.delivered[2]["seq"]), 1, "post-wrap last (seq0 skipped)")
	assert_eq(spy.event_apply_gaps, 0, "no gap was skipped")
	spy._handle_datagram(_hit_event(0xFFFFFFFE, 1, 1)) # pre-wrap duplicate
	assert_eq(spy.delivered.size(), 3, "the pre-wrap duplicate is not redelivered")
	assert_eq(spy.acked.back(), 0xFFFFFFFE, "but it is re-acked")
