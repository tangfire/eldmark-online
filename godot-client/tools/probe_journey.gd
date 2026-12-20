class_name ProbeJourney
extends RefCounted
## The party probe's journey (M6-2C-03 §4.2 / M6-2C-04): an ordered,
## bounded-timeout flow over a duck-typed backend so the SAME code runs
## against the real stack (party_probe.gd) and against the fake server
## of tests/test_party_probe.gd — the lifecycle, sequencing, party
## state machine and recipient derivations are executed, never
## text-matched.
## [br][br]
## Backend interface (async methods may be plain):
## [codeblock]
## open_client(label, display_name, device, zone) -> ProbeClient (null = fatal)
## open_chat(client) -> bool
## rpc(client, rpc_id, payload_string) -> {ok, code, data, error}
## seed_presence(client, payload: Dictionary) -> {ok,applied,error}
##                                       # payload built HERE (full roster)
## status_addr(zone) -> String
## rejoin_zone(client, zone) -> bool                   # ticket only
## reconnect_chat(client) -> bool
## set_sample(zone, ref, health_q, x) / clear_sample(zone, ref)
## set_gen(zone, gen)                       # served samples match the
##                                          # presence instance version
## notify_status_ready()                                # real: no-op (the
##                                                      # ticker pushes)
## cleanup()
## [/codeblock]
##
## Recipients of every case are DERIVED from what the clients actually
## received (their inboxes) — the report never hardcodes an empty list
## (M6-2C-04 C/E).

const PUMP_SECONDS: float = 0.05
const DEFAULT_COOLDOWN_S: float = 3.2
const DEFAULT_LEAK_WAIT_S: float = 1.5
const QUEST: String = "ford_captain_felled"

var backend = null
var run_id: String = ""
var key: String = ""
var zone_a: String = ""
var zone_b: String = ""
var name_a: String = ""
var name_b: String = ""
var device_a: String = ""
var device_b: String = ""
## The per-sender quest-share cooldown (server: 3 s). Tests shrink it.
var offer_cooldown_s: float = DEFAULT_COOLDOWN_S
## How long the cross-zone share waits for a LEAKED offer before
## declaring "nobody received it". Tests shrink it.
var leak_wait_s: float = DEFAULT_LEAK_WAIT_S

var cases: Array = []
var errors: PackedStringArray = []
var party_id: String = ""
var client_a: ProbeClient = null
var client_b: ProbeClient = null

# Presence sequencing: ONE gen/seq space per ZONE instance (the server
# keys chatZoneInsts by zone), shared by every client that seeds it —
# renewals rise, and returning to a zone continues ITS counter under
# the SAME gen (B).
var _zone_seq: Dictionary = {}
var _zone_gen: Dictionary = {}
# Presence MEMBERSHIP (zone -> refs): presence is a FULL replace per
# zone (chat.go upsert) — every report must carry the zone's whole
# roster, or everyone absent is departed (M6-2C-05 finding4).
var zone_members: Dictionary = {}


## A character lives in exactly ONE zone: [param ref] joins [param zone]
## and leaves every other zone's roster.
func _enter_zone(ref: String, zone: String) -> void:
	for z: Variant in zone_members.keys().duplicate():
		var list: Array = zone_members[z]
		list.erase(ref)
	if not zone_members.has(zone):
		zone_members[zone] = []
	var members: Array = zone_members[zone]
	if not members.has(ref):
		members.append(ref)


## [param ref] departs [param zone]'s roster (its report will remove it
## from the directory — the old zone is always updated).
func _leave_zone(ref: String, zone: String) -> void:
	if zone_members.has(zone):
		var list: Array = zone_members[zone]
		list.erase(ref)


## The party_snapshot request body — the ONE serializer every snapshot
## pull uses (the handler unmarshals a real body: {} is refused with
## code13, M6-2C-05 finding3).
static func snapshot_request(actor_ref: String) -> String:
	return JSON.stringify({"actor_ref": actor_ref})


func setup(p_backend, opts: Dictionary) -> void:
	backend = p_backend
	run_id = str(opts.get("run_id", ""))
	key = str(opts.get("key", ""))
	zone_a = str(opts.get("zone_a", ""))
	zone_b = str(opts.get("zone_b", ""))
	name_a = str(opts.get("name_a", ""))
	name_b = str(opts.get("name_b", ""))
	device_a = str(opts.get("device_a", ""))
	device_b = str(opts.get("device_b", ""))
	offer_cooldown_s = float(opts.get("offer_cooldown_s", DEFAULT_COOLDOWN_S))
	leak_wait_s = float(opts.get("leak_wait_s", DEFAULT_LEAK_WAIT_S))


## The report the e2e validator consumes; [param extra_errors] carries
## the backend's own failures (auth, endpoints, watchdog).
func build_report(extra_errors: PackedStringArray = PackedStringArray()) -> Dictionary:
	var all_errors: PackedStringArray = errors.duplicate()
	for e: String in extra_errors:
		all_errors.append(e)
	var ok: bool = all_errors.is_empty()
	for entry: Dictionary in cases:
		if str(entry.get("result", "")) != "pass":
			ok = false
	return {"run_id": run_id, "ok": ok, "cases": cases, "errors": all_errors}


## Runs the whole journey. Returns true when every case passed.
func run() -> bool:
	# --- real clients: device auth -> join_zone -> real characters ---
	client_a = await backend.open_client("A", name_a, device_a, zone_a)
	client_b = await backend.open_client("B", name_b, device_b, zone_b)
	if client_a == null or client_b == null:
		errors.append("open_client failed (see backend errors)")
		return false
	backend.set_sample(zone_a, client_a.char_ref, 240, 10.0)
	backend.set_sample(zone_b, client_b.char_ref, 180, -20.0)
	_enter_zone(client_a.char_ref, zone_a)
	_enter_zone(client_b.char_ref, zone_b)

	# --- chat sockets + stream FIRST: presence and bind are RPCs on
	#     that socket, so nothing may be sent before it exists (A) ---
	if not await backend.open_chat(client_a):
		return false
	if not await backend.open_chat(client_b):
		return false
	if not await _seed_or_fail(client_a):
		return false
	if not await _seed_or_fail(client_b):
		return false

	# --- bind both (presence must be in world first) ---
	var ok_a: bool = await _bind(client_a)
	var ok_b: bool = await _bind(client_b)
	var bind_recips: Array = []
	if ok_a:
		bind_recips.append(client_a.char_ref)
	if ok_b:
		bind_recips.append(client_b.char_ref)
	_case("bind_both", ok_a and ok_b, bind_recips,
			[client_a.char_ref, client_b.char_ref],
			"chat_bind refused (see errors)")
	if not ok_a or not ok_b:
		return false

	# --- invite / accept -> both rosters (the real prompt path) ---
	var invite: Dictionary = await _rpc(client_a, "party_invite", JSON.stringify({
		"actor_ref": client_a.char_ref, "target_name": client_b.display_name,
		"request_id": "probe-invite-%s" % run_id}))
	var invitation: Dictionary = {}
	if bool(invite.get("ok", false)):
		invitation = await _wait_for_msg(client_b, "party_invitation", 10.0)
	var responded: Dictionary = {}
	if not invitation.is_empty():
		responded = await _rpc(client_b, "party_respond", JSON.stringify({
			"actor_ref": client_b.char_ref,
			"invite_id": str(invitation.get("invite_id", "")),
			"target_ref": str(invitation.get("from", "")),
			"accept": true, "request_id": "probe-respond-%s" % run_id}))
	var roster_a: Dictionary = {}
	var roster_b: Dictionary = {}
	if bool(responded.get("ok", false)):
		roster_a = await _wait_roster(client_a, 2, 10.0)
		roster_b = await _wait_roster(client_b, 2, 10.0)
	party_id = str(roster_a.get("party_id", ""))
	if party_id.is_empty():
		party_id = str(roster_b.get("party_id", ""))
	var invite_ok: bool = not invitation.is_empty() \
			and bool(responded.get("ok", false)) \
			and not roster_a.is_empty() and not roster_b.is_empty()
	_case("invite_and_roster", invite_ok,
			_recips_of([[not roster_a.is_empty(), client_a.char_ref],
				[not roster_b.is_empty(), client_b.char_ref]]),
			[client_a.char_ref, client_b.char_ref],
			"invite=%s respond=%s rosterA=%d rosterB=%d" % [
				str(invite.get("error", invite)), str(responded.get("error", responded)),
				roster_a.size(), roster_b.size()])

	# --- cross-zone status frames: A in zone-a, B in zone-b ---
	backend.notify_status_ready()
	var status_a: Dictionary = await _wait_status(client_a, 12.0)
	var status_b: Dictionary = await _wait_status(client_b, 12.0)
	var zones_ok: bool = _status_frame_has(status_a, client_a.char_ref, zone_a) \
			and _status_frame_has(status_a, client_b.char_ref, zone_b) \
			and _status_frame_has(status_b, client_a.char_ref, zone_a) \
			and _status_frame_has(status_b, client_b.char_ref, zone_b)
	_case("cross_zone_status",
			zones_ok and not status_a.is_empty() and not status_b.is_empty(),
			_recips_of([[not status_a.is_empty(), client_a.char_ref],
				[not status_b.is_empty(), client_b.char_ref]]),
			[client_a.char_ref, client_b.char_ref],
			"frames: A=%s B=%s" % [str(status_a.get("type", "none")),
				str(status_b.get("type", "none"))])

	# --- renewals keep BOTH present (full-roster reports; finding4):
	#     after the background renewals the directory must still hold
	#     both characters, proved through the real bind admission ---
	await renew_presence()
	var renew_a: bool = await _bind(client_a)
	var renew_b: bool = await _bind(client_b)
	_case("presence_renewal_keeps_both", renew_a and renew_b,
			_recips_of([[renew_a, client_a.char_ref],
				[renew_b, client_b.char_ref]]),
			[client_a.char_ref, client_b.char_ref],
			"rebindA=%s rebindB=%s" % [str(renew_a), str(renew_b)])

	# --- party chat echo: the server echoes to the SENDER too
	#     (chat_send.go: "StreamSend to an explicit list (echo to the
	#     sender included)") — both sides are observed (C/E)
	var echo_text: String = "probe echo %s" % run_id
	var sent: Dictionary = await _rpc(client_a, "chat_send", JSON.stringify({
		"actor_ref": client_a.char_ref, "channel": ChatChannel.Id.PARTY,
		"text": echo_text, "request_id": "probe-chat-%s" % run_id}))
	var echoed_a: bool = await _wait_text(client_a, echo_text, 8.0)
	var echoed_b: bool = await _wait_text(client_b, echo_text, 8.0)
	_case("party_chat_echo",
			bool(sent.get("ok", false)) and echoed_a and echoed_b,
			_recips_of([[echoed_a, client_a.char_ref],
				[echoed_b, client_b.char_ref]]),
			[client_a.char_ref, client_b.char_ref],
			"send=%s echoA=%s echoB=%s" % [str(sent.get("error", sent)),
				str(echoed_a), str(echoed_b)])

	# --- B reconnects: the snapshot restores the roster ---
	var rechat: bool = await backend.reconnect_chat(client_b)
	var rebind: bool = rechat and await _bind(client_b)
	var snap: Dictionary = {}
	if rebind:
		snap = await _rpc(client_b, "party_snapshot",
				snapshot_request(client_b.char_ref))
	var snap_ok: bool = false
	if bool(snap.get("ok", false)):
		var data: Variant = snap.get("data", null)
		var snap_members: Variant = data.get("members", []) \
				if data is Dictionary else null
		snap_ok = data is Dictionary \
				and str(data.get("type", "")) == "party_snapshot" \
				and snap_members is Array and (snap_members as Array).size() == 2
	_case("reconnect_restore", rebind and snap_ok,
			_recips_of([[snap_ok, client_b.char_ref]]),
			[client_b.char_ref],
			"rebind=%s snapshot=%s" % [str(rebind), str(snap.get("error", snap))])

	# --- BOTH clients must hold the SAME party before any share: the
	#     snapshots are the authority (C/E) ---
	var snap_a: Dictionary = await _rpc(client_a, "party_snapshot",
			snapshot_request(client_a.char_ref))
	var snap_b: Dictionary = await _rpc(client_b, "party_snapshot",
			snapshot_request(client_b.char_ref))
	var pid_a: String = ""
	var same_party: bool = false
	if bool(snap_a.get("ok", false)) and bool(snap_b.get("ok", false)):
		var data_a: Variant = snap_a.get("data", null)
		var data_b: Variant = snap_b.get("data", null)
		if data_a is Dictionary and data_b is Dictionary:
			pid_a = str((data_a as Dictionary).get("party_id", ""))
			var pid_b: String = str((data_b as Dictionary).get("party_id", ""))
			same_party = not pid_a.is_empty() and pid_a != "0" and pid_a == pid_b
	_case("same_party_before_share", same_party,
			_recips_of([[bool(snap_a.get("ok", false)), client_a.char_ref],
				[bool(snap_b.get("ok", false)), client_b.char_ref]]),
			[client_a.char_ref, client_b.char_ref],
			"partyA=%s partyB=%s" % [pid_a,
				str((snap_b.get("data", null) as Dictionary).get("party_id", ""))
					if snap_b.get("data", null) is Dictionary else "none"])

	# --- A holds a quest; a CROSS-zone share must reach nobody ---
	var accepted: Dictionary = await _rpc(client_a, "accept_quest", JSON.stringify({
		"character_id": client_a.character_id, "quest_id": QUEST}))
	var offer1: Dictionary = await _rpc(client_a, "quest_share_offer", JSON.stringify({
		"actor_ref": client_a.char_ref, "quest_id": ""}))
	await _sleep(leak_wait_s)
	# the recipients are DERIVED from who actually received THIS offer
	# (by id) — an empty list is an observation, never a constant (C/E)
	var offer1_id: String = ""
	if offer1.get("data", null) is Dictionary:
		offer1_id = str((offer1.get("data") as Dictionary).get("offer_id", ""))
	var leak_recips: Array = []
	if not offer1_id.is_empty():
		for c: ProbeClient in [client_a, client_b]:
			if not _find_offer(c, offer1_id).is_empty():
				leak_recips.append(c.char_ref)
	# an EMPTY offer_id must never fake this pass (M6-2C-05 §4): the
	# observation only counts when the offer actually exists with an id
	_case("cross_zone_share_reaches_nobody",
			bool(accepted.get("ok", false)) and bool(offer1.get("ok", false))
					and not offer1_id.is_empty() and leak_recips.is_empty(),
			leak_recips,
			[],
			"accept=%s offer=%s receivers=%s" % [
				str(accepted.get("error", accepted)),
				str(offer1.get("error", offer1)), str(leak_recips)])

	# --- B returns to A's zone: presence is a FULL replace per zone —
	#     the OLD zone gets a roster without B, the NEW zone gets the
	#     whole [A, B], and the binds prove the directory (finding4) ---
	await _sleep(offer_cooldown_s) # the per-sender cooldown
	if not await backend.rejoin_zone(client_b, zone_a):
		errors.append("B could not return to " + zone_a)
		return false
	backend.clear_sample(zone_b, client_b.char_ref)
	backend.set_sample(zone_a, client_b.char_ref, 200, 12.0)
	_leave_zone(client_b.char_ref, zone_b)
	_enter_zone(client_b.char_ref, zone_a)
	# the OLD zone first: its roster no longer contains B
	if not await _seed_or_fail(client_b, zone_b):
		return false
	# then the new zone's FULL roster (both characters)
	if not await _seed_or_fail(client_b, zone_a):
		return false
	var back_a: bool = await _bind(client_a)
	var back_b: bool = await _bind(client_b)
	# negative probe: the moved character must NOT bind its old zone
	var stale_b: Dictionary = await _bind_zone(client_b, zone_b)
	var old_zone_clean: bool = not bool(stale_b.get("ok", false))
	_case("zone_return_full_roster", back_a and back_b and old_zone_clean,
			_recips_of([[back_a, client_a.char_ref],
				[back_b, client_b.char_ref]]),
			[client_a.char_ref, client_b.char_ref],
			"bindA=%s bindB=%s staleB=%s" % [str(back_a), str(back_b),
				str(stale_b.get("error", stale_b))])
	var offer2: Dictionary = await _rpc(client_a, "quest_share_offer", JSON.stringify({
		"actor_ref": client_a.char_ref, "quest_id": ""}))
	var offer_msg: Dictionary = {}
	if bool(offer2.get("ok", false)):
		offer_msg = await _wait_for_msg(client_b, "quest_share_offer", 10.0)
	var answered: Dictionary = {}
	if not offer_msg.is_empty():
		answered = await _rpc(client_b, "quest_share_respond", JSON.stringify({
			"actor_ref": client_b.char_ref,
			"offer_id": str(offer_msg.get("offer_id", "")), "accept": true}))
	var progress: Dictionary = {}
	if bool(answered.get("ok", false)):
		progress = await _rpc(client_b, "get_quests", JSON.stringify({
			"character_id": client_b.character_id}))
	var active: Array = []
	if progress.get("data") is Dictionary:
		active = (progress["data"] as Dictionary).get("active", [])
	var has_quest: bool = false
	for entry: Variant in active:
		if entry is Dictionary and str(entry.get("quest_id", "")) == QUEST:
			has_quest = true
	var titled: bool = not str(offer_msg.get("title", "")).is_empty()
	_case("share_same_zone_progress",
			bool(offer2.get("ok", false)) and not offer_msg.is_empty() and titled
					and bool(answered.get("ok", false)) and has_quest,
			_recips_of([[not offer_msg.is_empty(), client_b.char_ref]]),
			[client_b.char_ref],
			"offer=%s titled=%s answer=%s progress=%s" % [
				str(offer2.get("error", offer2)), str(titled),
				str(answered.get("error", answered)), str(has_quest)])

	# --- the leave runs LAST: every share precondition needed the party
	#     (a two-member party DISSOLVES when B leaves — removeMember's
	#     "<2 remain" — so BOTH views end empty) ---
	var left: Dictionary = await _rpc(client_b, "party_leave", JSON.stringify({
		"actor_ref": client_b.char_ref, "party_id": party_id,
		"request_id": "probe-leave-%s" % run_id}))
	var cleared_b: bool = await _wait_empty_roster(client_b, 8.0)
	var cleared_a: bool = await _wait_empty_roster(client_a, 8.0)
	_case("leave_clears_both_views", bool(left.get("ok", false)) and cleared_b and cleared_a,
			_recips_of([[cleared_a, client_a.char_ref],
				[cleared_b, client_b.char_ref]]),
			[client_a.char_ref, client_b.char_ref],
			"leave=%s clearA=%s clearB=%s" % [str(left.get("error", left)),
				str(cleared_a), str(cleared_b)])

	return _all_pass()


func _all_pass() -> bool:
	if not errors.is_empty():
		return false
	for entry: Dictionary in cases:
		if str(entry.get("result", "")) != "pass":
			return false
	return true


# --- presence sequencing (M6-2C-04 B) --------------------------------------

## Builds and sends one signed presence report for the client's CURRENT
## zone. The signature and the payload share the exact same
## gen/seq/ts values (ProbeRpc.presence_sig_input is the one source).
## Seeds [param zone]'s FULL roster through [param carrier]'s socket:
## presence is a full replace, so a partial report would depart
## everyone the report omits (M6-2C-05 finding4). The gen/seq space
## belongs to the ZONE instance (B); the signature covers every ref,
## sorted, exactly like Go's SignChatPresence.
func _seed_zone(carrier: ProbeClient, zone: String) -> Dictionary:
	var addr: String = backend.status_addr(zone)
	var ts: int = int(Time.get_unix_time_from_system())
	if not _zone_gen.has(zone):
		_zone_gen[zone] = int(Time.get_unix_time_from_system())
	var gen: int = int(_zone_gen[zone])
	var seq: int = int(_zone_seq.get(zone, 0)) + 1
	_zone_seq[zone] = seq
	var refs: Array = []
	if zone_members.has(zone):
		refs = (zone_members[zone] as Array).duplicate()
	# the endpoint must serve THIS gen: Nakama's Apply gate drops
	# samples older than the confirmed presence instance
	backend.set_gen(zone, gen)
	var input: String = ProbeRpc.presence_sig_input(zone, addr, ts, gen, seq, refs)
	var sig: String = ProbeRpc.hmac_sha256_base64url(key.to_utf8_buffer(), input)
	var payload: Dictionary = {
		"zone_id": zone, "query_addr": addr,
		"char_refs": refs, "ts": ts,
		"gen": gen, "seq": seq, "sig": sig}
	return await backend.seed_presence(carrier, payload)


## Seeds one client's CURRENT zone and enforces BOTH halves of the
## contract: the report must be accepted (ok) AND applied — a stale
## instance/sequence answers applied=false and is a FAILURE, never a
## silent success (M6-2C-05 finding4).
func _seed_or_fail(c: ProbeClient, zone: String = "") -> bool:
	var z: String = zone if not zone.is_empty() else c.zone_id
	var res: Dictionary = await _seed_zone(c, z)
	if not bool(res.get("ok", false)):
		errors.append("%s chat_presence(%s): %s" % [c.label, z,
				str(res.get("error", res))])
		return false
	if not bool(res.get("applied", false)):
		errors.append("%s chat_presence(%s): applied=false (stale instance/sequence)" % [c.label, z])
		return false
	return true


## The renewal the SceneTree timer drives (presence TTL is15 s): every
## zone WITH members re-reports its FULL roster through any present
## member's socket; an unapplied renewal is recorded as a failure.
func renew_presence() -> void:
	for zone: Variant in zone_members.keys():
		var members: Array = zone_members[zone]
		if members.is_empty():
			continue # nothing present → nothing to renew
		var carrier: ProbeClient = null
		for ref: Variant in members:
			if client_a != null and client_a.chat_open \
					and client_a.char_ref == str(ref):
				carrier = client_a
				break
			if client_b != null and client_b.chat_open \
					and client_b.char_ref == str(ref):
				carrier = client_b
				break
		if carrier == null:
			continue
		var res: Dictionary = await _seed_zone(carrier, str(zone))
		if not bool(res.get("ok", false)) or not bool(res.get("applied", false)):
			errors.append("presence renewal %s: %s" % [str(zone), str(res)])


# --- plumbing ---------------------------------------------------------------

func _rpc(c: ProbeClient, id: String, payload: String) -> Dictionary:
	return await backend.rpc(c, id, payload)


func _bind(c: ProbeClient) -> bool:
	var res: Dictionary = await _bind_zone(c, c.zone_id)
	if not bool(res.get("ok", false)):
		errors.append("%s chat_bind: %s" % [c.label, str(res.get("error", res))])
		return false
	return true


## Binds the client to an EXPLICIT zone without logging the expected
## failures (the negative probe: a moved character must NOT bind its
## old zone — that refusal is the assertion, not an error).
func _bind_zone(c: ProbeClient, zone: String) -> Dictionary:
	return await _rpc(c, "chat_bind", JSON.stringify({
		"char_ref": c.char_ref, "zone_id": zone}))


func _case(name: String, ok: bool, recipients: Array, expect: Array,
		detail: String) -> void:
	cases.append({"name": name, "result": "pass" if ok else "fail",
			"recipients": recipients, "expect_recipients": expect})
	if ok:
		print("[Probe] PASS %s" % name)
	else:
		print("[Probe] FAIL %s: %s" % [name, detail])
		errors.append("%s: %s" % [name, detail])


## [[condition, ref], …] → the refs whose condition held (who actually
## received), as the report's recipients list.
func _recips_of(pairs: Array) -> Array:
	var out: Array = []
	for pair: Variant in pairs:
		if pair is Array and pair.size() == 2 and bool(pair[0]):
			out.append(str(pair[1]))
	return out


func _sleep(seconds: float) -> void:
	await _timer(seconds)


## A bounded SceneTree timer usable from this RefCounted (the journey
## runs both under the probe's SceneTree and under the test runner).
func _timer(seconds: float) -> Signal:
	return Engine.get_main_loop().create_timer(seconds).timeout


# --- bounded waits (every await has a deadline) -----------------------------

## The offer with this id in the client's inbox (or {}): lets the
## journey attribute a pushed offer to THE case that produced it.
func _find_offer(c: ProbeClient, offer_id: String) -> Dictionary:
	if offer_id.is_empty():
		return {}
	for entry: Dictionary in c.inbox:
		if str(entry.get("type", "")) == "quest_share_offer" \
				and str(entry.get("offer_id", "")) == offer_id:
			return entry
	return {}


func _find_msg(c: ProbeClient, type: String) -> Dictionary:
	for entry: Dictionary in c.inbox:
		if str(entry.get("type", "")) == type:
			return entry
	return {}


func _wait_for_msg(c: ProbeClient, type: String, timeout_s: float) -> Dictionary:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s * 1000)
	while Time.get_ticks_msec() < deadline:
		var found: Dictionary = _find_msg(c, type)
		if not found.is_empty():
			return found
		await _timer(PUMP_SECONDS)
	return _find_msg(c, type)


func _wait_roster(c: ProbeClient, members: int, timeout_s: float) -> Dictionary:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s * 1000)
	while Time.get_ticks_msec() < deadline:
		var found: Dictionary = _latest_roster(c, members)
		if not found.is_empty():
			return found
		await _timer(PUMP_SECONDS)
	return _latest_roster(c, members)


func _latest_roster(c: ProbeClient, members: int) -> Dictionary:
	var best: Dictionary = {}
	for entry: Dictionary in c.inbox:
		if str(entry.get("type", "")) != "party_roster":
			continue
		var list: Variant = entry.get("members", [])
		var size: int = (list as Array).size() if list is Array else -1
		if size == members:
			best = entry
	return best


func _wait_empty_roster(c: ProbeClient, timeout_s: float) -> bool:
	var found: Dictionary = await _wait_roster(c, 0, timeout_s)
	return not found.is_empty()


func _wait_roster_count(c: ProbeClient, members: int, timeout_s: float) -> bool:
	var found: Dictionary = await _wait_roster(c, members, timeout_s)
	return not found.is_empty()


func _wait_status(c: ProbeClient, timeout_s: float) -> Dictionary:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s * 1000)
	while Time.get_ticks_msec() < deadline:
		for entry: Dictionary in c.inbox:
			if str(entry.get("type", "")) == "party_status":
				return entry
		await _timer(PUMP_SECONDS)
	return {}


func _status_frame_has(frame: Dictionary, ref: String, zone: String) -> bool:
	for entry: Variant in frame.get("members", []):
		if entry is Dictionary and str(entry.get("ref", "")) == ref \
				and str(entry.get("zone", "")) == zone:
			return true
	return false


func _wait_text(c: ProbeClient, text: String, timeout_s: float) -> bool:
	var deadline: int = Time.get_ticks_msec() + int(timeout_s * 1000)
	while Time.get_ticks_msec() < deadline:
		for entry: Dictionary in c.inbox:
			if JSON.stringify(entry).contains(text):
				return true
		await _timer(PUMP_SECONDS)
	return false
