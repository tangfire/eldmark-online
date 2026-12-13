extends TestCase
## The client text renderers for realms and for the name and address rules ([RealmText], [NameRuleText]),
## in English (the language of the suite) and in Spanish, which must read exactly as it did before they existed
## (docs/localization.md section 6, increment L1b).


func test_realm_names_come_from_the_catalog_in_both_languages() -> void:
	assert_eq(RealmText.name_of(RealmCatalog.VARDHEIM), "Vardheim")
	assert_eq(RealmText.name_of_code(NetProtocol.Realm.ASKARRA), "Askarra")
	assert_eq(RealmText.name_of_code(NetProtocol.Realm.NONE), "None")
	assert_eq(RealmText.name_of_code(99), "None", "a code that is not a realm")
	with_locale("es")
	assert_eq(RealmText.name_of(RealmCatalog.SOLMARCH), "Solmarch", "invented names do not change")
	assert_eq(RealmText.name_of_code(NetProtocol.Realm.NONE), "Ninguno")
	assert_eq(RealmText.name_of_code(NetProtocol.Realm.NONE), NetProtocol.realm_display_name(NetProtocol.Realm.NONE),
			"the same as the shared helper that the server keeps")


func test_every_realm_name_matches_the_shared_catalog() -> void:
	# The names live twice (RealmCatalog for logs, RealmText for players): they must not drift apart.
	for id: StringName in RealmCatalog.REALM_IDS:
		assert_eq(RealmText.name_of(id), RealmCatalog.display_name(id), "name of %s" % id)


func test_the_hollow_keeps_the_catalog_name_until_the_war_texts_arrive() -> void:
	assert_eq(RealmText.name_of(RealmCatalog.HUECOS), RealmCatalog.display_name(RealmCatalog.HUECOS))


func test_every_name_reason_has_a_sentence_in_english() -> void:
	var expected: Dictionary = {
		NameRules.Reason.OK: "Valid name",
		NameRules.Reason.TOO_SHORT: "The name must have at least 3 letters",
		NameRules.Reason.TOO_LONG: "The name can have 16 letters at most",
		NameRules.Reason.HAS_SPACE: "The name cannot contain spaces",
		NameRules.Reason.HAS_DIGIT: "The name cannot contain numbers",
		NameRules.Reason.INVALID_CHARACTER: "The name can only contain letters (with accents and ñ)",
		NameRules.Reason.NOT_CAPITALIZED: "The name must start with a capital letter",
		NameRules.Reason.RESERVED: "That name is reserved",
		NameRules.Reason.TAKEN: "A player with that name is already connected",
	}
	for reason: int in expected:
		assert_eq(NameRuleText.reason(reason), expected[reason], "reason %d" % reason)
	assert_eq(NameRuleText.reason(99), "Invalid name")


func test_the_spanish_sentences_are_the_ones_the_shared_helper_writes() -> void:
	with_locale("es")
	for reason: int in NameRules.REASON_CODES:
		assert_eq(NameRuleText.reason(reason), NameRules.reason_text(reason), "reason %d" % reason)
	assert_eq(NameRuleText.reason(99), NameRules.reason_text(99))


func test_the_limits_come_from_the_rules() -> void:
	assert_true(NameRuleText.reason(NameRules.Reason.TOO_SHORT).contains(str(NameRules.MIN_LENGTH)))
	assert_true(NameRuleText.reason(NameRules.Reason.TOO_LONG).contains(str(NameRules.MAX_LENGTH)))
	assert_eq(NameRuleText.name_placeholder(), "3 to 16 letters, starting with a capital letter")
	with_locale("es")
	assert_eq(NameRuleText.name_placeholder(), "de 3 a 16 letras, empezando por mayúscula")


func test_address_errors_carry_a_code_and_the_text_they_refer_to() -> void:
	var cases: Dictionary = {
		"": [ClientConfig.ADDRESS_EMPTY, "", "Enter the server address", "Escribe la dirección del servidor"],
		"[::1": [ClientConfig.ADDRESS_MALFORMED, "[::1", "Malformed address: “[::1”", "Dirección mal escrita: «[::1»"],
		":24600": [ClientConfig.ADDRESS_NO_HOST, ":24600", "Address without a server: “:24600”",
				"Dirección sin servidor: «:24600»"],
		"host:99999": [ClientConfig.ADDRESS_BAD_PORT, "99999", "Invalid port “99999”", "Puerto no válido «99999»"],
	}
	for text: String in cases:
		var expected: Array = cases[text]
		var parsed: Dictionary = ClientConfig.parse_address(text)
		assert_eq(parsed["code"], expected[0], "code of \"%s\"" % text)
		assert_eq(parsed["arg"], expected[1], "argument of \"%s\"" % text)
		assert_eq(NameRuleText.address_error(parsed), expected[2], "English text of \"%s\"" % text)
		# The log line the developer sees is unchanged, and so is the Spanish sentence of the player.
		assert_eq(parsed["error"], expected[3], "Spanish log line of \"%s\"" % text)
	with_locale("es")
	for text: String in cases:
		assert_eq(NameRuleText.address_error(ClientConfig.parse_address(text)), cases[text][3], "Spanish text of \"%s\"" % text)


func test_a_valid_address_has_no_error() -> void:
	for text: String in ["localhost", "10.0.0.5:24700", "[::1]:24800"]:
		var parsed: Dictionary = ClientConfig.parse_address(text)
		assert_eq(parsed["code"], &"", text)
		assert_eq(NameRuleText.address_error(parsed), "", text)


func test_the_new_status_effects_read_in_both_languages() -> void:
	var english: Dictionary[StringName, String] = {
		&"fortified": "Fortified", &"vulnerable": "Vulnerable", &"weakened": "Weakened",
		&"wounded": "Grievous wounds", &"lifesteal": "Lifesteal", &"unstoppable": "Unstoppable",
	}
	var spanish: Dictionary[StringName, String] = {
		&"fortified": "Fortalecido", &"vulnerable": "Vulnerable", &"weakened": "Debilitado",
		&"wounded": "Heridas graves", &"lifesteal": "Robo de vida", &"unstoppable": "Imparable",
	}
	for status_name: StringName in english:
		assert_eq(StatusText.title(status_name), english[status_name], "%s in English" % status_name)
		assert_false(StatusText.description(status_name).is_empty())
	assert_eq(StatusText.title(&"bleed"), "", "the older effects are not here")
	with_locale("es")
	for status_name: StringName in spanish:
		assert_eq(StatusText.title(status_name), spanish[status_name], "%s in Spanish" % status_name)
		assert_ne_text(StatusText.description(status_name), status_name)
	assert_eq(CombatText.status_title(CombatCatalog.status_id(&"unstoppable")), "Imparable", "the HUD reads it from here")


func assert_ne_text(actual: String, status_name: StringName) -> void:
	assert_false(actual == String(StatusText.DESCRIPTIONS[status_name]), "%s description is translated" % status_name)
