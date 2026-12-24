#!/usr/bin/env python3
"""M7-04 §C: verify the local dual graphical Godot demo reports.

Checks both real rendered clients entered the real vado_gris map, saw each
other, moved/jumped/dodged, produced attacks/hits/deaths/respawns, the bow
client fired projectiles/abilities, captured real screenshots, and that both
clients observed the same NPC trajectory (aligned across their 30 Hz snapshot
parity, linear interpolation; small interpolation error expected).
"""
import argparse
import json
import math
import os
import re
import sys


def load(path):
    with open(path, "r", encoding="utf-8") as fh:
        return json.load(fh)


def load_filler_protocol(d):
    path = os.path.join(d, "godot_filler.log")
    if not os.path.isfile(path):
        return {}
    with open(path, "r", encoding="utf-8", errors="replace") as fh:
        for line in fh:
            if line.startswith("GODOT_GO_ZONE_PROBE_PROTOCOL "):
                try:
                    return json.loads(line[len("GODOT_GO_ZONE_PROBE_PROTOCOL "):].strip())
                except Exception:  # noqa: BLE001
                    return {}
    return {}


def load_zone_metrics(d):
    path = os.path.join(d, "zone-metrics.txt")
    vals = {}
    accounts = {}
    if not os.path.isfile(path):
        return vals, accounts
    pat = re.compile(r"^tickfire_zone_event_session\{([^}]*)\}\s+1$")
    with open(path, "r", encoding="utf-8", errors="replace") as fh:
        for line in fh:
            line = line.strip()
            if not line or line.startswith("#"):
                continue
            m = pat.match(line)
            if m:
                kv = {}
                for item in m.group(1).split(","):
                    if "=" in item:
                        k, v = item.split("=", 1)
                        kv[k.strip()] = v.strip().strip('"')
                try:
                    sid = int(kv.get("session_id", "0"))
                except ValueError:
                    continue
                if sid > 0:
                    def gi(k, default=0):
                        try:
                            return int(kv.get(k, default))
                        except ValueError:
                            return default
                    accounts[sid] = {
                        "session_id": sid, "protocol_version": gi("protocol_version"),
                        "closed": kv.get("closed", "false") == "true",
                        "close_reason": gi("close_reason"), "first_seq": gi("first_seq"),
                        "last_seq": gi("last_seq"), "enqueued": gi("enqueued"),
                        "acked": gi("acked"), "retransmitted": gi("retransmitted"),
                        "dropped": gi("dropped"), "removed_on_close": gi("removed_on_close"),
                        "queue_rejected": gi("queue_rejected"), "pending": gi("pending"),
                    }
                continue
            parts = line.split()
            if len(parts) != 2 or "{" in parts[0]:
                continue
            try:
                vals[parts[0]] = float(parts[1])
            except ValueError:
                pass
    return vals, accounts


def interp_at(samples, tick):
    """samples: dict tick -> [tick, x, y, z, action, health_q]"""
    if tick in samples:
        return samples[tick][1:4]
    lo = None
    hi = None
    for t in samples:
        if t < tick and (lo is None or t > lo):
            lo = t
        if t > tick and (hi is None or t < hi):
            hi = t
    if lo is None or hi is None:
        return None
    a = samples[lo]
    b = samples[hi]
    w = (tick - lo) / float(hi - lo)
    return [
        a[1] + (b[1] - a[1]) * w,
        a[2] + (b[2] - a[2]) * w,
        a[3] + (b[3] - a[3]) * w,
    ]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--expect-wire-version", type=int, default=0,
                    help="0=report only; 3/4=require both clients negotiated this protocol version")
    args = ap.parse_args()
    d = args.dir
    A = load(os.path.join(d, "A_report.json"))
    B = load(os.path.join(d, "B_report.json"))
    checks = []

    def chk(name, ok, detail):
        checks.append({"check": name, "ok": bool(ok), "detail": str(detail)})

    expected_wire = args.expect_wire_version
    for label, r in (("A", A), ("B", B)):
        chk(f"{label}_exit_zero", r.get("exit_code") == 0, f"exit={r.get('exit_code')} failed={r.get('failed')!r}")
        pinfo = r.get("protocol_info") or {}
        chk(f"{label}_protocol_info_present", isinstance(pinfo, dict) and int(pinfo.get("wire_version", 0)) in (3, 4),
            f"wire_version={pinfo.get('wire_version')} event_batch={pinfo.get('event_batch')} ack_batch={pinfo.get('ack_batch')}")
        if expected_wire in (3, 4):
            chk(f"{label}_wire_version_{expected_wire}", int(pinfo.get("wire_version", 0)) == expected_wire,
                f"wire_version={pinfo.get('wire_version')} expected={expected_wire} preferred={pinfo.get('preferred_version')}")
            if expected_wire == 4:
                chk(f"{label}_event_batch_negotiated", bool(pinfo.get("event_batch")),
                    f"event_batch={pinfo.get('event_batch')} ack_batch={pinfo.get('ack_batch')}")
                chk(f"{label}_both_capabilities", bool(pinfo.get("event_batch")) and bool(pinfo.get("ack_batch")),
                    f"event_batch={pinfo.get('event_batch')} ack_batch={pinfo.get('ack_batch')}")
                ebd = int(pinfo.get("event_batch_datagrams", 0))
                ebe = int(pinfo.get("event_batch_events", 0))
                abd = int(pinfo.get("ack_batch_datagrams", 0))
                abi = int(pinfo.get("ack_batch_items", 0))
                chk(f"{label}_event_batch_observed", ebd > 0 and ebe > 0,
                    f"event_batch_datagrams={ebd} event_batch_events={ebe} single_event_events={pinfo.get('single_event_events')}")
                chk(f"{label}_ack_batch_observed", abd > 0 and abi > 0 and abi >= ebe,
                    f"ack_batch_datagrams={abd} ack_batch_items={abi} event_batch_events={ebe} "
                    f"ack_single_datagrams={pinfo.get('ack_single_datagrams')} ack_single_items={pinfo.get('ack_single_items')}")
                delivered = int(pinfo.get("events_delivered", 0))
                dup = int(pinfo.get("duplicate_events_suppressed", 0))
                arrival = ebe + int(pinfo.get("single_event_events", 0))
                chk(f"{label}_wire_event_accounting",
                    delivered + dup == arrival and int(pinfo.get("event_apply_gaps", 0)) == 0 and delivered > 0,
                    f"delivered={delivered} duplicate_suppressed={dup} wire_arrivals={arrival} "
                    f"apply_gaps={pinfo.get('event_apply_gaps')}")
            else:
                chk(f"{label}_v3_no_event_batch", not bool(pinfo.get("event_batch")) and not bool(pinfo.get("ack_batch")),
                    f"event_batch={pinfo.get('event_batch')} ack_batch={pinfo.get('ack_batch')}")
                chk(f"{label}_v3_single_acks",
                    int(pinfo.get("ack_single_datagrams", 0)) > 0 and int(pinfo.get("ack_single_items", 0)) > 0
                    and int(pinfo.get("event_batch_datagrams", 0)) == 0 and int(pinfo.get("ack_batch_datagrams", 0)) == 0,
                    f"ack_single_datagrams={pinfo.get('ack_single_datagrams')} ack_single_items={pinfo.get('ack_single_items')} "
                    f"event_batch_datagrams={pinfo.get('event_batch_datagrams')} ack_batch_datagrams={pinfo.get('ack_batch_datagrams')}")
                delivered = int(pinfo.get("events_delivered", 0))
                dup = int(pinfo.get("duplicate_events_suppressed", 0))
                arrival = int(pinfo.get("single_event_events", 0))
                chk(f"{label}_wire_event_accounting",
                    delivered + dup == arrival and int(pinfo.get("event_apply_gaps", 0)) == 0 and delivered > 0,
                    f"delivered={delivered} duplicate_suppressed={dup} wire_arrivals={arrival} "
                    f"apply_gaps={pinfo.get('event_apply_gaps')}")
        chk(f"{label}_entered_world", bool(r.get("entered_world")), r.get("entered_world"))
        chk(f"{label}_zone_vado_gris", r.get("zone") == "vado_gris", r.get("zone"))
        chk(f"{label}_in_world_ever", bool(r.get("entered_world")) and r.get("net_id", 0) > 0,
            f"net_id={r.get('net_id')}")
        chk(f"{label}_saw_partner", bool(r.get("saw_other_player")) and r.get("partner_name") in (r.get("other_players") or {}),
            f"partner={r.get('partner_name')} others={list((r.get('other_players') or {}).keys())}")
        own = r.get("own") or {}
        chk(f"{label}_moved", float(own.get("moved_total_m", 0)) > 1.0, f"moved={own.get('moved_total_m')}m")
        chk(f"{label}_jumped", bool(own.get("airborne_seen")), f"min_y={own.get('min_y')} max_y={own.get('max_y')}")
        chk(f"{label}_dodged", "DODGE" in (own.get("actions_seen") or []), own.get("actions_seen"))
        chk(f"{label}_screenshots", len(r.get("screenshots") or []) >= 3, f"count={len(r.get('screenshots') or [])}")
        fps = r.get("fps") or {}
        chk(f"{label}_fps_positive", float(fps.get("avg", 0)) > 5.0, f"avg={fps.get('avg')} min={fps.get('min')}")
        chk(f"{label}_npc_seen", len(r.get("npc_names") or []) > 0 and bool(r.get("npc_positions_changed")),
            f"npcs={r.get('npc_names')} moved={r.get('npc_positions_changed')}")
    chk("distinct_identities", A.get("net_id") != B.get("net_id") and A.get("name") != B.get("name"),
        f"A={A.get('name')}#{A.get('net_id')} B={B.get('name')}#{B.get('net_id')}")

    # Inputs requested via the real device input path.
    all_inputs = {}
    for label, r in (("A", A), ("B", B)):
        acts = [e.get("action") for e in (r.get("input_log") or [])]
        all_inputs[label] = acts
        chk(f"{label}_input_actions", len(acts) > 0, f"actions={sorted(set(acts))}")
        acts_set = set(acts)
        chk(f"{label}_bow_projectile_and_abilities",
            int(r.get("projectiles_seen", 0)) > 0 and {"primary_attack", "ability_1", "ability_2", "ability_3"}.issubset(acts_set),
            f"projectiles={r.get('projectiles_seen')} actions={sorted(acts_set)}")

    total_hits = sum(int(v) for r in (A, B) for k, v in (r.get("events_total") or {}).items() if k == "1")
    total_deaths = sum(int(v) for r in (A, B) for k, v in (r.get("events_total") or {}).items() if k == "2")
    total_respawns = sum(int(v) for r in (A, B) for k, v in (r.get("events_total") or {}).items() if k == "4")
    chk("combat_hits", total_hits >= 2, f"hits={total_hits}")
    chk("combat_death", total_deaths >= 1, f"deaths={total_deaths}")
    chk("combat_respawn", total_respawns >= 1, f"respawns={total_respawns}")
    own_death = any((r.get("own") or {}).get("death_seen") for r in (A, B))
    own_respawn = any((r.get("own") or {}).get("respawn_after_death") for r in (A, B))
    chk("own_death_respawn_observed", own_death and own_respawn,
        f"death={own_death} respawn={own_respawn}")
    # M7-05 §G strong constraints: actual skill submission -> skill id HIT ->
    # slowed status application/duration/expiry and both clients observing
    # the same server ticks. Key presses alone are not accepted as proof.
    proto_a = A.get("protocol_info") or {}
    proto_b = B.get("protocol_info") or {}
    if expected_wire in (3, 4):
        chk("both_clients_same_wire_version",
            int(proto_a.get("wire_version", 0)) == expected_wire and int(proto_b.get("wire_version", 0)) == expected_wire,
            f"A={proto_a.get('wire_version')} B={proto_b.get('wire_version')} expected={expected_wire}")
    for label, r in (("A", A), ("B", B)):
        st = r.get("status_summary") or {}
        ah = r.get("ability_hits") or {}
        chk(f"{label}_slowing_skill_id_hit",
            int(st.get("slowed_hits", 0)) >= 1 and int(ah.get("16386", 0)) >= 1,
            f"slowed_hits={st.get('slowed_hits')} ability_hits={ah}")
        chk(f"{label}_status_applied_slowed",
            int(st.get("applied_events", 0)) >= 1 and int(st.get("duration_ticks", 0)) == 180,
            f"applied_events={st.get('applied_events')} duration_ticks={st.get('duration_ticks')} "
            f"applied_tick={st.get('applied_tick')} until_tick={st.get('until_tick')} target={st.get('target_net_id')}")
        active_ticks = st.get("active_ticks") or []
        chk(f"{label}_status_display_active_and_expired",
            bool(st.get("client_active_seen")) and bool(st.get("client_expired_seen"))
            and int(st.get("client_expired_tick", -1)) >= int(st.get("until_tick", 0))
            and len(active_ticks) > 0
            and max(active_ticks) < int(st.get("until_tick", 0))
            and min(active_ticks) >= int(st.get("applied_tick", 0)),
            f"active_seen={st.get('client_active_seen')} expired_seen={st.get('client_expired_seen')} "
            f"active_ticks={active_ticks[:3]}..{active_ticks[-2:] if active_ticks else []} "
            f"applied={st.get('applied_tick')} until={st.get('until_tick')} expired_tick={st.get('client_expired_tick')}")
    sa = A.get("status_summary") or {}
    sb = B.get("status_summary") or {}
    chk("status_ticks_match_both_clients",
        int(sa.get("applied_tick", -1)) >= 0 and int(sa.get("applied_tick", -1)) == int(sb.get("applied_tick", -2))
        and int(sa.get("until_tick", -1)) == int(sb.get("until_tick", -2))
        and int(sa.get("duration_ticks", 0)) == 180,
        f"A=({sa.get('applied_tick')},{sa.get('until_tick')}) B=({sb.get('applied_tick')},{sb.get('until_tick')}) duration={sa.get('duration_ticks')}")
    # Server-side status result read from zone-metrics.txt (same run dir).
    zone_vals, zone_accounts = load_zone_metrics(d)
    srv = {k: zone_vals[k] for k in ("game_status_applied", "game_status_removed", "game_status_pulses", "game_live_status_effects") if k in zone_vals}
    chk("server_status_applied_and_removed",
        srv.get("game_status_applied", 0) >= 1 and srv.get("game_status_removed", 0) >= 1,
        f"game_status_applied={srv.get('game_status_applied')} game_status_removed={srv.get('game_status_removed')} "
        f"game_status_pulses={srv.get('game_status_pulses')} live_status_effects={srv.get('game_live_status_effects')}")

    # M7-06 D: separate A/B/filler/server protocol + ACK + lifecycle accounting.
    filler = load_filler_protocol(d)
    chk("filler_protocol_present", isinstance(filler, dict) and int(filler.get("wire_version", 0)) in (3, 4),
        f"wire={filler.get('wire_version')} event_batch={filler.get('event_batch')} ack_batch={filler.get('ack_batch')}")
    chk("filler_short_client_v3", int(filler.get("wire_version", 0)) == 3 and not bool(filler.get("event_batch")),
        f"wire={filler.get('wire_version')} event_batch={filler.get('event_batch')} "
        f"events_delivered={filler.get('events_delivered')} ack_single_dgrams={filler.get('ack_single_datagrams')}")
    if expected_wire == 4:
        chk("server_v4_batches_observed",
            zone_vals.get("tickfire_zone_event_batch_datagrams", 0) > 0 and
            zone_vals.get("tickfire_zone_event_batch_events", 0) > 0 and
            zone_vals.get("tickfire_zone_event_ack_batch_datagrams", 0) > 0 and
            zone_vals.get("tickfire_zone_event_ack_items", 0) > 0,
            f"event_batch_dgrams={zone_vals.get('tickfire_zone_event_batch_datagrams')} "
            f"event_batch_events={zone_vals.get('tickfire_zone_event_batch_events')} "
            f"ack_batch_dgrams={zone_vals.get('tickfire_zone_event_ack_batch_datagrams')} "
            f"ack_items={zone_vals.get('tickfire_zone_event_ack_items')} "
            f"single_event_dgrams={zone_vals.get('tickfire_zone_event_single_datagrams')} "
            f"single_ack_dgrams={zone_vals.get('tickfire_zone_event_ack_datagrams')}")
    elif expected_wire == 3:
        chk("server_v3_no_batches",
            zone_vals.get("tickfire_zone_event_batch_datagrams", 0) == 0 and
            zone_vals.get("tickfire_zone_event_ack_batch_datagrams", 0) == 0 and
            zone_vals.get("tickfire_zone_event_single_datagrams", 0) > 0 and
            zone_vals.get("tickfire_zone_event_ack_datagrams", 0) > 0,
            f"event_batch_dgrams={zone_vals.get('tickfire_zone_event_batch_datagrams')} "
            f"ack_batch_dgrams={zone_vals.get('tickfire_zone_event_ack_batch_datagrams')} "
            f"single_event_dgrams={zone_vals.get('tickfire_zone_event_single_datagrams')} "
            f"single_ack_dgrams={zone_vals.get('tickfire_zone_event_ack_datagrams')}")
    srv_enq = int(zone_vals.get("tickfire_zone_events_enqueued", 0))
    srv_ack = int(zone_vals.get("tickfire_zone_events_acked", 0))
    srv_pending = int(zone_vals.get("tickfire_zone_pending_events", 0))
    srv_drop = int(zone_vals.get("tickfire_zone_events_dropped", 0))
    srv_removed = int(zone_vals.get("tickfire_zone_events_removed_on_close", 0))
    acc_enq = sum(a["enqueued"] for a in zone_accounts.values())
    acc_ack = sum(a["acked"] for a in zone_accounts.values())
    acc_pending = sum(a["pending"] for a in zone_accounts.values())
    acc_drop = sum(a["dropped"] for a in zone_accounts.values())
    acc_removed = sum(a["removed_on_close"] for a in zone_accounts.values())
    chk("server_event_accounting_balanced",
        srv_enq == srv_ack + srv_pending + srv_drop + srv_removed and
        srv_enq == acc_enq and srv_ack == acc_ack and srv_pending == acc_pending and
        srv_drop == acc_drop and srv_removed == acc_removed,
        f"metrics enq={srv_enq} acked={srv_ack} pending={srv_pending} dropped={srv_drop} removed_on_close={srv_removed}; "
        f"accounts enq={acc_enq} acked={acc_ack} pending={acc_pending} dropped={acc_drop} removed_close={acc_removed}")
    closed_accounts = [a for a in zone_accounts.values() if a["closed"]]
    chk("server_closed_sessions_accounted",
        len(zone_accounts) >= 3 and len(closed_accounts) == len(zone_accounts) and
        all(a["pending"] == 0 for a in zone_accounts.values()),
        f"accounts={len(zone_accounts)} closed={len(closed_accounts)} pending={acc_pending} "
        f"removed_on_close={acc_removed} protocols={sorted(a['protocol_version'] for a in zone_accounts.values())}")
    v4_accounts = [a for a in zone_accounts.values() if a["protocol_version"] == 4]
    v3_accounts = [a for a in zone_accounts.values() if a["protocol_version"] == 3]
    if expected_wire == 4:
        chk("server_mixed_v4_and_v3_sessions", len(v4_accounts) >= 2 and len(v3_accounts) >= 1,
            f"v4_sessions={len(v4_accounts)} v3_sessions={len(v3_accounts)}")
    else:
        chk("server_v3_sessions", len(v4_accounts) == 0 and len(v3_accounts) >= 3,
            f"v4_sessions={len(v4_accounts)} v3_sessions={len(v3_accounts)}")
    chk("server_no_error_counters",
        zone_vals.get("tickfire_zone_event_batch_encode_errors", 0) == 0 and
        zone_vals.get("tickfire_zone_events_queue_rejected", 0) == 0 and
        zone_vals.get("tickfire_zone_kick_overflow", 0) == 0 and
        zone_vals.get("tickfire_zone_event_ack_batches_throttled", 0) == 0,
        f"encode_errors={zone_vals.get('tickfire_zone_event_batch_encode_errors')} "
        f"queue_rejected={zone_vals.get('tickfire_zone_events_queue_rejected')} "
        f"kick_overflow={zone_vals.get('tickfire_zone_kick_overflow')} "
        f"ack_throttled={zone_vals.get('tickfire_zone_event_ack_batches_throttled')}")

    # Same NPC trajectory on both clients (raw snapshot sample positions).
    ta = {int(k): v for k, v in (A.get("npc_trajectories") or {}).items()}
    tb = {int(k): v for k, v in (B.get("npc_trajectories") or {}).items()}
    common_ids = sorted(set(ta) & set(tb))
    traj = []
    for nid in common_ids:
        ma = {int(x[0]): x for x in ta[nid]}
        mb = {int(x[0]): x for x in tb[nid]}
        lo = max(min(ma), min(mb))
        hi = min(max(ma), max(mb))
        # Exact common server ticks: A and B share snapshot tick parity in the
        # demo script (filler occupies net_id 4 between A=3 and B=5), so raw
        # NPC samples on the same tick must be identical (float32 wire values).
        exact_common = sorted(set(ma) & set(mb))
        exact_max_diff = 0.0
        for t in exact_common:
            pa = ma[t][1:4]
            pb = mb[t][1:4]
            exact_max_diff = max(exact_max_diff, math.sqrt(sum((pa[i] - pb[i]) ** 2 for i in range(3))))
        compared = 0
        max_diff = 0.0
        for t in sorted(ma):
            if t < lo or t > hi:
                continue
            pb = interp_at(mb, t)
            if pb is None:
                continue
            pa = ma[t][1:4]
            diff = math.sqrt(sum((pa[i] - pb[i]) ** 2 for i in range(3)))
            max_diff = max(max_diff, diff)
            compared += 1
        traj.append({"npc_id": nid, "exact_ticks": len(exact_common),
                     "exact_max_diff_m": round(exact_max_diff, 5),
                     "compared_ticks": compared, "max_interp_diff_m": round(max_diff, 5),
                     "a_samples": len(ma), "b_samples": len(mb)})
    chk("npc_trajectories_shared",
        len(common_ids) > 0 and len(traj) > 0 and all(t["exact_ticks"] >= 10 for t in traj),
        traj)
    # Same-parity clients must agree exactly on every shared server tick; the
    # interpolation error is reported only as diagnostics for missing ticks.
    chk("npc_trajectories_consistent",
        len(traj) > 0 and all(t["exact_max_diff_m"] <= 0.01 for t in traj),
        f"exact_max={max((t['exact_max_diff_m'] for t in traj), default=None)} "
        f"interp_max={max((t['max_interp_diff_m'] for t in traj), default=None)}")

    # Real rendered screenshots: files exist and are non-trivial PNGs.
    shots = []
    for label, r in (("A", A), ("B", B)):
        for s in (r.get("screenshots") or []):
            p = s.get("path", "")
            exists = bool(p) and os.path.isfile(p)
            size = os.path.getsize(p) if exists else 0
            shots.append({"role": label, "tag": s.get("tag"), "path": p, "exists": exists, "bytes": size,
                          "width": s.get("width"), "height": s.get("height"), "error": s.get("error")})
    chk("screenshots_real_files", len(shots) >= 8 and all(s["exists"] and s["bytes"] > 20000 and s["error"] == 0 for s in shots),
        f"count={len(shots)} min_bytes={min((s['bytes'] for s in shots), default=0)}")
    tags = {s["tag"] for s in shots}
    chk("screenshots_cover_death_respawn", "death" in tags and "respawn" in tags, sorted(tags))
    chk("screenshots_cover_attack_abilities",
        bool(tags & {"quick_arrow", "charge", "volley", "projectile", "slowing_shot", "evasive_shot"}),
        sorted(tags))

    failed = [c for c in checks if not c["ok"]]
    out = {
        "verdict": "PASS" if not failed else "FAIL",
        "checks": checks,
        "trajectory_comparison": traj,
        "screenshots": shots,
        "clients": {
            "A": {k: A.get(k) for k in ("name", "net_id", "role", "style", "zone", "godot_version", "os", "git_sha", "exit_code", "failed", "fps", "own", "events_total", "projectiles_seen", "saw_other_player")},
            "B": {k: B.get(k) for k in ("name", "net_id", "role", "style", "zone", "godot_version", "os", "git_sha", "exit_code", "failed", "fps", "own", "events_total", "projectiles_seen", "saw_other_player")},
        },
        "combat_summary": {"hits": total_hits, "deaths": total_deaths, "respawns": total_respawns},
        "expected_wire_version": expected_wire,
        "status_summary": {"A": sa, "B": sb, "server_metrics": srv},
        "protocol_stats": {
            "A": proto_a, "B": proto_b, "filler": filler,
            "server": {k: zone_vals.get(k) for k in (
                "tickfire_zone_event_single_datagrams", "tickfire_zone_event_batch_datagrams",
                "tickfire_zone_event_batch_events", "tickfire_zone_event_ack_datagrams",
                "tickfire_zone_event_ack_batch_datagrams", "tickfire_zone_event_ack_items",
                "tickfire_zone_events_enqueued", "tickfire_zone_events_acked",
                "tickfire_zone_pending_events", "tickfire_zone_events_dropped",
                "tickfire_zone_events_removed_on_close",
                "tickfire_zone_event_batch_size_1", "tickfire_zone_event_batch_size_2_4",
                "tickfire_zone_event_batch_size_5_8", "tickfire_zone_event_batch_size_9_16",
                "tickfire_zone_event_batch_size_17_32", "tickfire_zone_event_batch_size_33_64")},
        },
        "server_accounts": sorted(zone_accounts.values(), key=lambda a: a["session_id"]),
        "server_event_accounting": {
            "enqueued": srv_enq, "acked": srv_ack, "pending": srv_pending,
            "dropped": srv_drop, "removed_on_close": srv_removed,
            "accounts_enqueued": acc_enq, "accounts_acked": acc_ack,
            "accounts_pending": acc_pending, "accounts_dropped": acc_drop,
            "accounts_removed_on_close": acc_removed, "accounts": len(zone_accounts),
            "closed_accounts": len(closed_accounts), "v4_sessions": len(v4_accounts),
            "v3_sessions": len(v3_accounts),
        },
    }
    with open(args.out, "w", encoding="utf-8") as fh:
        json.dump(out, fh, indent=2, sort_keys=True)
    for c in checks:
        print(("OK   " if c["ok"] else "FAIL ") + c["check"] + ": " + c["detail"])
    print("DUAL_DEMO_VERIFY=%s checks=%d failed=%d" % (out["verdict"], len(checks), len(failed)))
    sys.exit(0 if not failed else 1)


if __name__ == "__main__":
    main()
