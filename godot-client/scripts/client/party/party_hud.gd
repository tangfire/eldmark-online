class_name PartyHud
extends VBoxContainer
## Party UI of the HUD (SOC-08, docs/social.md, section 12.5): on the left of the screen, the
## invitation prompt ([PartyInvitePrompt]) and below it the member frames ([PartyFrames]). It is mounted by the [HUD] online
## and fed by the [NetClient]'s [PartyState].
## [br][br]
## It also translates the chat box's party commands ([code]/invitar[/code], [code]/salir[/code],
## [code]/expulsar[/code], [code]/lider[/code]; invite, leave, kick, leader) into requests to the server ([method handle_command]); the server
## decides and answers through the system channel.
## [br][br]
## Client only.

## Column measurements (px of the base window).
const MARGIN_LEFT: float = 16.0
const MARGIN_TOP: float = 110.0
const WIDTH: float = PartyFrame.SIZE.x
## Shown when a kick/transfer names a display name several members
## answer to: a destructive action must have an explicit target.
const TEXT_AMBIGUOUS: String = "Varios miembros se llaman «%s»: el nombre debe ser único."

var _client: NetClient = null
var _prompt: PartyInvitePrompt = null
var _share_prompt: QuestSharePrompt = null
var _frames: PartyFrames = null
var _req_seq: int = 0


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	add_theme_constant_override(&"separation", 8)
	anchor_left = 0.0
	anchor_right = 0.0
	anchor_top = 0.0
	anchor_bottom = 0.0
	offset_left = MARGIN_LEFT
	offset_top = MARGIN_TOP
	offset_right = MARGIN_LEFT + WIDTH
	offset_bottom = MARGIN_TOP
	_prompt = PartyInvitePrompt.new()
	_prompt.name = "Invitacion"
	add_child(_prompt)
	_share_prompt = QuestSharePrompt.new()
	_share_prompt.name = "CompartirMision"
	add_child(_share_prompt)
	_frames = PartyFrames.new()
	_frames.name = "Marcos"
	add_child(_frames)


## Connects the UI to the network client [param client] (its [PartyState], its position and the requests). With
## [param camera_rig], the invitation prompt's keys do not respond while another piece of the UI other than
## [param allowed_holder] holds the cursor ([method PartyInvitePrompt.bind]).
func bind(client: NetClient, camera_rig: CameraRig = null, allowed_holder: Object = null) -> void:
	_client = client
	var party: PartyState = client.get_party() if is_instance_valid(client) else null
	_prompt.bind(party, client, camera_rig, allowed_holder)
	_share_prompt.bind(party, client, camera_rig, allowed_holder)
	_frames.bind(party, client)


func get_prompt() -> PartyInvitePrompt:
	return _prompt


## The quest share prompt (accept / decline a mate's offer).
func get_share_prompt() -> QuestSharePrompt:
	return _share_prompt


func get_frames() -> PartyFrames:
	return _frames


## Handles a party command from the chat box ([constant ChatCommandParser.Kind.INVITE], [code]LEAVE[/code],
## [code]KICK[/code] or [code]LEADER[/code]). Returns false if it is not one of them or could not be sent.
func handle_command(command: ChatCommandParser.Command) -> bool:
	if not is_instance_valid(_client):
		return false
	# Go mode: the JSON link owns the commands whenever this session HAS
	# one; the original binary path stays for the non-Go servers (a
	# session without a link — compatibility). An unarmed link (chat_bind
	# not confirmed yet) refuses cleanly instead of misrouting the
	# command down the binary path (M6-2C-03 §3).
	var link: PartyLink = _client.get_party_link()
	if link != null:
		var req := "hud-%d-%d" % [Time.get_ticks_msec(), _req_seq]
		_req_seq += 1
		match command.kind:
			ChatCommandParser.Kind.INVITE:
				# the chat box gives a NAME: the server resolves it
				# uniquely (the same rule as the whisper target)
				return link.send_invitation("", command.target, req)
			ChatCommandParser.Kind.LEAVE:
				var party: PartyState = _client.get_party()
				if party == null or party.party_id.is_empty():
					return false
				return link.send_leave(party.party_id, req)
			ChatCommandParser.Kind.KICK, ChatCommandParser.Kind.LEADER:
				# Go mode resolves the NAME to a CharRef here, so the
				# ambiguity decision is the CLIENT's: several members
				# answering to it is refused with a notice — a
				# destructive action never guesses (M6-2C-03 §3)
				var matches: Array[String] = _member_refs_by_name(command.target)
				if matches.size() > 1:
					if is_instance_valid(_client):
						_client.chat_send_rejected.emit(TEXT_AMBIGUOUS % command.target)
					return false
				var ref: String = matches[0] if matches.size() == 1 else ""
				if ref.is_empty():
					return false
				var party2: PartyState = _client.get_party()
				if party2 == null or party2.party_id.is_empty():
					return false
				if command.kind == ChatCommandParser.Kind.KICK:
					return link.send_kick(ref, party2.party_id, req)
				return link.send_transfer(ref, party2.party_id, req)
			ChatCommandParser.Kind.SHARE:
				# the share entry point (M6-2C-03 §3): no quest id travels
				# from here — the client keeps no quest state, the server
				# offers the sender's oldest active quest
				return link.send_share_offer("")
		return false
	match command.kind:
		ChatCommandParser.Kind.INVITE:
			return _client.send_party_invite(command.target)
		ChatCommandParser.Kind.LEAVE:
			return _client.send_party_leave()
		ChatCommandParser.Kind.KICK:
			return _client.send_party_kick(command.target)
		ChatCommandParser.Kind.LEADER:
			return _client.send_party_leader(command.target)
	return false


## The CharRefs of the CURRENT members whose display name matches
## [param target_name] (case/accent-insensitive): kick and transfer only
## accept members, so the party itself is the resolution universe. ALL
## the matches come back — the caller decides: exactly one resolves,
## several are ambiguous and must not be guessed (M6-2C-03 §3).
func _member_refs_by_name(target_name: String) -> Array[String]:
	var matches: Array[String] = []
	var party: PartyState = _client.get_party() if is_instance_valid(_client) else null
	if party == null:
		return matches
	var wanted := NameRules.normalize_key(target_name)
	for member: PartyState.Member in party.get_members():
		if not member.char_ref.is_empty() \
				and NameRules.normalize_key(member.display_name) == wanted:
			matches.append(member.char_ref)
	return matches

