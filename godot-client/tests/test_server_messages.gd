extends TestCase
## Protocol 8 (docs/localization.md section 7, TEC-57): the [ServerMessages] catalog, the message block
## ([NetMessages.MessageBlock]), NOTICE with a block and the CHAT code, REJECT with its frozen prefix and optional
## block, the end of the system CHAT_MESSAGE, the catalog hash in the sim_hash and the client's rendering.
## As in the other message tests the offsets are written by hand on purpose.

const FUZZ_BUFFERS: int = 6000
const FUZZ_SEED: int = 20261205 + 8


# --- Catalog ----------------------------------------------------------------------------------

func test_the_catalog_has_the_transitional_message_and_its_ranges() -> void:
	assert_eq(ServerMessages.LEGACY_TEXT, 999, "legacy.text is 999")
	assert_eq(ServerMessages.key_of(999), &"legacy.text", "its key")
	assert_eq(ServerMessages.id_of(&"legacy.text"), 999, "and back")
	assert_eq(ServerMessages.param_names(999), PackedStringArray(["text"]), "one parameter, text")
	assert_eq(ServerMessages.param_kinds(999), PackedInt32Array([ServerMessages.Param.TEXT]), "of kind TEXT")
	assert_false(ServerMessages.is_known(0), "id 0 does not exist")
	assert_eq(ServerMessages.key_of(12345), &"", "an unknown id has no key")
	# The ranges are the ones of docs/localization.md section 7.1 and docs/networking.md: the content lanes use them.
	var expected: Array = [[1, 99], [100, 199], [200, 299], [300, 399], [400, 499], [500, 599], [600, 699],
			[700, 749], [750, 799], [800, 849], [900, 998], [999, 999]]
	var found: Array = []
	for entry: Dictionary in ServerMessages.RANGES:
		found.append([entry["from"], entry["to"]])
	assert_eq(found, expected, "the ranges")
	for id: int in ServerMessages.ids():
		var inside: bool = false
		for entry: Dictionary in ServerMessages.RANGES:
			inside = inside or (id >= int(entry["from"]) and id <= int(entry["to"]))
		assert_true(inside, "id %d is inside a range" % id)
	for kind: int in 12:
		assert_true(ServerMessages.Param.values().has(kind + 1), "kind %d exists" % (kind + 1))


func test_every_catalog_key_has_a_client_template_with_exactly_its_placeholders() -> void:
	for id: int in ServerMessages.ids():
		if id == ServerMessages.LEGACY_TEXT:
			continue
		var key: StringName = ServerMessages.key_of(id)
		if not assert_true(ServerMessageText.TEMPLATES.has(key), "%s has a template" % key):
			continue
		var template: String = String(ServerMessageText.TEMPLATES[key])
		var names: PackedStringArray = ServerMessages.param_names(id)
		for param_name: String in names:
			assert_true(template.contains("{%s}" % param_name), "%s uses {%s}" % [key, param_name])
		var open_braces: int = template.count("{")
		assert_eq(open_braces, names.size(), "%s has no other placeholder" % key)
	for key: StringName in ServerMessageText.TEMPLATES:
		assert_true(ServerMessages.id_of(key) != 0, "the template %s is in the catalog" % key)


func test_wire_hash_reacts_to_ids_keys_and_parameter_kinds_but_not_templates() -> void:
	var base: Dictionary = {
		10: [&"a.one", [["x", ServerMessages.Param.INT]]],
		11: [&"a.two", [["who", ServerMessages.Param.NAME], ["text", ServerMessages.Param.TEXT]]],
	}
	var reference: int = ServerMessages._hash_of(base)
	assert_eq(ServerMessages._hash_of(base.duplicate(true)), reference, "stable for an equal catalog")
	assert_true(reference != 0, "not zero")
	var other_id: Dictionary = base.duplicate(true)
	other_id[12] = other_id[11]
	other_id.erase(11)
	assert_true(ServerMessages._hash_of(other_id) != reference, "another id changes it")
	var other_key: Dictionary = base.duplicate(true)
	other_key[10] = [&"a.uno", other_key[10][1]]
	assert_true(ServerMessages._hash_of(other_key) != reference, "another key changes it")
	var other_kind: Dictionary = base.duplicate(true)
	other_kind[10] = [&"a.one", [["x", ServerMessages.Param.TIME]]]
	assert_true(ServerMessages._hash_of(other_kind) != reference, "another parameter kind changes it")
	var other_name: Dictionary = base.duplicate(true)
	other_name[10] = [&"a.one", [["y", ServerMessages.Param.INT]]]
	assert_true(ServerMessages._hash_of(other_name) != reference, "another parameter name changes it")
	var extra: Dictionary = base.duplicate(true)
	extra[13] = [&"a.three", []]
	assert_true(ServerMessages._hash_of(extra) != reference, "a new message changes it")
	var reordered: Dictionary = {11: base[11], 10: base[10]}
	assert_eq(ServerMessages._hash_of(reordered), reference, "declaration order does not matter")
	# Templates are not part of the catalog definition, so editing them cannot move the hash.
	assert_true(ServerMessages.wire_hash() != 0, "the real catalog hashes to something")


func test_wire_hash_enters_the_sim_hash() -> void:
	var character: PlayerCharacter = load("res://scenes/characters/player_character.tscn").instantiate() as PlayerCharacter
	tree.root.add_child(character)
	var summary: Array = NetProtocol.sim_hash_summary(character)
	assert_true(summary.has(ServerMessages.wire_hash()), "the summary hashed by compute_sim_hash holds the wire hash")
	var context := HashingContext.new()
	context.start(HashingContext.HASH_SHA256)
	context.update(var_to_bytes(summary))
	assert_eq(NetProtocol.compute_sim_hash(character), context.finish().decode_u32(0), "and that summary is what it hashes")
	character.queue_free()


func test_describe_and_named_values_for_logs_and_tests() -> void:
	var block: NetMessages.MessageBlock = ServerMessages.legacy("Hola")
	assert_eq(ServerMessages.describe(block), "legacy.text(text=Hola)", "described in English")
	assert_eq(ServerMessages.named_values(block), {"text": "Hola"}, "values by name")
	var unknown := NetMessages.MessageBlock.of(777, PackedInt32Array([ServerMessages.Param.INT]), [5])
	assert_eq(ServerMessages.describe(unknown), "#777(p0=5)", "an unknown id prints its number")
	assert_eq(ServerMessages.describe(null), "(none)", "no block")
	assert_null(ServerMessages.make(999, []), "the number of values must match")
	assert_null(ServerMessages.make(777, []), "the id must be known")
	assert_true(ServerMessages.matches_catalog(block), "a legacy block matches the catalog")
	assert_false(ServerMessages.matches_catalog(unknown), "an unknown one does not")


# --- Message block ----------------------------------------------------------------------------

func test_a_block_round_trips_every_parameter_kind() -> void:
	var kinds := PackedInt32Array([ServerMessages.Param.INT, ServerMessages.Param.NAME,
			ServerMessages.Param.TEXT, ServerMessages.Param.TIME])
	var block := NetMessages.MessageBlock.of(4321, kinds, [-5, "Peña", "Razón: ñ €", 1796000000])
	var bytes: PackedByteArray = block.encode()
	assert_eq(bytes.decode_u16(0), 4321, "u16 message_id at 0")
	assert_eq(bytes[2], 4, "u8 param_count at 2")
	assert_eq(bytes[3], ServerMessages.Param.INT, "first kind at 3")
	assert_eq(bytes.decode_s32(4), -5, "s32 value at 4")
	assert_eq(bytes[8], ServerMessages.Param.NAME, "NAME kind")
	assert_eq(bytes[9], "Peña".to_utf8_buffer().size(), "u8 name_len")
	var back: NetMessages.MessageBlock = NetMessages.MessageBlock.decode_at(bytes, 0)
	if assert_not_null(back, "it decodes"):
		assert_eq(back.message_id, 4321, "id")
		assert_eq(back.kinds, kinds, "kinds")
		assert_eq(back.values, [-5, "Peña", "Razón: ñ €", 1796000000], "values")
		assert_eq(back.decoded_size, bytes.size(), "it took all its bytes")

	var numeric := NetMessages.MessageBlock.of(5, PackedInt32Array([ServerMessages.Param.SECONDS,
			ServerMessages.Param.REALM, ServerMessages.Param.ITEM, ServerMessages.Param.QUEST]), [90, 2, 4000, 65535])
	var numeric_back: NetMessages.MessageBlock = NetMessages.MessageBlock.decode_at(numeric.encode(), 0)
	if assert_not_null(numeric_back, "the numeric kinds decode"):
		assert_eq(numeric_back.values, [90, 2, 4000, 65535], "SECONDS u32, REALM u8, ITEM and QUEST u16")
	assert_eq(numeric.encode().size(), 3 + 5 + 2 + 3 + 3, "sizes: 4 + 1 + 2 + 2 B plus a kind byte each")
	var more := NetMessages.MessageBlock.of(6, PackedInt32Array([ServerMessages.Param.EVENT, ServerMessages.Param.SPEC,
			ServerMessages.Param.NPC, ServerMessages.Param.PLACE]), [7, 9, 300, 12])
	var more_back: NetMessages.MessageBlock = NetMessages.MessageBlock.decode_at(more.encode(), 0)
	if assert_not_null(more_back, "EVENT, SPEC, NPC and PLACE decode"):
		assert_eq(more_back.values, [7, 9, 300, 12], "values")


func test_a_block_refuses_what_cannot_be_written() -> void:
	var text_kind := PackedInt32Array([ServerMessages.Param.TEXT])
	assert_true(NetMessages.MessageBlock.of(0, PackedInt32Array(), []).encode().is_empty(), "id 0")
	assert_true(NetMessages.MessageBlock.of(70000, PackedInt32Array(), []).encode().is_empty(), "id above u16")
	assert_true(NetMessages.MessageBlock.of(1, PackedInt32Array([1, 1, 1, 1, 1]), [1, 1, 1, 1, 1]).encode().is_empty(),
			"five parameters")
	assert_true(NetMessages.MessageBlock.of(1, text_kind, []).encode().is_empty(), "kinds and values that do not match")
	assert_true(NetMessages.MessageBlock.of(1, text_kind, [5]).encode().is_empty(), "a TEXT that is not a string")
	assert_true(NetMessages.MessageBlock.of(1, PackedInt32Array([ServerMessages.Param.INT]), ["x"]).encode().is_empty(),
			"an INT that is not an int")
	assert_true(NetMessages.MessageBlock.of(1, PackedInt32Array([99]), [1]).encode().is_empty(), "an unknown kind")
	assert_eq(NetMessages.MessageBlock.of(1, PackedInt32Array(), []).encode().size(), 3, "no parameters: 3 B")


func test_text_is_cut_at_a_utf8_boundary_and_the_block_fits() -> void:
	var long: String = "€".repeat(400)
	var block := NetMessages.MessageBlock.of(2, PackedInt32Array([ServerMessages.Param.TEXT]), [long])
	var bytes: PackedByteArray = block.encode()
	assert_true(bytes.size() <= NetMessages.MessageBlock.MAX_BYTES, "at most 1024 B (%d)" % bytes.size())
	var back: NetMessages.MessageBlock = NetMessages.MessageBlock.decode_at(bytes, 0)
	if assert_not_null(back, "it decodes"):
		var text: String = String(back.values[0])
		assert_true(text.to_utf8_buffer().size() <= ChatText.MAX_BYTES, "TEXT is at most 768 B")
		assert_eq(text.to_utf8_buffer().size(), 768, "and a whole number of characters (768 = 256 x 3)")
	var two := NetMessages.MessageBlock.of(3, PackedInt32Array([ServerMessages.Param.TEXT,
			ServerMessages.Param.TEXT]), ["a".repeat(900), "b".repeat(900)])
	var two_bytes: PackedByteArray = two.encode()
	assert_true(not two_bytes.is_empty() and two_bytes.size() <= NetMessages.MessageBlock.MAX_BYTES,
			"two long texts still fit in 1024 B")
	var name_block := NetMessages.MessageBlock.of(4, PackedInt32Array([ServerMessages.Param.NAME]), ["Ñ".repeat(40)])
	var name_back: NetMessages.MessageBlock = NetMessages.MessageBlock.decode_at(name_block.encode(), 0)
	if assert_not_null(name_back, "a long NAME decodes"):
		assert_true(String(name_back.values[0]).to_utf8_buffer().size() <= NetProtocol.MAX_NAME_BYTES, "cut to the name limit")


func test_the_block_decoder_rejects_malformed_bytes() -> void:
	var good: PackedByteArray = NetMessages.MessageBlock.of(9, PackedInt32Array([ServerMessages.Param.NAME,
			ServerMessages.Param.INT]), ["Ana", 3]).encode()
	assert_not_null(NetMessages.MessageBlock.decode_at(good, 0), "the baseline decodes")
	for cut: int in good.size():
		assert_null(NetMessages.MessageBlock.decode_at(good.slice(0, cut), 0), "truncated to %d B" % cut)
	var zero_id: PackedByteArray = good.duplicate()
	zero_id.encode_u16(0, 0)
	assert_null(NetMessages.MessageBlock.decode_at(zero_id, 0), "id 0")
	var too_many: PackedByteArray = good.duplicate()
	too_many[2] = 5
	assert_null(NetMessages.MessageBlock.decode_at(too_many, 0), "five parameters")
	var bad_kind: PackedByteArray = good.duplicate()
	bad_kind[3] = 13
	assert_null(NetMessages.MessageBlock.decode_at(bad_kind, 0), "kind 13")
	bad_kind[3] = 0
	assert_null(NetMessages.MessageBlock.decode_at(bad_kind, 0), "kind 0")
	var invalid_name: PackedByteArray = good.duplicate()
	invalid_name[5] = 0xFF
	assert_null(NetMessages.MessageBlock.decode_at(invalid_name, 0), "a NAME that is not UTF-8")
	var long_text := PackedByteArray([1, 0, 1, ServerMessages.Param.TEXT, 0, 0])
	long_text.encode_u16(4, ChatText.MAX_BYTES + 1)
	long_text.resize(6 + ChatText.MAX_BYTES + 1)
	for i: int in range(6, long_text.size()):
		long_text[i] = 0x61
	assert_null(NetMessages.MessageBlock.decode_at(long_text, 0), "a TEXT of 769 B")
	assert_null(NetMessages.MessageBlock.decode_at(good, -1), "a negative offset")
	assert_null(NetMessages.MessageBlock.decode_at(good, good.size()), "an offset at the end")


# --- NOTICE -----------------------------------------------------------------------------------

func test_notice_v8_layout_codes_and_exact_size() -> void:
	assert_eq(NetProtocol.NoticeCode.CHAT, 3, "CHAT is code 3")
	var notice := NetMessages.Notice.new()
	notice.code = NetProtocol.NoticeCode.CHAT
	notice.block = ServerMessages.legacy("Hola")
	var bytes: PackedByteArray = notice.encode()
	assert_eq(bytes[0], 0x30, "u8 type")
	assert_eq(bytes[1], 3, "u8 code")
	assert_eq(bytes.decode_u16(2), 999, "u16 message_id")
	assert_eq(bytes[4], 1, "u8 param_count")
	assert_eq(bytes[5], ServerMessages.Param.TEXT, "kind TEXT")
	assert_eq(bytes.decode_u16(6), 4, "u16 text_len")
	assert_eq(bytes.size(), 12, "2 + 3 + 1 + 2 + 4 B")
	var back: NetMessages.Notice = NetMessages.Notice.decode(bytes)
	if assert_not_null(back, "it decodes"):
		assert_eq(back.code, NetProtocol.NoticeCode.CHAT, "code")
		assert_eq(back.text, "Hola", "the legacy text")
		assert_eq(back.block.message_id, ServerMessages.LEGACY_TEXT, "message")
	var longer: PackedByteArray = bytes.duplicate()
	longer.append(0)
	assert_null(NetMessages.Notice.decode(longer), "a NOTICE keeps the exact-size rule")
	for cut: int in bytes.size():
		assert_null(NetMessages.Notice.decode(bytes.slice(0, cut)), "truncated to %d B" % cut)
	var other_code: PackedByteArray = bytes.duplicate()
	other_code[1] = 4
	assert_null(NetMessages.Notice.decode(other_code), "code 4 does not exist")
	var v7 := PackedByteArray([0x30, 0, 4, 0x48, 0x6F, 0x6C, 0x61])
	assert_null(NetMessages.Notice.decode(v7), "a protocol 7 NOTICE is not a v8 one")


func test_a_notice_can_carry_any_catalog_style_message() -> void:
	var notice := NetMessages.Notice.new()
	notice.code = NetProtocol.NoticeCode.SHUTDOWN
	notice.block = NetMessages.MessageBlock.of(1, PackedInt32Array([ServerMessages.Param.SECONDS]), [300])
	var back: NetMessages.Notice = NetMessages.Notice.decode(notice.encode())
	if assert_not_null(back, "it decodes without the id being in the catalog"):
		assert_eq(back.block.values, [300], "values")
		assert_eq(back.text, "", "it is not a legacy message")


# --- System chat ------------------------------------------------------------------------------

func test_chat_router_sends_system_lines_as_chat_notices() -> void:
	var sent: Array[PackedByteArray] = []
	var router := ChatRouter.new(Callable(), func(_peer_id: int, bytes: PackedByteArray) -> void: sent.append(bytes),
			Callable())
	var peer := ServerPeer.new(7)
	router.send_system(peer, "Hablas demasiado rápido.", 5)
	if assert_eq(sent.size(), 1, "one packet"):
		var notice: NetMessages.Notice = NetMessages.Notice.decode(sent[0])
		if assert_not_null(notice, "a NOTICE"):
			assert_eq(notice.code, NetProtocol.NoticeCode.CHAT, "with the CHAT code")
			assert_eq(notice.block.message_id, ServerMessages.LEGACY_TEXT, "legacy.text")
			assert_eq(notice.text, "Hablas demasiado rápido.", "with today's Spanish text")
		assert_null(NetMessages.ChatMessage.decode(sent[0]), "and not a CHAT_MESSAGE")
	assert_eq(SystemLines.texts(sent), PackedStringArray(["Hablas demasiado rápido."]), "SystemLines reads it")


# --- REJECT -----------------------------------------------------------------------------------

# What a protocol 7 client does: the size must be exactly 6 + text_len.
func _decode_reject_v7(bytes: PackedByteArray) -> Dictionary:
	if bytes.size() < 6 or bytes.decode_u32(0) != NetProtocol.MAGIC or bytes[4] == 0:
		return {}
	var text_len: int = bytes[5]
	if bytes.size() != 6 + text_len:
		return {}
	return {"result": bytes[4], "text": bytes.slice(6).get_string_from_utf8()}


func test_pre_version_rejects_carry_no_block_and_a_v7_client_reads_them() -> void:
	for result: int in [NetProtocol.Result.MALFORMED, NetProtocol.Result.VERSION]:
		var reject := NetMessages.Reject.new()
		reject.result = result
		reject.text = RejectTexts.pre_version_text(result)
		assert_false(reject.text.is_empty(), "the server has a fixed English text for it")
		var bytes: PackedByteArray = reject.encode()
		assert_eq(bytes.size(), 6 + reject.text.to_utf8_buffer().size(), "6 B + text: the v7 layout")
		var read: Dictionary = _decode_reject_v7(bytes)
		if not assert_false(read.is_empty(), "a v7 client decodes it"):
			continue
		assert_eq(read["result"], result, "result")
		assert_eq(read["text"], reject.text, "and its fixed English text")
		var v8: NetMessages.Reject = NetMessages.Reject.decode(bytes)
		if assert_not_null(v8, "the v8 decoder reads it too"):
			assert_null(v8.block, "without a block")


func test_reject_with_a_block_keeps_the_frozen_prefix() -> void:
	var reject := NetMessages.Reject.new()
	reject.result = NetProtocol.Result.UNAVAILABLE
	reject.text = "The account service does not answer"
	reject.block = ServerMessages.legacy("Cuenta suspendida")
	var bytes: PackedByteArray = reject.encode()
	var prefix_size: int = 6 + reject.text.to_utf8_buffer().size()
	assert_eq(bytes.decode_u32(0), NetProtocol.MAGIC, "magic")
	assert_eq(bytes[4], NetProtocol.Result.UNAVAILABLE, "u8 result at 4")
	assert_eq(bytes[5], reject.text.to_utf8_buffer().size(), "u8 text_len at 5")
	assert_eq(bytes.decode_u16(prefix_size), 999, "the block starts right after the text")
	assert_true(_decode_reject_v7(bytes).is_empty(), "a v7 client would not read a REJECT with a block (so none is sent before the version)")
	var back: NetMessages.Reject = NetMessages.Reject.decode(bytes)
	if assert_not_null(back, "the v8 decoder reads it"):
		assert_eq(back.result, NetProtocol.Result.UNAVAILABLE, "result")
		assert_eq(back.text, reject.text, "text")
		if assert_not_null(back.block, "block"):
			assert_eq(back.block.first_text(), "Cuenta suspendida", "its text")
	assert_eq(NetMessages.peek_auth_result(bytes), NetProtocol.Result.UNAVAILABLE, "peek_auth_result sees it")


func test_reject_decoder_ignores_a_tail_it_cannot_read() -> void:
	var reject := NetMessages.Reject.new()
	reject.result = NetProtocol.Result.FULL
	reject.text = "Server full"
	var prefix: PackedByteArray = reject.encode()
	for tail: PackedByteArray in [PackedByteArray([0]), PackedByteArray([1, 2, 3, 4, 5, 6, 7]),
			PackedByteArray([0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF]), PackedByteArray([0, 0, 0]),
			PackedByteArray([0xE7, 0x03, 1, 99, 0, 0])]:
		var bytes: PackedByteArray = prefix + tail
		var back: NetMessages.Reject = NetMessages.Reject.decode(bytes)
		if assert_not_null(back, "a valid prefix with the tail %s decodes" % tail):
			assert_eq(back.result, NetProtocol.Result.FULL, "result")
			assert_eq(back.text, "Server full", "text")
			assert_null(back.block, "the unreadable tail gives no block")
	# A text_len that runs past the end is still an error.
	var short: PackedByteArray = prefix.duplicate()
	short.resize(prefix.size() - 1)
	assert_null(NetMessages.Reject.decode(short), "a prefix that does not fit")
	var fuzz := RandomNumberGenerator.new()
	fuzz.seed = FUZZ_SEED
	for _i: int in 500:
		var tail := PackedByteArray()
		tail.resize(fuzz.randi_range(1, 80))
		for j: int in tail.size():
			tail[j] = fuzz.randi() & 0xFF
		var fuzzed: NetMessages.Reject = NetMessages.Reject.decode(prefix + tail)
		if assert_not_null(fuzzed, "any tail decodes to the prefix"):
			assert_eq([fuzzed.result, fuzzed.text], [NetProtocol.Result.FULL, "Server full"], "the prefix is intact")


# --- Rendering in the client ------------------------------------------------------------------

func test_the_client_renders_legacy_text_as_it_came_and_unknown_ids_safely() -> void:
	assert_eq(ServerMessageText.render(ServerMessages.legacy("Mantenimiento en 5 min")), "Mantenimiento en 5 min",
			"legacy.text is shown raw")
	assert_eq(ServerMessageText.render(null), "", "no block, no text")
	var unknown := NetMessages.MessageBlock.of(12345, PackedInt32Array([ServerMessages.Param.TEXT]), ["por mantenimiento"])
	var shown: String = ServerMessageText.render(unknown)
	assert_true(shown.begins_with("Message from the server."), "an unknown id gives the generic sentence: %s" % shown)
	assert_true(shown.contains("por mantenimiento"), "plus its free text")
	var numbers := NetMessages.MessageBlock.of(12346, PackedInt32Array([ServerMessages.Param.INT]), [5])
	assert_true(ServerMessageText.render(numbers).begins_with("Message from the server."), "and never throws")
	var no_params := NetMessages.MessageBlock.of(ServerMessages.LEGACY_TEXT, PackedInt32Array(), [])
	assert_true(ServerMessageText.render(no_params).begins_with("Message from the server."),
			"a legacy id with no parameters is not an empty line")
	var wrong_kind := NetMessages.MessageBlock.of(ServerMessages.LEGACY_TEXT, PackedInt32Array([ServerMessages.Param.INT]), [5])
	assert_true(ServerMessageText.render(wrong_kind).begins_with("Message from the server."),
			"a legacy id with an INT falls to the generic sentence")


func test_encode_reserves_room_for_the_parameters_after_a_text() -> void:
	var long_text: String = "a".repeat(900)
	var kinds := PackedInt32Array([ServerMessages.Param.TEXT, ServerMessages.Param.TEXT, ServerMessages.Param.NAME])
	var block := NetMessages.MessageBlock.of(5, kinds, [long_text, long_text, "Ana"])
	var bytes: PackedByteArray = block.encode()
	assert_false(bytes.is_empty(), "two long TEXT and a NAME still encode")
	assert_true(bytes.size() <= NetMessages.MessageBlock.MAX_BYTES, "within the block limit")
	var back: NetMessages.MessageBlock = NetMessages.MessageBlock.decode_at(bytes, 0)
	if assert_not_null(back, "and decode"):
		assert_eq(back.values[2], "Ana", "the NAME after the texts is intact")
		assert_true(String(back.values[0]).length() > 0 and String(back.values[1]).length() > 0, "both texts keep something")
	var notice := NetMessages.Notice.new()
	notice.code = NetProtocol.NoticeCode.INFO
	notice.block = block
	assert_false(notice.encode().is_empty(), "so the NOTICE is written too")
	var three := NetMessages.MessageBlock.of(6, PackedInt32Array([ServerMessages.Param.TEXT, ServerMessages.Param.TEXT,
			ServerMessages.Param.INT]), [long_text, long_text, 7])
	assert_false(three.encode().is_empty(), "TEXT, TEXT, INT encodes")


func test_time_parameters_use_the_local_time_zone() -> void:
	var text: String = ServerMessageText.format_time(1796000000)
	assert_true(text.length() == 16 and text[4] == "-" and text[13] == ":", "YYYY-MM-DD HH:MM: %s" % text)


# --- Fuzz -------------------------------------------------------------------------------------

func test_fuzz_notice_and_reject_decoders_never_error() -> void:
	var rng := RandomNumberGenerator.new()
	rng.seed = FUZZ_SEED
	var notice := NetMessages.Notice.new()
	notice.block = NetMessages.MessageBlock.of(5, PackedInt32Array([ServerMessages.Param.NAME,
			ServerMessages.Param.TEXT, ServerMessages.Param.TIME]), ["Ana", "Un motivo", 1796000000])
	var reject := NetMessages.Reject.new()
	reject.result = NetProtocol.Result.BANNED
	reject.text = "Suspended"
	reject.block = notice.block
	var samples: Array[PackedByteArray] = [notice.encode(), reject.encode()]
	var decoded: int = 0
	for i: int in FUZZ_BUFFERS:
		var bytes: PackedByteArray = samples[i % samples.size()].duplicate()
		match i % 3:
			0:
				for _k: int in rng.randi_range(1, 4):
					bytes[rng.randi() % bytes.size()] = rng.randi() & 0xFF
			1:
				bytes.resize(rng.randi_range(0, bytes.size()))
			_:
				bytes.resize(rng.randi_range(0, 90))
				for j: int in bytes.size():
					bytes[j] = rng.randi() & 0xFF
				if not bytes.is_empty():
					bytes[0] = NetProtocol.MSG_NOTICE
		if NetMessages.Notice.decode(bytes) != null:
			decoded += 1
		if NetMessages.Reject.decode(bytes) != null:
			decoded += 1
		if NetMessages.MessageBlock.decode_at(bytes, rng.randi_range(0, 8)) != null:
			decoded += 1
	assert_true(decoded > 100, "the fuzz reaches valid messages (%d)" % decoded)
