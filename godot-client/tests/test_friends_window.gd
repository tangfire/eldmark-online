extends TestCase
## FriendsWindow (M6-2A §6): the friends & blocks UI over the social RPCs.
## A fake online node plus a scripted rpc_hook drive the HTTP-refresh
## window exactly like the server sees it: profile → list on open, find →
## request for new friends, row actions per bucket, server errors mapped
## through L10n and the offline fallback.

## The slice of OnlineMain the window touches.
class FakeChat extends Node:
	var opened: String = ""

	func open(prefill: String) -> void:
		opened = prefill


class FakeHud extends Node:
	var chat: FakeChat = FakeChat.new()

	func get_chat() -> FakeChat:
		return chat


class FakeOnline extends Node:
	var display_name: String = "Ana"
	var _hud: FakeHud = FakeHud.new()


	func get_display_name() -> String:
		return display_name

	func get_realm() -> int:
		return 1


const REF_ANA := "cr_ana000001"
const REF_BORIS := "cr_boris0001"
const REF_CYRA := "cr_cyra00001"
const REF_TOM := "cr_tom000001"

var _online: FakeOnline = null
var _window: FriendsWindow = null
var _nodes: Array[Node] = []
var _calls: Array = []
var _scripts: Dictionary = {}


func before_each() -> void:
	_calls.clear()
	_scripts.clear()
	_online = FakeOnline.new()
	_online.name = "FakeOnline"
	_track(_online)
	_window = FriendsWindow.new()
	_window.name = "FriendsWindow"
	_track(_window)
	_window.bind(_online)
	_window.rpc_hook = _hook


func after_each() -> void:
	for node: Node in _nodes:
		if is_instance_valid(node):
			node.free()
	_nodes.clear()


func _track(node: Node) -> Node:
	tree.root.add_child(node)
	_nodes.append(node)
	return node


## Scripted transport: _scripts overrides per rpc id; everything else is a
## success no-op. Records every call for the assertions.
func _hook(id: String, payload: Dictionary) -> Dictionary:
	_calls.append({"id": id, "payload": payload})
	if _scripts.has(id):
		return _scripts[id]
	return {"data": {"ok": true}, "code": 0, "error": ""}


func _profile_response(char_ref: String = REF_ANA) -> Dictionary:
	return {"data": {"character_id": "char-Ana", "name": "Ana", "realm": 1,
			"char_ref": char_ref}, "code": 0, "error": ""}


func _list_response() -> Dictionary:
	return {"data": {
			"char_ref": REF_ANA, "name": "Ana", "realm": 1,
			"friends": [{"ref": REF_CYRA, "name": "Cyra", "realm": 1}],
			"incoming": [{"ref": REF_BORIS, "name": "Boris", "realm": 1}],
			"outgoing": [{"ref": REF_TOM, "name": "Tom", "realm": 2}],
			"blocked": [{"user_id": "u-tom", "ref": REF_TOM, "name": "Tom"}],
		}, "code": 0, "error": ""}


func _calls_of(id: String) -> Array:
	var out: Array = []
	for call: Dictionary in _calls:
		if str(call["id"]) == id:
			out.append(call)
	return out


func _find_section(box: VBoxContainer, needle: String) -> bool:
	return _find_label(box, needle)


func _find_label(node: Node, needle: String) -> bool:
	if node is Label and str((node as Label).text).contains(needle):
		return true
	for child: Node in node.get_children():
		if _find_label(child, needle):
			return true
	return false


# --- refresh on open -------------------------------------------------------------

func test_open_refreshes_identity_and_lists() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = _list_response()
	_window.open()
	assert_true(_window.is_open(), "window opened")
	var profile_calls: Array = _calls_of("get_profile")
	assert_eq(profile_calls.size(), 1, "profile read once")
	assert_eq(str(profile_calls[0]["payload"].get("character_id", "")), "char-Ana",
			"character id derived from the display name")
	var list_calls: Array = _calls_of("social_list")
	assert_eq(list_calls.size(), 1, "list read once")
	assert_eq(str(list_calls[0]["payload"].get("actor_ref", "")), REF_ANA,
			"list keyed by the resolved actor ref")
	var identity: String = _window.get_identity_text()
	assert_true(identity.contains(REF_ANA), "identity shows the ref: " + identity)
	assert_true(identity.contains("Vardheim"), "identity shows the realm: " + identity)
	# Every bucket rendered its row (or the empty fallback below).
	var boxes: Dictionary = _window.get_section_boxes()
	assert_true(_find_section(boxes["incoming"], "Boris"), "incoming row")
	assert_true(_find_section(boxes["friends"], "Cyra"), "friends row")
	assert_true(_find_section(boxes["outgoing"], "Tom"), "outgoing row")
	assert_true(_find_section(boxes["blocked"], "Tom"), "blocked row")


func test_open_renders_empty_fallbacks() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = {"data": {
			"char_ref": REF_ANA, "name": "Ana", "realm": 1,
			"friends": [], "incoming": [], "outgoing": [], "blocked": [],
		}, "code": 0, "error": ""}
	_window.open()
	var boxes: Dictionary = _window.get_section_boxes()
	assert_true(_find_section(boxes["incoming"], "No pending requests"),
			"incoming fallback")
	assert_true(_find_section(boxes["friends"], "No friends yet"), "friends fallback")
	assert_true(_find_section(boxes["blocked"], "Nobody blocked"), "blocked fallback")


# --- find → add friend ------------------------------------------------------------

func test_find_then_request() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = _list_response()
	_scripts["social_find"] = {"data": {"found": true, "char_ref": REF_BORIS,
			"name": "Boris", "realm": 1}, "code": 0, "error": ""}
	_window.open()
	_window.set_search_text("Boris")
	_window.press_find()
	var finds: Array = _calls_of("social_find")
	assert_eq(finds.size(), 1, "find called")
	assert_eq(str(finds[0]["payload"].get("name", "")), "Boris",
			"plain names search by name")
	assert_true(_window.is_add_visible(), "add button appears after a hit")
	_window.press_add()
	var requests: Array = _calls_of("social_request")
	assert_eq(requests.size(), 1, "request sent")
	assert_eq(str(requests[0]["payload"].get("actor_ref", "")), REF_ANA,
			"request carries the actor ref")
	assert_eq(str(requests[0]["payload"].get("char_ref", "")), REF_BORIS,
			"request carries the target ref")
	# HTTP refresh: the lists re-read after the commit.
	assert_eq(_calls_of("social_list").size(), 2, "list refreshed after request")


func test_find_by_reference_and_not_found() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = _list_response()
	_scripts["social_find"] = {"data": {"found": false}, "code": 0, "error": ""}
	_window.open()
	_window.set_search_text(REF_BORIS)
	_window.press_find()
	var finds: Array = _calls_of("social_find")
	assert_eq(str(finds[0]["payload"].get("char_ref", "")), REF_BORIS,
			"cr_ inputs search by reference")
	assert_false(bool(finds[0]["payload"].has("name")), "no name field for ref search")
	assert_false(_window.is_add_visible(), "no add button without a hit")
	assert_true(_window.get_result_text().contains("Player not found"),
			"not-found result: " + _window.get_result_text())


func test_block_from_search_result() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = _list_response()
	_scripts["social_find"] = {"data": {"found": true, "char_ref": REF_TOM,
			"name": "Tom", "realm": 2}, "code": 0, "error": ""}
	_window.open()
	_window.set_search_text("tom")
	_window.press_find()
	assert_true(_window.is_block_visible(), "block button appears after a hit")
	_window.press_block()
	var blocks: Array = _calls_of("social_block")
	assert_eq(blocks.size(), 1, "block sent")
	assert_eq(str(blocks[0]["payload"].get("actor_ref", "")), REF_ANA)
	assert_eq(str(blocks[0]["payload"].get("char_ref", "")), REF_TOM)
	assert_eq(_calls_of("social_list").size(), 2, "list refreshed after block")


# --- row actions -------------------------------------------------------------------

func test_row_actions_call_their_rpcs() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = _list_response()
	_window.open()
	_window.press_row_action("accept", REF_BORIS)
	var accepts: Array = _calls_of("social_accept")
	assert_eq(accepts.size(), 1, "accept called")
	assert_eq(str(accepts[0]["payload"].get("actor_ref", "")), REF_ANA)
	assert_eq(str(accepts[0]["payload"].get("char_ref", "")), REF_BORIS)

	_window.press_row_action("decline", REF_BORIS)
	assert_eq(_calls_of("social_decline").size(), 1, "decline called")

	_window.press_row_action("remove", REF_CYRA)
	var removes: Array = _calls_of("social_remove")
	assert_eq(removes.size(), 1, "remove called")
	assert_eq(str(removes[0]["payload"].get("char_ref", "")), REF_CYRA)

	_window.press_row_action("unblock", REF_TOM)
	var unblocks: Array = _calls_of("social_unblock")
	assert_eq(unblocks.size(), 1, "unblock called")
	assert_eq(str(unblocks[0]["payload"].get("char_ref", "")), REF_TOM)

	# Every successful action refreshes the authoritative lists.
	assert_true(_calls_of("social_list").size() >= 5,
			"list refreshed after each action")


# --- server errors -------------------------------------------------------------------

func test_server_errors_are_reported_and_mapped() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = _list_response()
	_scripts["social_find"] = {"data": {"found": true, "char_ref": REF_BORIS,
			"name": "Boris", "realm": 2}, "code": 0, "error": ""}
	_scripts["social_request"] = {"data": null, "code": 9, "error": "",
			"server_error": "players on opposing realms cannot become friends"}
	_window.open()
	_window.set_search_text("Boris")
	_window.press_find()
	_window.press_add()
	var status: String = _window.get_status_text()
	assert_true(status.contains("players on opposing realms"),
			"server message surfaced: " + status)
	# A rate-limit style message maps through the same path (msgid passthrough
	# in the default locale, translated in es).
	assert_eq(LocalizeSocial.server_text("friend limit reached"),
			"friend limit reached", "unknown-locale passthrough")
	assert_eq(LocalizeSocial.server_text("something new"), "something new",
			"unknown messages pass through")


# --- offline fallback -----------------------------------------------------------------

func test_offline_shows_unavailable_without_calls() -> void:
	_window.bind(null)
	_window.open()
	assert_eq(_calls.size(), 0, "no RPCs without a session")
	assert_true(_window.get_status_text().contains("Not available"),
			"status: " + _window.get_status_text())


func test_profile_without_ref_shows_unavailable() -> void:
	_scripts["get_profile"] = _profile_response("")
	_window.open()
	assert_eq(_calls_of("social_list").size(), 0, "list skipped without a ref")
	assert_true(_window.get_status_text().contains("Not available"),
			"status: " + _window.get_status_text())


# --- whisper from a friend row (M6-2B.1 §2.3) ---------------------------------

func test_whisper_row_binds_the_charref() -> void:
	_scripts["get_profile"] = _profile_response()
	_scripts["social_list"] = _list_response()
	_window.open()
	var boxes: Dictionary = _window.get_section_boxes()
	var btn := _find_action_button(boxes["friends"], "whisper")
	assert_true(btn != null, "friend rows offer a whisper action")
	btn.pressed.emit()
	var want := "/s " + REF_CYRA + " "
	assert_eq(_online._hud.chat.opened, want,
			"the prefill addresses the real CharRef: " + _online._hud.chat.opened)


## Finds a row button by its social_action metadata (the action KEY, not
## the localized label — the same seam the production rows set).
func _find_action_button(box: Node, action: String) -> Button:
	for row in box.get_children():
		if not (row is Container):
			continue
		for child in row.get_children():
			if child is Button and str(child.get_meta("social_action", "")) == action:
				return child
	return null
