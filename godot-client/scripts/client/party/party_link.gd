class_name PartyLink
extends RefCounted
## The Go-mode party link (M6-2C-NIGHT-02 O): the JSON-era counterpart of the
## original binary PARTY_* path. It reuses the SAME WebSocket as [ChatLink]
## (never a second socket that could fight for the login), sends the six
## party RPCs plus the quest-share pair, and dispatches the incoming
## partywire messages into [PartyState]'s JSON reducers.
## [br][br]
## [b]Compatibility.[/b] The original non-Go path (NetClient's binary
## PARTY_INVITE/ROSTER/STATUS, [PartyState.apply_roster] and friends) is
## untouched: [member active] decides which path the chat box and the
## prompt use. Everything here is static-checked only tonight — the engine
## runs are pending (see PARTY_MIGRATION §17).
## [br][br]
## [b]Identity.[/b] CharRef is the cross-zone stable key; net_id is display
## only and never appears in these messages. [member PartyState.Invitation.invite_id]
## round-trips on every accept/decline (a delayed click can never consume a
## replacement invitation — the server enforces it too).

## The socket became unusable / a command failed (the UI may retry with a
## fresh request id or fall back to the binary path).
signal command_failed(rpc: String, code: int, message: String)
## A command the server answered (for tests and the system channel).
signal command_ok(rpc: String, payload: Dictionary)
## An incoming share offer (quest_share_offer): the UI shows the prompt.
signal share_offer_received(offer: Dictionary)
## An incoming share cancellation (expired / superseded).
signal share_offer_cancelled(offer_id: String)

## True once the link is armed on a live socket (the chat box routes
## party commands here instead of the binary path).
var active: bool = false

var _socket: NakamaSocket = null
var _generation: int = 0
var _party_state: PartyState = null
var _actor_ref: String = ""
## The invitation id of the in-flight party_respond (M6-2C-03 §2.1):
## the card is retired only when the SERVER confirms this answer, and
## only if it is still the current invitation — a late answer can never
## delete a newer card.
var _pending_respond: String = ""


## Arms the link on the chat socket (the SAME socket instance [ChatLink]
## opened — one socket, one login, never a second contender).
## [param actor_ref] is the bound character (as chat_bind confirmed it).
func bind(socket: NakamaSocket, generation: int, actor_ref: String,
		party_state: PartyState) -> void:
	_socket = socket
	_generation = generation
	_actor_ref = actor_ref
	_party_state = party_state
	active = socket != null


## Drops the binding (socket lost or a new session took over): pending
## commands die with their generation, exactly like ChatLink's.
func reset() -> void:
	_socket = null
	_generation = 0
	_actor_ref = ""
	_pending_respond = ""
	active = false


# --- commands (C→S) -----------------------------------------------------------------

## Invites [param target_ref] (a CharRef from the friends list) or the
## uniquely-resolved [param target_name] (from /invitar). One of the two
## must be set; request ids make retries idempotent.
func send_invitation(target_ref: String, target_name: String, request_id: String) -> bool:
	var payload := {"request_id": request_id}
	if not target_ref.is_empty():
		payload["target_ref"] = target_ref
	if not target_name.is_empty():
		payload["target_name"] = target_name
	return _rpc("party_invite", payload)


## Accepts or declines the invitation [param invite_id] — the id the
## prompt displayed, never "whatever the sender last sent" — echoing the
## inviter [param target_ref] from the card (omitted when unknown: the
## server then derives it from the invitation itself, while an EXPLICIT
## contradiction is refused — M6-2C-03 §2.1). Returns true when the
## request went out; the card is retired only on the server's confirmed
## answer ([method response_payload] pins the exact body).
func send_response(invite_id: String, accept: bool, request_id: String,
		target_ref: String = "") -> bool:
	_pending_respond = invite_id
	if not _rpc("party_respond",
			response_payload(_actor_ref, invite_id, target_ref, accept, request_id)):
		_pending_respond = ""
		return false
	return true


## The exact party_respond request body — the shared contract
## testdata/party_prompt_contract_v1.json drives both this builder's
## consumers (the Godot contract test) and the real server handler (the
## Go contract test), so the two sides can never drift apart.
static func response_payload(actor_ref: String, invite_id: String,
		target_ref: String, accept: bool, request_id: String) -> Dictionary:
	var payload := {
		"actor_ref": actor_ref,
		"invite_id": invite_id,
		"accept": accept,
		"request_id": request_id,
	}
	if not target_ref.is_empty():
		payload["target_ref"] = target_ref
	return payload


## Leaves the party, bound to the party id the client is showing (a late
## click from a dead membership is refused server-side).
func send_leave(party_id: String, request_id: String) -> bool:
	return _rpc("party_leave", {
		"party_id": party_id,
		"request_id": request_id,
	})


## The captain kicks [param target_ref] (a CharRef).
func send_kick(target_ref: String, party_id: String, request_id: String) -> bool:
	return _rpc("party_kick", {
		"target_ref": target_ref,
		"party_id": party_id,
		"request_id": request_id,
	})


## The captain transfers the lead to [param target_ref].
func send_transfer(target_ref: String, party_id: String, request_id: String) -> bool:
	return _rpc("party_transfer", {
		"target_ref": target_ref,
		"party_id": party_id,
		"request_id": request_id,
	})


## Pulls the authoritative snapshot (reconnect restore / after a resync
## flag): the answer arrives through [method dispatch] as a
## [code]party_snapshot[/code] message.
func request_snapshot() -> bool:
	return _rpc("party_snapshot", {})


## Offers the active quest [param quest_id] to the eligible members.
func send_share_offer(quest_id: String) -> bool:
	return _rpc("quest_share_offer", {
		"quest_id": quest_id,
	})


## Accepts or declines the share offer [param offer_id].
func send_share_response(offer_id: String, accept: bool) -> bool:
	return _rpc("quest_share_respond", {
		"offer_id": offer_id,
		"accept": accept,
	})



# --- dispatch (S→C) ----------------------------------------------------------------

## Handles one incoming stream payload. Returns true when the message was
## a party/share message this link owns (the chat log must not see it).
func dispatch(data: Dictionary) -> bool:
	var ptype := str(data.get("type", ""))
	if ptype.is_empty():
		return false
	if _party_state == null:
		return ptype.begins_with("party_") or ptype.begins_with("quest_share_")
	match ptype:
		"party_roster":
			_party_state.apply_roster_json(data)
		"party_member_joined", "party_member_left", "party_leader_changed", \
		"party_disbanded":
			_party_state.apply_party_event_json(data)
		"party_status":
			_party_state.apply_status_json(data)
		"party_invitation":
			_party_state.apply_invitation_json(data)
		"party_invitation_cancelled":
			_party_state.cancel_invitation_json(data)
		"party_snapshot":
			_party_state.apply_snapshot_json(data)
		"quest_share_offer":
			share_offer_received.emit(data)
		"quest_share_offer_cancelled":
			share_offer_cancelled.emit(str(data.get("offer_id", "")))
		_:
			return false
	return true


# --- internals ---------------------------------------------------------------------

func _rpc(rpc: String, payload: Dictionary) -> bool:
	if _socket == null or _actor_ref.is_empty():
		command_failed.emit(rpc, -1, "not connected")
		return false
	# every gameplay command carries the bound actor and a request id
	payload["actor_ref"] = _actor_ref
	var generation := _generation
	var body := JSON.stringify(payload)
	_rpc_async(rpc, body, generation)
	return true


func _rpc_async(rpc: String, body: String, my_generation: int) -> void:
	if _socket == null or my_generation != _generation:
		return
	var res: Variant = await _socket.rpc_async(rpc, body)
	if my_generation != _generation:
		return # a newer session took over: the late answer is dropped
	if res == null:
		_failed(rpc, -1, "no answer")
		return
	# The socket addon answers with an ApiRpc object: failures carry the
	# server's runtime.Error code in status_code (there is NO "code"
	# property — reading one always yielded -1), successes carry the
	# RPC's JSON as a payload STRING (never a Dictionary).
	if res is NakamaAsyncResult and res.is_exception():
		var exc = res.get_exception()
		var code := -1
		if "status_code" in exc:
			code = int(exc.status_code)
		_failed(rpc, code, str(exc.message))
		return
	var parsed: Variant = null
	if "payload" in res:
		parsed = JSON.parse_string(str(res.payload))
	if typeof(parsed) != TYPE_DICTIONARY:
		_failed(rpc, -1, "unreadable answer")
		return
	var answered: Dictionary = parsed
	# party_snapshot answers with the WIRE MESSAGE itself (§16): reduce
	# it into the state instead of treating it as a bare ack.
	var atype := str(answered.get("type", ""))
	if atype.begins_with("party_") or atype.begins_with("quest_share_"):
		dispatch(answered)
		command_ok.emit(rpc, answered)
		return
	if answered.get("ok", false):
		# A CONFIRMED respond retires the card it was sent for — by id,
		# so a late answer can never delete a newer invitation; a
		# temporary failure keeps the card (retryable), an unknown-state
		# failure recovers through the authoritative snapshot (§2.1).
		if rpc == "party_respond" and not _pending_respond.is_empty():
			if _party_state != null:
				_party_state.cancel_invitation_json(
					{"invite_id": _pending_respond, "reason": "answered"})
			_pending_respond = ""
		command_ok.emit(rpc, answered)
		return
	_failed(rpc, int(answered.get("code", -1)),
		str(answered.get("error", "")))


## One failure path: a party_respond whose outcome is unknown (no answer,
## unreadable payload) must not leave the prompt guessing — drop the
## pending id and pull the authoritative snapshot; a server refusal
## keeps the card so the player can simply try again.
func _failed(rpc: String, code: int, message: String) -> void:
	if rpc == "party_respond":
		_pending_respond = ""
		if code == -1:
			request_snapshot()
	command_failed.emit(rpc, code, message)
