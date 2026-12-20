class_name ProbeRpc
extends RefCounted
## Shared RPC-answer decoding and presence signing for the M6-2C
## probes (M6-2C-04 E).
##
## The Nakama socket wraps a server runtime error as
## NakamaAsyncResult → NakamaException, whose code lives in
## [member NakamaException.status_code] — the object has NO "code"
## property, so a reader looking for "code" always yields -1 and every
## real refusal is misclassified (the old rate-probe bug).


## The server's runtime error code for [param res]: -1 = no answer,
## 0 = success, otherwise NakamaException.status_code.
static func code_of(res) -> int:
	if res == null:
		return -1
	if res is NakamaAsyncResult and res.is_exception():
		# NakamaException.status_code — the object has NO "code"
		# property, so a reader looking for "code" always yields -1 and
		# every real refusal is misclassified (E)
		return int(res.get_exception().status_code)
	return 0


## The error message for [param res], or "" when it succeeded.
static func error_of(res) -> String:
	if res == null:
		return "no answer"
	if res is NakamaAsyncResult and res.is_exception():
		return str(res.get_exception().message)
	return ""


## The RPC's payload (the server wraps it as { "payload": "<json>" } —
## a STRING that must be parsed) or null when absent/unparseable.
static func payload_of(res) -> Variant:
	if res == null:
		return null
	if "payload" in res:
		return JSON.parse_string(str(res.payload))
	return null


## The canonical chat_presence signature input — the ONE source of
## truth (byte-identical to Go's SignChatPresence/PresenceSigInput):
## ALL the roster's refs, SORTED and comma-joined, over the same
## gen/seq the payload carries (M6-2C-04 B / M6-2C-05 finding4 — a
## full-roster report signs its whole member list, not one ref).
static func presence_sig_input(zone_id: String, query_addr: String,
		ts: int, gen: int, seq: int, refs: Array) -> String:
	var sorted: Array = refs.duplicate()
	sorted.sort()
	var joined: String = ""
	for i: int in range(sorted.size()):
		if i > 0:
			joined += ","
		joined += str(sorted[i])
	return "chatpresence|%s|%s|%d|%d|%d|%s" % [zone_id, query_addr, ts, gen, seq, joined]


## The canonical zone_heartbeat signature input — byte-identical to
## nakama-server heartbeatSigInput / go-zone control SigInput (the
## golden vector is pinned in BOTH Go repos and by
## test_heartbeat_signature_matches_the_go_golden).
static func heartbeat_sig_input(zone_id: String, host: String, port: int,
		protocol: int, max_players: int, sessions: int, tick: int,
		state: String, ts: int) -> String:
	return "zone|%s|%s|%d|%d|%d|%d|%d|%s|%d" % [zone_id, host, port,
			protocol, max_players, sessions, tick, state, ts]


## HMAC-SHA256, base64url (RawURLEncoding) — the SAME construction the
## Go side uses (hmacBase64), from tools/rate_burst_probe.gd.
static func hmac_sha256_base64url(key: PackedByteArray, message: String) -> String:
	var block: int = 64
	var k: PackedByteArray = key.duplicate()
	if k.size() > block:
		var ctx := HashingContext.new()
		ctx.start(HashingContext.HASH_SHA256)
		ctx.update(k)
		k = ctx.finish()
	k.resize(block) # zero-padded
	var opad: PackedByteArray = k.duplicate()
	var ipad: PackedByteArray = k.duplicate()
	for i: int in range(block):
		opad[i] = opad[i] ^ 0x5c
		ipad[i] = ipad[i] ^ 0x36
	var inner := HashingContext.new()
	inner.start(HashingContext.HASH_SHA256)
	inner.update(ipad)
	inner.update(message.to_utf8_buffer())
	var inner_hash: PackedByteArray = inner.finish()
	var outer := HashingContext.new()
	outer.start(HashingContext.HASH_SHA256)
	outer.update(opad)
	outer.update(inner_hash)
	return Marshalls.raw_to_base64(outer.finish()) \
			.replace("+", "-").replace("/", "_").replace("=", "")
