extends TestCase
## Go-mode party protocol tests (M6-2C-NIGHT-02 O): the JSON reducers of
## [PartyState] and the [PartyLink] dispatch are replayed against the SAME
## golden vector the Go receiver tests pin
## (nakama-server/internal/partywire/testdata/party_wire_v1.json — read
## through the relative path below, so a contract change breaks BOTH
## suites instead of drifting a copy).
##
## STATIC-CHECK ONLY tonight: written for `godot --headless -s
## res://tests/run_tests.gd -- --filter=party_link`, NOT yet executed
## (no engine run in this session — see PARTY_MIGRATION §17).

const WIRE_GOLDEN: String = "../nakama-server/internal/partywire/testdata/party_wire_v1.json"
## The shared prompt contract (M6-2C-03 §2.1): consumed by THIS test
## (client serialization + reducer journey) and by the Go contract test
## (real handler with the same bytes).
const PROMPT_CONTRACT: String = "../testdata/party_prompt_contract_v1.json"


func _golden_cases() -> Array:
	var path: String = ProjectSettings.globalize_path("res://") + WIRE_GOLDEN
	assert_true(FileAccess.file_exists(path), "the shared wire golden exists at " + path)
	var parsed: Variant = JSON.parse_string(FileAccess.get_file_as_string(path))
	assert_true(parsed is Array, "the golden is an array of {label, wire} cases")
	return parsed if parsed is Array else []


func _msg(wire: String) -> Dictionary:
	var parsed: Variant = JSON.parse_string(wire)
	assert_true(parsed is Dictionary, "case payload is an object: " + wire)
	return parsed if parsed is Dictionary else {}


func test_golden_roster_and_status_reducers() -> void:
	var state: PartyState = PartyState.new()
	var applied := false
	for case: Dictionary in _golden_cases():
		match str(case.get("label", "")):
			"roster_5":
				state.apply_roster_json(_msg(str(case.get("wire", ""))))
				applied = true
				assert_eq(state.get_member_count(), 5, "five members from the golden roster")
				assert_eq(state.leader_ref, "cr_carol", "the golden leader is carried by ref")
				assert_true(state.is_leader_ref("cr_carol"), "leader query by ref")
				# string identity goes through get_member_by_ref —
				# has_member takes int net_ids (M6-2C-03 §3)
				assert_true(state.get_member_by_ref("cr_eve") != null,
						"members are keyed by CharRef, not net_id")
				var dan_roster: PartyState.Member = state.get_member_by_ref("cr_dan")
				assert_true(dan_roster != null and not dan_roster.online,
						"Dan is the offline member of the roster")
			"status_5":
				state.apply_status_json(_msg(str(case.get("wire", ""))))
				# per-column and per-member assertions — the vector's
				# health_q and stamina are different columns and Bob/Dan
				# are different members (M6-2C-03 §3)
				var alice: PartyState.Member = state.get_member_by_ref("cr_alice")
				assert_true(alice != null, "status applies to the roster member")
				assert_eq(alice.health_q, 255, "Alice health_q column of the vector")
				assert_eq(alice.stamina_q, 200, "Alice stamina column of the vector")
				assert_true(alice.stamina_known, "the golden carries a real stamina value")
				assert_eq(alice.status, 3, "Alice status bitmask of the vector")
				assert_eq(alice.zone, "inst-1", "Alice zone of the vector")
				var bob: PartyState.Member = state.get_member_by_ref("cr_bob")
				assert_true(bob != null and bob.online and not bob.stale,
						"Bob is online on another instance, fresh")
				assert_eq(bob.health_q, 180, "Bob health_q column of the vector")
				assert_true(not bob.stamina_known, "Bob stamina is explicit unknown (null)")
				var dan: PartyState.Member = state.get_member_by_ref("cr_dan")
				assert_true(dan != null and not dan.online and dan.stale,
						"Dan is the offline and stale member")
				assert_eq(dan.health_q, 0, "Dan is dead in the vector")
	assert_true(applied, "the golden roster case was present")


func test_golden_snapshot_replaces_state() -> void:
	var state: PartyState = PartyState.new()
	# a stale local roster first…
	state.apply_roster_json({"type": "party_roster", "party_id": "99",
			"revision": "4", "leader": "cr_x",
			"members": [{"ref": "cr_x", "name": "X", "online": true}]})
	assert_eq(state.party_id, "99", "the local roster is applied")
	for case: Dictionary in _golden_cases():
		if str(case.get("label", "")) != "snapshot_2":
			continue
		state.apply_snapshot_json(_msg(str(case.get("wire", ""))))
		# the server's snapshot is authoritative: two members, its party
		assert_eq(state.get_member_count(), 2, "the snapshot replaced the roster")
		assert_eq(state.party_id, "3", "the snapshot's party id")
		assert_true(state.get_member_by_ref("cr_alice") != null, "alice restored")
	assert_true(state.get_member_by_ref("cr_x") == null, "the stale local member is gone")


func test_golden_invitation_roundtrip_and_cancel() -> void:
	var state: PartyState = PartyState.new()
	for case: Dictionary in _golden_cases():
		if str(case.get("label", "")) != "invitation":
			continue
		var msg := _msg(str(case.get("wire", "")))
		state.apply_invitation_json(msg)
		var invitation: PartyState.Invitation = state.get_invitation_by_id(
				str(msg.get("invite_id", "")))
		assert_true(invitation != null, "the invitation is keyed by invite_id")
		assert_eq(invitation.invite_id, "9", "the golden invite id")
		assert_eq(invitation.from_ref, "cr_carol", "the inviter's CharRef is carried")
		assert_true(invitation.expire_at_msec > Time.get_ticks_msec(),
				"the countdown starts at RECEIPT (a delayed push cannot grant a fresh60 s)")
		# a redelivery of the same id changes nothing
		state.apply_invitation_json(msg)
		var count := state.get_invitations().size()
		assert_eq(count, 1, "a redelivered invitation does not duplicate")
	state.cancel_invitation_json({"type": "party_invitation_cancelled",
			"invite_id": "9", "reason": "expired"})
	assert_eq(state.get_invitations().size(), 0, "the cancel retired the invitation")
	# a cancel for an unknown id is a no-op
	state.cancel_invitation_json({"type": "party_invitation_cancelled",
			"invite_id": "404", "reason": "expired"})
	assert_eq(state.get_invitations().size(), 0, "an unknown cancel changes nothing")


func test_status_sequence_drops_stale_frames() -> void:
	var state: PartyState = PartyState.new()
	state.apply_roster_json({"type": "party_roster", "party_id": "7",
			"revision": "1", "leader": "cr_a",
			"members": [{"ref": "cr_a", "name": "A", "online": true}]})
	state.apply_status_json({"type": "party_status", "party_id": "7", "seq": "9",
			"members": [{"ref": "cr_a", "health_q": 200, "stamina": null,
			"status": 0, "x": 0.0, "y": 0.0, "z": 0.0, "zone": "z1",
			"online": true, "stale": false}]})
	# an OLDER frame (reordered) must not win
	state.apply_status_json({"type": "party_status", "party_id": "7", "seq": "8",
			"members": [{"ref": "cr_a", "health_q": 10}]})
	var member: PartyState.Member = state.get_member_by_ref("cr_a")
	assert_eq(member.health_q, 200, "the older frame was dropped")
	# stamina null → explicit unknown (never a fabricated full bar)
	state.apply_status_json({"type": "party_status", "party_id": "7", "seq": "10",
			"members": [{"ref": "cr_a", "health_q": 180, "stamina": null}]})
	assert_true(not member.stamina_known, "null stamina is explicit unknown")
	assert_eq(member.health_q, 180, "the newer frame applied")
	// a member NOT in the roster can never appear from a status frame
	state.apply_status_json({"type": "party_status", "party_id": "7", "seq": "11",
			"members": [{"ref": "cr_intruder", "health_q": 255}]})
	assert_true(state.get_member_by_ref("cr_intruder") == null,
			"a late frame never adds members")


func test_party_link_dispatch_classification() -> void:
	var state: PartyState = PartyState.new()
	var link: PartyLink = PartyLink.new()
	# no socket: the dispatch side still classifies messages
	link.bind(null, 0, "", state)
	assert_true(not link.active, "no socket means inactive")

	# lambdas capture locals BY VALUE: collect into an Array (reference)
	# so the assertion sees what the signal delivered
	var received: Array = []
	link.share_offer_received.connect(func(data: Dictionary) -> void:
		received.append(str(data.get("offer_id", ""))))
	assert_true(link.dispatch({"type": "party_invitation", "invite_id": "5",
			"from": "cr_a", "from_name": "A", "ttl_seconds": 60}),
			"an invitation dispatches into the state")
	assert_eq(state.get_invitation_by_id("5") != null, true, "stored by id")
	assert_true(link.dispatch({"type": "quest_share_offer", "offer_id": "77",
			"quest_id": "ford_captain_felled", "from": "cr_a", "from_name": "A",
			"ttl_seconds": 40}), "a share offer dispatches to the signal")
	assert_eq(received, ["77"], "the share signal fired with the offer id")
	assert_true(not link.dispatch({"type": "something_else"}), "unknown types are not ours")
	assert_true(not link.dispatch({"message_id": "m1", "sender": {}}),
			"chat messages are not the party link's")
	link.reset()
	assert_true(not link.active, "reset drops the binding")


func test_empty_roster_is_the_terminal_clear() -> void:
	var state: PartyState = PartyState.new()
	state.apply_roster_json({"type": "party_roster", "party_id": "7",
			"revision": "4", "leader": "cr_a",
			"members": [{"ref": "cr_a", "name": "A", "online": true}]})
	assert_eq(state.party_id, "7", "a live roster carries the id")
	# the leaver's authoritative clear: empty members = no party, and the
	# stale id must not survive (a dead membership must not offer /salir)
	state.apply_roster_json({"type": "party_roster", "party_id": "7",
			"revision": "0", "leader": "", "members": []})
	assert_eq(state.get_member_count(), 0, "the clear removed the members")
	assert_eq(state.party_id, "", "an empty roster clears the party id")
	# a nil "members" (Go nil slice → JSON null) is the same terminal clear
	state.apply_roster_json({"type": "party_roster", "party_id": "7",
			"revision": "4", "leader": "cr_a", "members": null})
	assert_eq(state.get_member_count(), 0, "a null member list clears too")
	assert_eq(state.party_id, "", "a null member list clears the id too")
	# the partless snapshot sentinel ("0") must not survive either
	state.apply_snapshot_json({"type": "party_snapshot", "party_id": "0",
			"revision": "0", "leader": "", "members": [], "invites": []})
	assert_eq(state.party_id, "", "the NoPartyID sentinel reads as partyless")


func test_go_invitation_survives_the_tick_pruner() -> void:
	var state: PartyState = PartyState.new()
	state.apply_invitation_json({"type": "party_invitation",
			"invite_id": "5", "from": "cr_a", "from_name": "A",
			"ttl_seconds": 60})
	assert_eq(state.get_invitations().size(), 1, "the invitation is stored")
	# the tick pruner must NOT touch it: a Go invitation has expire_tick0
	# and any positive server tick used to prune it on the very next frame
	assert_eq(state.prune_expired(999999), 0,
			"the tick pruner skips wall-clock invitations")
	assert_eq(state.get_invitations().size(), 1, "it is still there")
	# the wall pruner owns it — before the deadline nothing goes…
	assert_eq(state.prune_expired_wall(Time.get_ticks_msec() + 1000), 0,
			"alive before the deadline")
	# …and after it the card retires
	assert_eq(state.prune_expired_wall(Time.get_ticks_msec() + 61000), 1,
			"the wall pruner retires it past the deadline")
	assert_eq(state.get_invitations().size(), 0, "it is gone")


func _contract_doc() -> Dictionary:
	var path: String = ProjectSettings.globalize_path("res://") + PROMPT_CONTRACT
	assert_true(FileAccess.file_exists(path), "the shared prompt contract exists at " + path)
	var parsed: Variant = JSON.parse_string(FileAccess.get_file_as_string(path))
	assert_true(parsed is Dictionary, "the contract is a JSON object")
	return parsed if parsed is Dictionary else {}


func _contract_case(label: String) -> Dictionary:
	for case: Dictionary in _contract_doc().get("cases", []):
		if str(case.get("label", "")) == label:
			return case
	assert_true(false, "contract case missing: " + label)
	return {}


## Structural equality of two flat JSON objects (the request bodies are
## flat: strings, bools).
func _dict_eq(a: Dictionary, b: Dictionary) -> bool:
	if a.size() != b.size():
		return false
	for key: Variant in a:
		if not b.has(key) or b[key] != a[key]:
			return false
	return true


## The exact request bodies PartyLink serializes must equal the shared
## contract — the same JSON the Go test feeds to the real handler
## (M6-2C-03 §2.1). Built with the SAME production builder.
func test_prompt_contract_client_serialization() -> void:
	var accept_body: Dictionary = PartyLink.response_payload(
			"cr_bob", "9", "cr_carol", true, "prompt-1001-1")
	assert_true(_dict_eq(accept_body,
			_msg(str(_contract_case("accept_request").get("payload", "")))),
			"the accept request matches the shared contract")
	var decline_body: Dictionary = PartyLink.response_payload(
			"cr_bob", "9", "cr_carol", false, "prompt-1001-2")
	assert_true(_dict_eq(decline_body,
			_msg(str(_contract_case("decline_request").get("payload", "")))),
			"the decline request matches the shared contract")
	var contra_body: Dictionary = PartyLink.response_payload(
			"cr_bob", "9", "cr_dave", true, "prompt-1001-5")
	assert_true(_dict_eq(contra_body,
			_msg(str(_contract_case("contradiction_request").get("payload", "")))),
			"a contradictory target_ref is part of the contract (server refuses it)")
	# an unknown inviter omits target_ref entirely — the server derives it
	var bare: Dictionary = PartyLink.response_payload("cr_bob", "9", "", true, "prompt-1001-6")
	assert_true(not bare.has("target_ref"), "an absent inviter omits target_ref")


## The reducer journey over the contract's wire cases: the received
## invitation lands, a reconnect snapshot restores it, the revocation
## retires it — the client half of the prompt lifecycle.
func test_prompt_contract_wire_journey() -> void:
	var state: PartyState = PartyState.new()
	var received := _msg(str(_contract_case("received_invite").get("payload", "")))
	state.apply_invitation_json(received)
	assert_true(state.get_invitation_by_id("9") != null, "the received card is stored")

	var snapshot := _msg(str(_contract_case("snapshot_restore").get("payload", "")))
	state.apply_snapshot_json(snapshot)
	assert_true(state.get_invitation_by_id("9") != null,
			"the reconnect snapshot restores the pending card")

	var revoked := _msg(str(_contract_case("revoked_invite").get("payload", "")))
	state.cancel_invitation_json(revoked)
	assert_true(state.get_invitations().is_empty(), "the revocation retires the card")
