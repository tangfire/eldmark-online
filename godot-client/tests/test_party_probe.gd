extends TestCase
## M6-2C-04 A/B/C/E — the party probe EXECUTED without a network:
## ProbeJourney runs against a FakeBackend that simulates the server's
## rules (chat bind needs presence, a two-member party dissolves on
## leave, the share needs a party + same zone + an active quest, the
## chat echo reaches the sender too) and records the lifecycle, the
## presence payloads and every push — so the ordering, the sequence
## contract, the party state machine and the recipient derivations are
## asserted against ground truth, never against text.
##
## The status ProbeEndpoint is tested over REAL loopback TCP
## (valid / partial / wrong-length / garbage requests), and the RPC
## decoder against the real NakamaException shape.
##
## STATIC-CHECK + ENGINE: written for
## `godot --headless --path godot-client -s res://tests/run_tests.gd
## -- --filter=party_probe`.

const TEST_KEY: String = "test-key-0123456789abcdef"
const RUN_ID: String = "test-run"
const ZONE_A: String = "vado_gris_a"
const ZONE_B: String = "vado_gris_b"
const ECHO_TEXT: String = "probe echo " + RUN_ID

## One journey run per mode (base / leaky), shared by the tests — the
## journey is read-only for them.
static var _runs: Dictionary = {}


# --- fake backend -----------------------------------------------------------

## The server rules + observation points the journey tests need.
class FakeBackend:
	extends RefCounted

	var key: String = ""
	var errors: PackedStringArray = []
	## Lifecycle violations: an RPC issued before the socket opened, or
	## a presence signature that drifted from its payload (M6-2C-04 A/B).
	var violations: PackedStringArray = []
	## The leaky server mode: a cross-zone offer is (wrongly) delivered —
	## the recipient test proves the report SURFACES it (M6-2C-04 C/E).
	var cross_zone_leak: bool = false
	var offer_cooldown_ms: int = 10
	## Every push, in order: {type, to, text?, offer_id?, leak?} — the
	## ground truth the report's recipients are compared against.
	var push_log: Array = []
	## Every presence payload, in send order (M6-2C-04 B).
	var presence_payloads: Array = []

	var _clients_by_ref: Dictionary = {}
	## THE presence directory (ref -> zone): FULL-REPLACE semantics,
	## mirroring chat.go upsertChatPresence (M6-2C-05 finding4) — a
	## report lists a zone's whole roster; anyone absent is departed.
	var presence: Dictionary = {}
	## join_zone's issuance intent (ref -> zone): the only authority
	## that may take a live record over to another zone.
	var char_auth: Dictionary = {}
	## Per-zone instance gen/seq (mirror chatZoneInsts): a stale report
	## is rejected as a WHOLE with applied=false — never an error.
	var zone_gen: Dictionary = {}
	var zone_seq: Dictionary = {}
	## Fault injection: the next seed answers applied=false — the
	## journey must record it as a failure (finding4).
	var reject_next_seed: bool = false
	var _bound: Dictionary = {} # ref -> true
	var _party: Dictionary = {} # {id, members: Array[String], leader}
	var _party_seq: int = 0
	var _invites: Dictionary = {} # id -> {to, from}
	var _invite_seq: int = 0
	var _quests: Dictionary = {} # ref -> Array[quest_id]
	var _offered_to: Dictionary = {} # offer_id -> ref
	var _offer_seq: int = 0
	var _last_offer_ms: int = -100000
	var _samples: Dictionary = {} # ref -> {zone, health}
	var _status_seq: int = 0

	func open_client(label: String, display_name: String, device: String,
			zone: String) -> ProbeClient:
		var c: ProbeClient = ProbeClient.new()
		c.label = label
		c.display_name = display_name
		c.device_id = device
		c.zone_id = zone
		c.character_id = "char-" + display_name
		c.char_ref = "cr_" + label.to_lower()
		char_auth[c.char_ref] = zone # join_zone issues the character
		_clients_by_ref[c.char_ref] = c
		return c

	func open_chat(c: ProbeClient) -> bool:
		c.chat_open = true
		return true

	func status_addr(zone: String) -> String:
		return "127.0.0.1:0"

	func rejoin_zone(c: ProbeClient, zone: String) -> bool:
		c.zone_id = zone
		char_auth[c.char_ref] = zone # the join_zone issuance intent
		return true

	func reconnect_chat(c: ProbeClient) -> bool:
		c.chat_open = false
		c.chat_open = true
		return true

	func set_gen(zone: String, zone_gen: int) -> void:
		pass # the fake pushes frames directly — no Apply gate to feed

	func set_sample(zone: String, ref: String, health_q: int, x: float) -> void:
		_samples[ref] = {"zone": zone, "health": health_q}

	func clear_sample(zone: String, ref: String) -> void:
		_samples.erase(ref)

	func notify_status_ready() -> void:
		_push_status_frames()

	func cleanup() -> void:
		for c: Variant in _clients_by_ref.values():
			(c as ProbeClient).chat_open = false

	func seed_presence(c: ProbeClient, payload: Dictionary) -> Dictionary:
		if not c.chat_open:
			violations.append("presence-before-open:" + c.label)
		c.log_rpc("chat_presence")
		presence_payloads.append(payload)
		# the signature must be built from the SAME values the payload
		# carries (ProbeRpc.presence_sig_input is the one source — ALL
		# refs, sorted, comma-joined)
		var refs: Variant = payload.get("char_refs", [])
		var ref_list: Array = refs if refs is Array else []
		var expect: String = ProbeRpc.hmac_sha256_base64url(key.to_utf8_buffer(),
				ProbeRpc.presence_sig_input(str(payload.get("zone_id", "")),
					str(payload.get("query_addr", "")), int(payload.get("ts", 0)),
					int(payload.get("gen", 0)), int(payload.get("seq", 0)), ref_list))
		if str(payload.get("sig", "")) != expect:
			violations.append("sig-drift:" + c.label)
		if reject_next_seed:
			reject_next_seed = false
			return {"ok": true, "applied": false, "error": ""}
		# instance gate (mirror chatZoneInsts): stale gen/seq rejects
		# the WHOLE report with applied=false — never an error
		var zone := str(payload.get("zone_id", ""))
		var gen := int(payload.get("gen", 0))
		var seq := int(payload.get("seq", 0))
		if gen < int(zone_gen.get(zone, 0)) \
				or (gen == int(zone_gen.get(zone, 0)) and seq <= int(zone_seq.get(zone, 0))):
			return {"ok": true, "applied": false, "error": ""}
		zone_gen[zone] = gen
		zone_seq[zone] = seq
		# FULL REPLACE (mirror chat.go upsertChatPresence): the report
		# lists the zone's whole roster — absent members depart, and a
		# live record of ANOTHER zone is only taken over when join_zone
		# issued the character to THIS zone.
		var seen: Dictionary = {}
		for entry: Variant in ref_list:
			var ref: String = str(entry)
			if ref.is_empty():
				continue
			seen[ref] = true
			var current: String = str(presence.get(ref, ""))
			if current == zone:
				continue # renew
			if not current.is_empty() and str(char_auth.get(ref, "")) != zone:
				continue # unauthorized takeover: silently skipped
			presence[ref] = zone
		for existing: Variant in presence.keys().duplicate():
			if str(presence[existing]) == zone and not seen.has(str(existing)):
				presence.erase(str(existing)) # departed (full replace)
		return {"ok": true, "applied": true, "error": ""}

	func rpc(c: ProbeClient, id: String, payload: String) -> Dictionary:
		if not c.chat_open:
			violations.append("rpc-before-open:%s:%s" % [c.label, id])
		c.log_rpc(id)
		var req: Dictionary = {}
		var parsed: Variant = JSON.parse_string(payload)
		if parsed is Dictionary:
			req = parsed
		match id:
			"chat_bind":
				if not presence.has(c.char_ref):
					return _err(9, "chat_bind: not in the world")
				if str(req.get("zone_id", "")) != str(presence[c.char_ref]):
					return _err(9, "zone not confirmed")
				_bound[c.char_ref] = true
				return _ok({"ok": true})
			"party_invite":
				if not _party.is_empty():
					return _err(9, "already in a party")
				var target_ref: String = _ref_by_name(str(req.get("target_name", "")))
				if target_ref.is_empty():
					return _err(9, "target not found")
				if not _party_for(target_ref).is_empty():
					return _err(9, "target already in a party")
				_invite_seq += 1
				var iid: String = "inv-%d" % _invite_seq
				_invites[iid] = {"to": target_ref, "from": c.char_ref}
				_push(target_ref, {"type": "party_invitation", "invite_id": iid,
						"from": c.char_ref, "from_name": c.display_name,
						"ttl_seconds": 60})
				return _ok({"ok": true})
			"party_respond":
				var iid: String = str(req.get("invite_id", ""))
				if not _invites.has(iid):
					return _err(59, "invitation not found")
				var inv: Dictionary = _invites[iid]
				if str(inv.get("to", "")) != c.char_ref:
					return _err(59, "not the invitee")
				_invites.erase(iid)
				if not bool(req.get("accept", false)):
					return _ok({"ok": true})
				_party_seq += 1
				_party = {"id": "pt-%d" % _party_seq,
						"members": [str(inv.get("from", "")), c.char_ref],
						"leader": str(inv.get("from", ""))}
				for m: Variant in (_party.get("members", []) as Array):
					_push_roster(str(m))
				return _ok({"ok": true})
			"party_snapshot":
				# the real handler unmarshals a real body: {} is
				# refused with13, and actor_ref must be THIS session's
				# character (M6-2C-05 finding3)
				var snap_ref := str(req.get("actor_ref", ""))
				if snap_ref.is_empty():
					return _err(13, "actor_ref required")
				if snap_ref != c.char_ref:
					return _err(13, "actor_ref is not this session's character")
				if _party.is_empty() or not _members().has(c.char_ref):
					return _ok({"type": "party_snapshot", "party_id": "0",
							"revision": "0", "leader": "", "members": [],
							"invites": [], "status_seq": "0", "status": []})
				return _ok({"type": "party_snapshot", "party_id": str(_party.id),
						"revision": str(_party_seq), "leader": str(_party.leader),
						"members": _roster_members(), "invites": [],
						"status_seq": str(_status_seq), "status": []})
			"party_leave":
				if _party.is_empty() or not _members().has(c.char_ref):
					return _err(94, "not in a party")
				if str(req.get("party_id", "")) != str(_party.id):
					return _err(9, "party mismatch")
				var former: Array = (_party.get("members", []) as Array).duplicate()
				var former_id: String = str(_party.id)
				former.erase(c.char_ref)
				_party = {}
				# the leaver always gets the authoritative clear; a
				# remaining group below2 DISSOLVES (the server's rule)
				_push(c.char_ref, _empty_roster(former_id))
				if former.size() < 2:
					for m: Variant in former:
						_push(str(m), _empty_roster(former_id))
				else:
					_party = {"id": former_id, "members": former,
							"leader": former[0]}
					for m: Variant in former:
						_push_roster(str(m))
				return _ok({"ok": true})
			"accept_quest":
				var ref: String = _ref_by_character(str(req.get("character_id", "")))
				if ref.is_empty():
					return _err(5, "unknown character")
				var q: String = str(req.get("quest_id", ""))
				if not _quests.has(ref):
					_quests[ref] = []
				var held: Array = _quests[ref]
				if not held.has(q):
					held.append(q)
				return _ok({"ok": true})
			"quest_share_offer":
				if _party.is_empty() or not _members().has(c.char_ref):
					return _err(94, "No estás en un grupo.")
				var held: Array = _quests.get(c.char_ref, [])
				var q: String = str(req.get("quest_id", ""))
				if q.is_empty():
					if held.is_empty():
						return _err(9, "No tienes ninguna misión activa.")
					q = str(held[0])
				elif not held.has(q):
					return _err(9, "quest not active")
				var now_ms: int = Time.get_ticks_msec()
				if now_ms - _last_offer_ms < offer_cooldown_ms:
					return _err(95, "wait")
				_last_offer_ms = now_ms
				_offer_seq += 1
				var oid: String = "share:%s:%d" % [c.char_ref, _offer_seq]
				var sender_zone: String = str(presence.get(c.char_ref, ""))
				for m: Variant in _members():
					var mate: String = str(m)
					if mate == c.char_ref:
						continue
					var same_zone: bool = str(presence.get(mate, "")) == sender_zone
					var can: bool = same_zone and not (_quests.get(mate, []) as Array).has(q)
					if can or (cross_zone_leak and not same_zone):
						_push(mate, {"type": "quest_share_offer", "offer_id": oid,
								"quest_id": q, "title": "Fake Quest",
								"from": c.char_ref, "from_name": c.display_name,
								"ttl_seconds": 60,
								"leak": not can})
						_offered_to[oid] = mate
				return _ok({"ok": true, "offer_id": oid})
			"quest_share_respond":
				var oid: String = str(req.get("offer_id", ""))
				if not _offered_to.has(oid) or str(_offered_to[oid]) != c.char_ref:
					return _err(90, "offer not found")
				if _party.is_empty() or not _members().has(c.char_ref):
					return _err(94, "not in a party")
				if bool(req.get("accept", false)):
					# the responder starts at stage0 on their OWN progress
					if not _quests.has(c.char_ref) or (_quests[c.char_ref] as Array).is_empty():
						_quests[c.char_ref] = ["ford_captain_felled"]
				return _ok({"ok": true, "offer_id": oid})
			"get_quests":
				var ref: String = _ref_by_character(str(req.get("character_id", "")))
				var active: Array = []
				for q: Variant in _quests.get(ref, []):
					active.append({"quest_id": str(q), "state": "active",
							"complete": false})
				return _ok({"active": active, "completed": [], "available": []})
			"chat_send":
				if not _bound.has(c.char_ref):
					return _err(9, "not bound")
				var text: String = str(req.get("text", ""))
				# the echo rule: the sender AND every other member
				# (chat_send.go: "echo to the sender included")
				for m: Variant in _members():
					_push(str(m), {"type": "chat_message",
							"message_id": "m-%d" % _offer_seq, "text": text,
							"sender": {"char_ref": c.char_ref,
								"name": c.display_name}})
				return _ok({"ok": true})
		return _err(-1, "unknown rpc " + id)

	# --- helpers ----------------------------------------------------------

	func _ok(data: Dictionary) -> Dictionary:
		return {"ok": true, "code": 0, "data": data}

	func _err(code: int, message: String) -> Dictionary:
		return {"ok": false, "code": code, "error": message}

	func _members() -> Array:
		return _party.get("members", [])

	func _party_for(ref: String) -> String:
		if _party.is_empty():
			return ""
		if (_party.get("members", []) as Array).has(ref):
			return str(_party.id)
		return ""

	func _ref_by_name(display_name: String) -> String:
		for c: ProbeClient in _clients_by_ref.values():
			if c.display_name == display_name:
				return c.char_ref
		return ""

	func _ref_by_character(character_id: String) -> String:
		for c: ProbeClient in _clients_by_ref.values():
			if c.character_id == character_id:
				return c.char_ref
		return ""

	func _roster_members() -> Array:
		var out: Array = []
		for m: Variant in _members():
			var ref: String = str(m)
			out.append({"ref": ref, "name": _name_of(ref), "online": true})
		return out

	func _name_of(ref: String) -> String:
		var c: ProbeClient = _clients_by_ref.get(ref, null)
		return c.display_name if c != null else ref

	func _push_roster(ref: String) -> void:
		_push(ref, {"type": "party_roster", "party_id": str(_party.id),
				"revision": str(_party_seq), "leader": str(_party.leader),
				"members": _roster_members()})

	func _empty_roster(party_id: String) -> Dictionary:
		return {"type": "party_roster", "party_id": party_id,
				"revision": "0", "leader": "", "members": []}

	func _push(ref: String, msg: Dictionary) -> void:
		var c: ProbeClient = _clients_by_ref.get(ref, null)
		if c == null:
			return
		c.inbox.append(msg)
		var entry: Dictionary = {"type": str(msg.get("type", "chat_message")),
				"to": ref}
		if msg.has("text"):
			entry["text"] = str(msg.get("text"))
		if msg.has("offer_id"):
			entry["offer_id"] = str(msg.get("offer_id"))
		if bool(msg.get("leak", false)):
			entry["leak"] = true
		push_log.append(entry)

	func _push_status_frames() -> void:
		if _party.is_empty():
			return
		_status_seq += 1
		var members: Array = []
		for m: Variant in _members():
			var ref: String = str(m)
			var sample: Dictionary = _samples.get(ref, {})
			members.append({"ref": ref,
					"health_q": int(sample.get("health", 200)),
					"stamina": 200, "status": 0,
					"x": 0.0, "y": 0.0, "z": 0.0,
					"zone": str(presence.get(ref, "")),
					"online": true, "stale": false})
		for m: Variant in _members():
			_push(str(m), {"type": "party_status", "party_id": str(_party.id),
					"seq": str(_status_seq), "members": members})


# --- journey helpers --------------------------------------------------------

func _opts() -> Dictionary:
	return {"run_id": RUN_ID, "key": TEST_KEY,
			"zone_a": ZONE_A, "zone_b": ZONE_B,
			"name_a": "ProbeAlpha", "name_b": "ProbeBravo",
			"device_a": "dev-a", "device_b": "dev-b",
			"offer_cooldown_s": 0.05, "leak_wait_s": 0.1}


func _ensure_run(leaky: bool) -> Dictionary:
	var cache_key: String = "leak" if leaky else "base"
	if not _runs.has(cache_key):
		var fake := FakeBackend.new()
		fake.key = TEST_KEY
		fake.cross_zone_leak = leaky
		var journey := ProbeJourney.new()
		journey.setup(fake, _opts())
		await journey.run()
		_runs[cache_key] = {"j": journey, "f": fake}
	return _runs[cache_key]


func _case_of(journey: ProbeJourney, name: String) -> Dictionary:
	for c: Dictionary in journey.cases:
		if str(c.get("name", "")) == name:
			return c
	return {}


func _push_tos(fake: FakeBackend, type: String, text: String) -> PackedStringArray:
	var out := PackedStringArray()
	for e: Dictionary in fake.push_log:
		if str(e.get("type", "")) == type and str(e.get("text", "")) == text:
			out.append(str(e.get("to", "")))
	return out


func _strictly_increasing(values: Array) -> bool:
	if values.is_empty():
		return false
	for i: int in range(1, values.size()):
		if int(values[i]) <= int(values[i - 1]):
			return false
	return true


# --- A: lifecycle order -----------------------------------------------------

## The first RPC of every client is chat_presence, and NOTHING is sent
## before its socket opened (M6-2C-04 A — the old probe seeded presence
## on a null socket).
func test_lifecycle_socket_before_first_rpc() -> void:
	var run: Dictionary = await _ensure_run(false)
	var journey: ProbeJourney = run["j"]
	var fake: FakeBackend = run["f"]
	assert_eq(fake.violations.size(), 0,
			"no RPC before the socket opened: %s" % str(fake.violations))
	for c: ProbeClient in [journey.client_a, journey.client_b]:
		assert_true(c != null and not c.rpc_log.is_empty(),
				"a client issued its RPCs")
		assert_eq(c.first_rpc(), "chat_presence",
				"%s: the first RPC is chat_presence" % str(c.label))
		assert_true(c.rpc_log.size() >= 2 and c.rpc_log[1] == "chat_bind",
				"%s: presence then bind (%s)" % [str(c.label), str(c.rpc_log)])


# --- B: presence sequencing -------------------------------------------------

## Renewals RISE per zone instance, one gen per zone, and the signature
## always matches the payload's own seq — including after B returns to
## zone A (M6-2C-04 B — the old probe resent seq=1 forever, so every
## renew after the first was rejected and the record expired).
func test_presence_seq_rises_per_zone_and_signature_matches() -> void:
	var run: Dictionary = await _ensure_run(false)
	var journey: ProbeJourney = run["j"]
	var fake: FakeBackend = run["f"]
	# the SceneTree timer's work, twice
	await journey.renew_presence()
	await journey.renew_presence()
	var by_zone: Dictionary = {}
	for p: Dictionary in fake.presence_payloads:
		var z: String = str(p.get("zone_id", ""))
		if not by_zone.has(z):
			by_zone[z] = []
		(by_zone[z] as Array).append(p)
	assert_true(by_zone.has(ZONE_A) and by_zone.has(ZONE_B),
			"both zones were seeded (%s)" % str(by_zone.keys()))
	for z: Variant in by_zone:
		var seqs: Array = []
		var gens: Array = []
		for p: Dictionary in by_zone[z]:
			seqs.append(int(p.get("seq", 0)))
			gens.append(int(p.get("gen", 0)))
			# signature built from the SAME values the payload sends
			var refs: Variant = p.get("char_refs", [])
			var ref_list: Array = refs if refs is Array else []
			var expect: String = ProbeRpc.hmac_sha256_base64url(
					TEST_KEY.to_utf8_buffer(),
					ProbeRpc.presence_sig_input(str(p.get("zone_id", "")),
						str(p.get("query_addr", "")), int(p.get("ts", 0)),
						int(p.get("gen", 0)), int(p.get("seq", 0)), ref_list))
			assert_eq(str(p.get("sig", "")), expect,
					"zone %s seq %s: signature matches the payload" % [str(z), str(p.get("seq"))])
		assert_true(_strictly_increasing(seqs),
				"zone %s seqs rise monotonically: %s" % [str(z), str(seqs)])
		var first_gen: int = int(gens[0])
		for g: Variant in gens:
			assert_eq(int(g), first_gen,
					"zone %s keeps ONE instance gen (got %s)" % [str(z), str(gens)])


# --- C: the party state machine --------------------------------------------

## The journey's preconditions hold: the share runs while BOTH clients
## are in the SAME party (confirmed by snapshot), the leave runs LAST,
## every case passes and every case's recipients EQUAL its expectation
## (M6-2C-04 C/E — the old journey left first, so the share had no
## party, and its chat/leave recipients were incomplete).
func test_journey_party_state_machine_all_pass() -> void:
	var run: Dictionary = await _ensure_run(false)
	var journey: ProbeJourney = run["j"]
	var fake: FakeBackend = run["f"]
	assert_true(journey.errors.is_empty(), "journey errors: %s" % str(journey.errors))
	var names: Array = []
	for c: Dictionary in journey.cases:
		names.append(str(c.get("name", "")))
	assert_true(names.has("same_party_before_share"),
			"the same-party confirmation exists (%s)" % str(names))
	assert_true(names.find("same_party_before_share")
			< names.find("cross_zone_share_reaches_nobody"),
			"the confirmation precedes the cross-zone share")
	if not names.is_empty():
		assert_eq(str(names[names.size() - 1]), "leave_clears_both_views",
				"the leave runs LAST (%s)" % str(names))
	for c: Dictionary in journey.cases:
		assert_eq(str(c.get("result", "")), "pass",
				"case %s passes (errors: %s)" % [str(c.get("name")), str(journey.errors)])
		var rec := PackedStringArray(c.get("recipients", []))
		var exp := PackedStringArray(c.get("expect_recipients", []))
		rec.sort()
		exp.sort()
		assert_eq(rec, exp,
				"case %s: recipients %s == expected %s" % [str(c.get("name")), str(rec), str(exp)])
	# the chat echo's recipients are the GROUND TRUTH (the sender is
	# echoed too — chat_send.go) — not an observation of one side
	var truth := _push_tos(fake, "chat_message", ECHO_TEXT)
	truth.sort()
	var chat := PackedStringArray(_case_of(journey, "party_chat_echo").get("recipients", []))
	chat.sort()
	assert_eq(chat, truth,
			"the chat recipients are the actual receivers %s" % str(truth))


## A cross-zone offer that LEAKS must fail the case and SHOW the leak in
## the recipients — the old report hardcoded an empty list, masking it
## (M6-2C-04 C/E).
func test_cross_zone_leak_is_reported_not_masked() -> void:
	var run: Dictionary = await _ensure_run(true)
	var journey: ProbeJourney = run["j"]
	var fake: FakeBackend = run["f"]
	var cross := _case_of(journey, "cross_zone_share_reaches_nobody")
	assert_false(cross.is_empty(), "the cross-zone case exists")
	assert_eq(str(cross.get("result", "")), "fail",
			"a leaked offer must fail the case")
	var leaked_to := PackedStringArray()
	for e: Dictionary in fake.push_log:
		if bool(e.get("leak", false)):
			leaked_to.append(str(e.get("to", "")))
	assert_eq(PackedStringArray(cross.get("recipients", [])), leaked_to,
			"the recipients are the ACTUAL receivers of the leak %s" % str(leaked_to))
	assert_true(leaked_to.has("cr_b"), "the fake really leaked to B")


# --- E: the status endpoint over real loopback TCP --------------------------

## One HTTP exchange against the endpoint: pumps it (the production
## pump loop, emulated), reads a COMPLETE response (headers +
## Content-Length — never relying on the FIN) while the peer is open,
## then closes our side. [param close_after] sends the request and
## disconnects immediately (the partial-body case).
func _post_request(ep: ProbeEndpoint, request: PackedByteArray,
		close_after: bool = false) -> String:
	var parts := ep.url().split(":")
	var peer := StreamPeerTCP.new()
	if peer.connect_to_host(parts[0], int(parts[1])) != OK:
		return ""
	var connect_dl: int = Time.get_ticks_msec() + 2000
	while peer.get_status() == StreamPeerTCP.STATUS_CONNECTING \
			and Time.get_ticks_msec() < connect_dl:
		peer.poll()
		await _timer(0.01)
	if peer.get_status() != StreamPeerTCP.STATUS_CONNECTED:
		return ""
	peer.put_data(request)
	if close_after:
		peer.disconnect_from_host()
		# the endpoint must still see and REJECT the truncated request
		# (pump until it does, bounded)
		var reject_dl: int = Time.get_ticks_msec() + 1000
		while ep.rejects == 0 and Time.get_ticks_msec() < reject_dl:
			ep.pump()
			await _timer(0.01)
		return ""
	var out := PackedByteArray()
	var deadline: int = Time.get_ticks_msec() + 3000
	while Time.get_ticks_msec() < deadline:
		ep.pump()
		peer.poll()
		# status FIRST: never touch a dead peer (engine errors fail
		# the whole run through the error catcher)
		if peer.get_status() != StreamPeerTCP.STATUS_CONNECTED:
			break
		var n: int = peer.get_available_bytes()
		if n > 0:
			var got: Array = peer.get_data(n)
			if got[0] == OK:
				out.append_array(got[1])
		if _response_complete(out):
			break
		await _timer(0.01)
	peer.disconnect_from_host()
	return out.get_string_from_utf8()


## headers seen and every declared byte of the body received.
func _response_complete(buf: PackedByteArray) -> bool:
	var header_end: int = -1
	for i: int in range(buf.size() - 3):
		if buf[i] == 13 and buf[i + 1] == 10 and buf[i + 2] == 13 and buf[i + 3] == 10:
			header_end = i
			break
	if header_end < 0:
		return false
	var cl: int = -1
	for line: String in buf.slice(0, header_end).get_string_from_utf8() \
			.to_lower().split("\r\n"):
		if line.begins_with("content-length:"):
			cl = int(line.substr(15).strip_edges())
	return cl >= 0 and buf.size() >= header_end + 4 + cl


func _pull_bytes(body: String, declared: int = -1) -> PackedByteArray:
	var cl: int = body.length() if declared < 0 else declared
	var head: String = "POST /party_status HTTP/1.1\r\nHost: probe\r\n" + \
			"Content-Type: application/json\r\nContent-Length: %d\r\n\r\n" % cl
	return (head + body).to_utf8_buffer()


func _timer(seconds: float) -> Signal:
	return Engine.get_main_loop().create_timer(seconds).timeout


## A valid pull answers200 with the zone-shaped body and counts once;
## a partial body, a wrong length, a bad request line and a missing
## Content-Length are rejected with4xx and NEVER counted (M6-2C-04 E —
## the old handler answered200 to everything).
func test_endpoint_answers_only_valid_requests() -> void:
	var ep := ProbeEndpoint.new()
	ep.zone_id = ZONE_A
	var addr: String = ep.start()
	assert_false(addr.is_empty(), "the endpoint listens")
	assert_true(ep.is_ready(), "ready BEFORE any pump")
	ep.set_sample("cr_a", 240, 10.0)

	#1. a valid pull →200, zone-shaped, counted once
	var body: String = JSON.stringify({"ts": int(Time.get_unix_time_from_system()),
			"sig": "probe"})
	var ok_resp: String = await _post_request(ep, _pull_bytes(body))
	assert_true(ok_resp.begins_with("HTTP/1.1 200 OK"),
			"a valid pull answers a well-formed200 (got %s)" % ok_resp.substr(0, 60))
	assert_true(ok_resp.contains("\"zone_id\":\"" + ZONE_A + "\""),
			"the zone-shaped body")
	assert_true(ok_resp.contains("cr_a"), "the sample rides along")
	assert_eq(ep.pulls, 1, "counted exactly once")
	assert_eq(ep.rejects, 0, "not rejected")

	#2. partial body: Content-Length500, a few bytes, then FIN
	var partial: String = await _post_request(ep, _pull_bytes(
			"only-a-few-bytes", 500), true)
	assert_false(partial.begins_with("HTTP/1.1 200 OK"),
			"a partial body never answers200 (got %s)" % partial.substr(0, 60))
	assert_eq(ep.pulls, 1, "a partial pull is NOT counted")
	assert_eq(ep.rejects, 1, "and IS rejected")

	#3. a bad request line
	var garbage: String = await _post_request(ep,
			"GET / HTTP/1.1\r\nHost: probe\r\n\r\n".to_utf8_buffer())
	assert_true(garbage.begins_with("HTTP/1.1 400 Bad Request"),
			"a bad request line answers400 (got %s)" % garbage.substr(0, 60))
	assert_eq(ep.pulls, 1, "still counted once")

	#4. a missing Content-Length
	var no_len: String = await _post_request(ep,
			"POST /party_status HTTP/1.1\r\nHost: probe\r\n\r\n".to_utf8_buffer())
	assert_true(no_len.begins_with("HTTP/1.1 400 Bad Request"),
			"a missing Content-Length answers400 (got %s)" % no_len.substr(0, 60))
	assert_eq(ep.pulls, 1, "still counted once")

	#5. a WRONG length: shorter than the JSON → the body truncates →
	#    unparseable →400
	var wrong: String = await _post_request(ep,
			_pull_bytes(body, body.length() - 5))
	assert_true(wrong.begins_with("HTTP/1.1 400 Bad Request"),
			"a wrong length answers400 (got %s)" % wrong.substr(0, 60))
	assert_eq(ep.pulls, 1, "still counted once")
	assert_eq(ep.rejects, 4, "four rejections total")

	ep.close()
	assert_false(ep.is_ready(), "closed resources are closed")


# --- E: RPC decoding --------------------------------------------------------

## The runtime code lives on NakamaException.status_code — there is NO
## "code" property, so the old reader always saw -1 and misclassified
## every refusal (M6-2C-04 E).
func test_rpc_decoding_reads_status_code() -> void:
	var exc := NakamaException.new("rate limited", 8)
	var res := NakamaAsyncResult.new(exc)
	assert_false("code" in exc,
			"NakamaException exposes NO code property (reading it yields -1)")
	assert_eq(ProbeRpc.code_of(res), 8, "the runtime code is status_code")
	assert_eq(ProbeRpc.code_of(null), -1, "no answer → -1")
	assert_eq(ProbeRpc.code_of({"ok": true}), 0, "a non-exception succeeded")
	assert_eq(ProbeRpc.error_of(res), "rate limited", "the message rides along")
	# the success wrapper: { "payload": "<json string>" } is a STRING
	var parsed: Variant = ProbeRpc.payload_of({"payload": "{\"ok\":true}"})
	assert_true(parsed is Dictionary and bool((parsed as Dictionary).get("ok", false)),
			"the payload wrapper parses")
	assert_true(ProbeRpc.payload_of(null) == null, "no payload → null")


## The zone_heartbeat canonical input + HMAC must equal the GOLDEN
## pinned in BOTH Go repos (nakama-server/zone_registry_test.go and
## go-zone control/heartbeat_test.go) — the probe registers its own
## zone ids with this signature (M6-2C-05 §4).
func test_heartbeat_signature_matches_the_go_golden() -> void:
	var key := "shared-zone-key-0123456789abcdef"
	var input := ProbeRpc.heartbeat_sig_input("vado_gris_a", "127.0.0.1",
			24700, 1, 32, 3, 12345, "live", 1700000000)
	assert_eq(input,
			"zone|vado_gris_a|127.0.0.1|24700|1|32|3|12345|live|1700000000",
			"the cross-repo canonical input")
	var sig := ProbeRpc.hmac_sha256_base64url(key.to_utf8_buffer(), input)
	assert_eq(sig, "v0eiMwgEVBKexL0WP7CuwAghXqxdatPQyhrHIvvOvLg",
			"the cross-repo golden signature")


## The probe/rate-probe channel ids are the SERVER's constants
## (nakama-server/chat_send.go: Say0 Zone1 Whisper2 Party3) — the rate
## probe's burst runs on ZONE (M6-2C-04 E).
func test_channel_ids_match_the_server_constants() -> void:
	assert_eq(ChatChannel.Id.SAY, 0, "chatChannelSay")
	assert_eq(ChatChannel.Id.ZONE, 1, "chatChannelZone (the rate probe's channel)")
	assert_eq(ChatChannel.Id.WHISPER, 2, "chatChannelWhisper")
	assert_eq(ChatChannel.Id.PARTY, 3, "chatChannelParty")

# --- M6-2C-05 findings3/4: the journey's own guarantees --------------------

## The journey must run EXACTLY this case list, in this order — no
## missing case (a skipped phase can never pass), no duplicate (a
## double-counted case can never pass), and the share/leave ordering
## that gives every case its precondition (M6-2C-05: "按名称核对实际
## 执行项，拒绝缺项、重复或空 offer_id 造成的假通过").
func test_journey_case_registry_is_exact() -> void:
	var run: Dictionary = await _ensure_run(false)
	var journey: ProbeJourney = run["j"]
	var names: Array = []
	for c: Dictionary in journey.cases:
		names.append(str(c.get("name", "")))
	var expected: Array = ["bind_both", "invite_and_roster", "cross_zone_status",
			"presence_renewal_keeps_both", "party_chat_echo", "reconnect_restore",
			"same_party_before_share", "cross_zone_share_reaches_nobody",
			"zone_return_full_roster", "share_same_zone_progress",
			"leave_clears_both_views"]
	assert_eq(names, expected,
			"exactly these cases in this order (got %s)" % str(names))
	var seen: Dictionary = {}
	for n: Variant in names:
		assert_false(seen.has(str(n)), "duplicate case %s" % str(n))
		seen[str(n)] = true
	# every case carries a real recipients list (no omitted field)
	for c: Dictionary in journey.cases:
		assert_true(c.has("recipients") and c.has("expect_recipients"),
				"case %s carries its recipients" % str(c.get("name")))


## After B returns to zone A the directory must hold BOTH characters
## there — the old single-ref report deleted A (the audit's live
## repro), and the OLD zone's roster must be updated too
## (M6-2C-05 finding4).
func test_zone_return_reports_the_full_roster() -> void:
	var run: Dictionary = await _ensure_run(false)
	var fake: FakeBackend = run["f"]
	assert_eq(str(fake.presence.get("cr_a", "")), ZONE_A,
			"A is still present in zone A after B's return (full roster)")
	assert_eq(str(fake.presence.get("cr_b", "")), ZONE_A,
			"B moved to zone A")
	assert_false(str(fake.presence.get("cr_b", "")) == ZONE_B,
			"B no longer lingers in zone B (the old zone was updated)")


## chat_presence answers applied=false for a stale instance/sequence —
## the journey must record that as a FAILURE, never swallow it as a
## success (M6-2C-05 finding4).
func test_presence_renewal_never_treats_applied_false_as_success() -> void:
	var run: Dictionary = await _ensure_run(false)
	var journey: ProbeJourney = run["j"]
	var fake: FakeBackend = run["f"]
	var before: int = journey.errors.size()
	fake.reject_next_seed = true
	await journey.renew_presence()
	assert_true(journey.errors.size() > before,
			"applied=false must be recorded as a failure (errors: %s)" % str(journey.errors))
