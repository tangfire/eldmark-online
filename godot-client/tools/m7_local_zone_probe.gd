extends SceneTree
## M7-03 §B local transport probe: a real Godot headless client using the
## production GoZoneTransport + NetClient against an independent cmd/go-zone
## process, authenticated with a normal HMAC join ticket (the zone verifies
## signature/zone/expiry/realm/nonce exactly like production). No Nakama or
## Docker is involved; this validates the client UDP transport layer locally
## and is not a substitute for the real two-window graphical acceptance.

var _host: String = "127.0.0.1"
var _port: int = 24700
var _ticket: String = ""
var _name: String = "GodotProbe"
var _realm: int = 1
var _hold_ms: int = 2500
var _event_batch: bool = false

var _client: NetClient = null
var _transport: GoZoneTransport = null
var _controller: LocalPlayerController = null
var _world_root: Node3D = null
var _started: bool = false
var _welcomed: bool = false
var _spawned: bool = false
var _spawned_at_ms: int = 0
var _events: int = 0
var _last_tick: int = 0
var _snapshot_updates: int = 0
var _zone_id: String = ""
var _error: String = ""
var _start_ms: int = 0
var _done: bool = false


func _init() -> void:
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--host="):
			_host = arg.trim_prefix("--host=")
		elif arg.begins_with("--port="):
			_port = int(arg.trim_prefix("--port="))
		elif arg.begins_with("--ticket="):
			_ticket = arg.trim_prefix("--ticket=")
		elif arg.begins_with("--name="):
			_name = arg.trim_prefix("--name=")
		elif arg.begins_with("--realm="):
			_realm = int(arg.trim_prefix("--realm="))
		elif arg.begins_with("--hold-ms="):
			_hold_ms = int(arg.trim_prefix("--hold-ms="))
		elif arg == "--event-batch":
			_event_batch = true


func _start() -> void:
	_transport = GoZoneTransport.new()
	if _event_batch:
		_transport.preferred_protocol_version = GoProtocol.VERSION_V4
	_transport.name = "NetTransport"
	root.add_child(_transport)
	_controller = LocalPlayerController.new()
	root.add_child(_controller)
	_client = NetClient.new()
	root.add_child(_client)
	_world_root = Node3D.new()
	root.add_child(_world_root)
	_client.welcomed.connect(_on_welcomed)
	_client.local_spawned.connect(_on_local_spawned)
	_client.rejected.connect(_on_rejected)
	_client.disconnected.connect(_on_disconnected)
	_client.combat_event.connect(_on_combat_event)
	var config := ClientConfig.new()
	config.mode = ClientConfig.Mode.ONLINE
	config.address = _host
	config.port = _port
	config.use_go_zone = true
	config.realm = _realm
	config.display_name = _name
	config.character_id = 1
	config.go_event_batch = _event_batch
	config.ticket = _ticket.to_utf8_buffer()
	var err: Error = _client.start(config, _transport, _controller)
	if err != OK:
		_fail("client.start error=%d" % err)
	else:
		_started = true
		_start_ms = Time.get_ticks_msec()


func _on_welcomed(welcome: NetMessages.Welcome) -> void:
	_welcomed = true
	_zone_id = welcome.zone_id
	print("GODOT_GO_ZONE_PROBE_WELCOME zone_id=%s tick_rate=%d" % [welcome.zone_id, welcome.tick_rate])
	_client.notify_zone_ready(_world_root)


func _on_local_spawned(_character: PlayerCharacter) -> void:
	if not _spawned:
		_spawned = true
		_spawned_at_ms = Time.get_ticks_msec()
		print("GODOT_GO_ZONE_PROBE_SPAWN ok")


func _on_rejected(code: int, text: String) -> void:
	_fail("rejected code=%d text=%s" % [code, text])


func _on_disconnected(text: String) -> void:
	if not _done:
		_fail("disconnected before probe end: %s" % text)


func _on_combat_event(_event: NetMessages.EntityEvent, _own: bool) -> void:
	_events += 1


func _fail(reason: String) -> void:
	if _done:
		return
	_done = true
	_error = reason
	print("GODOT_GO_ZONE_PROBE_FAIL %s" % _error)
	quit(1)


func _process(_delta: float) -> bool:
	if _done:
		return true
	if not _started:
		if _ticket.is_empty():
			_fail("missing --ticket")
			return true
		_start()
		return false
	var now: int = Time.get_ticks_msec()
	if _client != null:
		var tick: int = _client.get_last_snapshot_tick()
		if tick != _last_tick:
			_last_tick = tick
			_snapshot_updates += 1
	if _spawned and now - _spawned_at_ms >= _hold_ms:
		_done = true
		if _last_tick <= 0:
			_fail("no snapshots received after spawn")
			return true
		if _zone_id != "vado_gris":
			_fail("unexpected welcome zone=%s" % _zone_id)
			return true
		var pinfo: Dictionary = _transport.get_go_protocol_info() if _transport != null else {}
		print("GODOT_GO_ZONE_PROBE_PROTOCOL %s" % JSON.stringify(pinfo))
		print("GODOT_GO_ZONE_PROBE_OK zone=%s spawned=%s snapshot_tick=%d snapshot_updates=%d events=%d elapsed_ms=%d" % [
			_zone_id, str(_spawned), _last_tick, _snapshot_updates, _events, now - _start_ms])
		_client.leave()
		quit(0)
		return true
	if now - _start_ms > 15000:
		_fail("timeout waited=%dms welcomed=%s spawned=%s tick=%d" % [now - _start_ms, str(_welcomed), str(_spawned), _last_tick])
		return true
	return false
