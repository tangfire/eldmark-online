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
## A revision gap or a status before the roster: the state cannot apply
## the message safely and needs the authoritative party_snapshot (the
## PartyLink pulls it; the pending flag keeps a burst to ONE request).
signal resync_requested
## The set of pending quest share offers changed.
signal share_offer_changed

## Milliseconds a position takes to slide to the next one (PARTY_STATUS comes at 2 Hz: every 500 ms).
const STATUS_BLEND_MSEC: int = 500
## The partyless snapshot sentinel (partywire.NoPartyID): the explicit
## "you have no party" snapshot.
const PARTYLESS_ID: String = "0"
## Bound of the redelivered-event keys and the retired invitation ids
## (the Go receiver's eventDedupCap).
const DEDUP_CAP: int = 256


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


## A quest share offer from a party mate (Go mode): transient — it is
## NOT part of the reconnect snapshot (a missed one is simply re-offered
## by the sender) and it leaves on the confirmed answer, on the server's
## cancellation (expired / superseded) or on its own wall-clock deadline.
class ShareOffer:
	extends RefCounted

	## The server's offer id — echoed back on accept or decline.
	var offer_id: String = ""
	## The shared quest's id.
	var quest_id: String = ""
	## The quest's display title ("" on older servers: the prompt falls
	## back to the id — a player reads a title, never a raw id).
	var title: String = ""
	## CharRef of the offering member.
	var from_ref: String = ""
	## Display name of the offering member.
	var from_name: String = ""
	## Wall-clock expiry in msec (from ttl_seconds at RECEIPT).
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
## Revision of the current party view (Go JSON layer: -1 = no baseline).
var _revision: int = -1
## The party this receiver is no longer in: its late messages drop
## WITHOUT a resync loop. Hard (never returns) after a disband — the
## server never reuses the id; soft after a leave or a character switch
## — a member roster or snapshot for the same id is a genuine re-join
## (M6-2C-03 §3).
var _dead_party: String = ""
var _dead_hard: bool = false
## Composite keys of applied events (party|revision|kind…): a
## redelivered event never double-notifies. Bounded FIFO.
var _event_keys: Dictionary = {}
var _event_order: Array = []
## Invitation ids that were cancelled or dropped by a snapshot: a
## delayed create can never resurrect them. Bounded FIFO.
var _retired: Dictionary = {}
var _retired_order: Array = []
## A snapshot was requested for a revision gap and has not landed yet.
var _resync_pending: bool = false
## The pending quest share offers, oldest first (Go mode).
var _offers: Array[ShareOffer] = []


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
	_revision = -1
	_dead_party = ""
	_dead_hard = false
	_event_keys.clear()
	_event_order.clear()
	_retired.clear()
	_retired_order.clear()
	_resync_pending = false
	_invitations.clear()
	var had_offers: bool = not _offers.is_empty()
	_offers.clear()
	if had_party:
		roster_changed.emit()
	if had_invitations:
		invitation_changed.emit()
	if had_offers:
		share_offer_changed.emit()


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
#
# M6-2C-03 §3: this layer mirrors the Go reference receiver's ordering
# rules on the REAL Godot path — a late or reordered revision drops, a
# duplicate never re-notifies, a revision GAP is not guessed (the state
# asks for the authoritative snapshot), a status frame must name the
# CONFIRMED party, a cancelled invitation id is retired forever, an
# empty invitation list refreshes the UI, and a dead-party marker
# absorbs the late traffic of a left or disbanded membership (never a
# resync loop). A leave may return through a genuine re-join; a disband
# never does. The disconnect and character-switch cleanup drops only
# what this link fed (clear_go_view / switch_character_view).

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


## Applies a partywire roster with the Go receiver's ordering rules
## (M6-2C-03 §3): a late or reordered revision is dropped, an idempotent
## echo applies, a GAP is not guessed — the state asks for the
## authoritative snapshot ([signal resync_requested]) instead; an empty
## list is the terminal clear at ANY revision; a disbanded id never
## returns, a left one may return through a genuine re-join.
func apply_roster_json(msg: Dictionary) -> void:
	var pid := str(msg.get("party_id", ""))
	var rev := _parse_rev(str(msg.get("revision", "")))
	if pid.is_empty() or rev < 0:
		return # malformed: the Go receiver drops it instead of guessing
	var list: Variant = msg.get("members", [])
	if list == null:
		list = [] # a Go nil slice marshals as null: the clear form
	if not list is Array:
		return
	if pid == _dead_party:
		# a disbanded id is dead forever; a left one returns only with a
		# member roster (the re-join) — an empty list is already clear
		if _dead_hard or list.is_empty():
			return
		_dead_party = ""
		_dead_hard = false
	if party_id.is_empty():
		if list.is_empty():
			return # nothing to clear (a baseline is never empty)
		_adopt_roster(pid, rev, str(msg.get("leader", "")), list, {}, true)
		return
	if pid != party_id:
		# another party's roster while we hold one: an empty list has
		# nothing to clear here, a member list means we missed a
		# transition — pull the snapshot instead of guessing
		if list.is_empty():
			return
		_request_resync()
		return
	if list.is_empty():
		# the leaver's authoritative clear: terminal at ANY revision
		# ("you have no party" is not a versioned update) — the dead
		# marker absorbs this id's late traffic without a resync loop
		_dead_party = pid
		_dead_hard = false
		_clear_party_view()
		return
	if rev < _revision:
		return # late or reordered roster
	if rev > _revision + 1:
		_request_resync() # version jump: do not guess, resync
		return
	# rev == _revision (the idempotent echo of an event's change) or
	# _revision + 1 (the next contiguous revision)
	_adopt_roster(pid, rev, str(msg.get("leader", "")), list,
			_previous_by_ref(), false)


## Applies a partywire party event with the receiver's rules: composite
## key dedup (ONE revision can carry several events — the revision
## alone must never dedup them), the same revision gates as the roster,
## and a dead party's event drops without a resync. The ROSTER that
## follows is still the state authority (the server sends event first,
## roster second, same revision).
func apply_party_event_json(msg: Dictionary) -> void:
	var ptype := str(msg.get("type", ""))
	var pid := str(msg.get("party_id", ""))
	var rev := _parse_rev(str(msg.get("revision", "")))
	if pid.is_empty() or rev < 0:
		return
	if pid == _dead_party:
		return # a late event of a dead membership: never a resync loop
	var full: String = pid + "|" + str(rev) + "|" + _event_key(msg, ptype)
	if _event_keys.has(full):
		return # redelivered: never double-notify
	if party_id.is_empty() or pid != party_id:
		# no roster to compare against (or a foreign party): the
		# snapshot is the authority — ask for it
		_request_resync()
		return
	if rev < _revision:
		return # stale: the roster already moved past it
	if rev > _revision + 1:
		_request_resync() # version jump: do not guess, resync
		return
	_remember_event(full)
	if rev > _revision:
		_revision = rev
	match ptype:
		"party_leader_changed":
			leader_ref = str(msg.get("leader", ""))
			roster_changed.emit()
		"party_disbanded":
			# the id is dead FOREVER (the server never reuses it): every
			# late message for it drops without a resync; the player's
			# pending invitations survive (they address the player, not
			# the party — the Go receiver keeps them too)
			_dead_party = pid
			_dead_hard = true
			_clear_party_view()
		_:
			# member_joined / member_left: the roster right after carries
			# the authoritative list — just wake the UI
			roster_changed.emit()


## Applies the members' compact status: the frame must name the
## CONFIRMED party (a late frame from a party we left never mutates the
## view), the per-party seq drops old or duplicated frames (latest
## wins), and a member the roster does not know can never appear from a
## frame — the seq still advances (newer data for the rest wins).
func apply_status_json(msg: Dictionary, now_msec: int = Time.get_ticks_msec()) -> void:
	var pid := str(msg.get("party_id", ""))
	var seq_text := str(msg.get("seq", ""))
	if pid.is_empty() or not seq_text.is_valid_int():
		return
	var seq := int(seq_text)
	if seq < 0:
		return
	if pid == _dead_party:
		return # a dead membership has no live status (never a resync loop)
	if party_id.is_empty() or pid != party_id:
		# status before the roster / for another party: pull the snapshot
		_request_resync()
		return
	if seq <= _status_seq:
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
## the same id is a no-op, a RETIRED id — cancelled or dropped by a
## snapshot — can never be resurrected by a delayed create; the
## countdown comes from ttl_seconds at RECEIPT time, so a delayed push
## never hands out a fresh60 s).
func apply_invitation_json(msg: Dictionary) -> void:
	var invite_id := str(msg.get("invite_id", ""))
	if invite_id.is_empty():
		return
	if _retired.has(invite_id):
		return # cancelled before: a late create never resurrects it
	for existing: Invitation in _invitations:
		if existing.invite_id == invite_id:
			return # redelivered: nothing changes
	_invitations.append(_invitation_from(msg))
	invitation_changed.emit()


## Cancels a partywire invitation by id (expired / superseded /
## answered). The id is RETIRED: a delayed duplicate of the create
## message can never bring the card back.
func cancel_invitation_json(msg: Dictionary) -> void:
	var invite_id := str(msg.get("invite_id", ""))
	for i: int in _invitations.size():
		if _invitations[i].invite_id == invite_id:
			_invitations.remove_at(i)
			_retire_invite(invite_id)
			invitation_changed.emit()
			return
	# unknown or already retired id: a no-op (never double-notify)


## The status sequence of the current party (Go mode: latest applied
## frame seq; -1 before the first frame). The 2 Hz acceptance evidence
## reads consecutive values with their arrival time (M6-2C-06 §2.4).
func get_status_seq() -> int:
	return _status_seq


## The pending quest share offers, oldest first.
func get_offers() -> Array[ShareOffer]:
	return _offers.duplicate()


## The share offer shown now (the oldest live one), or null.
func get_current_offer() -> ShareOffer:
	return _offers[0] if not _offers.is_empty() else null


## Applies a partywire share offer (keyed by offer_id: a redelivery is a
## no-op — the countdown comes from ttl_seconds at RECEIPT time, so a
## delayed push never hands out a fresh TTL).
func apply_offer_json(msg: Dictionary) -> void:
	var offer_id := str(msg.get("offer_id", ""))
	if offer_id.is_empty():
		return
	for existing: ShareOffer in _offers:
		if existing.offer_id == offer_id:
			return # redelivered: nothing changes
	var offer := ShareOffer.new()
	offer.offer_id = offer_id
	offer.quest_id = str(msg.get("quest_id", ""))
	offer.title = str(msg.get("title", ""))
	offer.from_ref = str(msg.get("from", ""))
	var from_name := str(msg.get("from_name", ""))
	offer.from_name = from_name if not from_name.is_empty() else offer.from_ref
	offer.expire_at_msec = Time.get_ticks_msec() \
			+ int(msg.get("ttl_seconds", 0)) *1000
	_offers.append(offer)
	share_offer_changed.emit()


## Cancels a quest share offer by id (expired / superseded / answered).
func cancel_offer_json(msg: Dictionary) -> void:
	var offer_id := str(msg.get("offer_id", ""))
	for i: int in _offers.size():
		if _offers[i].offer_id == offer_id:
			_offers.remove_at(i)
			share_offer_changed.emit()
			return


## Removes the offers whose wall-clock deadline passed (the server also
## pushes its own cancellation; this is the lost-notice backup).
## Returns how many it removed.
func prune_expired_offers(now_msec: int) -> int:
	var removed: int = 0
	for offer: ShareOffer in _offers.duplicate():
		if offer.expire_at_msec > 0 and offer.expire_at_msec <= now_msec:
			_offers.erase(offer)
			removed += 1
	if removed > 0:
		share_offer_changed.emit()
	return removed


## Applies the authoritative reconnect snapshot: it REPLACES the party
## view (an older revision is dropped, a disbanded id never returns),
## its status wins only when it is not older, and its invitation list
## is the server's view of what we hold — everything it dropped is
## retired (a delayed create cannot resurrect it) and the UI refreshes
## whenever the set changed, an EMPTY list included (M6-2C-03 §3).
func apply_snapshot_json(msg: Dictionary) -> void:
	var pid := str(msg.get("party_id", ""))
	var rev := _parse_rev(str(msg.get("revision", "")))
	if rev < 0:
		return # malformed: do not guess
	var entries: Variant = msg.get("invites", [])
	var invites: Array = entries if entries is Array else []
	if pid == PARTYLESS_ID:
		# the explicit "you have no party" snapshot: drop the live view
		# (a late roster must not survive it), take the server's
		# invitations as the authoritative list, clear every resync
		if not party_id.is_empty():
			_dead_party = party_id # soft: a re-join may still return
			_dead_hard = false
			_clear_party_view()
		else:
			_resync_pending = false
		_replace_invites(invites)
		return
	if pid == _dead_party and _dead_hard:
		return # H4: a disbanded id is never reused — stale forever
	var list: Variant = msg.get("members", [])
	if list == null:
		list = []
	if not list is Array:
		return
	if pid == _dead_party and list.is_empty():
		return # nothing to bring back
	var switching: bool = party_id.is_empty() or pid != party_id
	if not switching and rev < _revision:
		return # a snapshot older than what we hold
	if pid == _dead_party:
		# a genuine re-join after a leave: the snapshot brings the
		# membership back (the marker only ever blocks stale traffic)
		_dead_party = ""
		_dead_hard = false
	if list.is_empty():
		# defensive: a member-less snapshot for a real id reads as the
		# terminal clear — and self-heals (the id is NOT marked dead)
		_clear_party_view()
		_replace_invites(invites)
		return
	_resync_pending = false
	_adopt_roster(pid, rev, str(msg.get("leader", "")), list,
			_previous_by_ref() if not switching else {}, switching)
	var status: Variant = msg.get("status", [])
	if status is Array and not status.is_empty():
		# apply_status_json enforces the same seq gate: a snapshot whose
		# status is older than what we hold keeps our fresher frame
		apply_status_json({"type": "party_status", "party_id": pid,
				"seq": str(msg.get("status_seq", "")), "members": status})
	_replace_invites(invites)


# --- receiver helpers (M6-2C-03 §3) ---------------------------------------

## The wire carries revisions as strings; -1 marks a malformed one (the
## Go receiver drops those instead of guessing a number).
func _parse_rev(text: String) -> int:
	if text.is_empty() or not text.is_valid_int():
		return -1
	var value := int(text)
	return value if value >= 0 else -1


## Asks for the authoritative snapshot after a revision gap or a status
## before the roster — ONE request per burst (a status stream arriving
## before the answer never stacks requests).
func _request_resync() -> void:
	if _resync_pending:
		return
	_resync_pending = true
	resync_requested.emit()


## The snapshot request failed or answered without a message: the next
## gap may ask again (the reconnect bind pulls one regardless).
func drop_resync() -> void:
	_resync_pending = false


## The composite key of one event (party|revision|kind…): ONE revision
## can carry several different events (a join emits cancellations plus
## member_joined), so the revision alone must never dedup them.
func _event_key(msg: Dictionary, ptype: String) -> String:
	match ptype:
		"party_member_joined":
			return "joined:%s:%s" % [str(msg.get("subject", "")),
					str(msg.get("subject_name", ""))]
		"party_member_left":
			return "left:%s:%s" % [str(msg.get("subject", "")),
					str(msg.get("reason", ""))]
		"party_leader_changed":
			return "leader:%s" % str(msg.get("leader", ""))
		"party_disbanded":
			return "disbanded"
	return ptype


## Remembers one applied event key (bounded FIFO — a redelivered event
## must never double-notify and the set must never grow unbounded).
func _remember_event(full: String) -> void:
	if _event_keys.has(full):
		return
	_event_keys[full] = true
	_event_order.append(full)
	while _event_order.size() > DEDUP_CAP:
		_event_keys.erase(_event_order.pop_front())


## Marks an invitation id as dead forever (bounded FIFO): a delayed
## duplicate of the create message can never resurrect the card.
func _retire_invite(invite_id: String) -> void:
	if _retired.has(invite_id):
		return
	_retired[invite_id] = true
	_retired_order.append(invite_id)
	while _retired_order.size() > DEDUP_CAP:
		_retired.erase(_retired_order.pop_front())


## The previous members keyed by CharRef (the status smoothing and the
## roster identity survive a same-party update; a PARTY SWITCH passes
## an empty dictionary — the old members are not theirs).
func _previous_by_ref() -> Dictionary:
	var previous: Dictionary = {}
	for member: Member in _members:
		if not member.char_ref.is_empty():
			previous[member.char_ref] = member
	return previous


## Replaces the party view: members carried over from [param previous],
## the id/leader/revision adopted, and the status stream reset ONLY on
## a party switch — a same-party roster must NOT drop the seq (a late
## frame of the old stream can then never win over a fresh one).
func _adopt_roster(pid: String, rev: int, leader: String, list: Array,
		previous: Dictionary, switching: bool) -> void:
	if switching:
		_status_seq = -1 # a new party's status stream starts fresh
	_members = _build_members(list, previous)
	party_id = pid
	leader_ref = leader
	_revision = rev
	_leader_id = 0 # net ids are display-only in Go mode
	roster_changed.emit()


## Builds the member list, carrying over [param previous] members by
## CharRef (their status smoothing survives).
func _build_members(list: Array, previous: Dictionary) -> Array[Member]:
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
	return fresh


## Drops the party view only: members, leader, id, revision, status
## stream, event keys and the pending resync. Pending INVITATIONS
## survive — they address the player, not the party.
func _clear_party_view() -> void:
	var had_party: bool = not _members.is_empty() or not party_id.is_empty()
	_members.clear()
	_leader_id = 0
	leader_ref = ""
	party_id = ""
	_revision = -1
	_status_seq = -1
	_event_keys.clear()
	_event_order.clear()
	_resync_pending = false
	if had_party:
		roster_changed.emit()


## The bound character changed (M6-2C-03 §3): the current view belongs
## to the OLD character — its party becomes a soft-dead id (late pushes
## for it drop without a resync; a genuine re-join may still return) and
## the Go view (members, cards, status stream) is dropped.
func switch_character_view() -> void:
	if not party_id.is_empty():
		_dead_party = party_id
		_dead_hard = false
	clear_go_view()


## Drops the Go view when its socket dies (the reconnect cleanup): the
## members, invitations and status stream go; the dead-party marker and
## the retired invitation ids SURVIVE — a late push from the old
## connection must be dropped, never answered with a resync, and a
## retired card must never resurrect.
func clear_go_view() -> void:
	var had_invitations: bool = not _invitations.is_empty()
	var had_offers: bool = not _offers.is_empty()
	_clear_party_view()
	_invitations.clear()
	_offers.clear()
	if had_invitations:
		invitation_changed.emit()
	if had_offers:
		share_offer_changed.emit()


## Builds one invitation from a wire message: the countdown starts at
## RECEIPT (the wire carries the REMAINING ttl, so a delayed push never
## hands out a fresh60 s).
func _invitation_from(msg: Dictionary) -> Invitation:
	var invitation := Invitation.new()
	invitation.invite_id = str(msg.get("invite_id", ""))
	invitation.from_ref = str(msg.get("from", ""))
	var from_name := str(msg.get("from_name", ""))
	invitation.inviter = from_name if not from_name.is_empty() \
			else invitation.from_ref
	invitation.expire_at_msec = Time.get_ticks_msec() \
			+ int(msg.get("ttl_seconds", 0)) *1000
	return invitation


## The snapshot's invitation list is the SERVER's view of what this
## receiver holds: an authoritative replace. Everything live locally
## but absent from it is retired (a delayed create cannot resurrect it)
## and the UI refreshes whenever the set changed — an EMPTY list
## included (M6-2C-03 §3).
func _replace_invites(entries: Array) -> void:
	var before: Dictionary = {}
	for invitation: Invitation in _invitations:
		before[invitation.invite_id] = true
	var keep: Dictionary = {}
	var fresh: Array[Invitation] = []
	for entry: Dictionary in entries:
		var id := str(entry.get("invite_id", ""))
		if id.is_empty() or _retired.has(id) or keep.has(id):
			continue
		keep[id] = true
		fresh.append(_invitation_from(entry))
	var changed := false
	for id: Variant in before:
		if not keep.has(id):
			_retire_invite(str(id))
			changed = true
	if not changed:
		for id: Variant in keep:
			if not before.has(id):
				changed = true
				break
	_invitations = fresh
	if changed:
		invitation_changed.emit()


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
