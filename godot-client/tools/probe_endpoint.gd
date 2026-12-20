class_name ProbeEndpoint
extends RefCounted
## In-process stand-in for one zone's /party_status endpoint
## (M6-2C-03 §4.2 honest scope): Nakama's status ticker pulls it for
## real; the sample list is updated by the probe as characters move.
## [br][br]
## [b]M6-2C-04 E:[/b] the handler must VALIDATE the request — request
## line, Content-Length, a fully-read body and parseable JSON — before
## answering200 and counting a pull. A partial body, a wrong length or
## garbage is answered with4xx and never counted, so a broken pull can
## never masquerade as a healthy zone.

var zone_id: String = ""
## The ZONE_TICKET_KEY: validates /chat_peers queries exactly like the
## real zone (HMAC over "chatpeers|ref|channel|ts", ±60 s window).
var key: String = ""
## The character this zone holds: sender_found answers true only for
## it ("" = accept any, the pre-chat_peers default).
var expected_ref: String = ""
## Valid /chat_peers queries answered200 (the zone-route half of the
## say/zone chat path, M6-2C-05 §6).
var peer_queries: int = 0
## Instance version served on every pull — it must equal the gen the
## probe's presence reports for THIS zone: Nakama's Apply gate drops
## any payload older than the confirmed instance (M6-2C-05 finding5).
var gen: int = 1
## The address Nakama dials to reach us. Loopback by default; a
## containerized Nakama must advertise the host-gateway name instead —
## its own127.0.0.1 is the container, not this machine (M6-2C-05 §4).
var advertise_host: String = "127.0.0.1"
var server: TCPServer = null
var port: int = 0
var samples: Array = []
var seq: int = 0
## Valid pulls answered with200 (invalid requests are NOT counted).
var pulls: int = 0
## Requests rejected with4xx (malformed / incomplete / wrong length).
var rejects: int = 0
## Answered connections awaiting the client's close (the response says
## Connection: close; the client reads to completeness and goes away —
## the sweep frees them on the next pump, never blocking the loop).
var _pending: Array = []


## Starts listening on an ephemeral port. Returns the ADVERTISED
## "host:port" address, or "" on failure. bind_host selects the local
## interface ("0.0.0.0" when a container must reach us); MUST be called
## before the pump loop starts — the ticker never gets an
## un-listening endpoint.
func start(bind_host: String = "127.0.0.1") -> String:
	server = TCPServer.new()
	if server.listen(0, bind_host) != OK:
		server = null
		return ""
	port = server.get_local_port()
	return url()


func url() -> String:
	return "%s:%d" % [advertise_host, port]


## true once the endpoint is listening (start() succeeded).
func is_ready() -> bool:
	return server != null and port > 0


## Stops accepting and frees the listener and every answered
## connection (probe exit / error / watchdog).
func close() -> void:
	_pending.clear() # last refs → destructors close the sockets
	if server != null:
		server.stop()
		server = null
	port = 0


func set_sample(ref: String, health_q: int, x: float) -> void:
	seq += 1
	var next: Array = []
	for sample: Dictionary in samples:
		if str(sample.get("CharRef", "")) != ref:
			next.append(sample)
	next.append({"CharRef": ref, "HealthQ": health_q, "Stamina": 200,
			"Status": 0, "X": x, "Y": 0.0, "Z": 0.0, "Seq": seq})
	samples = next


func clear_sample(ref: String) -> void:
	var next: Array = []
	for sample: Dictionary in samples:
		if str(sample.get("CharRef", "")) != ref:
			next.append(sample)
	samples = next


## Accepts every pending connection and answers it (the pull cadence
## is Nakama's; this only ever answers, never initiates) and frees the
## connections whose client has closed (dropping the last reference
## closes the socket — no method call on a dead peer, no engine error).
func pump() -> void:
	if server == null:
		return
	for peer: Variant in _pending.duplicate():
		var pending_peer: StreamPeerTCP = peer
		pending_peer.poll()
		if pending_peer.get_status() != StreamPeerTCP.STATUS_CONNECTED:
			_pending.erase(pending_peer) # last ref → destructor closes
	while server.is_connection_available():
		var peer: StreamPeerTCP = server.take_connection()
		if peer != null:
			_handle(peer)


func _handle(peer: StreamPeerTCP) -> void:
	peer.set_no_delay(true)
	var buf: PackedByteArray = PackedByteArray()
	var header_end: int = -1
	var need: int = -1
	var deadline: int = Time.get_ticks_msec() + 2000
	while Time.get_ticks_msec() < deadline:
		peer.poll()
		# status FIRST: get_data/get_available_bytes on a dead peer
		# logs an engine error (which fails the test run)
		if peer.get_status() != StreamPeerTCP.STATUS_CONNECTED:
			break
		var available: int = peer.get_available_bytes()
		if available > 0:
			var got: Array = peer.get_data(available)
			if got[0] == OK:
				buf.append_array(got[1])
		if header_end < 0:
			header_end = _header_end(buf)
			if header_end >= 0:
				need = _content_length(buf, header_end)
		if header_end >= 0 and need < 0:
			break # headers done, no Content-Length: nothing to wait for
		if header_end >= 0 and need >= 0 and buf.size() >= header_end + 4 + need:
			break
	# Validate BEFORE counting (E): a partial body, a wrong length, a
	# bad request line or an unparseable body is answered4xx and never
	# counts as a healthy pull.
	if header_end < 0 or need < 0 or buf.size() < header_end + 4 + need:
		_reject(peer, "incomplete request")
		return
	var head_text: String = buf.slice(0, header_end).get_string_from_utf8()
	var route: String = ""
	if head_text.begins_with("POST /party_status HTTP/1."):
		route = "party_status"
	elif head_text.begins_with("POST /chat_peers HTTP/1."):
		route = "chat_peers"
	else:
		_reject(peer, "bad request line")
		return
	var body_text: String = buf.slice(header_end + 4, header_end + 4 + need) \
			.get_string_from_utf8()
	# JSON.new().parse reports WITHOUT logging (JSON.parse_string pushes
	# an engine error, which the test runner would fail the run on)
	var parser := JSON.new()
	if parser.parse(body_text) != OK or not (parser.data is Dictionary):
		_reject(peer, "bad json body")
		return
	if route == "chat_peers":
		_answer_chat_peers(peer, parser.data)
		return
	pulls += 1
	_reply(peer, JSON.stringify({"zone_id": zone_id, "gen": gen,
			"ts": int(Time.get_unix_time_from_system()), "samples": samples}))


## The zone-route half of chat_send's say/zone path: Nakama asks who
## this zone holds; a bad signature or a foreign sender is answered4xx
## / sender_found=false exactly like the real zone's VerifyChatPeers.
func _answer_chat_peers(peer: StreamPeerTCP, query: Dictionary) -> void:
	var sender: String = str(query.get("sender_ref", ""))
	var channel: int = int(query.get("channel", -1))
	var ts: int = int(query.get("ts", 0))
	var sig: String = str(query.get("sig", ""))
	var now: int = int(Time.get_unix_time_from_system())
	if sender.is_empty() or channel < 0 or sig.is_empty() \
			or abs(now - ts) > 60:
		_reject(peer, "bad chat_peers query")
		return
	var expect: String = ProbeRpc.hmac_sha256_base64url(key.to_utf8_buffer(),
			"chatpeers|%s|%d|%d" % [sender, channel, ts])
	if sig != expect:
		_reject(peer, "bad chat_peers signature")
		return
	peer_queries += 1
	var found: bool = expected_ref.is_empty() or sender == expected_ref
	_reply(peer, JSON.stringify({"tick": 0, "sender_found": found,
			"peers": []}))


## One valid200 answer; the connection stays open for the client to
## read to completeness and the sweep frees it on the next pump.
func _reply(peer: StreamPeerTCP, body: String) -> void:
	var head: String = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n" + \
			"Content-Length: %d\r\nConnection: close\r\n\r\n" % body.to_utf8_buffer().size()
	if peer.get_status() == StreamPeerTCP.STATUS_CONNECTED:
		peer.put_data((head + body).to_utf8_buffer())
	_pending.append(peer)


## Answers4xx for an invalid request (never counted as a pull) and
## hands the connection to the sweep.
func _reject(peer: StreamPeerTCP, reason: String) -> void:
	rejects += 1
	var body: String = reason
	var head: String = "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain\r\n" + \
			"Content-Length: %d\r\nConnection: close\r\n\r\n" % body.to_utf8_buffer().size()
	if peer.get_status() == StreamPeerTCP.STATUS_CONNECTED:
		peer.put_data((head + body).to_utf8_buffer())
	_pending.append(peer)


func _header_end(buf: PackedByteArray) -> int:
	for i: int in range(buf.size() - 3):
		if buf[i] == 13 and buf[i + 1] == 10 and buf[i + 2] == 13 and buf[i + 3] == 10:
			return i
	return -1


## The declared body length, or -1 when the header is absent — the
## distinction matters: no Content-Length is an invalid request, not a
## zero-length one (E).
func _content_length(buf: PackedByteArray, header_end: int) -> int:
	var head: String = buf.slice(0, header_end).get_string_from_utf8().to_lower()
	for line: String in head.split("\r\n"):
		if line.begins_with("content-length:"):
			var value: int = int(line.substr(15).strip_edges())
			return value if value >= 0 else -1
	return -1
