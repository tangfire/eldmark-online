class_name InscriptionWindow
extends UIWindow
## The window that shows what an inscription says (a notice board, a carved stone, a book: docs/npcs.md section 5.1, the
## interaction "Read"). It holds an object id and builds its words when it is shown, so it follows the language. Esc
## closes it.
## [br][br]
## Client only.

const TEXT_WIDTH: float = 460.0

var _object_id: StringName = &""
var _body: Label = null


func _init() -> void:
	super._init()
	name = "InscriptionWindow"
	_body = Label.new()
	_body.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	_body.custom_minimum_size = Vector2(TEXT_WIDTH, 0.0)
	get_content().add_child(_body)


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _body != null and _object_id != &"":
		_fill()


## Opens the window with what [param object_id] says.
func show_object(object_id: StringName) -> void:
	_object_id = object_id
	_fill()
	open()


func get_object_id() -> StringName:
	return _object_id


func get_body_label() -> Label:
	return _body


func _fill() -> void:
	window_title = InteractionTexts.title(_object_id)
	_body.text = InteractionTexts.body(_object_id)
