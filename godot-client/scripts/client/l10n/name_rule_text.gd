class_name NameRuleText
extends RefCounted
## Text for the player of the name and server address rules (docs/localization.md section 6).
## [br][br]
## [NameRules] returns reason codes and limits and [ClientConfig] returns address error codes; this class turns
## them into sentences in the language in use. The limits come from the rules, so a change there cannot leave a
## stale sentence. The text helpers of [NameRules] and [NetProtocol] stay for the server, which still sends
## them as text, until the server messages move to codes (L4b).

const CONTEXT: StringName = &"name_rule"
const ADDRESS_CONTEXT: StringName = &"address_error"


## Sentence for [param reason_code] (a value of [enum NameRules.Reason]).
static func reason(reason_code: int) -> String:
	var limits: Dictionary = {"min": NameRules.MIN_LENGTH, "max": NameRules.MAX_LENGTH}
	match reason_code:
		NameRules.Reason.OK:
			return L10n.t("Valid name", CONTEXT)
		NameRules.Reason.TOO_SHORT:
			return L10n.tfn("The name must have at least {min} letter", "The name must have at least {min} letters",
					NameRules.MIN_LENGTH, limits, CONTEXT)
		NameRules.Reason.TOO_LONG:
			return L10n.tfn("The name can have {max} letter at most", "The name can have {max} letters at most",
					NameRules.MAX_LENGTH, limits, CONTEXT)
		NameRules.Reason.HAS_SPACE:
			return L10n.t("The name cannot contain spaces", CONTEXT)
		NameRules.Reason.HAS_DIGIT:
			return L10n.t("The name cannot contain numbers", CONTEXT)
		NameRules.Reason.INVALID_CHARACTER:
			return L10n.t("The name can only contain letters (with accents and ñ)", CONTEXT)
		NameRules.Reason.NOT_CAPITALIZED:
			return L10n.t("The name must start with a capital letter", CONTEXT)
		NameRules.Reason.RESERVED:
			return L10n.t("That name is reserved", CONTEXT)
		NameRules.Reason.TAKEN:
			return L10n.t("A player with that name is already connected", CONTEXT)
	return L10n.t("Invalid name", CONTEXT)


## Hint shown in the empty name field.
static func name_placeholder() -> String:
	return L10n.tf("{min} to {max} letters, starting with a capital letter",
			{"min": NameRules.MIN_LENGTH, "max": NameRules.MAX_LENGTH}, CONTEXT)


## Sentence for the error of [method ClientConfig.parse_address] ([param parsed] is its result); empty if the
## address is valid.
static func address_error(parsed: Dictionary) -> String:
	var arg: String = String(parsed.get("arg", ""))
	match StringName(parsed.get("code", &"")):
		ClientConfig.ADDRESS_EMPTY:
			return L10n.t("Enter the server address", ADDRESS_CONTEXT)
		ClientConfig.ADDRESS_MALFORMED:
			return L10n.tf("Malformed address: {address}", {"address": L10n.quote(arg)}, ADDRESS_CONTEXT)
		ClientConfig.ADDRESS_NO_HOST:
			return L10n.tf("Address without a server: {address}", {"address": L10n.quote(arg)}, ADDRESS_CONTEXT)
		ClientConfig.ADDRESS_BAD_PORT:
			return L10n.tf("Invalid port {port}", {"port": L10n.quote(arg)}, ADDRESS_CONTEXT)
	return ""
