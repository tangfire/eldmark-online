class_name TitleScreen
extends FrontScreen
## Title screen (UI-22, docs/platform.md §13.2): "Eldmark", the service status and the news from
## [code]GET /v1/status[/code], and login: email, password, "Remember email" (only the email, in
## [code]user://settings.cfg[/code]; never the password), Log in, Create account, Forgot your password?,
## Settings and Quit. The password recovery panel asks for the email and always responds with the same thing
## (§4.3). Its texts go through [L10n] (docs/localization.md): the fixed ones are bound and the status is
## composed again in [method _refresh_texts].
## [br][br]
## Keyboard: Enter logs in (or submits the open panel), Tab walks through the fields and Esc closes the
## panel. "Log in" is only enabled with email and password. Placeholder background (the fixed
## Vado Gris capture belongs to ART-21). Client only.

## Pressed "Log in" with everything filled in. [param remember]: save the email.
signal login_requested(email: String, password: String, remember: bool)
## Pressed "Create account".
signal register_requested
## Submitted the password recovery panel with [param email].
signal forgot_requested(email: String)
## Pressed "Settings".
signal settings_requested
## Pressed "Quit".
signal quit_requested

const TEXT_TITLE: String = "Eldmark"  # l10n-ignore: the name of the game

var _status_label: Label = null
# The last status handed to [method set_status]; null until it arrives. The label is composed again from it on
# a language change.
var _status: Variant = null
var _news: VBoxContainer = null
var _email_edit: LineEdit = null
var _password_edit: LineEdit = null
var _remember_check: CheckBox = null
var _enter_button: Button = null
var _register_button: Button = null
var _forgot_button: Button = null
var _settings_button: Button = null
var _quit_button: Button = null
var _login_box: VBoxContainer = null
var _forgot_box: VBoxContainer = null
var _forgot_email: LineEdit = null
var _forgot_send: Button = null
var _forgot_back: Button = null


func _init() -> void:
	super()
	name = "TitleScreen"
	var column: VBoxContainer = _make_panel("", 520.0)
	var title := make_label(TEXT_TITLE, &"TitleLabel")
	title.name = "Titulo"
	title.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	title.add_theme_font_size_override(&"font_size", 56)
	column.add_child(title)
	column.move_child(title, 0)
	_status_label = make_label("", &"DimLabel")
	_status_label.name = "Estado"
	_status_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	column.add_child(_status_label)
	column.move_child(_status_label, 1)
	_news = VBoxContainer.new()
	_news.name = "Noticias"
	_news.add_theme_constant_override(&"separation", 4)
	column.add_child(_news)
	column.add_child(HSeparator.new())

	_login_box = VBoxContainer.new()
	_login_box.name = "Sesion"
	_login_box.add_theme_constant_override(&"separation", ROW_SEPARATION)
	column.add_child(_login_box)
	_email_edit = make_line_edit("")
	L10n.bind(_email_edit, "email@example.com", &"", &"placeholder_text")
	_email_edit.name = "Correo"
	L10n.bind(add_row(_login_box, "", _email_edit).get_child(0), "Email", &"field")
	_password_edit = make_line_edit("", true, 128)
	L10n.bind(_password_edit, "password", &"", &"placeholder_text")
	_password_edit.name = "Contrasena"
	L10n.bind(add_row(_login_box, "", _password_edit).get_child(0), "Password", &"field")
	_remember_check = CheckBox.new()
	_remember_check.name = "Recordar"
	L10n.bind(_remember_check, "Remember email")
	_login_box.add_child(_remember_check)
	_enter_button = make_button("", 200.0)
	L10n.bind(_enter_button, "Log in")
	_enter_button.name = "Entrar"
	_register_button = make_button("", 160.0, &"GhostButton")
	L10n.bind(_register_button, "Create account")
	_register_button.name = "CrearCuenta"
	add_button_row(_login_box, [_register_button], [_enter_button])
	_forgot_button = make_button("", 0.0, &"GhostButton")
	L10n.bind(_forgot_button, "Forgot your password?")
	_forgot_button.name = "Olvidada"
	_login_box.add_child(_forgot_button)

	_forgot_box = VBoxContainer.new()
	_forgot_box.name = "Recuperar"
	_forgot_box.visible = false
	_forgot_box.add_theme_constant_override(&"separation", ROW_SEPARATION)
	column.add_child(_forgot_box)
	var help := make_label("", &"DimLabel")
	L10n.bind(help, "Enter your email and we will send you a link to choose a new password.")
	help.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	_forgot_box.add_child(help)
	_forgot_email = make_line_edit("")
	L10n.bind(_forgot_email, "email@example.com", &"", &"placeholder_text")
	_forgot_email.name = "CorreoRecuperar"
	L10n.bind(add_row(_forgot_box, "", _forgot_email).get_child(0), "Email", &"field")
	_forgot_back = make_button("", 120.0, &"GhostButton")
	L10n.bind(_forgot_back, "Back", &"button")
	_forgot_send = make_button("", 180.0)
	L10n.bind(_forgot_send, "Send link")
	add_button_row(_forgot_box, [_forgot_back], [_forgot_send])

	column.add_child(HSeparator.new())
	_settings_button = make_button("", 140.0, &"GhostButton")
	L10n.bind(_settings_button, "Settings", &"button")
	_settings_button.name = "Ajustes"
	_quit_button = make_button("", 140.0, &"GhostButton")
	L10n.bind(_quit_button, "Quit", &"button")
	_quit_button.name = "Salir"
	add_button_row(column, [_settings_button], [_quit_button])

	_busy_controls = [_email_edit, _password_edit, _enter_button, _register_button, _forgot_button, _forgot_send,
			_forgot_email]
	_email_edit.text_changed.connect(_on_text_changed)
	_password_edit.text_changed.connect(_on_text_changed)
	_email_edit.text_submitted.connect(_on_email_submitted)
	_password_edit.text_submitted.connect(func(_text: String) -> void: try_login())
	_enter_button.pressed.connect(try_login)
	_register_button.pressed.connect(func() -> void: register_requested.emit())
	_forgot_button.pressed.connect(open_forgot)
	_forgot_back.pressed.connect(close_forgot)
	_forgot_send.pressed.connect(try_forgot)
	_forgot_email.text_submitted.connect(func(_text: String) -> void: try_forgot())
	_settings_button.pressed.connect(func() -> void: settings_requested.emit())
	_quit_button.pressed.connect(func() -> void: quit_requested.emit())
	_refresh_texts()
	_refresh_state()


func _ready() -> void:
	focus_first()


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _status_label != null:
		_refresh_texts()


func _unhandled_key_input(event: InputEvent) -> void:
	if not is_visible_in_tree():
		return
	if event.is_action_pressed(&"ui_cancel") and is_forgot_open():
		close_forgot()
		get_viewport().set_input_as_handled()


## Puts focus on the first empty field (the email, or the password if the email is remembered).
func focus_first() -> void:
	if not is_inside_tree():
		return
	if _email_edit.text.is_empty():
		_email_edit.grab_focus()
	else:
		_password_edit.grab_focus()


## The service status from [code]GET /v1/status[/code] ([param status]); empty = offline.
func set_status(status: Dictionary) -> void:
	_status = status
	for child: Node in _news.get_children():
		child.queue_free()
	_refresh_texts()
	if status.is_empty():
		return
	var news: Variant = status.get("news", [])
	if news is Array:
		for entry: Variant in news:
			if entry is Dictionary:
				# The news are written by the staff: they are shown as they come.
				var item := make_label("%s · %s" % [str((entry as Dictionary).get("title", "")),
						str((entry as Dictionary).get("body", ""))], &"DimLabel")
				L10n.raw(item)
				item.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
				_news.add_child(item)


## The status text for [param status] in the language in use: "Online · Eld", "Under maintenance until 18:00"...
static func status_text(status: Dictionary) -> String:
	if str(status.get("status", "")) == "maintenance":
		var until: Variant = status.get("maintenance_at")
		if until is float or until is int:
			return L10n.t("Under maintenance until %s") % PlatformErrors.format_date(int(until)).get_slice(" ", 1)
		return L10n.t("Under maintenance")
	var world_name: String = "Eld"  # l10n-ignore: the default name of the world
	var worlds: Variant = status.get("worlds", [])
	if worlds is Array and not (worlds as Array).is_empty() and (worlds as Array)[0] is Dictionary:
		world_name = str(((worlds as Array)[0] as Dictionary).get("name", world_name))
	return L10n.t("Online · %s") % world_name


func get_status_text() -> String:
	return _status_label.text


# Writes the status line again in the language in use: "Checking the server…" until the status arrives.
func _refresh_texts() -> void:
	if _status == null:
		_status_label.text = L10n.t("Checking the server…")
	elif (_status as Dictionary).is_empty():
		_status_label.text = L10n.t("No connection to the server")
	else:
		_status_label.text = status_text(_status as Dictionary)


## Fills in the remembered email (and checks "Remember email").
func set_remembered_email(email: String) -> void:
	_email_edit.text = email
	_remember_check.button_pressed = not email.is_empty()
	_refresh_state()


## Clears the password (after a failure or when returning to the title).
func clear_password() -> void:
	_password_edit.text = ""
	_refresh_state()


## Emits [signal login_requested] if there is an email and password (what "Log in" and Enter do).
## Returns true if it emitted it.
func try_login() -> bool:
	if _busy or not _can_login():
		return false
	login_requested.emit(_email_edit.text.strip_edges(), _password_edit.text, _remember_check.button_pressed)
	return true


## Opens the password recovery panel (with the typed email).
func open_forgot() -> void:
	_forgot_email.text = _email_edit.text.strip_edges()
	_login_box.visible = false
	_forgot_box.visible = true
	set_notice("")
	if is_inside_tree():
		_forgot_email.grab_focus()


func close_forgot() -> void:
	_forgot_box.visible = false
	_login_box.visible = true
	focus_first()


func is_forgot_open() -> bool:
	return _forgot_box.visible


## Emits [signal forgot_requested] if an email has been typed. Returns true if it emitted it.
func try_forgot() -> bool:
	var email: String = _forgot_email.text.strip_edges()
	if _busy or email.is_empty():
		return false
	forgot_requested.emit(email)
	return true


## The platform has received the recovery request: the usual message and back to the login.
func show_forgot_sent() -> void:
	close_forgot()
	set_notice("", false)
	# Bound after set_notice, which unbinds: the message follows the language.
	L10n.bind(_notice_label, "If an account exists, we have sent you a link")
	_notice_label.visible = true


func get_email_edit() -> LineEdit:
	return _email_edit


func get_password_edit() -> LineEdit:
	return _password_edit


func get_remember_check() -> CheckBox:
	return _remember_check


func get_enter_button() -> Button:
	return _enter_button


func get_register_button() -> Button:
	return _register_button


func get_forgot_email_edit() -> LineEdit:
	return _forgot_email


func _can_login() -> bool:
	return not _email_edit.text.strip_edges().is_empty() and not _password_edit.text.is_empty()


func _refresh_state() -> void:
	super()
	if _enter_button != null:
		_enter_button.disabled = _busy or not _can_login()


func _on_text_changed(_text: String) -> void:
	_refresh_state()


# Enter in the email field: moves to the password if it is empty; otherwise, logs in.
func _on_email_submitted(_text: String) -> void:
	if _password_edit.text.is_empty() and is_inside_tree():
		_password_edit.grab_focus()
	else:
		try_login()
