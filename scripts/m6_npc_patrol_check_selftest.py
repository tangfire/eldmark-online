#!/usr/bin/env python3
"""Self-test for m6_npc_patrol_check.py (M6-3B §3).

Runs the checker against:
  * the M6-3A original evidence (negative case: the north guard teleports
    from (5.60,10.24,-12) to its post (12,-12) three times in the protocol
    report and nine times in each graphical report — the checker must fail
    and name the jumps, even though both clients saw the same wrong
    trajectory);
  * a synthetic good run (must PASS);
  * synthetic counterexamples, each of which must FAIL:
      - pass_by_without_chase (guard walks past the hold point, no COMBAT);
      - only_two_route_points (route never reaches the third point);
      - sudden_reset (jump in all three sources, same wrong trajectory);
      - fixed_posts_only (patrol guards missing);
      - missing_route_map (no route_of in the live report);
      - wrong_walkway_heights (route points on the yard height);
      - missing_observer_b (one graphical report missing).

Usage: python scripts/m6_npc_patrol_check.py --selftest <m6-3a-run-dir>
"""
import json
import math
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
    # dedupe by tick
    seen, ded = set(), []
    for s in out:
        if s[0] in seen:
            continue
        seen.add(s[0])
        ded.append(s)
    ded.sort()
    return ded


def _south_legs():
    # post → P0 (600t) → rest → P0→P1 (700t) → rest → P1→P2 (800t) → rest →
    # P2→P1 (700t) → rest → P1→P0 (600t) → rest → hold at P0 (chase) →
    # RETURN to post (100t) → rest at post → PATROL to P0 (300t) → ...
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
        (4200, 4300, SOUTH[0], POST_S),     # RETURN home (7.07 m in 100 t = 4.2 m/s)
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


def build_fixture(root, mutate=None):
    """Writes a synthetic run directory. mutate(fx) may edit the in-memory
    fixture dict {live, a, b, states, findings, ...} before writing."""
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
    }
    if mutate is not None:
        mutate(fx)

    live_guards, a_guards, b_guards = {}, [], []
    live_s, ab_s = fx["live_range"], fx["ab_range"]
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
        as_ = _samples_for(legs, ab_s[0], ab_s[1], step=2, offset=1)  # odd ticks: neighbour vs live
        bs = _samples_for(legs, ab_s[0], ab_s[1], step=2, offset=0)   # even ticks: exact vs live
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
        "nav_searches": 42, "nav_failures": 0, "nav_replans": 7,
    }
    findings.update(fx["findings_extra"])
    live = {
        "observer": "PatrolWatcher", "zone": "vado_gris", "own_net": fx["own_net"],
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
                            "nav_searches": 42, "nav_failures": 0, "nav_replans": 7},
        "findings": findings,
    }
    if not fx["no_route_map"]:
        live["route_of"] = fx["route_of"]
    os.makedirs(os.path.join(root, "observer_a"), exist_ok=True)
    os.makedirs(os.path.join(root, "observer_b"), exist_ok=True)
    with open(os.path.join(root, "live-observer.json"), "w", encoding="utf-8") as fh:
        json.dump(live, fh)
    for tag, guards in (("observer_a", a_guards), ("observer_b", b_guards)):
        if tag in fx.get("drop_observers", []):
            continue
        rep = {"probe": "npc_observe", "ok": True, "spot_ok": True, "errors": [],
               "guards": guards, "fps_avg": 29.7, "fps_min": 25.0}
        with open(os.path.join(root, tag, "report.json"), "w", encoding="utf-8") as fh:
            json.dump(rep, fh)
        for i in range(3):
            with open(os.path.join(root, tag, "%02d_guard.png" % (i + 1)), "wb") as fh:
                fh.write(PNG_1X1)


def _mut_no_chase(fx):
    fx["states"] = [s for s in fx["states"] if not (s["net_id"] == 6 and s["state"] in (2, 3, 4))]
    fx["findings_extra"].update({"server_combat": False, "server_return": False,
                                 "server_home": False, "server_resume": False})


def _mut_two_points(fx):
    # the south guard never reaches P2: clamp the legs to P1 and back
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
            "" if not fails else " | first failure: " + fails[0][:140]))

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

    # 2. synthetic good run
    base = tempfile.mkdtemp(prefix="m6b_good_")
    try:
        build_fixture(base, None)
        ok, lines, fails = chk.check(base)
        report("good_fixture", True, ok, fails)
    finally:
        shutil.rmtree(base, ignore_errors=True)

    # 3. counterexamples
    cases = [
        ("pass_by_without_chase", _mut_no_chase, "server never reported COMBAT"),
        ("only_two_route_points", _mut_two_points, "is not covered by any bound guard"),
        ("sudden_reset_all_sources", None, "movement anomalies"),
        ("fixed_posts_only", _mut_fixed_only, "no guard bound to it"),
        ("missing_route_map", _mut_no_route_map, "no route_of map"),
        ("wrong_walkway_heights", _mut_wrong_heights, "is not covered by any bound guard"),
        ("missing_observer_b", _mut_missing_b, "missing report.json"),
    ]
    for name, mut, needle in cases:
        d = tempfile.mkdtemp(prefix="m6b_" + name + "_")
        try:
            if name == "sudden_reset_all_sources":
                # rebuild with the jump applied to every source
                fx = {"jump": True}
                build_fixture_jump(d)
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


def build_fixture_jump(root):
    """Good fixture with guard 5 jumping from the ramp side (5.6,10.25,-12) to
    its post (12,10.25,-12) at tick 4200 in ALL sources (same wrong
    trajectory in the live protocol report and both graphical clients)."""
    build_fixture(root, None)
    for name, path in (("live", os.path.join(root, "live-observer.json")),
                       ("a", os.path.join(root, "observer_a", "report.json")),
                       ("b", os.path.join(root, "observer_b", "report.json"))):
        with open(path, encoding="utf-8") as fh:
            rep = json.load(fh)
        guards = rep["guards"]
        items = guards.items() if isinstance(guards, dict) else [(g["net_id"], g) for g in guards]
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
        with open(path, "w", encoding="utf-8") as fh:
            json.dump(rep, fh)


if __name__ == "__main__":
    sys.exit(run(sys.argv[1] if len(sys.argv) > 1 else ""))
