class_name GoProtocol
extends RefCounted
## GDScript codec for the Eldmark Online Go Zone protocol DRAFT v2.
##
## Byte-for-byte port of tickfire/protocol (github.com/tangfire/tickfire): 26-byte
## little-endian header, AUTH/WELCOME/REJECT/INPUT_BATCH/SNAPSHOT/
## SNAPSHOT_PART/EVENT/EVENT_ACK/READY/LEAVE/PING/PONG. The GoZoneTransport
## uses it to talk to the Go Dedicated Zone and translates to/from the
## original NetMessages formats for NetClient.
## Any layout change must be mirrored in the Go package and covered by both test
## suites (golden vectors live in each repo).
##
## v2 (tickfire v0.3.0): MSG_SNAPSHOT_PART shards a snapshot frame whose
## records exceed the single-datagram budget (see MAX_SNAPSHOT_ENTITIES),
## and EVENT_ACK is per-seq (every arrival — including retransmitted
## duplicates — is acked; the GoZoneTransport already does this).

const MAGIC: int = 0x5A45
## Default/legacy wire version (v3 frozen bytes). v4 adds MsgEventBatch and
## MsgEventAckBatch plus a WELCOME capability byte; the header accepts 3 or 4.
const VERSION: int = 3
const VERSION_V3: int = 3
const VERSION_V4: int = 4
const HEADER_SIZE: int = 26
const MAX_DATAGRAM: int = 1200
const INPUT_RECORD_SIZE: int = 12
const MAX_BATCH_EVENTS: int = 64
const MAX_ACK_BATCH_SEQS: int = 128
const MAX_EVENT_BATCH_PAYLOAD: int = MAX_DATAGRAM - HEADER_SIZE - 1

## WELCOME v4 capability bits.
const CAP_EVENT_BATCH: int = 1 << 0
const CAP_EVENT_ACK_BATCH: int = 1 << 1

# Snapshot wire budget (mirror of tickfire protocol.go): a MsgSnapshot is
# header(26) + fixed block(57) + count(1) +20 B/record ->84+20n <=1200
# gives55 records per datagram; parts add2 B of meta and keep the same
# per-record budget.
const SNAPSHOT_FIXED_BYTES: int = 84
const ENTITY_RECORD_BYTES: int = 20
const MAX_SNAPSHOT_ENTITIES: int = (MAX_DATAGRAM - SNAPSHOT_FIXED_BYTES) / ENTITY_RECORD_BYTES
const SNAPSHOT_PART_TIMEOUT_TICKS: int =6

# Message types.
const MSG_AUTH: int = 0x01
const MSG_WELCOME: int = 0x02
const MSG_REJECT: int = 0x03
const MSG_INPUT_BATCH: int = 0x10
const MSG_SNAPSHOT: int = 0x11
const MSG_EVENT: int = 0x12
const MSG_EVENT_ACK: int = 0x13
const MSG_SNAPSHOT_PART: int = 0x14
const MSG_EVENT_BATCH: int = 0x15
const MSG_EVENT_ACK_BATCH: int = 0x16
const MSG_READY: int = 0x20
const MSG_LEAVE: int = 0x21
const MSG_PING: int = 0x30
const MSG_PONG: int = 0x31

# Reject codes (protocol.go).
const REJECT_BAD_TICKET: int = 1
const REJECT_EXPIRED: int = 2
const REJECT_REPLAY: int = 3
const REJECT_WRONG_ZONE: int = 4
const REJECT_VERSION: int = 5
const REJECT_DUPLICATE: int = 6
const REJECT_FULL: int = 7
const REJECT_PROTOCOL_ERR: int = 8
const REJECT_RATE_LIMIT: int = 9
## v3 (M6-2A): the ticket's realm this zone does not admit.
const REJECT_REALM: int = 10

## SPAWN event flags (Event.Flags, v3): bit0 marks the recipient's own entity.
const SPAWN_FLAG_SELF: int = 1 << 0

# Snapshot own-state flags.
const STATE_GROUNDED: int = 1 << 0
const STATE_SPRINT: int = 1 << 1
const STATE_DEAD: int = 1 << 2

# Entity record flags (wire flags of our records: bit0 dead, bit1 player,
# bit2 grounded — bit2 is Eldmark's addition on the shared flags byte, set
# by the zone from CharState.Grounded so remote bodies can play real
# jump/land/fall (M6-1C §2); bits3-7 reserved).
const ENT_FLAG_DEAD: int = 1 << 0
const ENT_FLAG_PLAYER: int = 1 << 1
const ENT_FLAG_GROUNDED: int = 1 << 2

# Event kinds.
const EVENT_HIT: int = 1
const EVENT_DEATH: int = 2
const EVENT_KILL: int = 3
const EVENT_RESPAWN: int = 4
const EVENT_SPAWN: int = 0x20
const EVENT_DESPAWN: int = 0x21

# Despawn reasons.
const DESPAWN_LEAVE: int = 0
const DESPAWN_KICK: int = 1

const SIM_VERSION: int = 1


## Writes the fixed header for `msg_type` into `out` and returns the new size.
static func write_header(out: PackedByteArray, msg_type: int, session_id: int,
		sequence: int, ack: int, version: int = VERSION) -> int:
	var base: int = out.size()
	out.resize(base + HEADER_SIZE)
	out.encode_u16(base + 0, MAGIC)
	out.encode_u8(base + 2, version)
	out.encode_u8(base + 3, msg_type)
	out.encode_u16(base + 4, 0) # flags
	out.encode_u64(base + 6, session_id)
	out.encode_u32(base + 14, sequence)
	out.encode_u32(base + 18, ack)
	out.encode_u32(base + 22, 0) # ackBits
	return base + HEADER_SIZE


## Parses and validates the fixed header. Returns {} on any error.
static func read_header(b: PackedByteArray) -> Dictionary:
	if b.size() < HEADER_SIZE or b.size() > MAX_DATAGRAM:
		return {}
	if b.decode_u16(0) != MAGIC:
		return {}
	var version: int = b.decode_u8(2)
	if version != VERSION_V3 and version != VERSION_V4:
		return {}
	return {
		"type": b.decode_u8(3),
		"flags": b.decode_u16(4),
		"session_id": b.decode_u64(6),
		"sequence": b.decode_u32(14),
		"ack": b.decode_u32(18),
	}


# PackedByteArray.encode_* writes into EXISTING bytes: these helpers append.
static func _app_u8(out: PackedByteArray, v: int) -> void:
	var at: int = out.size()
	out.resize(at + 1)
	out.encode_u8(at, v)


static func _app_u16(out: PackedByteArray, v: int) -> void:
	var at: int = out.size()
	out.resize(at + 2)
	out.encode_u16(at, v)


static func _app_s16(out: PackedByteArray, v: int) -> void:
	var at: int = out.size()
	out.resize(at + 2)
	out.encode_s16(at, v)


static func _app_u32(out: PackedByteArray, v: int) -> void:
	var at: int = out.size()
	out.resize(at + 4)
	out.encode_u32(at, v)


static func _app_u64(out: PackedByteArray, v: int) -> void:
	var at: int = out.size()
	out.resize(at + 8)
	out.encode_u64(at, v)


## CLIENT_AUTH payload: u16 ticketLen, ticket, u64 clientNonce.
static func encode_auth(ticket: PackedByteArray, nonce: int, version: int = VERSION) -> PackedByteArray:
	var out := PackedByteArray()
	write_header(out, MSG_AUTH, 0, 0, 0, version)
	_app_u16(out, ticket.size())
	out.append_array(ticket)
	_app_u64(out, nonce)
	return out


## SERVER_WELCOME payload -> Dictionary (server_tick, sim_version, net_id, spawn, zone, name).
static func decode_welcome(b: PackedByteArray) -> Dictionary:
	var off: int = HEADER_SIZE
	if b.size() < off + 4 + 4 + 4 + 16:
		return {}
	var out := {
		"server_tick": b.decode_u32(off), "sim_version": b.decode_u32(off + 4),
		"net_id": b.decode_u32(off + 8),
		"spawn_x": b.decode_float(off + 12), "spawn_y": b.decode_float(off + 16),
		"spawn_z": b.decode_float(off + 20), "yaw": b.decode_float(off + 24),
	}
	off += 28
	if b.size() < off + 2:
		return {}
	var zone_len: int = b.decode_u16(off)
	off += 2
	if b.size() < off + zone_len + 2:
		return {}
	out["zone_id"] = b.slice(off, off + zone_len).get_string_from_utf8()
	off += zone_len
	var name_len: int = b.decode_u16(off)
	off += 2
	if b.size() < off + name_len:
		return {}
	out["name"] = b.slice(off, off + name_len).get_string_from_utf8()
	off += name_len
	if b.decode_u8(2) == VERSION_V4:
		# v4 WELCOME carries exactly one trailing capability byte.
		if b.size() != off + 1:
			return {}
		out["capabilities"] = b.decode_u8(off)
	return out


## SERVER_REJECT payload -> {code, reason}.
static func decode_reject(b: PackedByteArray) -> Dictionary:
	var off: int = HEADER_SIZE
	if b.size() < off + 1 + 2:
		return {}
	var code: int = b.decode_u8(off)
	var len: int = b.decode_u16(off + 1)
	off += 3
	if b.size() < off + len:
		return {}
	return {"code": code, "reason": b.slice(off, off + len).get_string_from_utf8()}


## INPUT_BATCH: ackSnapshotTick u32, viewOffsetQ i16, count u8, count x PlayerInput (12 B).
static func encode_input_batch(ack_snapshot_tick: int, view_offset_q: int,
		inputs: Array) -> PackedByteArray:
	var out := PackedByteArray()
	write_header(out, MSG_INPUT_BATCH, 0, 0, 0)
	_app_u32(out, ack_snapshot_tick)
	_app_s16(out, view_offset_q)
	_app_u8(out, inputs.size())
	for input: Dictionary in inputs:
		_app_u32(out, input["tick"])
		var at: int = out.size()
		out.resize(at + 1)
		out.encode_s8(at, int(input["move_x"]))
		at = out.size()
		out.resize(at + 1)
		out.encode_s8(at, int(input["move_y"]))
		_app_u16(out, int(input["yaw"]))
		_app_s16(out, int(input["pitch"]))
		_app_u16(out, int(input["buttons"]))
	return out



## Rewrites seq/session/ack of an encoded datagram (called by the transport).
static func stamp_header(b: PackedByteArray, session_id: int, sequence: int, ack: int) -> void:
	b.encode_u64(6, session_id)
	b.encode_u32(14, sequence)
	b.encode_u32(18, ack)


## SNAPSHOT -> Dictionary:
## {server_tick, input_ack_tick, input_margin, substitutions, own: {...}, entities: [...]}
## Reads the snapshot fixed block (server tick..own state) starting at the
## payload offset [param off]. Returns {} when truncated; otherwise the block
## fields plus "off" pointing past the block. Shared by decode_snapshot and
## decode_snapshot_part (the part meta sits between the block and the count).
static func _decode_snapshot_fixed(b: PackedByteArray, off: int) -> Dictionary:
	if b.size() < off + 4 + 4 + 1 + 2 + 1:
		return {}
	var out := {
		"server_tick": b.decode_u32(off), "input_ack_tick": b.decode_u32(off + 4),
		"input_margin": int(b.decode_s8(off + 8)), "substitutions": b.decode_u16(off + 9),
	}
	off += 11
	if b.size() < off + 1:
		return {}
	out["flags"] = b.decode_u8(off)
	off += 1
	var own := {}
	# OwnState: x,y,z,vx,vy,vz f32(24) yaw u16 pitch s16 flags u8 action u8
	# actionTick u32 combo u8 health u16 maxHealth u16 coyote u8 jump u8 respawn u32
	if b.size() < off + 24 + 2 + 2 + 1 + 1 + 4 + 1 + 2 + 2 + 1 + 1 + 4:
		return {}
	own["x"] = b.decode_float(off)
	own["y"] = b.decode_float(off + 4)
	own["z"] = b.decode_float(off + 8)
	own["vx"] = b.decode_float(off + 12)
	own["vy"] = b.decode_float(off + 16)
	own["vz"] = b.decode_float(off + 20)
	own["yaw"] = b.decode_u16(off + 24)
	own["pitch"] = int(b.decode_s16(off + 26))
	own["flags"] = b.decode_u8(off + 28)
	own["action"] = b.decode_u8(off + 29)
	own["action_tick"] = b.decode_u32(off + 30)
	own["combo_step"] = b.decode_u8(off + 34)
	own["health"] = b.decode_u16(off + 35)
	own["max_health"] = b.decode_u16(off + 37)
	own["coyote"] = b.decode_u8(off + 39)
	own["jump_buffer"] = b.decode_u8(off + 40)
	own["respawn_tick"] = b.decode_u32(off + 41)
	off += 45
	out["own"] = own
	out["off"] = off
	return out

static func decode_snapshot(b: PackedByteArray) -> Dictionary:
	var fixed := _decode_snapshot_fixed(b, HEADER_SIZE)
	if fixed.is_empty():
		return {}
	var off: int = fixed["off"]
	fixed.erase("off")
	if b.size() < off + 1:
		return {}
	var count: int = b.decode_u8(off)
	off += 1
	if b.size() != off + count * ENTITY_RECORD_BYTES:
		return {}
	var entities: Array = []
	for i in count:
		entities.append(_decode_entity_record(b, off))
		off += ENTITY_RECORD_BYTES
	fixed["entities"] = entities
	return fixed

## decode_snapshot_part parses MSG_SNAPSHOT_PART: the fixed block, then the
## part meta (partIndex/partCount, PartCount >= 2 and PartIndex < PartCount),
## then the usual count + records. Same entity bytes as decode_snapshot.
static func decode_snapshot_part(b: PackedByteArray) -> Dictionary:
	var fixed := _decode_snapshot_fixed(b, HEADER_SIZE)
	if fixed.is_empty():
		return {}
	var off: int = fixed["off"]
	fixed.erase("off")
	if b.size() < off + 3:
		return {}
	var part_index: int = b.decode_u8(off)
	var part_count: int = b.decode_u8(off + 1)
	off += 2
	if part_count < 2 or part_index >= part_count:
		return {}
	var count: int = b.decode_u8(off)
	off += 1
	if b.size() != off + count * ENTITY_RECORD_BYTES:
		return {}
	var entities: Array = []
	for i in count:
		entities.append(_decode_entity_record(b, off))
		off += ENTITY_RECORD_BYTES
	fixed["part_index"] = part_index
	fixed["part_count"] = part_count
	fixed["entities"] = entities
	return fixed

## One20 B EntityRecord at [param off] (shared by both snapshot decoders).
static func _decode_entity_record(b: PackedByteArray, off: int) -> Dictionary:
	return {
		"net_id": b.decode_u16(off), "x": b.decode_float(off + 2),
		"y": b.decode_float(off + 6), "z": b.decode_float(off + 10),
		"yaw": b.decode_u16(off + 14), "health": b.decode_u16(off + 16),
		"flags": b.decode_u8(off + 18), "action": b.decode_u8(off + 19),
	}


## One event record at [param off] (shared by MsgEvent and MsgEventBatch).
## Returns {"event": Dictionary, "next": endOffset} or {} on truncation/bad kind.
static func _decode_event_body(b: PackedByteArray, off: int) -> Dictionary:
	if b.size() < off + 4 + 4 + 1:
		return {}
	var out := {"seq": b.decode_u32(off), "tick": b.decode_u32(off + 4),
		"kind": b.decode_u8(off + 8)}
	off += 9
	match out["kind"]:
		EVENT_HIT:
			if b.size() < off + 2 + 2 + 2 + 1 + 1 + 4:
				return {}
			out["attacker"] = b.decode_u16(off)
			out["target"] = b.decode_u16(off + 2)
			out["amount"] = b.decode_u16(off + 4)
			out["damage_type"] = b.decode_u8(off + 6)
			out["hit_flags"] = b.decode_u8(off + 7)
			out["attack_id"] = b.decode_u32(off + 8)
			off += 12
		EVENT_DEATH, EVENT_KILL:
			if b.size() < off + 4:
				return {}
			out["target"] = b.decode_u16(off)
			out["killer"] = b.decode_u16(off + 2)
			off += 4
		EVENT_RESPAWN:
			if b.size() < off + 2:
				return {}
			out["target"] = b.decode_u16(off)
			off += 2
		EVENT_SPAWN:
			# v3 (M6-2A): after max_health follow realm u8 and flags u8
			# (bit0 = the recipient's own entity); v2 peers must not parse
			# this layout — the header Version keeps them apart.
			if b.size() < off + 2 + 2:
				return {}
			out["target"] = b.decode_u16(off)
			var name_len: int = b.decode_u16(off + 2)
			off += 4
			if b.size() < off + name_len + 16 + 2 + 2:
				return {}
			out["name"] = b.slice(off, off + name_len).get_string_from_utf8()
			off += name_len
			out["x"] = b.decode_float(off)
			out["y"] = b.decode_float(off + 4)
			out["z"] = b.decode_float(off + 8)
			out["yaw"] = b.decode_float(off + 12)
			out["max_health"] = b.decode_u16(off + 16)
			out["realm"] = b.decode_u8(off + 18)
			out["flags"] = b.decode_u8(off + 19)
			off += 20
		EVENT_DESPAWN:
			if b.size() < off + 3:
				return {}
			out["target"] = b.decode_u16(off)
			out["reason"] = b.decode_u8(off + 2)
			off += 3
		_:
			return {}
	return {"event": out, "next": off}


## EVENT -> Dictionary {seq, tick, kind, ...fields per kind}.
static func decode_event(b: PackedByteArray) -> Dictionary:
	var r: Dictionary = _decode_event_body(b, HEADER_SIZE)
	if r.is_empty():
		return {}
	return r["event"]


## MSG_EVENT_BATCH (v4) -> Array of event Dictionaries in wire/seq order.
## Requires a v4 header, a count in [1,64] and exact payload consumption.
static func decode_event_batch(b: PackedByteArray) -> Array:
	if b.size() < HEADER_SIZE + 1:
		return []
	if b.decode_u8(2) != VERSION_V4:
		return []
	var count: int = b.decode_u8(HEADER_SIZE)
	if count < 1 or count > MAX_BATCH_EVENTS:
		return []
	var off: int = HEADER_SIZE + 1
	var out: Array = []
	for i in count:
		var r: Dictionary = _decode_event_body(b, off)
		if r.is_empty():
			return []
		out.append(r["event"])
		off = int(r["next"])
	if off != b.size():
		return []
	return out


## EVENT_ACK payload.
static func encode_event_ack(seq: int) -> PackedByteArray:
	var out := PackedByteArray()
	write_header(out, MSG_EVENT_ACK, 0, 0, 0)
	_app_u32(out, seq)
	return out


## MSG_EVENT_ACK_BATCH (v4): count u8 + count u32 explicit seqs.
## Returns empty on an invalid count (server bounds: 1..128).
static func encode_event_ack_batch(seqs: Array) -> PackedByteArray:
	if seqs.is_empty() or seqs.size() > MAX_ACK_BATCH_SEQS:
		return PackedByteArray()
	var out := PackedByteArray()
	write_header(out, MSG_EVENT_ACK_BATCH, 0, 0, 0, VERSION_V4)
	_app_u8(out, seqs.size())
	for seq in seqs:
		_app_u32(out, int(seq))
	return out


## Empty-payload message (READY / LEAVE).
static func encode_empty(msg_type: int) -> PackedByteArray:
	var out := PackedByteArray()
	write_header(out, msg_type, 0, 0, 0)
	return out


## PING payload: u64 clientTime.
static func encode_ping(client_time: int) -> PackedByteArray:
	var out := PackedByteArray()
	write_header(out, MSG_PING, 0, 0, 0)
	_app_u64(out, client_time)
	return out


## PONG payload -> {client_time, server_tick}.
static func decode_pong(b: PackedByteArray) -> Dictionary:
	var off: int = HEADER_SIZE
	if b.size() < off + 12:
		return {}
	return {"client_time": b.decode_u64(off), "server_tick": b.decode_u32(off + 8)}
