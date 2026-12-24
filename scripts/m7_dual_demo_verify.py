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
import sys


def load(path):
    with open(path, "r", encoding="utf-8") as fh:
        return json.load(fh)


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
            else:
                chk(f"{label}_v3_no_event_batch", not bool(pinfo.get("event_batch")) and not bool(pinfo.get("ack_batch")),
                    f"event_batch={pinfo.get('event_batch')} ack_batch={pinfo.get('ack_batch')}")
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
    pa = A.get("protocol_info") or {}
    pb = B.get("protocol_info") or {}
    if expected_wire in (3, 4):
        chk("both_clients_same_wire_version",
            int(pa.get("wire_version", 0)) == expected_wire and int(pb.get("wire_version", 0)) == expected_wire,
            f"A={pa.get('wire_version')} B={pb.get('wire_version')} expected={expected_wire}")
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
    metrics_path = os.path.join(d, "zone-metrics.txt")
    srv = {}
    if os.path.isfile(metrics_path):
        with open(metrics_path, "r", encoding="utf-8", errors="replace") as fh:
            for line in fh:
                parts = line.split()
                if len(parts) == 2 and parts[0] in ("game_status_applied", "game_status_removed", "game_status_pulses", "game_live_status_effects"):
                    try:
                        srv[parts[0]] = float(parts[1])
                    except ValueError:
                        pass
    chk("server_status_applied_and_removed",
        srv.get("game_status_applied", 0) >= 1 and srv.get("game_status_removed", 0) >= 1,
        f"game_status_applied={srv.get('game_status_applied')} game_status_removed={srv.get('game_status_removed')} "
        f"game_status_pulses={srv.get('game_status_pulses')} live_status_effects={srv.get('game_live_status_effects')}")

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
    }
    with open(args.out, "w", encoding="utf-8") as fh:
        json.dump(out, fh, indent=2, sort_keys=True)
    for c in checks:
        print(("OK   " if c["ok"] else "FAIL ") + c["check"] + ": " + c["detail"])
    print("DUAL_DEMO_VERIFY=%s checks=%d failed=%d" % (out["verdict"], len(checks), len(failed)))
    sys.exit(0 if not failed else 1)


if __name__ == "__main__":
    main()
