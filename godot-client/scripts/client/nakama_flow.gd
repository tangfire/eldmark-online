class_name NakamaFlow
extends RefCounted
## Nakama control-plane flow for the Go Zone: device authentication plus the
## [code]join_zone[/code] RPC, which returns the zone endpoint and a short-lived
## HMAC ticket. On success the [ClientConfig] carries everything
## [GoZoneTransport] needs (address, port, ticket bytes).
## [br]
## Uses the official Nakama Godot SDK addon (addons/com.heroiclabs.nakama).

## Nakama server key of the local stack (Nakama's default for development).
const SERVER_KEY: String = "defaultkey"

## Default HTTP port of the workspace Nakama (host HTTP 8450).
const DEFAULT_PORT: int = 8450

## Client/session/node of the last successful join, kept so later phases
## (the E2E progression flow) can call RPCs after join() returned: the
## HTTP adapter lives inside the Nakama node, so it must not be freed
## while last_client is still in use (the next join frees the previous one).
static var last_client: NakamaClient = null
static var last_session: NakamaSession = null
static var last_nakama: Node = null
## Address of the last join (host, port): what a rebuilt client dials when
## the join's node is already gone (M6-1A: shared by every RPC caller).
static var last_host: String = ""
static var last_port: int = DEFAULT_PORT


## Authenticates the device and fills [param config] from join_zone.
## [param host_node] is in the tree: the SDK's HTTP adapter needs it (the
## project declares no autoloads on purpose, tests/test_architecture.gd).
## Returns "" on success or a human-readable error.
static func join(config: ClientConfig, host_node: Node) -> String:
	var host: String = config.nakama_address
	var port: int = DEFAULT_PORT
	var colon: int = host.rfind(":")
	if colon > 0:
		port = int(host.substr(colon + 1))
		host = host.substr(0, colon)
	if host.is_empty():
		return "NakamaFlow: --nakama vacío"
	last_host = host
	last_port = port
	var nakama: Node = load("res://addons/com.heroiclabs.nakama/Nakama.gd").new()
	host_node.add_child(nakama)
	var client: NakamaClient = nakama.create_client(SERVER_KEY, host, port, "http")
	var result: String = await _run(client, config)
	if result != "":
		# Deferred: the SDK's HTTP adapter may still be unwinding its signal chain.
		nakama.call_deferred("free")
		return result
	# Success: retain the node for later RPC phases (the client's HTTP
	# adapter lives inside it); free the previous join's node instead.
	if last_nakama != null and is_instance_valid(last_nakama) and last_nakama != nakama:
		last_nakama.call_deferred("free")
	last_nakama = nakama
	return result


static func _run(client: NakamaClient, config: ClientConfig) -> String:
	var host: String = config.nakama_address
	var port: int = DEFAULT_PORT
	var colon: int = host.rfind(":")
	if colon > 0:
		port = int(host.substr(colon + 1))
		host = host.substr(0, colon)

	var device_id: String = config.device_id
	if device_id.is_empty():
		device_id = _load_or_create_device_id()
	var session: NakamaSession = await client.authenticate_device_async(device_id)
	if session == null:
		return "NakamaFlow: device auth sin respuesta (%s:%d)" % [host, port]
	if session.is_exception():
		return "NakamaFlow: device auth falló: %s" % str(session.get_exception())


	# The zone keys sessions by character id: derive a stable per-player id so
	# two clients on one machine do not evict each other.
	var character_id: String = "char-" + config.display_name
	var payload: Dictionary = {
		"character_id": character_id,
		"character_name": config.display_name,
		# Creation/completion intent (M6-2A): validated server-side against
		# the open realms; a persisted realm wins and is never overwritten.
		"realm": int(config.realm),
	}
	# M6-1: pin the join to a target zone when one was requested (initial
	# --zone= or a switch); empty lets the control plane allocate.
	if not config.zone_id.is_empty():
		payload["zone_id"] = config.zone_id
	var resp = await client.rpc_async(session, "join_zone", JSON.stringify(payload))
	if resp == null:
		return "NakamaFlow: join_zone sin respuesta"
	if resp.is_exception():
		return "NakamaFlow: join_zone falló: %s" % str(resp.get_exception())
	var inner: Variant = JSON.parse_string(str(resp.payload))
	if typeof(inner) != TYPE_DICTIONARY:
		return "NakamaFlow: join_zone payload ilegible: %s" % str(resp.payload)
	var ticket: String = str(inner.get("ticket", ""))
	var zone_host: String = str(inner.get("host", ""))
	var zone_port: int = int(inner.get("port", 0))
	var zone_id: String = str(inner.get("zone_id", ""))
	if ticket.is_empty() or zone_host.is_empty() or zone_port <= 0 or zone_id.is_empty():
		return "NakamaFlow: join_zone incompleto: %s" % str(resp.payload)

	config.address = zone_host
	config.port = zone_port
	config.ticket = ticket.to_utf8_buffer()
	config.use_go_zone = true
	# Remember the zone we are in: reconnects must return to the same
	# instance (the original's LastZoneID preference, simplified).
	config.zone_id = zone_id
	# Expose the live client/session for later RPC phases (E2E progression).
	NakamaFlow.last_client = client
	NakamaFlow.last_session = session
	return ""


## Calls a Nakama RPC over the retained session and returns the parsed inner
## payload with the gRPC outcome: [code]{data, code, error}[/code] — data is
## null unless code is 0, error carries a client-side diagnostic (no session,
## no answer, unreadable payload) for the caller to report. [param host_node]
## hosts the rebuilt client when the join's node is already gone (the HTTP
## adapter lives inside that node). One real path for the E2E driver, the
## zone-switch flow and any future RPC user (M6-1A).
static func rpc(id: String, payload: Dictionary, host_node: Node) -> Dictionary:
	var session: NakamaSession = last_session
	if session == null:
		return {"data": null, "code": -1, "error": "sin sesión Nakama para " + id}
	var client: NakamaClient = last_client
	if client == null or not is_instance_valid(client) \
			or not is_instance_valid(last_nakama):
		client = rebuild_client(host_node)
		if client == null:
			return {"data": null, "code": -1, "error": "sin cliente Nakama para " + id}
	var resp = await client.rpc_async(session, id, JSON.stringify(payload))
	if resp == null:
		return {"data": null, "code": -1, "error": id + " sin respuesta"}
	if resp.is_exception():
		var exc = resp.get_exception()
		# server_error carries the RPC's own message (the server-side
		# contract, M6-2A): additive, existing callers keep reading "error".
		return {"data": null, "code": int(exc.grpc_status_code), "error": "",
				"server_error": str(exc.message)}
	var inner: Variant = JSON.parse_string(str(resp.payload))
	if typeof(inner) != TYPE_DICTIONARY:
		return {"data": null, "code": -1,
				"error": "%s payload ilegible: %s" % [id, str(resp.payload)]}
	return {"data": inner, "code": 0, "error": ""}


## Creates a fresh Nakama client on a new node under [param host_node] when
## the join's node is gone; the retained session token is reused.
static func rebuild_client(host_node: Node) -> NakamaClient:
	if last_host.is_empty() or host_node == null or not is_instance_valid(host_node):
		return null
	var node: Node = load("res://addons/com.heroiclabs.nakama/Nakama.gd").new()
	host_node.add_child(node)
	var client: NakamaClient = node.create_client(SERVER_KEY, last_host, last_port, "http")
	last_nakama = node
	last_client = client
	print("[NakamaFlow] Cliente Nakama reconstruido en un nodo nuevo")
	return client


## Stable device id in user:// so the Nakama account survives restarts.
static func _load_or_create_device_id() -> String:
	const path: String = "user://nakama_device_id.txt"
	if FileAccess.file_exists(path):
		var file := FileAccess.open(path, FileAccess.READ)
		if file != null:
			var stored: String = file.get_text().strip_edges()
			file.close()
			if not stored.is_empty():
				return stored
	var generated: String = "godot-%s" % hex_id()
	var file := FileAccess.open(path, FileAccess.WRITE)
	if file != null:
		file.store_string(generated)
		file.close()
	return generated


## 128-bit random hex id (device identifier, not a secret).
static func hex_id() -> String:
	var bytes := PackedByteArray()
	bytes.resize(16)
	for i in 16:
		bytes[i] = randi() & 0xFF
	var out := ""
	for b in bytes:
		out += "%02x" % b
	return out
