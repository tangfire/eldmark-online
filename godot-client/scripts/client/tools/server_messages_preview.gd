class_name ServerMessagesPreview
extends Control
## Preview of the server messages of protocol 8 (TEC-57; development tool, client only): a test NOTICE and a test
## system line in the chat box, and a REJECT in the connection notice, each one written to bytes, decoded and rendered by
## [ServerMessageText] exactly as the client does with what the server sends.
## [br][br]
## Usage (needs a window: the [code]--headless[/code] renderer draws nothing):
## [codeblock]
## godot --path . res://scenes/tests/server_messages_preview.tscn -- --shots=<folder> [--locale=en|es]
## [/codeblock]
## It saves [code]notice.png[/code] (the chat with both lines) and [code]reject.png[/code] and quits. Until TEC-58 to TEC-60 move
## the senders to the catalog every message is [code]legacy.text[/code], so both languages show the same Spanish text.

## Texts of the server's [code]notice_test[/code] debug command (the same as [constant ZoneCommands.TEST_NOTICE_TEXT]).
const TEST_NOTICE_TEXT: String = "Aviso de prueba del servidor."
const TEST_SYSTEM_TEXT: String = "Línea de sistema de prueba."
const TEST_REJECT_TEXT: String = "Tu cuenta está suspendida"
const BACKGROUND_COLOR: Color = Color(0.2, 0.27, 0.24, 1.0)
const SETTLE_FRAMES: int = 8

var _chat: ChatBox = null
var _client: PreviewClient = null
var _notice: ConnectionNotice = null
var _shots_dir: String = ""


## Client without a connection: only its signals are used.
class PreviewClient:
	extends NetClient

	var preview_config: ClientConfig = ClientConfig.new()

	func get_config() -> ClientConfig:
		return preview_config


func _ready() -> void:
	InputBindings.ensure_defaults()
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--shots="):
			_shots_dir = arg.trim_prefix("--shots=")
	set_anchors_preset(Control.PRESET_FULL_RECT)
	var background := ColorRect.new()
	background.color = BACKGROUND_COLOR
	background.mouse_filter = Control.MOUSE_FILTER_IGNORE
	add_child(background)
	background.set_anchors_preset(Control.PRESET_FULL_RECT)
	_client = PreviewClient.new()
	_client.preview_config.display_name = "Ana"
	_client.preview_config.realm = NetProtocol.Realm.VARDHEIM
	add_child(_client)
	_chat = ChatBox.new()
	_chat.name = "Chat"
	add_child(_chat)
	_chat.bind(_client, null, null)
	_notice = ConnectionNotice.new()
	_notice.name = "ConnectionNotice"
	add_child(_notice)
	_notice.visible = false
	if not _shots_dir.is_empty():
		_run_shots.call_deferred()


## The preview's chat box.
func get_chat() -> ChatBox:
	return _chat


## The connection notice.
func get_connection_notice() -> ConnectionNotice:
	return _notice


## Sends the chat box a NOTICE with [param code] and [param text] the way the wire does: encoded, decoded and emitted.
func feed_notice(code: int, text: String) -> void:
	var sent := NetMessages.Notice.new()
	sent.code = code
	sent.text = text
	var received: NetMessages.Notice = NetMessages.Notice.decode(sent.encode())
	if received != null:
		_client.notice_received.emit(received.code, received.block)


## Shows the connection notice for a REJECT with a message block, written to bytes and decoded.
func show_reject(text: String) -> void:
	var sent := NetMessages.Reject.new()
	sent.result = NetProtocol.Result.BANNED
	sent.text = "Account suspended"
	sent.block = ServerMessages.legacy(text)
	var received: NetMessages.Reject = NetMessages.Reject.decode(sent.encode())
	if received == null:
		return
	var shown: String = ServerMessageText.render(received.block) if received.block != null else received.text
	_notice.show_notice(ConnectionNotice.Kind.LOST, shown, true, false)


func _run_shots() -> void:
	DirAccess.make_dir_recursive_absolute(_shots_dir)
	feed_notice(NetProtocol.NoticeCode.INFO, TEST_NOTICE_TEXT)
	feed_notice(NetProtocol.NoticeCode.CHAT, TEST_SYSTEM_TEXT)
	_chat.set_tab(5)
	await _settle()
	await _capture("notice.png")
	_chat.set_tab(0)
	show_reject(TEST_REJECT_TEXT)
	await _settle()
	await _capture("reject.png")
	print("[ServerMessagesPreview] Capturas en %s (idioma %s)" % [_shots_dir, L10n.language()])
	get_tree().quit()


func _settle() -> void:
	for _i: int in SETTLE_FRAMES:
		await get_tree().process_frame


func _capture(file_name: String) -> void:
	await RenderingServer.frame_post_draw
	var image: Image = get_viewport().get_texture().get_image()
	if image == null or image.is_empty():
		push_warning("[ServerMessagesPreview] Sin imagen: hace falta una ventana (no --headless).")
		return
	var error: Error = image.save_png(_shots_dir.path_join(file_name))
	if error != OK:
		push_warning("[ServerMessagesPreview] No se pudo guardar %s (%s)" % [file_name, error_string(error)])
