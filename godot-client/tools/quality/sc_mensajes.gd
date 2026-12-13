extends RefCounted
## Quality capture bench, server messages (TEC-57; scenario of online_driver.gd).
##
## In a real session: the server's debug command 44 [code]notice_test[/code] sends the player a test NOTICE and a test
## system line (NOTICE with the CHAT code), and the HUD paints them. Then a raw protocol 7 client says HELLO to the
## real server, which answers its pre-version REJECT (fixed English text, no block); that real REJECT goes through
## the client's own rejection path, so the screen is the one a player turned away would see.

var d: Variant
var _raw_transport: NetTransport = null
var _reject_bytes: PackedByteArray = PackedByteArray()


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	await d.wait(2.0)
	d.cmd(NetProtocol.DEBUG_NOTICE_TEST)
	await d.wait(1.2)
	await d.shot("mensajes/aviso_y_linea_sistema.png", "HUD after debug command 44: the test NOTICE and the system line in the chat",
			"send_debug_command(DEBUG_NOTICE_TEST)")
	await _real_reject()


# A v7 HELLO to the same server: the REJECT bytes are the ones the server really sends.
func _real_reject() -> void:
	var port: int = 0
	for a: String in OS.get_cmdline_user_args():
		if a.begins_with("--connect="):
			port = int(a.trim_prefix("--connect=").get_slice(":", 1))
	_raw_transport = NetTransport.new()
	d.root.add_child(_raw_transport)
	_raw_transport.peer_authenticating.connect(func(peer_id: int) -> void:
		var hello := NetMessages.Hello.new()
		hello.protocol_version = 7
		hello.realm = NetProtocol.Realm.VARDHEIM
		hello.display_name = "Viejo"
		_raw_transport.send_auth(peer_id, hello.encode()))
	_raw_transport.auth_received.connect(func(_peer_id: int, bytes: PackedByteArray) -> void:
		_reject_bytes = bytes)
	_raw_transport.connect_to("127.0.0.1", port, 2000)
	var tick: int = 0
	var end: int = Time.get_ticks_msec() + 8000
	while _reject_bytes.is_empty() and Time.get_ticks_msec() < end:
		await d.process_frame
		tick += 1
		_raw_transport.poll(tick)
		_raw_transport.flush()
	var reject: NetMessages.Reject = NetMessages.Reject.decode(_reject_bytes)
	if reject == null:
		d.note("no REJECT arrived for the protocol 7 HELLO")
		return
	d.note("real REJECT: result %d, %d bytes, text '%s', block %s" % [reject.result, _reject_bytes.size(),
			reject.text, str(reject.block)])
	d.main._on_rejected(reject.result, reject.text)
	await d.wait(1.5)
	await d.shot("mensajes/rechazo_version.png", "screen after the REJECT VERSION that the real server sent to a protocol 7 client",
			"raw v7 HELLO, real bytes, OnlineMain._on_rejected")
