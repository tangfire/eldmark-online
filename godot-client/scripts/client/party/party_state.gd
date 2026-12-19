class_name PartyState
extends RefCounted
## What the client knows about its party (SOC-06 and SOC-08, docs/social.md, sections 3 and 12.4): who the
## members are and who leads (PARTY_ROSTER), how they are doing (PARTY_STATUS, at 2 Hz and even if they are far away) and the
## invitations in front of it (PARTY_INVITATION). It is data only: it is fed by [NetClient] with the
## server's messages and drawn by [PartyFrames], [PartyInvitePrompt] and [Nameplates].
## [br][br]
## [b]Order and status.[/b] Members go in the order of the server's list (by seniority). A new
## member has no status until the next PARTY_STATUS (half a second at most): [member Member.has_status]
## says so and the frames show them dimmed and without data. A PARTY_STATUS from someone not in the list (a
## late message) is ignored.
## [br][br]
## [b]Invitations.[/b] There is one per inviter (a new one from the same player replaces the previous one); they are
## removed when the server says they have expired or been canceled and also on their own when the expiry
## tick passes ([method prune_expired]), in case the notice is lost or the UI is ahead. The one
## shown is the oldest that is still valid.

## The member list or who leads changed (also on joining or leaving a party).
signal roster_changed
## A PARTY_STATUS arrived: the health, stamina or position of some member changed.
signal status_changed
## The set of pending invitations changed.
signal invitation_changed

## Milliseconds a position takes to slide to the next one (PARTY_STATUS comes at 2 Hz: every 500 ms).
const STATUS_BLEND_MSEC: int = 500


## A party member.
class Member:
	extends RefCounted

	var net_id: int = 0
	## Cross-zone stable identity (Go mode / partywire). Empty on the
	## original binary path, where net_id is the display key.
	var char_ref: String = ""
	var display_name: String = ""
	## Quantized health from the record (0 dead, 1 to 255 alive).
	var health_q: int = 255
	var stamina_q: int = PartyRules.STAMINA_Q_MAX
	## Bits of [constant NetMessages.STATUS_IN_COMBAT] and company.
	var status: int = 0
	var position: Vector3 = Vector3.ZERO
	## false until the first PARTY_STATUS with this member arrives.
	var has_status: bool = false
	## Zone instance the last status came from (a cross-zone party
	## mixes instances; the UI must not assume one).
	var zone: String = ""
	## false when the server marked the frame stale (offline or zone
	## switching): the position must not be drawn as live.
	var stale: bool = false
	## Server session state of the member (the roster's online flag).
	var online: bool = true
	## false when the server sent stamina as null (explicit unknown):
	## the bar shows "no data" instead of a fabricated full bar.
	var stamina_known: bool = true
	# Smoothing of the 2 Hz positions (SOC-09): the position shown a moment ago, the last one that arrived and when.
	var _from: Vector3 = Vector3.ZERO
	var _stamp_msec: int = 0

	## Where the member is drawn on the compass, the minimap and the map [param now_msec]: the position of the
	## previous PARTY_STATUS slides to the latest one over [constant PartyState.STATUS_BLEND_MSEC] ms, so a mate seen only through
	## the 2 Hz status (outside the interest radius) glides instead of jumping.
	func get_smoothed_position(now_msec: int = Time.get_ticks_msec()) -> Vector3:
		if not has_status:
			return position
		var blend: float = clampf(float(now_msec - _stamp_msec) / float(PartyState.STATUS_BLEND_MSEC), 0.0, 1.0)
		return _from.lerp(position, blend)

	func is_dead() -> bool:
		return has_status and (status & NetMessages.STATUS_DEAD) != 0

	func is_in_combat() -> bool:
		return has_status and (status & NetMessages.STATUS_IN_COMBAT) != 0

	func get_health_fraction() -> float:
		return PartyRules.health_fraction(health_q)

	func get_stamina_fraction() -> float:
		return PartyRules.stamina_fraction(stamina_q)


## An invitation to another player's party.
class Invitation:
	extends RefCounted

	## Canonical name of the inviter.
	var inviter: String = ""
	## Server tick at which it expires (binary path).
	var expire_tick: int = 0
	## The server's invitation id — echoed back verbatim on accept or
	## decline (Go mode; the server refuses a stale id, so a delayed
	## click can never consume a replacement invitation).
	var invite_id: String = ""
	## CharRef of the inviter (Go mode).
	var from_ref: String = ""
	## Wall-clock expiry in msec (Go mode, from ttl_seconds);0 = unset.
	var expire_at_msec: int = 0


var _members: Array[Member] = []
var _leader_id: int = 0
var _invitations: Array[Invitation] = []
## The leader's CharRef (Go mode; "" when there is none).
var leader_ref: String = ""
## The server's party id (Go mode): echoed on leave/kick/transfer so a
## late click from a dead membership is refused server-side.
var party_id: String = ""
## The status sequence of the current party (Go mode: latest wins, an
## older frame is dropped — the same rule as the Go receiver).
var _status_seq: int = -1


# --- Queries ----------------------------------------------------------------------------------

## true if the player is in a party.
func is_in_party() -> bool:
	return not _members.is_empty()


## The members, in the order of the server's list (the leader need not be the first).
func get_members() -> Array[Member]:
	return _members.duplicate()


func get_member_count() -> int:
	return _members.size()


## The member with that network id, or null.
func get_member(net_id: int) -> Member:
	for member: Member in _members:
		if member.net_id == net_id:
			return member
	return null


func has_member(net_id: int) -> bool:
	return get_member(net_id) != null


## Network id of the leader (0 if there is no party).
func get_leader_id() -> int:
	return _leader_id


func is_leader(net_id: int) -> bool:
	return net_id != 0 and net_id == _leader_id


## The pending invitations, from oldest to newest.
func get_invitations() -> Array[Invitation]:
	return _invitations.duplicate()


## The invitation shown now (the oldest valid one), or null.
func get_current_invitation() -> Invitation:
	return _invitations[0] if not _invitations.is_empty() else null


# --- Server messages --------------------------------------------------------------------------

## Applies a member list: replaces the previous one while keeping the status of whoever remains. An empty list
## means "you are no longer in a party".
func apply_roster(roster: NetMessages.PartyRoster) -> void:
	var previous: Dictionary[int, Member] = {}
	for member: Member in _members:
		previous[member.net_id] = member
	var fresh: Array[Member] = []
	for entry: NetMessages.PartyRoster.Member in roster.members:
		var member: Member = previous.get(entry.net_id)
		if member == null:
			member = Member.new()
			member.net_id = entry.net_id
		member.display_name = entry.display_name
		fresh.append(member)
	_members = fresh
	_leader_id = roster.get_leader_id()
	roster_changed.emit()


## Applies the members' compact status.
func apply_status(status: NetMessages.PartyStatus, now_msec: int = Time.get_ticks_msec()) -> void:
	var changed: bool = false
	for entry: NetMessages.PartyStatus.MemberStatus in status.members:
		var member: Member = get_member(entry.net_id)
		if member == null:
			continue
		member._from = member.get_smoothed_position(now_msec) if member.has_status else entry.position
		member._stamp_msec = now_msec
		member.health_q = entry.health_q
		member.stamina_q = entry.stamina_q
		member.status = entry.status
		member.position = entry.position
		member.has_status = true
		changed = true
	if changed:
		status_changed.emit()


## Applies a new invitation, or one that has expired or been canceled.
func apply_invitation(message: NetMessages.PartyInvitation) -> void:
	var key: String = NameRules.normalize_key(message.inviter)
	var index: int = _index_of(key)
	if message.state == NetMessages.PartyInvitation.State.OFFERED:
		var invitation := Invitation.new()
		invitation.inviter = message.inviter
		invitation.expire_tick = message.tick
		if index >= 0:
			_invitations.remove_at(index)
		_invitations.append(invitation)
		invitation_changed.emit()
	elif index >= 0:
		_invitations.remove_at(index)
		invitation_changed.emit()


## Removes the invitation from [param inviter] (the player has already responded). Returns true if it was there.
func remove_invitation(inviter: String) -> bool:
	var index: int = _index_of(NameRules.normalize_key(inviter))
	if index < 0:
		return false
	_invitations.remove_at(index)
	invitation_changed.emit()
	return true


## Removes the invitations whose expiry tick has passed ([param server_tick] is the estimated server
## tick). Go-mode invitations carry no tick (they countdown on the wall
## clock — [method prune_expired_wall] owns those), so a zero tick must
## never match: it used to prune every Go invitation on the next frame.
## Returns how many it removed.
func prune_expired(server_tick: int) -> int:
	var removed: int = 0
	for invitation: Invitation in _invitations.duplicate():
		if invitation.expire_tick > 0 and invitation.expire_tick <= server_tick:
			_invitations.erase(invitation)
			removed += 1
	if removed > 0:
		invitation_changed.emit()
	return removed


## Forgets everything (new or ended session).
func clear() -> void:
	var had_party: bool = not _members.is_empty()
	var had_invitations: bool = not _invitations.is_empty()
	_members.clear()
	_leader_id = 0
	leader_ref = ""
	party_id = ""
	_status_seq = -1
	_invitations.clear()
	if had_party:
		roster_changed.emit()
	if had_invitations:
		invitation_changed.emit()


func _index_of(key: String) -> int:
	for i: int in _invitations.size():
		if NameRules.normalize_key(_invitations[i].inviter) == key:
			return i
	return -1


# --- Go-mode JSON layer (partywire, M6-2C-NIGHT-02 O) -------------------------------
# The CharRef-keyed path for the Go servers: the messages carry no net_id
# (the cross-zone identity is char_ref), invitations round-trip their
# invite_id, and unknown attributes are explicit (stamina null, stale
# flags). The binary methods above stay untouched for the original
# non-Go mode — both paths feed the SAME members and signals.

## The member with that CharRef, or null.
func get_member_by_ref(ref: String) -> Member:
	for member: Member in _members:
		if not member.char_ref.is_empty() and member.char_ref == ref:
			return member
	return null


## true when [param ref] leads (Go mode).
func is_leader_ref(ref: String) -> bool:
	return not ref.is_empty() and ref == leader_ref


## The invitation with that server id, or null.
func get_invitation_by_id(invite_id: String) -> Invitation:
	for invitation: Invitation in _invitations:
		if not invitation.invite_id.is_empty() and invitation.invite_id == invite_id:
			return invitation
	return null


## Applies a partywire roster: members keyed by CharRef, the authoritative
## empty list means "you are no longer in a party". The status of whoever
## stays is preserved (same contract as the binary path).
func apply_roster_json(msg: Dictionary) -> void:
	var previous: Dictionary = {}
	for member: Member in _members:
		if not member.char_ref.is_empty():
			previous[member.char_ref] = member
	# "members" may arrive as null (a Go nil slice marshals as null): an
	# empty list is the authoritative clear either way (T).
	var list: Variant = msg.get("members", [])
	if list == null:
		list = []
	var fresh: Array[Member] = []
	for entry: Dictionary in list:
		var ref := str(entry.get("ref", ""))
		if ref.is_empty():
			continue
		var member: Member = previous.get(ref)
		if member == null:
			member = Member.new()
			member.char_ref = ref
		member.display_name = str(entry.get("name", ref))
		member.online = bool(entry.get("online", true))
		fresh.append(member)
	_members = fresh
	leader_ref = str(msg.get("leader", ""))
	# an empty roster is terminal: you have no party, so the id must not
	# survive (a stale id would make the HUD offer /salir from a dead
	# membership, and a partless snapshot carries the sentinel "0")
	party_id = str(msg.get("party_id", "")) if not fresh.is_empty() else ""
	_leader_id = 0 # net ids are display-only in Go mode
	_status_seq = -1 # a new roster invalidates the old status stream
	roster_changed.emit()


## Applies a partywire party event. The ROSTER message that follows is the
## state authority (the server sends both): joined/left only nudge the
## UI, leader/disbanded apply directly.
func apply_party_event_json(msg: Dictionary) -> void:
	match str(msg.get("type", "")):
		"party_leader_changed":
			leader_ref = str(msg.get("leader", ""))
			roster_changed.emit()
		"party_disbanded":
			clear()
		_:
			# member_joined / member_left: the roster right after carries
			# the authoritative list — just wake the UI.
			roster_changed.emit()


## Applies a partywire status frame: per-party seq (older or duplicated
## frames are dropped), members keyed by CharRef, explicit unknown
## stamina, zone and stale flags.
func apply_status_json(msg: Dictionary) -> void:
	var seq := int(str(msg.get("seq", "-1")))
	if seq < 0:
		return
	if _status_seq >= 0 and seq <= _status_seq:
		return # old or duplicated frame (latest wins)
	_status_seq = seq
	var changed: bool = false
	for entry: Dictionary in msg.get("members", []):
		var ref := str(entry.get("ref", ""))
		if ref.is_empty():
			continue
		var member: Member = get_member_by_ref(ref)
		if member == null:
			continue # not in the roster: a late frame never adds members
		var now_msec := Time.get_ticks_msec()
		var pos := Vector3(float(entry.get("x", 0.0)), float(entry.get("y", 0.0)),
				float(entry.get("z", 0.0)))
		member._from = member.get_smoothed_position(now_msec) if member.has_status else pos
		member._stamp_msec = now_msec
		member.health_q = int(entry.get("health_q", 255))
		var stamina: Variant = entry.get("stamina", null)
		if stamina == null:
			member.stamina_known = false
			member.stamina_q = 0
		else:
			member.stamina_known = true
			member.stamina_q = int(stamina)
		member.status = int(entry.get("status", 0))
		member.position = pos
		member.zone = str(entry.get("zone", ""))
		member.online = bool(entry.get("online", true))
		member.stale = bool(entry.get("stale", false))
		member.has_status = true
		changed = true
	if changed:
		status_changed.emit()


## Applies a partywire invitation (keyed by invite_id: a redelivery of
## the same id is a no-op; the countdown comes from ttl_seconds at RECEIPT
## time, so a delayed push never hands out a fresh60 s).
func apply_invitation_json(msg: Dictionary) -> void:
	var invite_id := str(msg.get("invite_id", ""))
	if invite_id.is_empty():
		return
	for existing: Invitation in _invitations:
		if existing.invite_id == invite_id:
			return # redelivered: nothing changes
	var invitation := Invitation.new()
	invitation.invite_id = invite_id
	invitation.from_ref = str(msg.get("from", ""))
	var from_name := str(msg.get("from_name", ""))
	invitation.inviter = from_name if not from_name.is_empty() else invitation.from_ref
	invitation.expire_at_msec = Time.get_ticks_msec() \
			+ int(msg.get("ttl_seconds", 0)) *1000
	_invitations.append(invitation)
	invitation_changed.emit()


## Cancels a partywire invitation by id (expired / superseded / answered).
func cancel_invitation_json(msg: Dictionary) -> void:
	var invite_id := str(msg.get("invite_id", ""))
	for i: int in _invitations.size():
		if _invitations[i].invite_id == invite_id:
			_invitations.remove_at(i)
			invitation_changed.emit()
			return


## Applies the authoritative reconnect snapshot: roster, invitations (the
## server's list replaces ours) and the freshest status.
func apply_snapshot_json(msg: Dictionary) -> void:
	apply_roster_json(msg)
	_invitations.clear()
	for entry: Dictionary in msg.get("invites", []):
		apply_invitation_json(entry)
	var status: Variant = msg.get("status", [])
	if status is Array and not status.is_empty():
		apply_status_json({"type": "party_status",
				"seq": str(msg.get("status_seq", "-1")), "members": status})


## Removes the JSON-layer invitations whose wall-clock expiry passed (the
## notice may be lost; the prompt must not outlive the server's
## invitation). Returns how many it removed.
func prune_expired_wall(now_msec: int) -> int:
	var removed: int = 0
	for invitation: Invitation in _invitations.duplicate():
		if invitation.expire_at_msec > 0 and invitation.expire_at_msec <= now_msec:
			_invitations.erase(invitation)
			removed += 1
	if removed > 0:
		invitation_changed.emit()
	return removed
