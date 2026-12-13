class_name InteractionTexts
extends RefCounted
## What the interaction prompt, its window and its notices say (docs/npcs.md section 5, UI-27). The scene nodes and the
## server hold ids and codes, never text: the client turns them into words here, so the language follows the player
## (docs/localization.md).
## [br][br]
## Client only.


## The verb of the prompt ("Open", "Talk"...), a [enum Interactable.Verb], in the context [code]interact_verb[/code].
static func verb(verb_id: int) -> String:
	match verb_id:
		Interactable.Verb.TALK:
			return L10n.t("Talk", &"interact_verb")
		Interactable.Verb.OPEN:
			return L10n.t("Open", &"interact_verb")
		Interactable.Verb.CLOSE:
			return L10n.t("Close", &"interact_verb")
		Interactable.Verb.USE:
			return L10n.t("Use", &"interact_verb")
		Interactable.Verb.READ:
			return L10n.t("Read", &"interact_verb")
		Interactable.Verb.PICK_UP:
			return L10n.t("Pick up", &"interact_verb")
		Interactable.Verb.TRAVEL:
			return L10n.t("Travel", &"interact_verb")
	return ""


## The name of the object ([param object_id] is its [member Interactable.id]); the id itself if it has none.
static func title(object_id: StringName) -> String:
	match object_id:
		&"test_door":
			return L10n.t("Wooden door", &"interact_object")
		&"test_chest", &"vado_gris_vardheim_chest", &"vado_gris_solmarch_chest":
			return L10n.t("Supply chest", &"interact_object")
		&"test_inscription":
			return L10n.t("Carved stone", &"interact_object")
		&"vado_gris_vardheim_quartermaster":
			return DialogueTexts.speaker(object_id)
		&"vado_gris_vardheim_board":
			return L10n.t("Frostwall camp notices", &"interact_object")
		&"vado_gris_solmarch_board":
			return L10n.t("Dawnwall camp notices", &"interact_object")
	return String(object_id)


## What an inscription says, or an empty string if the object has no text.
static func body(object_id: StringName) -> String:
	match object_id:
		&"test_inscription":
			return L10n.t("Whoever opens the door should close it behind them.", &"interact_text")
		&"vado_gris_vardheim_board":
			return L10n.t("Muster at dawn by the fire. No company crosses the river without orders from the sergeant. The wounded go to the tents; the supply chest is for everyone, one issue each.", &"interact_text")
		&"vado_gris_solmarch_board":
			return L10n.t("The ford is contested. Keep to the road, cross the bridge in pairs and report any sign of the Hollow to the sergeant. One issue from the supply chest for each soldier.", &"interact_text")
	return ""


## The notice for a refused or interrupted interaction, an [enum InteractionRules.Result] ([code]OK[/code] and
## [code]STARTED[/code] have none).
static func result(code: int) -> String:
	match code:
		InteractionRules.Result.OUT_OF_RANGE:
			return L10n.t("You are too far away.", &"interact_notice")
		InteractionRules.Result.BUSY:
			return L10n.t("It is already in use.", &"interact_notice")
		InteractionRules.Result.IN_COMBAT:
			return L10n.t("You cannot do that in combat.", &"interact_notice")
		InteractionRules.Result.REQUIREMENT:
			return L10n.t("You do not meet the requirements.", &"interact_notice")
		InteractionRules.Result.DEPLETED:
			return L10n.t("There is nothing left.", &"interact_notice")
		InteractionRules.Result.ALREADY_OPENED:
			return L10n.t("You have already taken your share.", &"interact_notice")
		InteractionRules.Result.NO_SIGHT:
			return L10n.t("You cannot reach it from here.", &"interact_notice")
		InteractionRules.Result.CANCELED:
			return L10n.t("Interrupted.", &"interact_notice")
		InteractionRules.Result.NO_ROOM:
			return L10n.t("Your bag is full.", &"interact_notice")
		InteractionRules.Result.NOT_ALLOWED:
			return L10n.t("You cannot do that now.", &"interact_notice")
	return ""
