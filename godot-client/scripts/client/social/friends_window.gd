class_name FriendsWindow extends UIWindow
## Friends & blocks window (M6-2A §6): the player-facing entry for the
## social RPCs. Opened from the game menu while in the world; it reads its
## authoritative lists from the server every time (HTTP refresh — there are
## no socket friend events) and re-reads after every action.
## [br][br]
## The acting character is the session's own (resolved server-side from
## [code]actor_ref[/code], never trusted from the payload). Local mode has
## no Nakama session: the game menu hides the entry instead of opening a
## dead window. Texts go through [L10n]; the server's error messages are
## matched as msgids so known ones translate.

const SECTION_GAP: float = 6.0

var _online: Node = null
## Tests (and only tests) replace the transport: same contract as
## ZoneSwitchFlow's hook — called instead of NakamaFlow.rpc when valid.
var rpc_hook: Callable = Callable()

var _identity_label: Label = null
var _refresh_button: Button = null
var _name_input: LineEdit = null
var _find_button: Button = null
var _result_label: Label = null
var _add_button: Button = null
var _block_button: Button = null
var _incoming_box: VBoxContainer = null
var _outgoing_box: VBoxContainer = null
var _friends_box: VBoxContainer = null
var _blocked_box: VBoxContainer = null
var _status_label: Label = null

var _actor_ref: String = ""
var _actor_realm: int = NetProtocol.Realm.NONE
var _target_ref: String = ""
var _target_name: String = ""
var _refresh_seq: int = 0


func _init() -> void:
	super()
	L10n.bind(self, "Friends", &"", &"window_title")
	custom_minimum_size = Vector2(520.0, 0.0)
	var content: VBoxContainer = get_content()
	var identity_row: HBoxContainer = HBoxContainer.new()
	identity_row.add_theme_constant_override(&"separation", 6)
	content.add_child(identity_row)
	_identity_label = _dim_label("")
	_identity_label.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	identity_row.add_child(_identity_label)
	# HTTP refresh on demand (§6: no socket friend events — the window
	# re-reads its authoritative lists when the player asks).
	_refresh_button = Button.new()
	_refresh_button.text = L10n.t("Refresh", &"friends")
	_refresh_button.focus_mode = Control.FOCUS_ALL
	_refresh_button.pressed.connect(_refresh)
	identity_row.add_child(_refresh_button)

	var search_row: HBoxContainer = HBoxContainer.new()
	search_row.add_theme_constant_override(&"separation", 6)
	content.add_child(search_row)
	_name_input = LineEdit.new()
	_name_input.placeholder_text = L10n.t("Player name or reference", &"friends")
	_name_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	_name_input.text_submitted.connect(func(_text: String) -> void: _on_find_pressed())
	search_row.add_child(_name_input)
	_find_button = Button.new()
	_find_button.text = L10n.t("Find", &"friends")
	_find_button.focus_mode = Control.FOCUS_ALL
	_find_button.pressed.connect(_on_find_pressed)
	search_row.add_child(_find_button)

	var result_row: HBoxContainer = HBoxContainer.new()
	result_row.add_theme_constant_override(&"separation", 6)
	content.add_child(result_row)
	_result_label = _dim_label("")
	_result_label.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	result_row.add_child(_result_label)
	_add_button = Button.new()
	_add_button.text = L10n.t("Add friend", &"friends")
	_add_button.focus_mode = Control.FOCUS_ALL
	_add_button.visible = false
	_add_button.pressed.connect(_on_add_pressed)
	result_row.add_child(_add_button)
	# Blocking works from the search result too (platform.md §9.3: ignore
	# is account-level, so it is offered for enemies as well as friends).
	_block_button = Button.new()
	_block_button.text = L10n.t("Block", &"friends")
	_block_button.focus_mode = Control.FOCUS_ALL
	_block_button.visible = false
	_block_button.pressed.connect(_on_block_pressed)
	result_row.add_child(_block_button)

	_incoming_box = _section(content, L10n.t("Requests received", &"friends"))
	_outgoing_box = _section(content, L10n.t("Requests sent", &"friends"))
	_friends_box = _section(content, L10n.t("Friends", &"friends"))
	_blocked_box = _section(content, L10n.t("Blocked", &"friends"))

	content.add_child(HSeparator.new())
	_status_label = _dim_label("")
	_status_label.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	content.add_child(_status_label)


## Connects the window to the online session (the host for the RPCs).
func bind(online: Node) -> void:
	_online = online


# --- test seams (same spirit as GameMenu's getters) -----------------------------

func get_identity_text() -> String:
	return _identity_label.text


func get_status_text() -> String:
	return _status_label.text


func get_result_text() -> String:
	return _result_label.text


func get_section_boxes() -> Dictionary:
	return {"incoming": _incoming_box, "outgoing": _outgoing_box,
			"friends": _friends_box, "blocked": _blocked_box}


func set_search_text(text: String) -> void:
	_name_input.text = text


func press_find() -> void:
	_on_find_pressed()


func press_add() -> void:
	_on_add_pressed()


func press_row_action(action: String, ref: String) -> void:
	_on_row_action(action, ref)


func get_find_button() -> Button:
	return _find_button


func get_add_button() -> Button:
	return _add_button


func get_block_button() -> Button:
	return _block_button


func get_name_input() -> LineEdit:
	return _name_input


func get_refresh_button() -> Button:
	return _refresh_button


func is_add_visible() -> bool:
	return _add_button.visible


func is_block_visible() -> bool:
	return _block_button.visible


func press_block() -> void:
	_on_block_pressed()


func open() -> void:
	super()
	_refresh()


# --- transport -----------------------------------------------------------------

func _rpc(id: String, payload: Dictionary) -> Dictionary:
	if rpc_hook.is_valid():
		return await rpc_hook.call(id, payload)
	if _online == null or not is_instance_valid(_online):
		return {"data": null, "code": -1, "error": id + " sin sesión"}
	return await NakamaFlow.rpc(id, payload, _online)


func _character_id() -> String:
	# Same derivation as NakamaFlow.join / ZoneSwitchFlow (the zone keys
	# sessions by character id).
	return "char-" + str(_online.get_display_name())


# --- refresh (HTTP model) -------------------------------------------------------

func _refresh() -> void:
	_refresh_seq += 1
	var seq: int = _refresh_seq
	if _online == null or not is_instance_valid(_online):
		_set_status(L10n.t("Not available without a session", &"friends"))
		return
	var profile: Dictionary = await _rpc("get_profile", {"character_id": _character_id()})
	if seq != _refresh_seq:
		return
	if int(profile.get("code", -1)) != 0 or profile.get("data") == null:
		_set_status(_error_text(profile, "get_profile"))
		return
	var prof: Dictionary = profile["data"]
	_actor_ref = str(prof.get("char_ref", ""))
	_actor_realm = int(prof.get("realm", NetProtocol.Realm.NONE))
	if _actor_ref.is_empty():
		_set_status(L10n.t("Not available without a session", &"friends"))
		return
	_identity_label.text = L10n.tf("Your character: {name} — {realm} · {ref}", {
			"name": str(prof.get("name", "")),
			"realm": NetProtocol.realm_display_name(_actor_realm),
			"ref": _actor_ref}, &"friends")
	var listing: Dictionary = await _rpc("social_list", {"actor_ref": _actor_ref})
	if seq != _refresh_seq:
		return
	if int(listing.get("code", -1)) != 0 or listing.get("data") == null:
		_set_status(_error_text(listing, "social_list"))
		return
	_render(listing["data"])


func _render(data: Dictionary) -> void:
	_render_section(_incoming_box, data.get("incoming", []),
			L10n.t("No pending requests", &"friends"),
			[[L10n.t("Accept", &"friends"), "accept"],
			[L10n.t("Decline", &"friends"), "decline"]])
	_render_section(_outgoing_box, data.get("outgoing", []),
			L10n.t("No requests sent", &"friends"),
			[[L10n.t("Cancel", &"friends"), "remove"]])
	_render_section(_friends_box, data.get("friends", []),
			L10n.t("No friends yet", &"friends"),
			[[SocialTarget.TEXT_WHISPER, "whisper"],
			[L10n.t("Remove", &"friends"), "remove"]])
	_render_section(_blocked_box, data.get("blocked", []),
			L10n.t("Nobody blocked", &"friends"),
			[[L10n.t("Unblock", &"friends"), "unblock"]])


func _render_section(box: VBoxContainer, entries: Variant, empty_text: String,
		actions: Array) -> void:
	_clear(box)
	var list: Array = entries if entries is Array else []
	if list.is_empty():
		box.add_child(_dim_label(empty_text))
		return
	for entry: Dictionary in list:
		var row: HBoxContainer = HBoxContainer.new()
		row.add_theme_constant_override(&"separation", 6)
		box.add_child(row)
		var who: Label = Label.new()
		who.text = _entry_title(entry)
		who.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		row.add_child(who)
		for action: Array in actions:
			var button: Button = Button.new()
			button.text = String(action[0])
			button.focus_mode = Control.FOCUS_ALL
			# The action KEY travels as metadata so probes/tests find rows
			# without matching localized labels.
			button.set_meta("social_action", str(action[1]))
			button.pressed.connect(_on_row_action.bind(str(action[1]),
					str(entry.get("ref", ""))))
			row.add_child(button)


static func _entry_title(entry: Dictionary) -> String:
	var name: String = str(entry.get("name", ""))
	if name.is_empty():
		name = str(entry.get("ref", ""))
	var realm: int = int(entry.get("realm", NetProtocol.Realm.NONE))
	if realm != NetProtocol.Realm.NONE:
		return "%s — %s" % [name, NetProtocol.realm_display_name(realm)]
	return name


# --- actions --------------------------------------------------------------------

func _on_find_pressed() -> void:
	var text: String = _name_input.text.strip_edges()
	if text.is_empty():
		return
	var payload: Dictionary = {}
	if text.begins_with("cr_"):
		payload["char_ref"] = text
	else:
		payload["name"] = text
	var r: Dictionary = await _rpc("social_find", payload)
	if int(r.get("code", -1)) != 0:
		_set_status(_error_text(r, "social_find"))
		return
	var data: Variant = r.get("data")
	if typeof(data) != TYPE_DICTIONARY or not bool(data.get("found", false)):
		_target_ref = ""
		_target_name = ""
		_add_button.visible = false
		_block_button.visible = false
		_result_label.text = L10n.t("Player not found", &"friends")
		return
	_target_ref = str(data.get("char_ref", ""))
	_target_name = str(data.get("name", ""))
	_result_label.text = "%s — %s" % [_target_name,
			NetProtocol.realm_display_name(int(data.get("realm", NetProtocol.Realm.NONE)))]
	_add_button.visible = true
	_block_button.visible = true
	_set_status("")


func _on_add_pressed() -> void:
	if _target_ref.is_empty() or _actor_ref.is_empty():
		return
	var r: Dictionary = await _rpc("social_request",
			{"actor_ref": _actor_ref, "char_ref": _target_ref})
	_report(r, "social_request")


func _on_block_pressed() -> void:
	if _target_ref.is_empty() or _actor_ref.is_empty():
		return
	var r: Dictionary = await _rpc("social_block",
			{"actor_ref": _actor_ref, "char_ref": _target_ref})
	_report(r, "social_block")


func _on_row_action(action: String, ref: String) -> void:
	if ref.is_empty() or _actor_ref.is_empty():
		return
	if action == "whisper":
		# M6-2B.1 §2.3: the friends list addresses the REAL CharRef —
		# a same-name player can never receive it by accident. The
		# window closes first, exactly like the reticle menu.
		var chat = null
		if _online != null and is_instance_valid(_online) and _online.get("_hud") != null:
			chat = _online._hud.get_chat()
		if chat != null and is_instance_valid(chat):
			close()
			chat.open("/s %s " % ref)
		return
	var ids: Dictionary = {
		"accept": "social_accept",
		"decline": "social_decline",
		"remove": "social_remove",
		"unblock": "social_unblock",
	}
	var rpc_id: String = str(ids.get(action, ""))
	if rpc_id.is_empty():
		return
	var r: Dictionary = await _rpc(rpc_id, {"actor_ref": _actor_ref, "char_ref": ref})
	_report(r, rpc_id)


func _report(r: Dictionary, id: String) -> void:
	if int(r.get("code", -1)) == 0:
		_set_status("")
		_refresh()
		return
	_set_status(_error_text(r, id))


# --- helpers --------------------------------------------------------------------

static func _error_text(r: Dictionary, id: String) -> String:
	# The server's message is the contract; known ones translate via L10n
	# (msgid = the English server text), unknown ones pass through.
	var server_msg: String = str(r.get("server_error", ""))
	if server_msg.is_empty():
		server_msg = str(r.get("error", ""))
	if server_msg.is_empty():
		return "%s: %d" % [id, int(r.get("code", -1))]
	return LocalizeSocial.server_text(server_msg)


func _set_status(text: String) -> void:
	_status_label.text = text


func _section(parent: VBoxContainer, title: String) -> VBoxContainer:
	var heading: Label = Label.new()
	heading.text = title
	heading.theme_type_variation = &"HeaderLabel"
	parent.add_child(heading)
	var box: VBoxContainer = VBoxContainer.new()
	box.add_theme_constant_override(&"separation", SECTION_GAP)
	parent.add_child(box)
	return box


func _dim_label(text: String) -> Label:
	var label: Label = Label.new()
	label.text = text
	label.theme_type_variation = &"DimLabel"
	return label


func _clear(box: VBoxContainer) -> void:
	while box.get_child_count() > 0:
		var child: Node = box.get_child(0)
		box.remove_child(child)
		child.free()
