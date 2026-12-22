extends SceneTree
## M6-4 exporter: dumps the baked combat catalog (CombatCatalog.tables()) to
## JSON so the Go zone tests can pin player dodge/bow/ability/status ticks
## against the real Godot resources. Usage:
##   godot --headless --path godot-client -s res://tools/export_combat_golden.gd -- --out=<path>

func _shape(s: HitShape) -> Dictionary:
	if s == null:
		return {}
	return {"range_m": s.range_m, "inner_m": s.inner_m, "angle_deg": s.angle_deg,
		"height_min": s.height_min, "height_max": s.height_max}

func _attack(a: AttackTicks) -> Dictionary:
	if a == null:
		return {}
	return {
		"id": a.id, "name": String(a.name), "heavy": a.heavy,
		"windup_ticks": a.windup_ticks, "active_ticks": a.active_ticks,
		"recovery_ticks": a.recovery_ticks, "total_ticks": a.total_ticks,
		"combo_window_ticks": a.combo_window_ticks,
		"cancel_to_dodge_from_ticks": a.cancel_to_dodge_from_ticks,
		"stamina_cost": a.stamina_cost, "lunge_speed": a.lunge_speed,
		"turn_rate": a.turn_rate, "move_speed_scale": a.move_speed_scale,
		"charge_min_ticks": a.charge_min_ticks, "charge_max_ticks": a.charge_max_ticks,
		"charge_move_scale": a.charge_move_scale, "charge_turn_rate": a.charge_turn_rate,
		"projectile_id": a.projectile_id, "projectile_speed_mps": a.projectile_speed_mps,
		"charge_speed_scale": a.charge_speed_scale,
		"shape": _shape(a.shape), "base_damage": a.base_damage, "damage_type": a.damage_type,
		"hyper_armor": a.hyper_armor, "unblockable": a.unblockable,
		"stagger_ticks": a.stagger_ticks, "knockback_speed": a.knockback_speed,
		"charge_damage_scale": a.charge_damage_scale, "stun_ticks": a.stun_ticks,
		"on_hit_status_id": a.on_hit_status_id,
		"on_hit_status_applications": a.on_hit_status_applications,
	}

func _status(s: StatusTicks) -> Dictionary:
	return {
		"id": s.id, "name": String(s.name), "kind": s.kind,
		"move_speed_scale": s.move_speed_scale, "duration_ticks": s.duration_ticks,
		"stacking": s.stacking, "max_stacks": s.max_stacks,
		"pulse_ticks": s.pulse_ticks, "pulse_amount": s.pulse_amount,
		"damage_type": s.damage_type, "magnitude": s.magnitude,
	}

func _ability(a: AbilityTicks) -> Dictionary:
	var out := {
		"id": a.id, "name": String(a.name), "slot": a.slot, "weapon_id": a.weapon_id,
		"consumable_index": a.consumable_index,
		"cast_ticks": a.cast_ticks, "active_ticks": a.active_ticks,
		"recovery_ticks": a.recovery_ticks, "total_ticks": a.total_ticks,
		"cooldown_ticks": a.cooldown_ticks, "channel": a.channel,
		"channel_hold": a.channel_hold, "channel_breaks_on_move": a.channel_breaks_on_move,
		"cancel_to_dodge_from_ticks": a.cancel_to_dodge_from_ticks,
		"cancel_to_attack_from_ticks": a.cancel_to_attack_from_ticks,
		"move_speed_scale": a.move_speed_scale, "turn_rate": a.turn_rate,
		"lunge_speed": a.lunge_speed, "dash_distance_m": a.dash_distance_m,
		"dash_from_ticks": a.dash_from_ticks, "dash_to_ticks": a.dash_to_ticks,
		"dash_direction": a.dash_direction,
		"dash_speeds": Array(a.dash_speeds),
		"usable_in_air": a.usable_in_air, "stamina_restore": a.stamina_restore,
		"blocks": a.blocks, "projectile_id": a.projectile_id,
		"projectile_count": a.projectile_count, "projectile_spread_deg": a.projectile_spread_deg,
		"projectile_speed_mps": a.projectile_speed_mps,
		"hit": _attack(a.hit),
		"self_status_id": a.self_status_id,
		"self_status_applications": a.self_status_applications,
		"self_heal": a.self_heal, "interrupt_on_damage": a.interrupt_on_damage,
		"wall_half_extents": [a.wall_half_extents.x, a.wall_half_extents.y, a.wall_half_extents.z],
		"wall_forward_m": a.wall_forward_m,
	}
	return out

func _initialize() -> void:
	var out_path := ""
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--out="):
			out_path = arg.substr(6)
	if out_path == "":
		out_path = "res://../go-zone-server/internal/game/testdata/player_combat_v2.json"
	var t: CombatTables = CombatCatalog.tables()
	var data := {}
	var rules := t.rules
	data["rules"] = {
		"stamina_max": rules.stamina_max,
		"stamina_regen_per_tick": rules.stamina_regen_per_tick,
		"stamina_regen_delay_ticks": t.regen_delay_ticks,
		"exhausted_regen_per_tick": rules.exhausted_regen_per_tick,
		"exhausted_exit_threshold": rules.exhausted_exit_threshold,
		"hold_to_heavy_ticks": rules.hold_to_heavy_ticks,
		"input_buffer_ticks": rules.input_buffer_ticks,
		"parry_window_ticks": rules.parry_window_ticks,
		"parry_cooldown_ticks": rules.parry_cooldown_ticks,
		"parry_stagger_s": rules.parry_stagger_s,
		"guard_break_stun_s": rules.guard_break_stun_s,
		"backstab_angle_deg": rules.backstab_angle_deg,
		"crit_multiplier": rules.crit_multiplier,
		"swap_ticks": t.swap_ticks,
		"consumable_cooldown_ticks": t.consumable_cooldown_ticks,
		"downed_ticks": t.downed_ticks,
		"revive_ticks": t.revive_ticks,
		"execute_ticks": t.execute_ticks,
		"structure_slash_multiplier": rules.structure_slash_multiplier,
		"structure_pierce_multiplier": rules.structure_pierce_multiplier,
		"structure_blunt_multiplier": rules.structure_blunt_multiplier,
		"structure_elemental_multiplier": rules.structure_elemental_multiplier,
		"armor_reference": rules.armor_reference,
		"armor_reference_elemental": rules.armor_reference_elemental,
		"ability_block_angle_deg": rules.ability_block_angle_deg,
		"ability_block_stamina_per_damage": rules.ability_block_stamina_per_damage,
		"max_projectiles_per_shooter": rules.max_projectiles_per_shooter,
		"max_projectiles_per_zone": rules.max_projectiles_per_zone,
		"consumable_ids": Array(t.consumable_ids),
		"default_template_id": t.default_template_id,
	}
	var attacks := {}
	for a: AttackTicks in t.attacks:
		attacks[String(a.name)] = _attack(a)
	data["attacks"] = attacks
	data["attack_ids"] = _ids(t.attack_ids)
	data["weapon_ids"] = _ids(t.weapon_ids)
	data["ability_ids"] = _ids(t.ability_ids)
	data["status_ids"] = _ids(t.status_ids)
	data["projectile_ids"] = _ids(t.projectile_ids)
	var weapons := {}
	for w: WeaponTicks in t.weapons:
		var d := {}
		if w.dodge != null:
			d = {
				"duration_ticks": w.dodge.duration_ticks,
				"invulnerable_from_ticks": w.dodge.invulnerable_from_ticks,
				"invulnerable_to_ticks": w.dodge.invulnerable_to_ticks,
				"distance_m": w.dodge.distance_m,
				"stamina_cost": w.dodge.stamina_cost,
				"cancel_to_attack_from_ticks": w.dodge.cancel_to_attack_from_ticks,
				"speeds": Array(w.dodge.speeds),
			}
		weapons[String(w.name)] = {
			"id": w.id, "light_ids": Array(w.light_ids), "heavy_id": w.heavy_id,
			"block_move_scale": w.block_move_scale, "block_turn_rate": w.block_turn_rate,
			"block_angle_deg": w.block_angle_deg, "block_mitigation": w.block_mitigation,
			"block_stamina_per_damage": w.block_stamina_per_damage,
			"can_block": w.can_block, "ability_ids": Array(w.ability_ids),
			"ability_pool_ids": Array(w.ability_pool_ids),
			"default_picks": Array(w.default_picks), "uses_mana": w.uses_mana,
			"backstab_multiplier": w.backstab_multiplier, "dodge": d,
		}
	data["weapons"] = weapons
	var abilities := {}
	for a: AbilityTicks in t.abilities:
		abilities[String(a.name)] = _ability(a)
	data["abilities"] = abilities
	var statuses := {}
	for s: StatusTicks in t.statuses:
		statuses[String(s.name)] = _status(s)
	data["statuses"] = statuses
	var projectiles := {}
	for p: ProjectileTicks in t.projectiles:
		projectiles[String(p.name)] = {
			"id": p.id, "gravity": p.gravity, "radius_m": p.radius_m,
			"lifetime_ticks": p.lifetime_ticks,
		}
	data["projectiles"] = projectiles
	data["errors"] = Array(t.errors)
	var text := JSON.stringify(data, "  ")
	var f := FileAccess.open(out_path, FileAccess.WRITE)
	if f == null:
		push_error("cannot write " + out_path)
		quit(1)
		return
	f.store_string(text)
	f.close()
	print("wrote ", out_path, " attacks=", t.attacks.size(), " weapons=", t.weapons.size(),
		" abilities=", t.abilities.size(), " statuses=", t.statuses.size(),
		" projectiles=", t.projectiles.size(), " errors=", t.errors.size())
	quit(0)

func _ids(d: Dictionary) -> Dictionary:
	var out := {}
	for k: StringName in d.keys():
		out[String(k)] = int(d[k])
	return out
