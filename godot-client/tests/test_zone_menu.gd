extends TestCase
## ZoneMenu (M6-1A): the player-facing zone list. Rows must disable the
## current, full, draining and lost zones; one click runs the shared flow
## exactly once; a second click while one runs is refused; success closes the
## window; failure keeps it open with the reason — and, when the old session
## is gone too, offers the two ways back.

## The flow with scripted answers (the real flow's RPC and session swap are
## covered by test_zone_switch_flow).
class FakeFlow extends ZoneSwitchFlow:
	var zones_result: Dictionary = {"ok": true, "code": 0, "error": "", "zones": []}
	var switch_result: Dictionary = {"ok": true, "stage": "done", "error": "",
			"zone_id": "vado_gris_b"}
	var busy: bool = false
	var lost: bool = false
	var unreachable: bool = false
	var switch_calls: Array = []

	func list_zones() -> Dictionary:
		return zones_result

	func switch_zone(zone_id: String) -> Dictionary:
		switch_calls.append(zone_id)
		return switch_result

	func is_busy() -> bool:
		return busy

	func old_session_lost() -> bool:
		return lost

	func old_zone_unreachable() -> bool:
		return unreachable


## Just the zone id the menu prints as the current one.
class FakeZoneHost extends Node:
	var _zone_id: String = "vado_gris_a"


var _menu: ZoneMenu = null
var _flow: FakeFlow = null
var _host: FakeZoneHost = null


func before_each() -> void:
	_host = FakeZoneHost.new()
	tree.root.add_child(_host)
	_flow = FakeFlow.new(_host)
	_menu = ZoneMenu.new()
	tree.root.add_child(_menu)
	_menu.bind(_flow, _host)


func after_each() -> void:
	if is_instance_valid(_menu):
		_menu.free()
	if is_instance_valid(_host):
		_host.free()
	# FakeFlow is a RefCounted: dropping the references is its cleanup.
	_menu = null
	_flow = null
	_host = null


func _zones_result() -> Dictionary:
	return {"ok": true, "code": 0, "error": "", "zones": [
		{"zone_id": "vado_gris_a", "status": "live", "sessions": 2,
			"max_players": 32, "current": true, "full": false,
			"switchable": false},
		{"zone_id": "vado_gris_b", "status": "live", "sessions": 32,
			"max_players": 32, "current": false, "full": true,
			"switchable": false},
		{"zone_id": "vado_gris_c", "status": "draining", "sessions": 1,
			"max_players": 32, "current": false, "full": false,
			"switchable": false},
		{"zone_id": "vado_gris_d", "status": "lost", "sessions": 0,
			"max_players": 32, "current": false, "full": false,
			"switchable": false},
		{"zone_id": "vado_gris_e", "status": "live", "sessions": 1,
			"max_players": 32, "current": false, "full": false,
			"switchable": true},
	]}


func test_the_rows_show_capacity_and_disable_everything_unreachable() -> void:
	_flow.zones_result = _zones_result()
	_menu.open()
	await wait_process_frames(2)
	assert_eq(_menu.get_zone_ids(), ["vado_gris_a", "vado_gris_b",
			"vado_gris_c", "vado_gris_d", "vado_gris_e"])
	var buttons: Array[Button] = _menu.get_switch_buttons()
	assert_eq(buttons.size(), 5)
	assert_true(buttons[0].disabled, "the current zone is not a target")
	assert_true(buttons[1].disabled, "a full zone is not a target")
	assert_true(buttons[2].disabled, "a draining zone is not a target")
	assert_true(buttons[3].disabled, "a lost zone is not a target")
	assert_false(buttons[4].disabled, "a live free zone is switchable")
	assert_eq(_menu.get_current_label().text, "Current zone: vado_gris_a")


func test_one_click_runs_the_flow_once_and_success_closes_the_window() -> void:
	_flow.zones_result = _zones_result()
	_menu.open()
	await wait_process_frames(2)
	_flow.switch_result = {"ok": true, "stage": "done", "error": "",
			"zone_id": "vado_gris_e"}
	_menu.get_switch_buttons()[4].pressed.emit()
	await wait_process_frames(3)
	assert_eq(_flow.switch_calls, ["vado_gris_e"], "exactly one switch")
	assert_false(_menu.is_open(), "the player is back in the world")
	assert_eq(_menu.get_status_label().text, "Zone switch complete")


func test_a_second_click_while_one_runs_is_refused() -> void:
	_flow.zones_result = _zones_result()
	_menu.open()
	await wait_process_frames(2)
	_flow.busy = true # a switch is already in flight
	_menu.get_switch_buttons()[4].pressed.emit()
	await wait_process_frames(2)
	assert_eq(_flow.switch_calls, [], "the busy flow was not called again")
	assert_eq(_menu.get_status_label().text, "A switch is already in progress")
	_menu.get_switch_buttons()[0].pressed.emit()
	await wait_process_frames(2)
	assert_eq(_flow.switch_calls, [], "the current zone stays unreachable too")


func test_a_failure_keeps_the_window_open_with_the_reason() -> void:
	_flow.zones_result = _zones_result()
	_menu.open()
	await wait_process_frames(2)
	_flow.switch_result = {"ok": false, "stage": "failed",
			"error": "join_zone(vado_gris_e): con código 14"}
	_menu.get_switch_buttons()[4].pressed.emit()
	await wait_process_frames(3)
	assert_true(_menu.is_open(), "the player reads what happened")
	assert_false(_menu.get_recovery_box().visible, "the old session is fine")
	assert_true(_menu.get_status_label().text.contains("Zone switch failed"),
			_menu.get_status_label().text)
	assert_true(_menu.get_status_label().text.contains("14"),
			_menu.get_status_label().text)


func test_a_failure_with_the_old_session_gone_offers_the_ways_back() -> void:
	_flow.zones_result = _zones_result()
	_menu.open()
	await wait_process_frames(2)
	_flow.switch_result = {"ok": false, "stage": "failed",
			"error": "timeout de conmutación (20 s)"}
	_flow.unreachable = true
	_menu.get_switch_buttons()[4].pressed.emit()
	await wait_process_frames(3)
	assert_true(_menu.get_recovery_box().visible,
			"relogin and reselect are offered")
	# Lambdas capture locals by value: count through a shared Dictionary.
	var counts: Dictionary = {"relogin": 0, "reselect": 0}
	_menu.relogin_requested.connect(func() -> void: counts["relogin"] += 1)
	_menu.reselect_requested.connect(func() -> void: counts["reselect"] += 1)
	_menu.get_relogin_button().pressed.emit()
	_menu.get_reselect_button().pressed.emit()
	assert_eq(int(counts["relogin"]), 1, "Retry logs in again")
	assert_eq(int(counts["reselect"]), 1, "Back returns to the choice")


func test_the_stage_feedback_follows_the_flow() -> void:
	_menu.open()
	_flow.stage_changed.emit(ZoneSwitchFlow.STAGE_SAVING, "vado_gris_b")
	assert_eq(_menu.get_status_label().text, "Saving your character…")
	_flow.stage_changed.emit(ZoneSwitchFlow.STAGE_TICKET, "vado_gris_b")
	assert_eq(_menu.get_status_label().text, "Connecting to the zone…")
	_flow.stage_changed.emit(ZoneSwitchFlow.STAGE_SWITCHING, "vado_gris_b")
	assert_eq(_menu.get_status_label().text, "Switching to vado_gris_b…")
	_flow.stage_changed.emit(ZoneSwitchFlow.STAGE_FAILED, "bad signature")
	assert_eq(_menu.get_status_label().text, "Zone switch failed: bad signature")
	_menu.close()
	_flow.stage_changed.emit(ZoneSwitchFlow.STAGE_SAVING, "vado_gris_b")
	assert_eq(_menu.get_status_label().text, "Zone switch failed: bad signature",
			"a closed window does not rewrite its line")


func test_an_unavailable_listing_says_so_and_keeps_the_window_usable() -> void:
	_flow.zones_result = {"ok": false, "code": 14, "error": "con código 14",
			"zones": []}
	_menu.open()
	await wait_process_frames(2)
	assert_true(_menu.get_status_label().text.contains("Zone list unavailable"),
			_menu.get_status_label().text)
	assert_false(_menu.get_refresh_button().disabled, "the player can retry")
	assert_eq(_menu.get_switch_buttons().size(), 0, "no rows were rendered")


func test_the_current_zone_line_uses_the_session_zone() -> void:
	_host._zone_id = "vado_gris_b"
	_flow.zones_result = _zones_result()
	_menu.open()
	await wait_process_frames(2)
	assert_eq(_menu.get_current_label().text, "Current zone: vado_gris_b")
