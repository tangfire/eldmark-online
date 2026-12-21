extends TestCase
## M6-2C-06 §2 — the graphical party report verdict and its pure checks,
## executed without the scene (positive AND negative cases per behavior):
##   * evaluate_report: required-item FAIL / BLOCKED / missing / conflict /
##     errors fail the role report; legitimate repeats do not;
##   * item15 share_offer_ok: only the protocol success ({ok:true,
##     offer_id}) passes — any error response fails;
##   * item18 invite_refused_ambiguous: only code52 "target not found or
##     ambiguous" passes;
##   * item16 quest_starts_at_zero: active + zero progress; the real DTO
##     omitting `progress` means zero; missing record / wrong quest /
##     completed / non-zero fail;
##   * items7/8 status_sample_ok: online, non-stale, expected zone, valid
##     HP and finite position, consecutive frames, 2 Hz interval band;
##   * title_shows_name: display name shown, no cr_ internal id.
##
## Run: godot --headless --path godot-client -s res://tests/run_tests.gd
##      -- --filter=party_live_report

const PLP = preload("res://scripts/client/party/party_live_probe.gd")


func _pass_set(role: String, overrides: Dictionary = {}) -> Array:
	var out: Array = []
	for id: Variant in PLP.REQUIRED_ITEMS.get(role, []):
		var v: String = str(overrides.get(int(id), "PASS"))
		if v == "MISSING":
			continue
		out.append({"item": int(id), "verdict": v, "note": "case"})
	return out


# --- evaluate_report: positive controls ------------------------------------------

func test_report_complete_role_passes() -> void:
	for role: String in PLP.REQUIRED_ITEMS.keys():
		var v: Dictionary = PLP.evaluate_report(role, _pass_set(role), [])
		if not assert_true(bool(v.get("ok", false)), "role %s should pass: %s" % [role, str(v)]):
			return
		assert_eq(int((v.get("missing_items", []) as Array).size()), 0, role)
		assert_eq(int((v.get("failed_items", []) as Array).size()), 0, role)
		assert_eq(int((v.get("conflicts", []) as Array).size()), 0, role)


func test_report_legit_repeats_are_not_conflicts() -> void:
	# item 19 fires after every popup; item 3 fires on rejection and acceptance
	var findings: Array = _pass_set("invitee")
	findings.append({"item": 19, "verdict": "PASS", "note": "tras rechazar"})
	findings.append({"item": 19, "verdict": "PASS", "note": "tras aceptar"})
	findings.append({"item": 3, "verdict": "PASS", "note": "rechazo"})
	var v: Dictionary = PLP.evaluate_report("invitee", findings, [])
	assert_true(bool(v.get("ok", false)), str(v))
	assert_eq(int((v.get("conflicts", []) as Array).size()), 0, "repeats must not conflict")


# --- evaluate_report: negative cases ---------------------------------------------

func test_report_fail_finding_fails() -> void:
	var v: Dictionary = PLP.evaluate_report("third",
			_pass_set("third", {16: "FAIL"}), [])
	assert_false(bool(v.get("ok", true)), "a FAIL finding must fail the report")
	assert_true((v.get("failed_items", []) as Array).has(16), str(v))
	assert_eq(str((v.get("item_verdicts", {}) as Dictionary).get(16, "")), "FAIL")


func test_report_blocked_finding_fails() -> void:
	var v: Dictionary = PLP.evaluate_report("inviter",
			_pass_set("inviter", {15: "BLOCKED"}), [])
	assert_false(bool(v.get("ok", true)), "a BLOCKED finding must fail the report")
	assert_true((v.get("failed_items", []) as Array).has(15), str(v))
	assert_eq(str((v.get("item_verdicts", {}) as Dictionary).get(15, "")), "BLOCKED")


func test_report_missing_required_item_fails() -> void:
	var findings: Array = _pass_set("inviter")
	findings.append({"item": 7, "verdict": "PASS", "note": "extra"})
	# drop the required item 8 entirely
	var kept: Array = []
	for f: Dictionary in findings:
		if int(f["item"]) != 8:
			kept.append(f)
	var v: Dictionary = PLP.evaluate_report("inviter", kept, [])
	assert_false(bool(v.get("ok", true)), "a missing required item must fail")
	assert_true((v.get("missing_items", []) as Array).has(8), str(v))


func test_report_pass_and_fail_conflict_fails() -> void:
	var findings: Array = _pass_set("inviter")
	findings.append({"item": 15, "verdict": "FAIL", "note": "conflict"})
	var v: Dictionary = PLP.evaluate_report("inviter", findings, [])
	assert_false(bool(v.get("ok", true)), "PASS+FAIL for one item is a conflict")
	assert_true((v.get("conflicts", []) as Array).has(15), str(v))
	assert_eq(str((v.get("item_verdicts", {}) as Dictionary).get(15, "")), "FAIL")


func test_report_errors_alone_fail() -> void:
	var v: Dictionary = PLP.evaluate_report("third", _pass_set("third"), ["boom"])
	assert_false(bool(v.get("ok", true)), "errors must fail even with all items PASS")


# --- item 15: sender's protocol answer -------------------------------------------

func test_share_offer_ok_accepts_only_protocol_success() -> void:
	assert_true(PLP.share_offer_ok({"ok": true, "code": 0,
			"payload": {"ok": true, "offer_id": "share:cr_a:1"}}))
	assert_false(PLP.share_offer_ok({"ok": false, "code": 93,
			"error": "No estás en la zona de esta oferta."}), "any error fails")
	assert_false(PLP.share_offer_ok({"ok": false, "code": 9, "error": "x"}))
	assert_false(PLP.share_offer_ok({"ok": true, "code": 0, "payload": {"ok": true}}),
			"success without offer_id is not conforming")
	assert_false(PLP.share_offer_ok({"ok": true, "code": 0, "payload": {"ok": false}}))
	assert_false(PLP.share_offer_ok({"ok": true, "code": 0, "payload": "text"}))
	assert_false(PLP.share_offer_ok({}), "no answer fails")


# --- item 18: ambiguity refusal ---------------------------------------------------

func test_invite_refused_ambiguous_accepts_only_the_ambiguous_refusal() -> void:
	assert_true(PLP.invite_refused_ambiguous({"ok": false, "code": 52,
			"error": "party: target not found or ambiguous"}))
	# over the WS pipeline every runtime code arrives as7: the message is
	# the discriminator (observed live in M6-2C-06 item18)
	assert_true(PLP.invite_refused_ambiguous({"ok": false, "code": 7,
			"error": "party: target not found or ambiguous"}))
	assert_false(PLP.invite_refused_ambiguous({"ok": false, "code": 7,
			"error": "party: stale session"}), "code7 with another message fails")
	assert_false(PLP.invite_refused_ambiguous({"ok": false, "code": 0,
			"error": "party: target not found or ambiguous"}), "code0 fails")
	assert_false(PLP.invite_refused_ambiguous({"ok": true, "code": 0,
			"payload": {"ok": true}}), "a success is not the ambiguity rule")
	assert_false(PLP.invite_refused_ambiguous({"ok": false, "code": 56,
			"error": "party: target is in another party"}), "other code fails")
	assert_false(PLP.invite_refused_ambiguous({"ok": false, "code": 52,
			"error": "party: target unavailable"}), "other message fails")
	assert_false(PLP.invite_refused_ambiguous({}), "no answer fails")


# --- item 16: own record active + zero progress -----------------------------------

func _quest_snap(entries: Array) -> Dictionary:
	return {"ok": true, "error": "", "snapshot": entries}


func test_quest_starts_at_zero_positive_shapes() -> void:
	# progress omitted by the real DTO (omitempty) means zero
	var r: Dictionary = PLP.quest_starts_at_zero(_quest_snap([
			{"quest_id": "ford_captain_felled", "state": "active", "complete": false}]),
			"ford_captain_felled")
	assert_true(bool(r.get("ok", false)), str(r))
	r = PLP.quest_starts_at_zero(_quest_snap([
			{"quest_id": "ford_captain_felled", "state": "active", "progress": {}}]),
			"ford_captain_felled")
	assert_true(bool(r.get("ok", false)), str(r))
	r = PLP.quest_starts_at_zero(_quest_snap([
			{"quest_id": "ford_captain_felled", "state": "active",
				"progress": {"kills": 0}}]), "ford_captain_felled")
	assert_true(bool(r.get("ok", false)), str(r))


func test_quest_starts_at_zero_negatives_fail() -> void:
	# non-zero progress fails
	var r: Dictionary = PLP.quest_starts_at_zero(_quest_snap([
			{"quest_id": "ford_captain_felled", "state": "active",
				"progress": {"kills": 1}}]), "ford_captain_felled")
	assert_false(bool(r.get("ok", true)), "non-zero progress must fail")
	# missing record fails
	r = PLP.quest_starts_at_zero(_quest_snap([
			{"quest_id": "daily_patrol", "state": "active"}]), "ford_captain_felled")
	assert_false(bool(r.get("ok", true)), "missing record must fail")
	# completed state fails
	r = PLP.quest_starts_at_zero(_quest_snap([
			{"quest_id": "ford_captain_felled", "state": "completed"}]),
			"ford_captain_felled")
	assert_false(bool(r.get("ok", true)), "completed must fail")
	# failed get_quests fails
	r = PLP.quest_starts_at_zero({"ok": false, "error": "boom", "snapshot": []},
			"ford_captain_felled")
	assert_false(bool(r.get("ok", true)), "get_quests failure must fail")
	# unreadable progress fails
	r = PLP.quest_starts_at_zero(_quest_snap([
			{"quest_id": "ford_captain_felled", "state": "active", "progress": "x"}]),
			"ford_captain_felled")
	assert_false(bool(r.get("ok", true)), "non-dict progress must fail")


# --- items 7/8: status sample -----------------------------------------------------

func _sample(overrides: Dictionary = {}) -> Dictionary:
	var base: Dictionary = {
		"window_ms": 2200, "seq_count": 5,
		"seqs": [[0, 10], [510, 11], [1010, 12], [1510, 13], [2010, 14]],
		"intervals_ms": [510, 500, 500, 500],
		"online": true, "stale": false, "zone": "vado_gris_b",
		"health_q": 255, "health": 1.0, "pos": Vector3(10.0, 0.0, -20.0),
		"pos_changes": 3,
	}
	for k: Variant in overrides.keys():
		base[k] = overrides[k]
	return base


func test_status_sample_ok_positive() -> void:
	assert_true(PLP.status_sample_ok(_sample(), "vado_gris_b"))
	assert_near(PLP.mean_interval_ms([510, 500, 500, 500]), 502.5, 0.01)
	assert_near(PLP.mean_interval_ms([]), -1.0, 0.01)


func test_status_sample_ok_negatives() -> void:
	assert_false(PLP.status_sample_ok(_sample({"online": false}), "vado_gris_b"), "offline")
	assert_false(PLP.status_sample_ok(_sample({"stale": true}), "vado_gris_b"), "stale")
	assert_false(PLP.status_sample_ok(_sample({"zone": "vado_gris_a"}), "vado_gris_b"),
			"wrong zone")
	assert_false(PLP.status_sample_ok(_sample({"health_q": 0}), "vado_gris_b"), "dead health")
	assert_false(PLP.status_sample_ok(_sample({"health_q": 300}), "vado_gris_b"), "health range")
	assert_false(PLP.status_sample_ok(_sample({"pos": "text"}), "vado_gris_b"), "no position")
	assert_false(PLP.status_sample_ok(_sample({"pos": Vector3(NAN, 0, 0)}), "vado_gris_b"),
			"non-finite position")
	assert_false(PLP.status_sample_ok(_sample({"seq_count": 1, "intervals_ms": []}),
			"vado_gris_b"), "no consecutive frames")
	assert_false(PLP.status_sample_ok(_sample({"intervals_ms": [1000, 1000],
			"seq_count": 3}), "vado_gris_b"), "1 Hz is not 2 Hz")
	assert_false(PLP.status_sample_ok(_sample({"intervals_ms": [200, 200],
			"seq_count": 3}), "vado_gris_b"), "5 Hz is not 2 Hz")


# --- prompt titles ----------------------------------------------------------------

func test_title_shows_name() -> void:
	assert_true(PLP.title_shows_name("GraphAna te invita a su grupo", "GraphAna"))
	assert_true(PLP.title_shows_name("GraphAna te ofrece la misión X", "GraphAna"))
	assert_false(PLP.title_shows_name("cr_XVNACUOGLZRZNYQB te invita a su grupo", "GraphAna"))
	assert_false(PLP.title_shows_name("GraphAna (cr_XVNACUOGLZRZNYQB) te invita", "GraphAna"),
			"an internal id must never show")
	assert_false(PLP.title_shows_name("", "GraphAna"))
