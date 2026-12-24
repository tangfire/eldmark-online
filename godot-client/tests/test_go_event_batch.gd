extends TestCase
## M7-05 v4 event batch / ACK batch protocol and transport tests.
## Verifies frozen v3 compatibility, v4 header/welcome capabilities, batch
## decode, ordered dedup/playout, per-arrival ACK semantics (single ACKs for
## the event-batch-only mode, one explicit ACK batch for v4+ACK), and that an
## old/unnegotiated session never consumes batch datagrams.


const HEADER: int = GoProtocol.HEADER_SIZE


class BatchSpy extends GoZoneTransport:
	var delivered: Array = []
	## Datagrams passed to _send_our (excluding auth).
	var sent: Array = []

	func _deliver_event_dict(d: Dictionary) -> void:
		delivered.append(d)
		super(d)

	func _send_our(out: PackedByteArray, is_auth: bool) -> void:
		if not is_auth:
			var copy: PackedByteArray = out.duplicate()
			copy.encode_u8(2, _wire_version)
			sent.append(copy)
		super(out, is_auth)

	func sent_types() -> Array:
		var out: Array = []
		for b: PackedByteArray in sent:
			out.append(int(b.decode_u8(3)))
		return out

	func ack_batch_seqs() -> Array:
		var out: Array = []
		for b: PackedByteArray in sent:
			if b.decode_u8(3) != GoProtocol.MSG_EVENT_ACK_BATCH:
				continue
			var n: int = b.decode_u8(HEADER)
			var seqs: Array = []
			for i in n:
				seqs.append(b.decode_u32(HEADER + 1 + i * 4))
			out.append(seqs)
		return out

	func ack_single_seqs() -> Array:
		var out: Array = []
		for b: PackedByteArray in sent:
			if b.decode_u8(3) != GoProtocol.MSG_EVENT_ACK:
				continue
			out.append(b.decode_u32(HEADER))
		return out


class AuthSpy extends GoZoneTransport:
	var sent: Array = []
	var failed: bool = false

	func _init() -> void:
		_socket = PacketPeerUDP.new()

	func close() -> void:
		# poll() calls close() on the final auth timeout; overriding avoids a
		# self-signal connection cycle that would leak this RefCounted spy.
		failed = true
		super.close()

	func _read_packets() -> void:
		pass

	func _send_our(out: PackedByteArray, is_auth: bool) -> void:
		var copy: PackedByteArray = out.duplicate()
		if not is_auth:
			copy.encode_u8(2, _wire_version)
		sent.append(copy)


func _auth_spy(version: int) -> AuthSpy:
	var spy := AuthSpy.new()
	spy._state = GoZoneTransport.St.CONNECTING
	spy.preferred_protocol_version = version
	spy._wire_version = version
	var hello := NetMessages.Hello.new()
	hello.protocol_version = NetProtocol.PROTOCOL_VERSION
	hello.display_name = "AuthSpy"
	hello.ticket = "ticket-same-nonce".to_utf8_buffer()
	assert_eq(spy.send_auth(GoZoneTransport.SERVER_PEER, hello.encode()), OK, "send_auth")
	return spy


func _reject_packet(code: int, reason: String) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_REJECT, 0, 0, 0, GoProtocol.VERSION_V3)
	_app_u8(out, code)
	var rb: PackedByteArray = reason.to_utf8_buffer()
	_app_u16(out, rb.size())
	out.append_array(rb)
	return out


func _welcome_packet(version: int, caps: int) -> PackedByteArray:
	var w := PackedByteArray()
	GoProtocol.write_header(w, GoProtocol.MSG_WELCOME, 9, 1, 0, version)
	_app_u32(w, 10); _app_u32(w, 1); _app_u32(w, 3)
	for i in 4:
		_app_u32(w, 0)
	_app_u16(w, 3); w.append_array("foo".to_utf8_buffer())
	_app_u16(w, 1); w.append_array("a".to_utf8_buffer())
	if version == GoProtocol.VERSION_V4:
		_app_u8(w, caps)
	return w


func _spy(event_batch: bool, ack_batch: bool) -> BatchSpy:
	var spy := BatchSpy.new()
	spy._state = GoZoneTransport.St.CONNECTED
	spy._session_id = 9
	spy._wire_version = GoProtocol.VERSION_V4
	spy._event_batch = event_batch
	spy._ack_batch = ack_batch
	spy._next_event_seq = 1
	return spy


func _app_u8(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 1)
	out.encode_u8(at, v)


func _app_u16(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 2)
	out.encode_u16(at, v)


func _app_u32(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 4)
	out.encode_u32(at, v)


func _event_hit(seq: int, attacker: int, target: int, attack_id: int) -> PackedByteArray:
	var out := PackedByteArray()
	_app_u32(out, seq)
	_app_u32(out, 100 + seq)
	_app_u8(out, GoProtocol.EVENT_HIT)
	_app_u16(out, attacker)
	_app_u16(out, target)
	_app_u16(out, 55)
	_app_u8(out, 1)
	_app_u8(out, 0)
	_app_u32(out, attack_id)
	return out


func _event_respawn(seq: int, target: int) -> PackedByteArray:
	var out := PackedByteArray()
	_app_u32(out, seq)
	_app_u32(out, 200 + seq)
	_app_u8(out, GoProtocol.EVENT_RESPAWN)
	_app_u16(out, target)
	return out


func _batch_packet(events: Array) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT_BATCH, 9, 1, 0, GoProtocol.VERSION_V4)
	_app_u8(out, events.size())
	for body: PackedByteArray in events:
		out.append_array(body)
	return out


func test_protocol_v4_header_and_welcome_capabilities() -> void:
	# v3 header decode unchanged; v4 accepted; other versions rejected.
	var v3 := PackedByteArray()
	GoProtocol.write_header(v3, GoProtocol.MSG_EVENT, 9, 1, 0)
	v3.resize(HEADER)
	assert_false(GoProtocol.read_header(v3).is_empty(), "v3 header accepted")
	var v4 := PackedByteArray()
	GoProtocol.write_header(v4, GoProtocol.MSG_EVENT_BATCH, 9, 1, 0, GoProtocol.VERSION_V4)
	v4.resize(HEADER)
	assert_false(GoProtocol.read_header(v4).is_empty(), "v4 header accepted")
	var bad := v4.duplicate()
	bad.encode_u8(2, 5)
	assert_true(GoProtocol.read_header(bad).is_empty(), "v5 header rejected")
	var auth4: PackedByteArray = GoProtocol.encode_auth("t".to_utf8_buffer(), 7, GoProtocol.VERSION_V4)
	assert_eq(auth4.decode_u8(2), GoProtocol.VERSION_V4, "v4 AUTH offered version")
	assert_eq(auth4.decode_u16(HEADER), 1, "ticket length")
	# v3 WELCOME dict has no capabilities key; v4 has exactly one trailing byte.
	var w3 := PackedByteArray()
	GoProtocol.write_header(w3, GoProtocol.MSG_WELCOME, 9, 1, 0)
	_app_u32(w3, 10); _app_u32(w3, 1); _app_u32(w3, 3)
	for i in 4:
		_app_u32(w3, 0) # spawn x/y/z + yaw as 4 f32 = 16 B
	_app_u16(w3, 3); w3.append_array("foo".to_utf8_buffer())
	_app_u16(w3, 1); w3.append_array("a".to_utf8_buffer())
	var d3: Dictionary = GoProtocol.decode_welcome(w3)
	assert_eq(str(d3.get("zone_id", "")), "foo", "v3 welcome zone")
	assert_false(d3.has("capabilities"), "v3 welcome has no capability byte")
	var w4 := w3.duplicate()
	w4.encode_u8(2, GoProtocol.VERSION_V4)
	_app_u8(w4, GoProtocol.CAP_EVENT_BATCH | GoProtocol.CAP_EVENT_ACK_BATCH)
	var d4: Dictionary = GoProtocol.decode_welcome(w4)
	assert_eq(int(d4.get("capabilities", 0)),
		GoProtocol.CAP_EVENT_BATCH | GoProtocol.CAP_EVENT_ACK_BATCH, "v4 welcome capabilities")
	var missing := w4.duplicate()
	missing.resize(missing.size() - 1)
	assert_true(GoProtocol.decode_welcome(missing).is_empty(), "v4 welcome missing caps rejected")


func test_ack_batch_golden_and_limits() -> void:
	var b: PackedByteArray = GoProtocol.encode_event_ack_batch([1, 0xDEADBEEF])
	assert_eq(b.size(), HEADER + 1 + 8, "ack batch size")
	assert_eq(b.decode_u8(2), GoProtocol.VERSION_V4, "ack batch version")
	assert_eq(b.decode_u8(3), GoProtocol.MSG_EVENT_ACK_BATCH, "ack batch type")
	assert_eq(b.decode_u8(HEADER), 2, "ack batch count")
	assert_eq(b.decode_u32(HEADER + 1), 1, "seq 1")
	assert_eq(b.decode_u32(HEADER + 5), 0xDEADBEEF, "seq 2")
	assert_true(GoProtocol.encode_event_ack_batch([]).is_empty(), "empty ack batch rejected")
	var too_many: Array = []
	for i in GoProtocol.MAX_ACK_BATCH_SEQS + 1:
		too_many.append(i + 1)
	assert_true(GoProtocol.encode_event_ack_batch(too_many).is_empty(), "129 seqs rejected")


func test_event_batch_wire_roundtrip_and_rejections() -> void:
	var pkt := _batch_packet([
		_event_hit(1, 3, 7, 16386),
		_event_respawn(2, 7),
	])
	var evs: Array = GoProtocol.decode_event_batch(pkt)
	assert_eq(evs.size(), 2, "two events decoded")
	assert_eq(int(evs[0]["seq"]), 1, "seq1")
	assert_eq(int(evs[0]["attack_id"]), 16386, "ability attack id preserved")
	assert_eq(int(evs[1]["kind"]), GoProtocol.EVENT_RESPAWN, "kind preserved")
	# v3 header with batch payload rejected.
	var v3 := pkt.duplicate()
	v3.encode_u8(2, GoProtocol.VERSION_V3)
	assert_true(GoProtocol.decode_event_batch(v3).is_empty(), "v3 batch rejected")
	# Truncated / trailing / count zero / count 65 rejected.
	assert_true(GoProtocol.decode_event_batch(pkt.slice(0, pkt.size() - 1)).is_empty(), "truncated")
	var trailing := pkt.duplicate()
	trailing.append(0)
	assert_true(GoProtocol.decode_event_batch(trailing).is_empty(), "trailing byte")
	var zero := pkt.duplicate()
	zero.encode_u8(HEADER, 0)
	assert_true(GoProtocol.decode_event_batch(zero).is_empty(), "zero count")
	var over := pkt.duplicate()
	over.encode_u8(HEADER, GoProtocol.MAX_BATCH_EVENTS + 1)
	assert_true(GoProtocol.decode_event_batch(over).is_empty(), "count 65")


func test_batch_transport_ordered_dedup_and_one_ack_batch() -> void:
	var spy := _spy(true, true)
	# Batch arrives with seq2 before seq1 in a separate datagram (reorder).
	spy._handle_datagram(_batch_packet([_event_respawn(2, 7)]))
	assert_eq(spy.delivered.size(), 0, "seq2 waits in ordered playout")
	assert_eq(spy.ack_batch_seqs(), [[2]], "arrival acked immediately as batch")
	spy._handle_datagram(_batch_packet([_event_hit(1, 3, 7, 16386), _event_respawn(3, 7)]))
	assert_eq(spy.delivered.size(), 3, "all three delivered once gap fills")
	assert_eq(int(spy.delivered[0]["seq"]), 1, "server seq order first")
	assert_eq(int(spy.delivered[1]["seq"]), 2, "server seq order second")
	assert_eq(int(spy.delivered[2]["seq"]), 3, "server seq order third")
	assert_eq(spy.ack_batch_seqs(), [[2], [1, 3]], "one ACKBatch per arriving batch")
	assert_eq(spy._ack_batch_datagrams, 2, "two ack batch datagrams")
	assert_eq(spy._ack_batch_items, 3, "three explicitly acked seqs")
	# Retransmitted duplicate batch: re-acked explicitly, never re-delivered.
	spy._handle_datagram(_batch_packet([_event_hit(1, 3, 7, 16386), _event_respawn(3, 7)]))
	assert_eq(spy.delivered.size(), 3, "duplicate events not re-applied")
	assert_eq(spy.ack_batch_seqs().size(), 3, "duplicate arrivals re-acked")
	assert_eq(spy._ack_batch_items, 5, "duplicate seqs included in re-ack")
	assert_eq(spy._event_batch_datagrams, 3, "three batch datagrams counted")
	assert_eq(spy._event_batch_events, 5, "five event arrivals counted")
	assert_eq(spy._events_delivered, 3, "three business deliveries")
	assert_eq(spy._duplicate_events_suppressed, 2, "two duplicate arrivals suppressed")
	assert_eq(spy._ack_single_datagrams, 0, "no single ACK in v4 batch+ack mode")
	assert_eq(spy._single_event_datagrams, 0, "no single event datagrams")
	assert_eq(spy.event_apply_gaps, 0, "no gaps")
	var pinfo: Dictionary = spy.get_go_protocol_info()
	assert_eq(int(pinfo.get("events_delivered", 0)), 3, "protocol info exposes delivered")
	assert_eq(int(pinfo.get("duplicate_events_suppressed", 0)), 2, "protocol info exposes duplicates")
	assert_eq(int(pinfo.get("ack_batch_items", 0)), 5, "protocol info exposes ACK items")
	spy.free()


func test_batch_transport_event_batch_only_acks_singly() -> void:
	var spy := _spy(true, false)
	spy._handle_datagram(_batch_packet([_event_hit(1, 3, 7, 2), _event_respawn(2, 7)]))
	assert_eq(spy.delivered.size(), 2, "both delivered")
	assert_eq(spy.sent_types(), [GoProtocol.MSG_EVENT_ACK, GoProtocol.MSG_EVENT_ACK],
		"event-batch-only mode sends one MsgEventAck per seq")
	assert_eq(spy.ack_single_seqs(), [1, 2], "single ACK seqs in arrival order")
	assert_eq(spy.sent[0].decode_u8(2), GoProtocol.VERSION_V4, "ACK header keeps negotiated v4")
	assert_eq(spy._ack_batch_datagrams, 0, "no ACK batch in this mode")
	assert_eq(spy._ack_single_datagrams, 2, "two single ACK datagrams")
	assert_eq(spy._ack_single_items, 2, "two single ACK seq items")
	assert_eq(spy._events_delivered, 2, "both events delivered once")
	spy.free()


func test_batch_transport_unnegotiated_drops_batch() -> void:
	var spy := _spy(false, false)
	spy._handle_datagram(_batch_packet([_event_hit(1, 3, 7, 2)]))
	assert_eq(spy.delivered.size(), 0, "unnegotiated client never applies batch")
	assert_eq(spy.sent.size(), 0, "unnegotiated client sends no ACK")
	assert_eq(spy._dropped_in, 1, "batch counted as dropped-in")
	spy.free()


func test_v3_single_event_counters() -> void:
	var spy := BatchSpy.new()
	spy._state = GoZoneTransport.St.CONNECTED
	spy._session_id = 9
	spy._wire_version = GoProtocol.VERSION_V3
	spy._event_batch = false
	spy._ack_batch = false
	spy._next_event_seq = 1
	var packet := PackedByteArray()
	GoProtocol.write_header(packet, GoProtocol.MSG_EVENT, 9, 1, 0, GoProtocol.VERSION_V3)
	packet.append_array(_event_hit(1, 3, 7, 2))
	spy._handle_datagram(packet)
	assert_eq(spy.delivered.size(), 1, "v3 single event delivered")
	assert_eq(spy.sent_types(), [GoProtocol.MSG_EVENT_ACK], "one single ACK")
	assert_eq(spy._ack_single_datagrams, 1, "single ACK datagram counted")
	assert_eq(spy._ack_single_items, 1, "single ACK item counted")
	assert_eq(spy._single_event_datagrams, 1, "single event datagram counted")
	assert_eq(spy._ack_batch_datagrams, 0, "no batch ACK in v3")
	assert_eq(spy._event_batch_datagrams, 0, "no event batch in v3")
	assert_eq(spy._events_delivered, 1, "delivered event counted")
	assert_eq(spy.sent[0].decode_u8(2), GoProtocol.VERSION_V3, "v3 ACK header")
	spy.free()


func test_auth_fallback_matrix() -> void:
	# 1) Old v0.5.1 server: silent timeout after 45 ticks -> retry v3 with the
	# same ticket/nonce payload; record reason and elapsed time.
	var spy := _auth_spy(GoProtocol.VERSION_V4)
	assert_eq(spy.sent.size(), 1, "initial v4 AUTH")
	assert_eq(spy.sent[0].decode_u8(2), GoProtocol.VERSION_V4, "AUTH offered v4")
	spy.poll(GoZoneTransport.AUTH_V4_FALLBACK_TICKS - 1)
	assert_eq(spy.sent.size(), 1, "no fallback before threshold")
	spy.poll(GoZoneTransport.AUTH_V4_FALLBACK_TICKS)
	assert_eq(spy.sent.size(), 2, "one v3 AUTH retry after timeout")
	assert_eq(spy.sent[1].decode_u8(2), GoProtocol.VERSION_V3, "fallback AUTH uses v3 header")
	assert_eq(spy.sent[0].slice(3), spy.sent[1].slice(3), "same ticket/nonce payload")
	assert_eq(spy._fallback_reason, "timeout", "fallback reason")
	assert_true(spy._fallback_elapsed_ms >= 0.0, "fallback elapsed recorded")
	assert_eq(spy._wire_version, GoProtocol.VERSION_V3, "wire downgraded")
	spy.close()
	spy.free()

	# 2) Explicit REJECT_VERSION for v4 AUTH triggers the same idempotent v3 retry.
	var spy2 := _auth_spy(GoProtocol.VERSION_V4)
	spy2._handle_datagram(_reject_packet(GoProtocol.REJECT_VERSION, "unsupported version"))
	assert_eq(spy2.sent.size(), 2, "REJECT_VERSION triggers one v3 retry")
	assert_eq(spy2.sent[1].decode_u8(2), GoProtocol.VERSION_V3, "retry v3")
	assert_eq(spy2.sent[0].slice(3), spy2.sent[1].slice(3), "same ticket/nonce payload")
	assert_eq(spy2._fallback_reason, "reject_version", "reason recorded")
	assert_eq(spy2._reject_code, GoProtocol.REJECT_VERSION, "reject code recorded")
	assert_eq(spy2._state, GoZoneTransport.St.AUTH_SENT, "still awaiting WELCOME")
	spy2.close()
	spy2.free()

	# 3) Business/admission rejects must NOT auto-retry with another protocol.
	for code: int in [GoProtocol.REJECT_BAD_TICKET, GoProtocol.REJECT_FULL,
			GoProtocol.REJECT_RATE_LIMIT, GoProtocol.REJECT_WRONG_ZONE,
			GoProtocol.REJECT_REPLAY, GoProtocol.REJECT_EXPIRED]:
		var s := _auth_spy(GoProtocol.VERSION_V4)
		s._handle_datagram(_reject_packet(code, "business reject"))
		assert_eq(s.sent.size(), 1, "no protocol retry for reject code %d" % code)
		assert_eq(s._fallback_reason, "", "no fallback reason for reject code %d" % code)
		assert_eq(s._reject_code, code, "reject code stored")
		s.close()
		s.free()

	# 4) New server with batching disabled replies a v3 WELCOME: runs v3.
	var s3 := _auth_spy(GoProtocol.VERSION_V4)
	s3._handle_datagram(_welcome_packet(GoProtocol.VERSION_V3, 0))
	assert_eq(s3._wire_version, GoProtocol.VERSION_V3, "disabled server negotiates v3")
	assert_false(s3._event_batch, "event batch off")
	assert_false(s3._ack_batch, "ACK batch off")
	s3.close()
	s3.free()

	# 5) Delayed v4 WELCOME arriving after the timeout fallback is still accepted
	# (actual negotiated version comes from WELCOME); batching stays consistent.
	var s4 := _auth_spy(GoProtocol.VERSION_V4)
	s4.poll(GoZoneTransport.AUTH_V4_FALLBACK_TICKS)
	assert_eq(s4.sent.size(), 2, "fallback sent before delayed WELCOME")
	s4._handle_datagram(_welcome_packet(GoProtocol.VERSION_V4,
		GoProtocol.CAP_EVENT_BATCH | GoProtocol.CAP_EVENT_ACK_BATCH))
	assert_eq(s4._wire_version, GoProtocol.VERSION_V4, "delayed v4 WELCOME accepted")
	assert_true(s4._event_batch, "v4 event batch negotiated")
	assert_true(s4._ack_batch, "v4 ACK batch negotiated")
	assert_true(s4._welcome_elapsed_ms >= 0.0, "welcome elapsed recorded")
	s4.close()
	s4.free()

	# 6) No WELCOME before the auth deadline: final timeout closes and signals.
	var s5 := _auth_spy(GoProtocol.VERSION_V4)
	s5._auth_deadline_us = Time.get_ticks_usec() - 1
	s5.poll(0)
	assert_true(s5.failed, "connection_failed emitted on final auth timeout")
	assert_eq(s5._state, GoZoneTransport.St.CLOSED, "transport closed after timeout")
	s5.free()
