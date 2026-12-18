extends TestCase
## ZoneSwitchFlow (M6-1A): the shared switch business path. A fake OnlineMain
## and a scripted RPC hook drive every branch the menu and the E2E driver
## rely on — one switch at a time, an immutable save barrier, ticket failures
## mapped without touching the session, spawn confirmation, timeout abort,
## stale-operation rejection and the zone-list flags the menu disables rows
## with.

## A client that reports whatever state the test sets (no sockets opened).
class FakeClient extends NetClient:
	var state: NetClient.State = NetClient.State.IN_WORLD

	func get_state() -> NetClient.State:
		return state


## The slice of OnlineMain the flow touches: session swap state, the zone
## id and the begin/abort entry points.
class FakeOnline extends Node:
	var _zone_id: String = "vado_gris_a"
	var _switching: bool = false
	var _zone_switch_error: String = ""
	var _client: NetClient = FakeClient.new()
	var display_name: String = "Ana"
	var begin_calls: Array = []
	var abort_calls: Array = []
	## Frames until the "new zone" spawns (-1 = never, for the timeout test).
	var spawn_frames: int = 2
	## Non-empty: the switch is aborted with this reason after one frame.
	var reject_reason: String = ""
	## Non-empty: begin_zone_switch refuses immediately with this reason.
	var begin_refuses: String = ""

	func get_display_name() -> String:
		return display_name

	func get_realm() -> int:
		return 1

	func begin_zone_switch(host: String, port: int, _ticket: PackedByteArray,
			zone_id: String) -> String:
		if not begin_refuses.is_empty():
			return begin_refuses
		begin_calls.append({"host": host, "port": port, "zone": zone_id})
		_switching = true
		_zone_switch_error = ""
		if not reject_reason.is_empty():
			_reject_later(reject_reason)
		elif spawn_frames >= 0:
			_spawn_later(zone_id, spawn_frames)
		return ""

	func _spawn_later(zone_id: String, frames: int) -> void:
		for _i: int in frames:
			await get_tree().process_frame
		_switching = false
		_zone_id = zone_id
		_client = FakeClient.new()

	func _reject_later(reason: String) -> void:
		await get_tree().process_frame
		_switching = false
		_zone_switch_error = reason

	func _abort_zone_switch(reason: String) -> void:
		abort_calls.append(reason)
		_switching = false
		_zone_switch_error = reason


var _online: FakeOnline = null
var _flow: ZoneSwitchFlow = null
var _stages: Array = []
var _rpc_scripts: Dictionary = {}


func before_each() -> void:
	_online = FakeOnline.new()
	_online.name = "FakeOnline"
	tree.root.add_child(_online)
	_flow = ZoneSwitchFlow.new(_online)
	_flow.set_rpc_hook(_rpc_hook)
	_stages = []
	_rpc_scripts = {}
	_flow.stage_changed.connect(func(stage: String, _detail: String) -> void:
		_stages.append(stage))


func after_each() -> void:
	if is_instance_valid(_online):
		_online.free()
	_online = null
	_flow = null
	_stages = []
	_rpc_scripts = {}


## Queues the next response for the RPC [param id] (FIFO).
func _queue(id: String, response: Dictionary) -> void:
	var list: Array = _rpc_scripts.get(id, [])
	list.append(response)
	_rpc_scripts[id] = list


func _rpc_hook(id: String, _payload: Dictionary) -> Dictionary:
	var list: Array = _rpc_scripts.get(id, [])
	if list.is_empty():
		return {"data": null, "code": -1, "error": "sin guion para " + id}
	var response: Dictionary = list.pop_front()
	_rpc_scripts[id] = list
	return response


func _receipt_response(duplicate: bool, gold: int = 0) -> Dictionary:
	return {"code": 0, "error": "", "data": {
		"save_id": "ho-1", "from_zone": "vado_gris_a", "duplicate": duplicate,
		"level": 1, "xp_total": 0, "gold": gold, "quests_active": 0,
		"quests_completed": 0, "updated_at": 100}}


func _ticket_response(zone_id: String = "vado_gris_b") -> Dictionary:
	return {"code": 0, "error": "", "data": {
		"ticket": "signed-ticket", "host": "127.0.0.1", "port": 24702,
		"zone_id": zone_id}}


# --- One switch at a time -----------------------------------------------------

func test_a_second_begin_while_one_runs_is_rejected() -> void:
	var first: Dictionary = _flow.begin_flow()
	assert_true(bool(first["ok"]), "the first operation starts")
	var second: Dictionary = _flow.begin_flow()
	assert_false(bool(second["ok"]), "a concurrent switch is refused")
	assert_true(str(second["error"]).contains("curso"), str(second["error"]))
	assert_true(_flow.is_busy())
	assert_eq(int(second["op"]), int(first["op"]), "no new operation was taken")


func test_cancel_releases_the_operation() -> void:
	assert_true(bool(_flow.begin_flow()["ok"]))
	_flow.cancel_flow()
	assert_false(_flow.is_busy())


# --- Save barrier --------------------------------------------------------------

func test_the_barrier_needs_both_sides_of_the_same_receipt() -> void:
	_queue("handoff_save", _receipt_response(false, 0))
	_queue("handoff_save", _receipt_response(true, 0))
	var result: Dictionary = await _flow.save_barrier()
	assert_true(bool(result["ok"]), str(result.get("error", "")))
	assert_true(_stages.is_empty(), "the barrier itself reports no stage")


func test_a_receipt_that_changed_fails_the_barrier() -> void:
	# The replay must return the ORIGINAL business fields: gold moving from
	# 0 to 7 between the two answers is the defect M6-1A fixed.
	_queue("handoff_save", _receipt_response(false, 0))
	_queue("handoff_save", _receipt_response(true, 7))
	var result: Dictionary = await _flow.save_barrier()
	assert_false(bool(result["ok"]))
	assert_true(str(result["error"]).contains("gold"), str(result["error"]))


func test_a_first_save_flagged_duplicate_fails_the_barrier() -> void:
	_queue("handoff_save", _receipt_response(true, 0))
	_queue("handoff_save", _receipt_response(true, 0))
	var result: Dictionary = await _flow.save_barrier()
	assert_false(bool(result["ok"]))
	assert_true(str(result["error"]).contains("duplicado"), str(result["error"]))


func test_a_failed_first_save_surfaces_its_code() -> void:
	_queue("handoff_save", {"code": 9, "error": "", "data": null})
	var result: Dictionary = await _flow.save_barrier()
	assert_false(bool(result["ok"]))
	assert_eq(int(result["code"]), 9)


# --- Zone list -----------------------------------------------------------------

func test_the_zone_list_flags_current_full_draining_lost_and_self() -> void:
	_queue("get_zones", {"code": 0, "error": "", "data": {"zones": [
		{"zone_id": "vado_gris_a", "status": "live", "sessions": 3,
			"max_players": 32, "host": "127.0.0.1", "port": 24700},
		{"zone_id": "vado_gris_b", "status": "live", "sessions": 32,
			"max_players": 32, "host": "127.0.0.1", "port": 24702},
		{"zone_id": "vado_gris_c", "status": "draining", "sessions": 1,
			"max_players": 32, "host": "127.0.0.1", "port": 24704},
		{"zone_id": "vado_gris_d", "status": "lost", "sessions": 0,
			"max_players": 32, "host": "127.0.0.1", "port": 24706},
		{"zone_id": "vado_gris_e", "status": "live", "sessions": 1,
			"max_players": 0, "host": "127.0.0.1", "port": 24708},
	]}})
	var result: Dictionary = await _flow.list_zones()
	assert_true(bool(result["ok"]), str(result.get("error", "")))
	var zones: Array = result["zones"]
	assert_eq(zones.size(), 5)
	assert_true(bool(zones[0]["current"]), "self is marked")
	assert_false(bool(zones[0]["switchable"]), "the current zone is not a target")
	assert_true(bool(zones[1]["full"]), "32/32 is full")
	assert_false(bool(zones[1]["switchable"]), "a full zone is not a target")
	assert_false(bool(zones[2]["switchable"]), "draining is not a target")
	assert_false(bool(zones[3]["switchable"]), "lost is not a target")
	assert_true(bool(zones[4]["switchable"]), "an uncapped live zone is usable")
	assert_false(bool(zones[4]["full"]), "max_players=0 means uncapped")


func test_a_failed_listing_is_reported_as_such() -> void:
	_queue("get_zones", {"code": 14, "error": "", "data": null})
	var result: Dictionary = await _flow.list_zones()
	assert_false(bool(result["ok"]))
	assert_eq(int(result["code"]), 14)


# --- The whole switch ----------------------------------------------------------

func test_a_full_switch_runs_the_stages_and_arrives() -> void:
	_queue("handoff_save", _receipt_response(false, 0))
	_queue("handoff_save", _receipt_response(true, 0))
	_queue("join_zone", _ticket_response())
	var started: Dictionary = _flow.begin_flow()
	assert_true(bool(started["ok"]))
	var op: int = int(started["op"])
	var barrier: Dictionary = await _flow.save_barrier()
	assert_true(bool(barrier["ok"]), str(barrier.get("error", "")))
	var ticket: Dictionary = await _flow.request_ticket("vado_gris_b")
	assert_true(bool(ticket["ok"]), str(ticket.get("error", "")))
	var begun: Dictionary = _flow.begin_switch(op, str(ticket["host"]),
			int(ticket["port"]), str(ticket["ticket"]).to_utf8_buffer(),
			"vado_gris_b")
	assert_true(bool(begun["ok"]), str(begun.get("error", "")))
	assert_eq(_online.begin_calls.size(), 1)
	var arrived: Dictionary = await _flow.await_switch(op, 5.0)
	assert_true(bool(arrived["ok"]), str(arrived.get("error", "")))
	assert_eq(str(arrived["zone_id"]), "vado_gris_b")
	assert_false(_flow.is_busy(), "the operation is released")
	assert_eq(_stages, ["switching", "done"])
	assert_eq(_online._zone_id, "vado_gris_b", "the fake really switched")
	assert_eq(_online.abort_calls, [], "no abort on the happy path")


func test_switch_zone_composes_the_whole_path() -> void:
	_queue("handoff_save", _receipt_response(false, 0))
	_queue("handoff_save", _receipt_response(true, 0))
	_queue("join_zone", _ticket_response())
	var result: Dictionary = await _flow.switch_zone("vado_gris_b")
	assert_true(bool(result["ok"]), str(result.get("error", "")))
	assert_eq(str(result["zone_id"]), "vado_gris_b")
	assert_eq(_stages, ["saving", "ticket", "switching", "done"],
			"the menu saw every stage in order")


func test_a_zone_rejection_mid_switch_fails_and_releases() -> void:
	_queue("handoff_save", _receipt_response(false, 0))
	_queue("handoff_save", _receipt_response(true, 0))
	_queue("join_zone", _ticket_response())
	_online.reject_reason = "rechazo en la zona destino (3): bad signature"
	var result: Dictionary = await _flow.switch_zone("vado_gris_b")
	assert_false(bool(result["ok"]))
	assert_true(str(result["error"]).contains("rechazo"), str(result["error"]))
	assert_false(_flow.is_busy())
	assert_eq(_stages[_stages.size() - 1], ZoneSwitchFlow.STAGE_FAILED)


func test_a_full_zone_ticket_failure_never_touches_the_session() -> void:
	_queue("handoff_save", _receipt_response(false, 0))
	_queue("handoff_save", _receipt_response(true, 0))
	_queue("join_zone", {"code": 8, "error": "", "data": null})
	var result: Dictionary = await _flow.switch_zone("vado_gris_b")
	assert_false(bool(result["ok"]))
	assert_eq(int(result["code"]), 8, "capacity refusal keeps its code")
	assert_eq(_online.begin_calls, [], "no session swap was attempted")
	assert_false(_flow.is_busy())


func test_the_timeout_aborts_and_reports_it() -> void:
	var started: Dictionary = _flow.begin_flow()
	var op: int = int(started["op"])
	_online.spawn_frames = -1 # the target never spawns
	var begun: Dictionary = _flow.begin_switch(op, "127.0.0.1", 24702,
			PackedByteArray([1, 2, 3]), "vado_gris_b")
	assert_true(bool(begun["ok"]))
	var result: Dictionary = await _flow.await_switch(op, 0.15)
	assert_false(bool(result["ok"]))
	assert_true(bool(result.get("timeout", false)), "it was the watchdog")
	assert_eq(_online.abort_calls.size(), 1, "the switch was aborted, not left hanging")
	assert_false(_flow.is_busy())


func test_a_stale_operation_cannot_drive_the_current_switch() -> void:
	var stale: Dictionary = _flow.begin_flow()
	var stale_op: int = int(stale["op"])
	_flow.cancel_flow()
	var fresh: Dictionary = _flow.begin_flow()
	var fresh_op: int = int(fresh["op"])
	assert_true(fresh_op > stale_op, "the operation number advanced")
	var begun: Dictionary = _flow.begin_switch(stale_op, "127.0.0.1", 24702,
			PackedByteArray([1]), "vado_gris_b")
	assert_false(bool(begun["ok"]), "an abandoned operation cannot begin a switch")
	var awaited: Dictionary = await _flow.await_switch(stale_op, 0.1)
	assert_false(bool(awaited["ok"]))
	assert_true(bool(awaited.get("stale", false)))
	assert_true(_flow.is_busy(), "the current operation is untouched")


func test_immediate_begin_refusal_clears_the_operation() -> void:
	var started: Dictionary = _flow.begin_flow()
	_online.begin_refuses = "conmutación ya en curso"
	var begun: Dictionary = _flow.begin_switch(int(started["op"]), "127.0.0.1",
			24702, PackedByteArray([1]), "vado_gris_b")
	assert_false(bool(begun["ok"]))
	assert_false(_flow.is_busy(), "a refused begin does not wedge the flow")


# --- Old session lost ----------------------------------------------------------

func test_old_session_lost_reads_the_restored_client_state() -> void:
	_online._client = FakeClient.new()
	(_online._client as FakeClient).state = NetClient.State.IN_WORLD
	assert_false(_flow.old_session_lost(), "a live session is not lost")
	(_online._client as FakeClient).state = NetClient.State.CLOSED
	assert_true(_flow.old_session_lost(), "a dead session offers the way back")
	(_online._client as FakeClient).state = NetClient.State.WELCOMED
	assert_false(_flow.old_session_lost())
	_online._switching = true
	assert_false(_flow.old_session_lost(), "mid-switch the old session is stashed")


func test_old_zone_unreachable_reads_the_registry() -> void:
	_online._zone_id = "vado_gris_a"
	_queue("get_zones", {"code": 0, "error": "", "data": {"zones": [
		{"zone_id": "vado_gris_a", "status": "lost", "sessions": 0,
			"max_players": 32}]}})
	assert_true(await _flow.old_zone_unreachable(),
			"a lost entry means the restored session is stuck")
	_queue("get_zones", {"code": 0, "error": "", "data": {"zones": [
		{"zone_id": "vado_gris_a", "status": "live", "sessions": 1,
			"max_players": 32}]}})
	assert_false(await _flow.old_zone_unreachable(), "a live zone is fine")
	_queue("get_zones", {"code": 14, "error": "", "data": null})
	assert_false(await _flow.old_zone_unreachable(),
			"no registry answer is not proof the zone is gone")
	_queue("get_zones", {"code": 0, "error": "", "data": {"zones": []}})
	assert_true(await _flow.old_zone_unreachable(),
			"a zone that fell out of the registry is gone")
