class_name QuestSharePrompt
extends PanelContainer
## Quest share prompt (M6-2C-03 §3, social.md §3.3): "%s te ofrece la misión %s" (Ana offers you the
## quest ...), the seconds remaining and the keys to accept and decline ([code]quest_share_accept[/code]
## and [code]quest_share_decline[/code], with the real key's glyph). It is visible while [PartyState] holds
## any live share offer, the oldest first; with more than one it says how many more there are.
## [br][br]
## Responding sends quest_share_respond ([method PartyLink.send_share_response]); the card leaves on the
## server's CONFIRMED answer, on its cancellation (expired / superseded / answered) or on its own wall-clock
## deadline — a temporary failure keeps it for a retry. Shares are transient: the reconnect snapshot does not
## carry them (a missed one is simply re-offered by the sender).
## [br][br]
## Its keys are its OWN ([code]quest_share_accept[/code] / [code]quest_share_decline[/code] — the invitation
## keeps Y/N), so both prompts can be on screen at once without one press answering both. Like
## [PartyInvitePrompt] they are handled with the prompt in view, in [method Node._unhandled_input], and never
## while another piece of the UI holds the cursor ([method CameraRig.is_ui_holding_cursor]: the social menu,
## the map, the settings, the chat line...). The prompt takes no input of its own — it grabs no focus and no
## cursor, so closing any window never leaves the game input captured.
## [br][br]
## Client only.

const TEXT_OFFERS: String = "%s te ofrece la misión %s"
const TEXT_MORE: String = " (+%d más)"
const TEXT_SECONDS: String = "%d s"
const TEXT_ACCEPT: String = "Aceptar"
const TEXT_DECLINE: String = "Rechazar"

var _party: PartyState = null
var _client: NetClient = null
var _camera_rig: CameraRig = null
# Who may hold the cursor without the keys ceasing to be handled (the death screen, via the HUD).
var _allowed_holder: Object = null
var _title: Label = null
var _timer: Label = null
var _accept_glyph: UIKeyGlyph = null
var _decline_glyph: UIKeyGlyph = null


func _init() -> void:
	theme_type_variation = &"DebugPanel"
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	var column := VBoxContainer.new()
	column.mouse_filter = Control.MOUSE_FILTER_IGNORE
	column.add_theme_constant_override(&"separation", 4)
	add_child(column)
	var top := HBoxContainer.new()
	top.mouse_filter = Control.MOUSE_FILTER_IGNORE
	top.add_theme_constant_override(&"separation", 10)
	column.add_child(top)
	_title = Label.new()
	_title.name = "Titulo"
	_title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	top.add_child(_title)
	_timer = Label.new()
	_timer.name = "Segundos"
	_timer.theme_type_variation = &"DimLabel"
	top.add_child(_timer)
	var keys := HBoxContainer.new()
	keys.mouse_filter = Control.MOUSE_FILTER_IGNORE
	keys.add_theme_constant_override(&"separation", 8)
	column.add_child(keys)
	_accept_glyph = UIKeyGlyph.for_action(&"quest_share_accept", true)
	keys.add_child(_accept_glyph)
	keys.add_child(_make_label(TEXT_ACCEPT))
	keys.add_child(_make_label("·"))
	_decline_glyph = UIKeyGlyph.for_action(&"quest_share_decline", true)
	keys.add_child(_decline_glyph)
	keys.add_child(_make_label(TEXT_DECLINE))
	visible = false


func _ready() -> void:
	refresh()


func _process(_delta: float) -> void:
	refresh()


func _exit_tree() -> void:
	_disconnect()


func _unhandled_input(event: InputEvent) -> void:
	if not visible or _party == null:
		return
	if is_instance_valid(_camera_rig) and _camera_rig.is_ui_holding_cursor(_allowed_holder):
		return
	if event.is_action_pressed(&"quest_share_accept"):
		respond(true)
		get_viewport().set_input_as_handled()
	elif event.is_action_pressed(&"quest_share_decline"):
		respond(false)
		get_viewport().set_input_as_handled()


## Connects the prompt to the party state [param party] and the client [param client] (the party link that
## sends the answer). With [param camera_rig], the keys do not respond while any piece of the UI other than
## [param allowed_holder] holds the cursor ([method CameraRig.is_ui_holding_cursor]).
func bind(party: PartyState, client: NetClient, camera_rig: CameraRig = null, allowed_holder: Object = null) -> void:
	_disconnect()
	_party = party
	_client = client
	_camera_rig = camera_rig
	_allowed_holder = allowed_holder
	if _party != null:
		_party.share_offer_changed.connect(refresh)
	refresh()


## Responds to the offer being shown: accepts or declines it. Returns false if there is none or if the
## response did not go out — the card then stays for a retry; it leaves only on the server's CONFIRMED
## answer (the link retires it) or on the offer's cancellation or expiry.
func respond(accept: bool) -> bool:
	var offer: PartyState.ShareOffer = _party.get_current_offer() if _party != null else null
	if offer == null or not is_instance_valid(_client):
		return false
	var link: PartyLink = _client.get_party_link()
	if link == null:
		return false # shares exist only in Go mode
	return link.send_share_response(offer.offer_id, accept)


## Redraws the prompt (removes what has expired, the text and the seconds remaining).
func refresh() -> void:
	if _party == null:
		visible = false
		return
	# the server also pushes its own cancellation; this is the backup
	# for a lost notice, so the prompt never outlives the offer
	_party.prune_expired_offers(Time.get_ticks_msec())
	var offer: PartyState.ShareOffer = _party.get_current_offer()
	visible = offer != null
	if offer == null:
		return
	# the title when the server sends one (a player reads a title, not an
	# id); the raw id is the fallback for older servers
	var quest: String = offer.title if not offer.title.is_empty() else offer.quest_id
	var text: String = TEXT_OFFERS % [offer.from_name, quest]
	var more: int = _party.get_offers().size() - 1
	if more > 0:
		text += TEXT_MORE % more
	_title.text = text
	_timer.text = TEXT_SECONDS % get_seconds_left()


## Seconds left on the offer being shown (0 if there is none or it has already expired).
func get_seconds_left() -> int:
	var offer: PartyState.ShareOffer = _party.get_current_offer() if _party != null else null
	if offer == null:
		return 0
	return maxi(ceili(float(offer.expire_at_msec - Time.get_ticks_msec()) / 1000.0), 0)


func get_title_text() -> String:
	return _title.text


func get_timer_text() -> String:
	return _timer.text


func get_accept_glyph() -> UIKeyGlyph:
	return _accept_glyph


func get_decline_glyph() -> UIKeyGlyph:
	return _decline_glyph


func _make_label(text: String) -> Label:
	var label := Label.new()
	label.text = text
	return label


func _disconnect() -> void:
	if _party != null and _party.share_offer_changed.is_connected(refresh):
		_party.share_offer_changed.disconnect(refresh)
