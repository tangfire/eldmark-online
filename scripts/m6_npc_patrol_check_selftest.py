#!/usr/bin/env python3
"""Self-test for m6_npc_patrol_check.py (M6-3B §3, extended M6-3B.1 §B).

Runs the checker against:
  * the M6-3A original evidence (negative case: the north guard teleports
    from (5.60,10.24,-12) to its post (12,-12) three times in the protocol
    report and nine times in each graphical report — the checker must fail
    and name the jumps, even though both clients saw the same wrong
    trajectory);
  * a synthetic good run (must PASS): run_meta, live report, two distinct
    graphical reports with their device/character identities, final
    metrics scrape with the same instance and counters, exit codes, ready
    markers, complete tail;
  * synthetic counterexamples, each of which must FAIL with a specific
    message (chase, route, continuity, identity, metrics, tail, exit).

Usage: python scripts/m6_npc_patrol_check.py --selftest <m6-3a-run-dir>
"""
import copy
import json
import os
import shutil
import sys
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import m6_npc_patrol_check as chk  # noqa: E402

SOUTH = [(7.0, 10.25, 7.0), (7.0, 13.55, 18.77), (-12.0, 13.55, 18.77)]
NORTH = [(7.0, 10.25, -7.0), (7.0, 13.55, -18.77), (-12.0, 13.55, -18.77)]
POST_S = (12.0, 10.25, 12.0)
POST_N = (12.0, 10.25, -12.0)
PNG_1X1 = (b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01"
           b"\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\nIDATx\x9cc\x00\x01"
           b"\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82")

FIX_RUN_ID = "fixture-run-1"
FIX_ZONE = "vado_gris"
FIX_BUILD = "fixture-build"
FIX_INSTANCE = "vado_gris#fixture-1"

OBSERVERS = {
    "live": {"role": "npc_observe_live", "device_id": "protocol-live-observer", "display_name": "PatrolWatcher"},
    "observer_a": {"role": "npc_observe", "device_id": "m63a-ana-1", "display_name": "PatrolAna"},
    "observer_b": {"role": "npc_observe", "device_id": "m63a-bruno-1", "display_name": "PatrolBruno"},
}


def _lerp(a, b, f):
    return tuple(a[i] + (b[i] - a[i]) * f for i in range(3))


def _walk(legs, step=2):
    """legs: [(t_start, t_end, from_pos, to_pos)] → [(tick, x, y, z)] sampled
    every `step` ticks, linearly along the leg (rests are zero-length legs)."""
    out = []
    for t0, t1, a, b in legs:
        n = max(1, (t1 - t0) // step)
        for i in range(0, n + 1):
            t = t0 + i * step
            if t > t1:
                t = t1
            f = 0.0 if t1 == t0 else (t - t0) / float(t1 - t0)
            p = _lerp(a, b, f)
            out.append((int(t), round(p[0], 3), round(p[1], 3), round(p[2], 3)))
    seen, ded = set(), []
    for s in out:
        if s[0] in seen:
            continue
        seen.add(s[0])
        ded.append(s)
    ded.sort()
    return ded


def _south_legs():
    return [
        (0, 600, POST_S, SOUTH[0]),
        (600, 700, SOUTH[0], SOUTH[0]),
        (700, 1400, SOUTH[0], SOUTH[1]),
        (1400, 1500, SOUTH[1], SOUTH[1]),
        (1500, 2300, SOUTH[1], SOUTH[2]),
        (2300, 2400, SOUTH[2], SOUTH[2]),
        (2400, 3100, SOUTH[2], SOUTH[1]),
        (3100, 3200, SOUTH[1], SOUTH[1]),
        (3200, 3800, SOUTH[1], SOUTH[0]),
        (3800, 4200, SOUTH[0], SOUTH[0]),   # hold at P0 (chase window)
        (4200, 4300, SOUTH[0], POST_S),     # RETURN home
        (4300, 4600, POST_S, POST_S),       # rest at post
        (4600, 5200, POST_S, SOUTH[0]),     # resumed patrol
        (5200, 5300, SOUTH[0], SOUTH[0]),
        (5300, 6000, SOUTH[0], SOUTH[1]),
        (6000, 6100, SOUTH[1], SOUTH[1]),
        (6100, 6900, SOUTH[1], SOUTH[2]),
        (6900, 7000, SOUTH[2], SOUTH[2]),
        (7000, 7600, SOUTH[2], SOUTH[1]),
    ]


def _north_legs():
    return [
        (0, 600, POST_N, NORTH[0]),
        (600, 700, NORTH[0], NORTH[0]),
        (700, 1400, NORTH[0], NORTH[1]),
        (1400, 1500, NORTH[1], NORTH[1]),
        (1500, 2300, NORTH[1], NORTH[2]),
        (2300, 2400, NORTH[2], NORTH[2]),
        (2400, 3100, NORTH[2], NORTH[1]),
        (3100, 3200, NORTH[1], NORTH[1]),
        (3200, 3800, NORTH[1], NORTH[0]),
        (3800, 3900, NORTH[0], NORTH[0]),
        (3900, 4500, NORTH[0], NORTH[1]),
        (4500, 4600, NORTH[1], NORTH[1]),
        (4600, 5400, NORTH[1], NORTH[2]),
        (5400, 5500, NORTH[2], NORTH[2]),
        (5500, 6300, NORTH[2], NORTH[1]),
        (6300, 6400, NORTH[1], NORTH[1]),
        (6400, 7000, NORTH[1], NORTH[0]),
        (7000, 7100, NORTH[0], NORTH[0]),
        (7100, 7600, NORTH[0], NORTH[1]),
    ]


def _bot_legs():
    inside = (-1.0, 10.2, 1.0)
    hold = (7.0, 10.2, 7.0)
    far = (-5.0, 10.2, -5.0)
    return [
        (0, 3700, inside, inside),
        (3700, 3800, inside, hold),      # 8 m in 100 t (0.08 m/tick)
        (3800, 4150, hold, hold),
        (4150, 4310, hold, far),         # 17 m in 160 t
        (4310, 5000, far, far),
    ]


def _samples_for(legs, t0, t1, step=2, offset=0):
    pts = _walk(legs, step=step)
    return [(p[0] + offset, p[1], p[2], p[3]) for p in pts if t0 <= p[0] + offset <= t1]


def _guard_dict(samples):
    return [{"tick": s[0], "x": s[1], "y": s[2], "z": s[3]} for s in samples]


def _guard_arr(samples):
    return [[s[0], s[1], s[2], s[3]] for s in samples]


def _metrics_text(overrides=None, meta_overrides=None, drop=()):
    meta = {"zone_id": FIX_ZONE, "run_id": FIX_RUN_ID, "instance_id": FIX_INSTANCE, "version": FIX_BUILD}
    if meta_overrides:
        meta.update(meta_overrides)
    vals = {
        "game_zone_info": 1,
        "game_nav_searches": 50, "game_nav_failures": 0, "game_nav_replans": 9,
        "game_nav_stalls": 0, "game_nav_teleports": 0, "game_patrol_stuck": 0,
        "game_nav_search_us_total": 12345, "game_nav_search_us_max": 900,
        "game_nav_search_zero_samples": 0,
        "game_nav_tiles_built": 11, "game_nav_cells_built": 651, "game_nav_edge_checks": 2680,
        "game_tick_samples": 4600, "game_tick_zero_samples": 0, "game_tick_mean_us": 42.5,
        "game_tick_p50_us": 40.0, "game_tick_p95_us": 66.0, "game_tick_p99_us": 90.0,
        "game_tick_max_us": 250.0,
    }
    if overrides:
        vals.update(overrides)
    out = ["# %s %s" % (k, v) for k, v in meta.items()]
    for k, v in vals.items():
        if k in drop:
            continue
        out.append("%s %s" % (k, v))
    return "\n".join(out) + "\n"


def build_fixture(root, mutate=None):
    """Writes a synthetic run directory. mutate(fx) may edit the in-memory
    fixture dict before writing."""
    fx = {
        "own_net": 100,
        "states": [
            {"tick": 0, "net_id": 5, "state": 1, "target_id": 0, "route_index": 0, "stuck_count": 0},
            {"tick": 0, "net_id": 6, "state": 1, "target_id": 0, "route_index": 0, "stuck_count": 0},
            {"tick": 3960, "net_id": 6, "state": 2, "target_id": 100, "route_index": 0, "stuck_count": 0},
            {"tick": 3980, "net_id": 6, "state": 3, "target_id": 100, "route_index": 0, "stuck_count": 0},
            {"tick": 4200, "net_id": 6, "state": 4, "target_id": 0, "route_index": 0, "stuck_count": 0},
            {"tick": 4300, "net_id": 6, "state": 0, "target_id": 0, "route_index": 0, "stuck_count": 0},
            {"tick": 4600, "net_id": 6, "state": 1, "target_id": 0, "route_index": 0, "stuck_count": 0},
        ],
        "south": _south_legs(),
        "north": _north_legs(),
        "bot": _bot_legs(),
        "home_posts": {"3": [-14.0, -14.0], "4": [-14.0, 14.0], "5": [12.0, -12.0],
                       "6": [12.0, 12.0], "7": [-8.5, 0.0]},
        "route_of": {"5": "hollow_north", "6": "hollow_south"},
        "fixed_drift": {"3": 0.0, "4": 0.0, "7": 0.0},
        "findings_extra": {},
        "drop_guards": [],
        "no_route_map": False,
        "live_range": (0, 5000),
        "ab_range": (2000, 7600),
        "snap_a": (0, 7600),
        "snap_b": (2000, 7600),
        "live_identity": {"run_id": FIX_RUN_ID, "zone": FIX_ZONE, "instance_id": FIX_INSTANCE,
                          "build_version": FIX_BUILD},
        "observe_mode": "original",
        "spot_a": [2.0, 1.0], "spot_b": [-6.0, -12.0],
        "final_pos_a": [2.05, 10.2, 1.02], "final_pos_b": [-5.95, 10.2, -11.98],
        "spawn_a": [0.0, 10.2, 4.0], "spawn_b": [0.0, 10.2, -10.0],
        "own_net_a": 1001, "own_net_b": 1002,
        "states_extra": [],
        "control_guard_near_b": False,
        "report_a_override": {},
        "report_b_override": {},
        "ready_a": True,
        "ready_b": True,
        "exit_codes": {"live_observer": "0", "observer_a": "0", "observer_b": "0"},
        "metrics": {},
        "metrics_meta": {},
        "metrics_drop": (),
        "metrics_missing": False,
        "run_meta_missing": False,
    }
    if mutate is not None:
        mutate(fx)

    live_guards, a_guards, b_guards = {}, [], []
    live_s, ab_s = fx["live_range"], fx["ab_range"]
    sa, sb = fx["snap_a"], fx["snap_b"]
    specs = [
        (3, "Hollow Guard", [(0, 7600, (-14.0, 10.2, -14.0), (-14.0, 10.2, -14.0))]),
        (4, "Hollow Guard", [(0, 7600, (-14.0, 10.2, 14.0), (-14.0, 10.2, 14.0))]),
        (5, "Hollow Guard", fx["north"]),
        (6, "Hollow Guard", fx["south"]),
        (7, "Ford Captain", [(0, 7600, (-8.5, 10.2, 0.0), (-8.5, 10.2, 0.0))]),
    ]
    for gid, name, legs in specs:
        if gid in fx["drop_guards"]:
            continue
        ls = _samples_for(legs, live_s[0], live_s[1], step=2, offset=0)
        as_ = _samples_for(legs, max(ab_s[0], sa[0]), min(ab_s[1], sa[1]), step=2, offset=1)
        bs = _samples_for(legs, max(ab_s[0], sb[0]), min(ab_s[1], sb[1]), step=2, offset=0)
        live_guards[str(gid)] = {"net_id": gid, "name": name, "samples": _guard_dict(ls)}
        a_guards.append({"net_id": gid, "name": name, "samples": _guard_arr(as_)})
        b_guards.append({"net_id": gid, "name": name, "samples": _guard_arr(bs)})
    own = _samples_for(fx["bot"], live_s[0], live_s[1], step=2, offset=0)
    findings = {
        "south_route_points_visited": 3, "north_route_points_visited": 3,
        "south_guard_net": 6, "north_guard_net": 5,
        "south_route_covered": True, "north_route_covered": True,
        "south_route_guard": 6, "north_route_guard": 5,
        "walkway_samples": {"3": 0, "4": 0, "5": 1200, "6": 1500, "7": 0},
        "fixed_post_drift": fx["fixed_drift"],
        "jumps": 0, "hold_tick": 3800, "chased": True, "chase_guard": 6,
        "chase_target_net": fx["own_net"], "chase_guard_post": [12.0, 12.0],
        "chase_min_distance": 0.0, "back_at_post": True, "return_tick": 4300,
        "resumed_patrol": True, "max_from_post_after_return": 7.07,
        "server_alert": True, "server_combat": True, "server_return": True,
        "server_home": True, "server_resume": True,
        "server_teleports": 0, "server_patrol_stuck": 0,
        "nav_searches": 42, "nav_failures": 0, "nav_replans": 7, "nav_stalls": 0,
    }
    findings.update(fx["findings_extra"])
    live = {
        "observer": "PatrolWatcher", "role": "npc_observe_live",
        "device_id": "protocol-live-observer", "display_name": "PatrolWatcher",
        "character": "PatrolWatcher",
        "run_id": fx["live_identity"]["run_id"], "zone": fx["live_identity"]["zone"],
        "instance_id": fx["live_identity"]["instance_id"],
        "build_version": fx["live_identity"]["build_version"],
        "own_net": fx["own_net"],
        "guards": live_guards,
        "own_samples": _guard_dict(own),
        "phases": [{"name": "patrol_inside_keep", "start_tick": 0, "end_tick": 3700},
                   {"name": "approach_and_hold", "start_tick": 3700, "end_tick": 4150},
                   {"name": "retreat_beyond_leash", "start_tick": 4150, "end_tick": 4310},
                   {"name": "watch_return_and_resume", "start_tick": 4310, "end_tick": 4600}],
        "home_posts": fx["home_posts"],
        "npc_states": fx["states"],
        "events": [],
        "jumps": [],
        "chase_guard": 6,
        "server_counters": {"tick": 4600, "teleports": 0, "patrol_stuck": 0,
                            "nav_searches": 42, "nav_failures": 0, "nav_replans": 7, "nav_stalls": 0},
        "findings": findings,
    }
    if not fx["no_route_map"]:
        live["route_of"] = fx["route_of"]
    os.makedirs(os.path.join(root, "observer_a"), exist_ok=True)
    os.makedirs(os.path.join(root, "observer_b"), exist_ok=True)
    os.makedirs(os.path.join(root, "exit"), exist_ok=True)
    with open(os.path.join(root, "live-observer.json"), "w", encoding="utf-8") as fh:
        json.dump(live, fh)
    for tag, guards, override, ready in (
            ("observer_a", a_guards, fx["report_a_override"], fx["ready_a"]),
            ("observer_b", b_guards, fx["report_b_override"], fx["ready_b"])):
        if tag in fx.get("drop_observers", []):
            continue
        ident = OBSERVERS[tag]
        is_a = tag == "observer_a"
        rep = {
            "probe": "npc_observe", "role": ident["role"], "mode": fx["observe_mode"], "ok": True,
            "errors": [],
            "device_id": ident["device_id"], "display_name": ident["display_name"],
            "character": ident["display_name"],
            "own_net": fx["own_net_a"] if is_a else fx["own_net_b"],
            "run_id": FIX_RUN_ID, "build_version": FIX_BUILD, "zone": FIX_ZONE,
            "spawn": fx["spawn_a"] if is_a else fx["spawn_b"],
            "spot": fx["spot_a"] if is_a else fx["spot_b"],
            "spot_ok": True,
            "final_pos": fx["final_pos_a"] if is_a else fx["final_pos_b"],
            "snap_samples": 2800, "fps_avg": 29.7, "fps_min": 25.0,
            "guards": guards,
        }
        if tag == "observer_b" and fx.get("control_guard_near_b"):
            # a guard sample right next to observer_b's real position
            for g in rep["guards"]:
                if int(g["net_id"]) == 7:
                    g["samples"] = [[t[0], 3.0, 10.2, 2.0] for t in g["samples"]]
        for k, v in override.items():
            if v is None:
                rep.pop(k, None)
            else:
                rep[k] = v
        with open(os.path.join(root, tag, "report.json"), "w", encoding="utf-8") as fh:
            json.dump(rep, fh)
        for i in range(3):
            with open(os.path.join(root, tag, "%02d_guard.png" % (i + 1)), "wb") as fh:
                fh.write(PNG_1X1)
        if ready:
            with open(os.path.join(root, tag, "ready"), "w", encoding="utf-8") as fh:
                fh.write("ready")
    if fx["states_extra"]:
        live["npc_states"] = list(live["npc_states"]) + list(fx["states_extra"])
        with open(os.path.join(root, "live-observer.json"), "w", encoding="utf-8") as fh:
            json.dump(live, fh)
    if not fx["run_meta_missing"]:
        with open(os.path.join(root, "run_meta.json"), "w", encoding="utf-8") as fh:
            json.dump({"run_id": FIX_RUN_ID, "zone": FIX_ZONE, "build_version": FIX_BUILD,
                       "observe_mode": fx["observe_mode"],
                       "observe_spots": {"observer_a": "keep" if fx["observe_mode"] == "control" else "auto",
                                         "observer_b": "keep" if fx["observe_mode"] == "control" else "auto"},
                       "observers": OBSERVERS}, fh)
    if not fx["metrics_missing"]:
        with open(os.path.join(root, "metrics.txt"), "w", encoding="utf-8") as fh:
            fh.write(_metrics_text(fx["metrics"] or None, fx["metrics_meta"] or None, fx["metrics_drop"]))
    for name, val in fx["exit_codes"].items():
        if val is None:
            continue
        with open(os.path.join(root, "exit", name + ".txt"), "w", encoding="utf-8") as fh:
            fh.write(str(val))


# --- counterexample mutations ---------------------------------------------------

def _mut_no_chase(fx):
    fx["states"] = [s for s in fx["states"] if not (s["net_id"] == 6 and s["state"] in (2, 3, 4))]
    fx["findings_extra"].update({"server_combat": False, "server_return": False,
                                 "server_home": False, "server_resume": False})


def _mut_two_points(fx):
    fx["south"] = [
        (0, 600, POST_S, SOUTH[0]), (600, 700, SOUTH[0], SOUTH[0]),
        (700, 1400, SOUTH[0], SOUTH[1]), (1400, 1500, SOUTH[1], SOUTH[1]),
        (1500, 2300, SOUTH[1], SOUTH[1]), (2300, 2400, SOUTH[1], SOUTH[1]),
        (2400, 3100, SOUTH[1], SOUTH[1]), (3100, 3200, SOUTH[1], SOUTH[1]),
        (3200, 3800, SOUTH[1], SOUTH[0]), (3800, 4200, SOUTH[0], SOUTH[0]),
        (4200, 4300, SOUTH[0], POST_S), (4300, 4600, POST_S, POST_S),
        (4600, 5200, POST_S, SOUTH[0]), (5200, 5300, SOUTH[0], SOUTH[0]),
        (5300, 6000, SOUTH[0], SOUTH[1]), (6000, 6100, SOUTH[1], SOUTH[1]),
        (6100, 6900, SOUTH[1], SOUTH[1]), (6900, 7000, SOUTH[1], SOUTH[1]),
        (7000, 7600, SOUTH[1], SOUTH[1]),
    ]


def _mut_fixed_only(fx):
    fx["drop_guards"] = [5, 6]


def _mut_no_route_map(fx):
    fx["no_route_map"] = True


def _mut_wrong_heights(fx):
    fx["south"] = [(a, b, (p[0], 10.2, p[2]), (q[0], 10.2, q[2])) for (a, b, p, q) in fx["south"]]


def _mut_missing_b(fx):
    fx["drop_observers"] = ["observer_b"]


def _mut_missing_metrics(fx):
    fx["metrics_missing"] = True


def _mut_metrics_teleports(fx):
    fx["metrics"] = {"game_nav_teleports": 1}


def _mut_metrics_stalls(fx):
    fx["metrics"] = {"game_nav_stalls": 1}


def _mut_metrics_missing_counter(fx):
    fx["metrics_drop"] = ("game_nav_teleports",)


def _mut_metrics_wrong_instance(fx):
    fx["metrics_meta"] = {"instance_id": "vado_gris#other-process"}


def _mut_metrics_wrong_run(fx):
    fx["metrics_meta"] = {"run_id": "old-run-99"}


def _mut_metrics_zero_search_time(fx):
    fx["metrics"] = {"game_nav_search_us_total": 0}


def _mut_metrics_below_mid(fx):
    fx["metrics"] = {"game_nav_searches": 10}


def _mut_duplicate_observer(fx):
    # observer_b's report is replaced by observer_a's report in the writer
    fx["report_b_override"] = {
        "device_id": OBSERVERS["observer_a"]["device_id"],
        "display_name": OBSERVERS["observer_a"]["display_name"],
        "character": OBSERVERS["observer_a"]["display_name"],
        "spot": [2.0, 1.0],
    }


def _mut_wrong_run_observer(fx):
    fx["report_b_override"] = {"run_id": "old-run-99"}


def _mut_abnormal_exit(fx):
    fx["exit_codes"]["observer_a"] = "1"


def _mut_missing_exit(fx):
    fx["exit_codes"]["observer_b"] = None


def _mut_missing_ready(fx):
    fx["ready_b"] = False


def _mut_tail_jump(fx):
    # a 6 m teleport of guard 6 in observer_a AFTER the live observer ended
    base = _south_legs()
    shifted = []
    for (tick, x, y, z) in _samples_for(base, fx["snap_a"][0], fx["snap_a"][1], step=2, offset=1):
        if tick >= 6200:
            x += 6.0
        shifted.append((tick, x, y, z))
    fx["_a_guard_override"] = {"6": _guard_arr(shifted)}


def _mut_late_observer(fx):
    fx["snap_b"] = (3900, 7600)


def _mut_wrong_spot(fx):
    fx["report_a_override"] = {"spot": [0.0, 0.0]}


def _mut_wrong_live_run(fx):
    fx["live_identity"]["run_id"] = "old-run-99"


def _mut_missing_meta(fx):
    fx["run_meta_missing"] = True


def _mut_wrong_device(fx):
    fx["report_a_override"] = {"device_id": "m63a-bruno-1", "display_name": "PatrolBruno"}


def _mut_live_abnormal_exit(fx):
    fx["exit_codes"]["live_observer"] = "2"


def _control_good(fx):
    fx["observe_mode"] = "control"
    fx["spot_a"] = [2.0, 1.0]
    fx["spot_b"] = [2.0, 1.0]
    fx["final_pos_a"] = [2.05, 10.2, 1.02]
    fx["final_pos_b"] = [1.96, 10.2, 0.97]
    fx["spawn_a"] = [0.0, 10.2, -4.0]
    fx["spawn_b"] = [0.0, 10.2, 4.0]


def _mut_control_good(fx):
    _control_good(fx)


def _mut_control_attracted(fx):
    _control_good(fx)
    fx["states_extra"] = [{"tick": 3000, "net_id": 6, "state": 2, "target_id": fx["own_net_a"],
                           "route_index": 0, "stuck_count": 0}]


def _mut_control_approach(fx):
    _control_good(fx)
    fx["control_guard_near_b"] = True


def _mut_control_wrong_spot(fx):
    _control_good(fx)
    fx["spot_b"] = [-6.0, -12.0]
    fx["final_pos_b"] = [-5.95, 10.2, -11.98]


def _mut_mode_mismatch(fx):
    fx["report_b_override"] = {"mode": "control"}


def _mut_own_net_duplicate(fx):
    fx["own_net_b"] = fx["own_net_a"]


def _mut_missing_final_pos(fx):
    fx["report_b_override"] = {"final_pos": None}


def _mut_missing_own_net(fx):
    fx["report_b_override"] = {"own_net": None}


def _mut_bad_mode_meta(fx):
    fx["observe_mode"] = "weird"


def run(m6a_run_dir):
    results = []

    def report(name, expect_ok, ok, fails, must_contain=None):
        good = (ok == expect_ok)
        if must_contain:
            joined = " | ".join(fails)
            good = good and (must_contain in joined)
        results.append(good)
        print("%s %-28s expected=%s got=%s%s" % (
            "PASS" if good else "FAIL", name, "PASS" if expect_ok else "FAIL",
            "PASS" if ok else "FAIL",
            "" if not fails else " | first failure: " + fails[0][:150]))

    # 1. M6-3A original evidence as the negative case (never modified)
    if m6a_run_dir and os.path.isdir(m6a_run_dir):
        ok, lines, fails = chk.check(m6a_run_dir)
        jump_fails = [x for x in fails if "movement anomalies" in x]
        live_jump = any(x.startswith("live guard 5:") and "'tick': 6162" in x for x in fails)
        a_jump = any(x.startswith("observer_a guard 5:") and "'tick': 6162" in x for x in fails)
        b_jump = any(x.startswith("observer_b guard 5:") and "'tick': 6161" in x for x in fails)
        good = (not ok) and live_jump and a_jump and b_jump
        results.append(good)
        print("%s %-28s expected=FAIL got=%s live5=%s A5=%s B5=%s jump_failures=%d" % (
            "PASS" if good else "FAIL", "m6-3a_original_evidence", "PASS" if ok else "FAIL",
            live_jump, a_jump, b_jump, len(jump_fails)))
    else:
        print("FAIL m6-3a_original_evidence: run dir not found (%s)" % m6a_run_dir)
        results.append(False)

    # 2. synthetic good runs: original and control observation modes
    base = tempfile.mkdtemp(prefix="m6b_good_")
    try:
        build_fixture(base, None)
        ok, lines, fails = chk.check(base)
        report("good_fixture", True, ok, fails)
    finally:
        shutil.rmtree(base, ignore_errors=True)
    ctl = tempfile.mkdtemp(prefix="m6b_good_control_")
    try:
        build_fixture(ctl, _mut_control_good)
        ok, lines, fails = chk.check(ctl)
        report("good_control_fixture", True, ok, fails)
    finally:
        shutil.rmtree(ctl, ignore_errors=True)

    # 3. counterexamples
    cases = [
        ("pass_by_without_chase", _mut_no_chase, "server never reported COMBAT"),
        ("only_two_route_points", _mut_two_points, "is not covered by any bound guard"),
        ("sudden_reset_all_sources", None, "movement anomalies"),
        ("fixed_posts_only", _mut_fixed_only, "no guard bound to it"),
        ("missing_route_map", _mut_no_route_map, "no route_of map"),
        ("wrong_walkway_heights", _mut_wrong_heights, "is not covered by any bound guard"),
        ("missing_observer_b", _mut_missing_b, "observer_b: missing report.json"),
        ("missing_final_metrics", _mut_missing_metrics, "missing metrics.txt"),
        ("final_metrics_teleports", _mut_metrics_teleports, "final metrics game_nav_teleports = 1"),
        ("final_metrics_nav_stalls", _mut_metrics_stalls, "final metrics game_nav_stalls = 1"),
        ("metrics_missing_counter", _mut_metrics_missing_counter, "missing required counters"),
        ("metrics_wrong_instance", _mut_metrics_wrong_instance, "not the same process"),
        ("metrics_wrong_run", _mut_metrics_wrong_run, "scrape from another run"),
        ("metrics_zero_search_time", _mut_metrics_zero_search_time, "zero search time is not zero cost"),
        ("metrics_below_midrun", _mut_metrics_below_mid, "below the mid-run value"),
        ("duplicate_observer_report", _mut_duplicate_observer, "observer_b: device_id"),
        ("stale_observer_run_id", _mut_wrong_run_observer, "observer_b: report run_id"),
        ("observer_wrong_device", _mut_wrong_device, "observer_a: device_id"),
        ("abnormal_observer_exit", _mut_abnormal_exit, "observer_a: process exit code 1"),
        ("abnormal_live_exit", _mut_live_abnormal_exit, "live observer process exit code 2"),
        ("missing_exit_code", _mut_missing_exit, "missing exit code file exit/observer_b.txt"),
        ("missing_ready_marker", _mut_missing_ready, "observer_b: missing ready marker"),
        ("tail_teleport_after_live", _mut_tail_jump, "observer_a guard 6: 1 movement anomalies"),
        ("observer_joins_after_chase", _mut_late_observer, "after the chase hold tick"),
        ("observer_wrong_spot", _mut_wrong_spot, "not one of the safe spots"),
        ("live_report_other_run", _mut_wrong_live_run, "live report run_id"),
        ("missing_run_meta", _mut_missing_meta, "missing run_meta.json"),
        ("control_observer_attracts", _mut_control_attracted, "control group: a guard locked onto a control observer"),
        ("control_guard_approaches", _mut_control_approach, "came within"),
        ("control_wrong_spot", _mut_control_wrong_spot, "control mode requires both graphical observers at KEEP_SPOT"),
        ("observer_mode_mismatch", _mut_mode_mismatch, "observation mode mismatch"),
        ("observer_own_net_duplicate", _mut_own_net_duplicate, "same own_net"),
        ("observer_missing_final_pos", _mut_missing_final_pos, "no final_pos"),
        ("observer_missing_own_net", _mut_missing_own_net, "own_net = None"),
        ("run_meta_bad_mode", _mut_bad_mode_meta, "observe_mode"),
    ]
    for name, mut, needle in cases:
        d = tempfile.mkdtemp(prefix="m6b_" + name + "_")
        try:
            if name == "sudden_reset_all_sources":
                build_fixture_jump(d)
            elif name == "tail_teleport_after_live":
                _build_fixture_tail_jump(d)
            else:
                build_fixture(d, mut)
            ok, lines, fails = chk.check(d)
            report(name, False, ok, fails, needle)
        finally:
            shutil.rmtree(d, ignore_errors=True)

    total = len(results)
    passed = sum(1 for r in results if r)
    print("== RESULT selftest pass=%d fail=%d ==" % (passed, total - passed))
    return 0 if passed == total else 1


def _rewrite_guards(root, tag, updater):
    rel = "live-observer.json" if tag == "live" else os.path.join(tag, "report.json")
    path = os.path.join(root, rel)
    with open(path, encoding="utf-8") as fh:
        rep = json.load(fh)
    updater(rep)
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(rep, fh)


def build_fixture_jump(root):
    """Good fixture with guard 5 jumping from the ramp side (5.6,10.25,-12) to
    its post (12,10.25,-12) at tick 4200 in ALL sources (same wrong
    trajectory in the live protocol report and both graphical clients)."""
    build_fixture(root, None)
    for tag in ("live", "observer_a", "observer_b"):
        def upd(rep):
            guards = rep["guards"]
            items = guards.items() if isinstance(guards, dict) else [(str(g["net_id"]), g) for g in guards]
            for k, g in items:
                if int(k) != 5:
                    continue
                for s in g["samples"]:
                    t = s["tick"] if isinstance(s, dict) else s[0]
                    if t >= 4200:
                        if isinstance(s, dict):
                            s["x"], s["y"], s["z"] = 12.0, 10.25, -12.0
                        else:
                            s[1], s[2], s[3] = 12.0, 10.25, -12.0
        _rewrite_guards(root, tag, upd)


def _build_fixture_tail_jump(root):
    """Good fixture whose observer_a guard 6 teleports 6 m at tick 6200,
    after the protocol observer exited (live range ends at 5000)."""
    build_fixture(root, None)

    def upd(rep):
        for g in rep["guards"]:
            if int(g["net_id"]) == 6:
                for s in g["samples"]:
                    if int(s[0]) >= 6200:
                        s[1] = float(s[1]) + 6.0
    _rewrite_guards(root, "observer_a", upd)


if __name__ == "__main__":
    sys.exit(run(sys.argv[1] if len(sys.argv) > 1 else ""))
