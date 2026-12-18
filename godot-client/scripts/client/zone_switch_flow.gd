class_name ZoneSwitchFlow
extends RefCounted
## The real zone-switch business path (M6-1A): save barrier → zone list →
## ticket → session swap → spawn confirmation, shared by the player-facing
## [ZoneMenu] and the E2E driver so the menu and the tests exercise the same
## code. Fault injection stays on the test side (the driver's rollback probes
## call [method OnlineMain.begin_zone_switch] directly).
## [br][br]
## Concurrency: one switch at a time. [method begin_flow] takes an operation
## number; every later step re-checks it, so a stale callback from an
## abandoned attempt can never drive the current one (rapid A→B→A, delayed
## RPC answers, old timers). The flow never talks to the server on its own —
## every RPC goes through [method _rpc], which tests replace with a script.

## Stages reported through [signal stage_changed] (the menu's feedback line).
const STAGE_SAVING: String = "saving"
const STAGE_TICKET: String = "ticket"
const STAGE_SWITCHING: String = "switching"
const STAGE_DONE: String = "done"
const STAGE_FAILED: String = "failed"

## Seconds the target zone gets to welcome and spawn us before the switch is
## aborted and the old session restored (the driver uses the same bound).
const SWITCH_TIMEOUT_S: float = 20.0

signal stage_changed(stage: String, detail: String)

var _online: Node = null
var _busy: bool = false
var _op: int = 0
var _pending_old_id: int = 0
## Tests: func(id: String, payload: Dictionary) -> Dictionary (awaitable),
## standing in for NakamaFlow.rpc.
var _rpc_hook: Callable = Callable()


func _init(online: Node) -> void:
	_online = online


## true while a switch is in flight (the menu disables its buttons).
func is_busy() -> bool:
	return _busy


## The current operation number (0 before the first switch).
func current_op() -> int:
	return _op


## Replaces the RPC transport in tests.
func set_rpc_hook(hook: Callable) -> void:
	_rpc_hook = hook


func _rpc(id: String, payload: Dictionary) -> Dictionary:
	if _rpc_hook.is_valid():
		return await _rpc_hook.call(id, payload)
	return await NakamaFlow.rpc(id, payload, _online)


func _character_id() -> String:
	return "char-" + _online.get_display_name()


func _emit_stage(stage: String, detail: String) -> void:
	stage_changed.emit(stage, detail)


# --- Steps -------------------------------------------------------------------

## Registry listing for the menu: each entry gains [code]full[/code],
## [code]current[/code] and [code]switchable[/code] so the UI can disable
## itself, full, draining and lost rows without re-deriving the rules.
func list_zones() -> Dictionary:
	var r: Dictionary = await _rpc("get_zones", {})
	if int(r.get("code", -1)) != 0 or r.get("data") == null:
		return {"ok": false, "code": int(r.get("code", -1)),
				"error": str(r.get("error", "get_zones con código %d" % int(r.get("code", -1)))),
				"zones": []}
	var current: String = str(_online._zone_id)
	var out: Array = []
	for z: Dictionary in (r["data"] as Dictionary).get("zones", []):
		var entry: Dictionary = (z as Dictionary).duplicate()
		var max_players: int = int(entry.get("max_players", 0))
		var sessions: int = int(entry.get("sessions", 0))
		var zone_id: String = str(entry.get("zone_id", ""))
		var status: String = str(entry.get("status", ""))
		entry["full"] = max_players > 0 and sessions >= max_players
		entry["current"] = zone_id == current
		entry["switchable"] = status == "live" and not entry["full"] and zone_id != current
		out.append(entry)
	return {"ok": true, "code": 0, "error": "", "zones": out}


## The idempotent pre-switch save barrier: the same save_id twice must give
## duplicate=false then duplicate=true with an IDENTICAL receipt (every
## business field, including updated_at — the receipt is immutable). The
## client never submits a state value.
func save_barrier() -> Dictionary:
	var save_id: String = "ho-%d-%d" % [Time.get_ticks_usec(), _op]
	var payload: Dictionary = {"character_id": _character_id(), "save_id": save_id,
			"from_zone": str(_online._zone_id)}
	var s1: Dictionary = await _rpc("handoff_save", payload)
	if int(s1.get("code", -1)) != 0:
		return {"ok": false, "stage": STAGE_SAVING, "code": int(s1["code"]),
				"error": "handoff_save: %s" % _rpc_error(s1, "handoff_save")}
	if bool(s1.get("data", {}).get("duplicate", true)):
		return {"ok": false, "stage": STAGE_SAVING, "code": 0,
				"error": "el primer guardado salió como duplicado"}
	var s2: Dictionary = await _rpc("handoff_save", payload)
	if int(s2.get("code", -1)) != 0:
		return {"ok": false, "stage": STAGE_SAVING, "code": int(s2["code"]),
				"error": "handoff_save (replay): %s" % _rpc_error(s2, "handoff_save")}
	if not bool(s2.get("data", {}).get("duplicate", false)):
		return {"ok": false, "stage": STAGE_SAVING, "code": 0,
				"error": "el save_id repetido no devolvió duplicate=true"}
	for key: String in ["level", "xp_total", "gold", "quests_active",
			"quests_completed", "updated_at"]:
		if s1["data"].get(key) != s2["data"].get(key):
			return {"ok": false, "stage": STAGE_SAVING, "code": 0,
					"error": "recibo de guardado inestable en %s" % key}
	return {"ok": true, "stage": STAGE_SAVING, "save_id": save_id,
			"receipt": s1["data"]}


## One-time ticket for [param zone_id] (character_name matters: the zone
## spawns by ticket name and the transport marks the own SPAWN by
## display-name equality).
func request_ticket(zone_id: String) -> Dictionary:
	var r: Dictionary = await _rpc("join_zone", {
			"character_id": _character_id(),
			"character_name": _online.get_display_name(),
			"realm": _online.get_realm(),
			"zone_id": zone_id})
	if int(r.get("code", -1)) != 0:
		return {"ok": false, "stage": STAGE_TICKET, "code": int(r["code"]),
				"error": "join_zone(%s): %s" % [zone_id, _rpc_error(r, "join_zone")]}
	var data: Dictionary = r.get("data") if r.get("data") != null else {}
	var ticket: String = str(data.get("ticket", ""))
	var host: String = str(data.get("host", ""))
	var port: int = int(data.get("port", 0))
	if ticket.is_empty() or host.is_empty() or port <= 0 \
			or str(data.get("zone_id", "")) != zone_id:
		return {"ok": false, "stage": STAGE_TICKET, "code": 0,
				"error": "join_zone devolvió destino inválido: %s" % JSON.stringify(data)}
	return {"ok": true, "stage": STAGE_TICKET, "zone_id": zone_id,
			"host": host, "port": port, "ticket": ticket}


# --- Flow lifecycle ----------------------------------------------------------

## Takes the switch operation: rejects a concurrent switch (double click,
## rapid second attempt) and stamps the op every later step re-checks.
## Returns [code]{ok, op, error}[/code].
func begin_flow() -> Dictionary:
	if _busy:
		return {"ok": false, "op": _op, "stage": STAGE_FAILED,
				"error": "conmutación ya en curso"}
	_busy = true
	_op += 1
	return {"ok": true, "op": _op, "stage": STAGE_SWITCHING, "error": ""}


## Releases the operation after a failure before begin_switch (save or
## ticket failed: no session swap ever started).
func fail_flow(stage: String, error_text: String) -> Dictionary:
	_busy = false
	_emit_stage(stage, error_text)
	return {"ok": false, "stage": stage, "op": _op, "error": error_text}


## Releases the operation without a result (single-zone skip, test teardown).
func cancel_flow() -> void:
	_busy = false


## Starts the session swap on [param zone_id]; the old zone keeps its
## connection until the new one spawns (OnlineMain sends the LEAVE from
## _on_local_spawned). [param op] must be the value of the begin_flow that
## authorized this attempt.
func begin_switch(op: int, host: String, port: int, ticket: PackedByteArray,
		zone_id: String) -> Dictionary:
	if not _busy or op != _op:
		return {"ok": false, "stage": STAGE_FAILED, "op": _op, "stale": true,
				"error": "operación de conmutación obsoleta"}
	var old_id: int = _online._client.get_instance_id() \
			if is_instance_valid(_online._client) else 0
	_emit_stage(STAGE_SWITCHING, zone_id)
	var err: String = _online.begin_zone_switch(host, port, ticket, zone_id)
	if err != "":
		_busy = false
		_emit_stage(STAGE_FAILED, err)
		return {"ok": false, "stage": STAGE_FAILED, "op": _op, "error": err}
	_pending_old_id = old_id
	return {"ok": true, "stage": STAGE_SWITCHING, "op": _op, "error": "",
			"old_client_id": old_id}


## Waits for the target zone to welcome and spawn us (or for the abort),
## then releases the operation. On timeout the switch is aborted and the old
## session restored, exactly like a rejection would.
func await_switch(op: int, timeout_s: float = SWITCH_TIMEOUT_S) -> Dictionary:
	if not _busy or op != _op:
		return {"ok": false, "stage": STAGE_FAILED, "op": _op, "stale": true,
				"error": "operación de conmutación obsoleta"}
	var tree: SceneTree = _online.get_tree()
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while Time.get_ticks_msec() / 1000.0 < deadline:
		if op != _op:
			# A newer flow superseded this one: its state is not ours to touch.
			return {"ok": false, "stage": STAGE_FAILED, "op": _op, "stale": true,
					"error": "operación de conmutación obsoleta"}
		if not str(_online._zone_switch_error).is_empty() \
				and not _online._switching:
			var reason: String = str(_online._zone_switch_error)
			_busy = false
			_emit_stage(STAGE_FAILED, reason)
			return {"ok": false, "stage": STAGE_FAILED, "op": op, "error": reason}
		if is_instance_valid(_online._client) \
				and _online._client.get_instance_id() != _pending_old_id \
				and _online._client.get_state() == NetClient.State.IN_WORLD \
				and not _online._switching:
			_busy = false
			_emit_stage(STAGE_DONE, str(_online._zone_id))
			return {"ok": true, "stage": STAGE_DONE, "op": op, "error": "",
					"zone_id": str(_online._zone_id)}
		await tree.process_frame
	# Timeout: abort so the old session is restored (never a half switch).
	_online._abort_zone_switch("timeout de conmutación (%.0f s)" % timeout_s)
	var reason: String = str(_online._zone_switch_error)
	_busy = false
	_emit_stage(STAGE_FAILED, reason)
	return {"ok": false, "stage": STAGE_FAILED, "op": op, "error": reason,
			"timeout": true}


## The whole player-facing switch: barrier → ticket → swap → spawn. The
## menu calls this; the E2E driver composes the same steps around its
## rollback probes (fault injection stays test-side).
func switch_zone(zone_id: String) -> Dictionary:
	var started: Dictionary = begin_flow()
	if not started["ok"]:
		return started
	_emit_stage(STAGE_SAVING, zone_id)
	var barrier: Dictionary = await save_barrier()
	if not barrier["ok"]:
		fail_flow(STAGE_FAILED, str(barrier["error"]))
		return barrier
	_emit_stage(STAGE_TICKET, zone_id)
	var ticket: Dictionary = await request_ticket(zone_id)
	if not ticket["ok"]:
		fail_flow(STAGE_FAILED, str(ticket["error"]))
		return ticket
	var begun: Dictionary = begin_switch(int(started["op"]),
			str(ticket["host"]), int(ticket["port"]),
			str(ticket["ticket"]).to_utf8_buffer(), zone_id)
	if not begun["ok"]:
		return begun
	return await await_switch(int(started["op"]))


## After a failed switch: whether the old session is gone too (its zone
## died or the restored client is dead) — the menu then offers relogin or
## a new zone choice instead of pretending the old session is fine.
func old_session_lost() -> bool:
	if _online._switching:
		return false
	var client: NetClient = _online._client
	if client == null or not is_instance_valid(client):
		return true
	var state: NetClient.State = client.get_state()
	return state != NetClient.State.IN_WORLD and state != NetClient.State.WELCOMED \
			and state != NetClient.State.READY_SENT


## true when the registry no longer reports the session's zone as live. The
## socket can still look alive while the zone is gone — UDP silence has no
## client-side timeout — and that is exactly when the player is stuck and
## needs the way back. No registry answer is NOT proof (join_zone decides).
func old_zone_unreachable() -> bool:
	if _online == null:
		return false
	var current: String = str(_online._zone_id)
	if current.is_empty():
		return false
	var result: Dictionary = await list_zones()
	if not bool(result.get("ok", false)):
		return false
	for zone: Dictionary in result["zones"]:
		if str(zone.get("zone_id", "")) == current:
			return str(zone.get("status", "")) != "live"
	return true


func _rpc_error(r: Dictionary, id: String) -> String:
	if str(r.get("error", "")) != "":
		return str(r["error"])
	return "%s con código %d" % [id, int(r.get("code", -1))]
