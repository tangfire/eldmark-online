#!/usr/bin/env python3
"""M6-3B.1 cross-check of the NPC patrol live run (also runs on M6-3A data as
a negative case).

Validates, for a run directory produced by scripts/m6_npc_patrol_e2e.sh:
  run_meta.json      the run identity: run_id, zone, build_version and the
                     expected live / observer_a / observer_b identities;
  live-observer.json real protocol client report (trajectories, server NPC
                     state log, server counters, zone instance identity);
  metrics.txt        the FINAL /metrics scrape after every observer exited;
  exit/*.txt         each process's own exit code and the ready markers;
  observer_a/report.json, observer_b/report.json  two NORMAL graphical
                     clients (their own device id / character / run).

Checks:
  0. identity: run_meta present; the live report, both observer reports and
     the final metrics carry this run_id, zone, build and the SAME zone
     process instance id; both observers are distinct real clients at the
     expected device/character; each process exited 0 and wrote its ready
     marker;
  1. per-entity movement continuity over the FULL record of every source:
     adjacent samples (tick gap <= 6) may not move further than the maximum
     walk/run speed allows; jumps explained by a guard lifecycle event
     (death/respawn/spawn/despawn within +/-3 ticks) are classified
     separately, everything else is an anomaly (teleports are never
     excused), including the second half and the tail after the protocol
     observer exited;
  2. route coverage per bound guard: all three route points on the expected
     surface heights, the bounce order (0,1,2,1 or 2,1,0,1), at least one
     reversal, ramp-band samples (the guard actually walked the ramp between
     the yard and the walkway), then back to the post and resumed; fixed
     posts stay within 1.5 m of their post;
  3. chase from the server's NPC state machine (/debug/npcs): the SAME
     guard entered COMBAT with target_id == the observer's net id, then
     RETURN, then REST at its post, then PATROL; the trajectory agrees
     (approached the observer within 4 m while chasing, walked back within
     3 m of its post, left again > 4 m);
  4. server counters: the live report's mid-run counters AND the final
     metrics scrape (same process, monotonic): zero forced resets, zero
     patrol stuck, zero navigation failures, real searches with non-zero
     measured search time, valid high-resolution tick samples;
  5. cross-client agreement: exact-tick matches, +/-2 neighbour matches and
     linear interpolation over continuous short intervals (<= 2 ticks,
     never across a jump) reported separately;
  6. the observers' complete tail after the protocol observer exited:
     they were in the zone before the chase, their records cover the whole
     tail without gaps, continuity holds in the tail and the patrolling
     guards keep moving.

A client or the whole harness seeing the same wrong trajectory (e.g. the
M6-3A north-guard teleport), a copied observer report, a stale report, a
non-zero exit, a missing final scrape or a final counter showing a reset
fails: continuity is checked per entity per source before any cross-client
agreement is considered.
"""
import bisect
import json
import math
import os
import sys

# Maximum NPC speed (chase = 0.85 * run speed 5 m/s) and player run speed,
# with a tolerance for float quantization and snapshot rounding.
GUARD_MAX_SPEED = 4.60
PLAYER_MAX_SPEED = 5.60
STEP_TOL = 0.06
# Collision push-out allowance (m): the capsule can be ejected by the
# collision resolver when it clips a wall/corner (up to ~2 x radius 0.4).
PUSH_TOL = 0.90

# Scene routes (exported vado_patrol_routes.json): world points and their
# surface heights (yard point on the ground ~10.2, walkway points 13.55).
ROUTES = {
    "hollow_south": [(7.0, 10.25, 7.0), (7.0, 13.6, 18.77), (-12.0, 13.6, 18.77)],
    "hollow_north": [(7.0, 10.25, -7.0), (7.0, 13.6, -18.77), (-12.0, 13.6, -18.77)],
}
ROUTE_HEIGHTS = [10.2, 13.55, 13.55]
ROUTE_ARRIVE = 1.6
ROUTE_HEIGHT_TOL = 0.6
# Ramp band (between the yard ~10.2 and the walkway 13.55): a guard walking
# between the two floors crosses it; a teleport does not.
RAMP_BAND = (10.8, 13.3)
POST_ARRIVE = 3.0
FIXED_POST_DRIFT = 1.5
STATE_REST, STATE_PATROL, STATE_ALERT, STATE_COMBAT, STATE_RETURN = 0, 1, 2, 3, 4
# protocol.Event* values (tickfire/protocol): SPAWN, DEATH, RESPAWN, DESPAWN
KIND_SPAWN, KIND_DEATH, KIND_RESPAWN, KIND_DESPAWN = 1, 2, 3, 4

# Safe observation spots of the graphical probe (npc_observe_probe.gd):
# inside the keep room, or outside the north guard's leash.
KEEP_SPOT = (2.0, 1.0)
LEASH_SPOT = (-6.0, -12.0)
SAFE_SPOTS = [KEEP_SPOT, LEASH_SPOT]
SAFE_SPOT_TOL = 0.6
# Observation modes (run_meta observe_mode):
#   original : spawn-based spots (M6-3A/3B.1 regression);
#   control  : both graphical observers hidden inside the keep at KEEP_SPOT,
#              no guard may notice or approach them, while the protocol
#              observer still triggers the expected chase.
OBSERVE_MODES = ("original", "control")
# The keep spot is hidden behind the walls and no guard route or post comes
# within 6 m of it; a guard sample closer than this in the control group
# means the observer attracted a guard.
CONTROL_MIN_GUARD_DIST = 6.0
FINAL_POS_TOL = 1.0

# Final /metrics counters required by the strict cross-check.
REQUIRED_METRICS = [
    "game_zone_info",
    "game_nav_searches", "game_nav_failures", "game_nav_replans",
    "game_nav_stalls", "game_nav_teleports", "game_patrol_stuck",
    "game_nav_search_us_total", "game_nav_search_us_max",
    "game_nav_search_zero_samples",
    "game_nav_tiles_built", "game_nav_cells_built", "game_nav_edge_checks",
    "game_tick_samples", "game_tick_zero_samples", "game_tick_mean_us",
    "game_tick_p50_us", "game_tick_p95_us", "game_tick_p99_us", "game_tick_max_us",
]
METRICS_META = ["zone_id", "run_id", "instance_id", "version"]

TAIL_MIN_TICKS = 600
TAIL_MAX_GAP = 30
TAIL_MAX_START_DELAY = 30


def _read_json(path):
    with open(path, encoding="utf-8-sig") as fh:
        return json.load(fh)


def _read_metrics(path):
    """Parses the Prometheus text scrape: '# key value' meta lines and
    'name value' counters (floats kept as float, integers as int)."""
    meta, metrics = {}, {}
    with open(path, encoding="utf-8-sig") as fh:
        for raw in fh:
            line = raw.strip()
            if not line:
                continue
            if line.startswith("#"):
                parts = line[1:].strip().split(None, 1)
                if len(parts) == 2:
                    meta[parts[0]] = parts[1].strip()
                continue
            parts = line.split()
            if len(parts) < 2:
                continue
            name, val = parts[0], parts[1]
            try:
                f = float(val)
            except ValueError:
                continue
            metrics[name] = int(f) if f.is_integer() else f
    return meta, metrics


def _samples_of(rep):
    """Normalizes guards to {net_id: (name, [(tick,x,y,z), ...])}. The live
    report stores guards as a dict and samples as objects; the graphical
    reports store a list of guards and array samples."""
    out = {}
    guards = rep.get("guards", [])
    if isinstance(guards, dict):
        items = list(guards.items())
    else:
        items = [(g.get("net_id"), g) for g in guards]
    for k, g in items:
        arr = []
        for s in g.get("samples", []):
            if isinstance(s, dict):
                arr.append((int(s["tick"]), float(s["x"]), float(s["y"]), float(s["z"])))
            else:
                arr.append((int(s[0]), float(s[1]), float(s[2]), float(s[3])))
        arr.sort(key=lambda v: v[0])
        out[int(k)] = (str(g.get("name", "")), arr)
    return out


def _own_samples(rep):
    out = []
    for s in rep.get("own_samples", []):
        if isinstance(s, dict):
            out.append((int(s["tick"]), float(s["x"]), float(s["y"]), float(s["z"])))
        else:
            out.append((int(s[0]), float(s[1]), float(s[2]), float(s[3])))
    out.sort(key=lambda v: v[0])
    return out


def _lifecycle_ticks(live, net_id):
    out = []
    for ev in live.get("events", []) or []:
        if int(ev.get("target", 0)) == int(net_id) and int(ev.get("kind", 0)) in (
                KIND_DEATH, KIND_RESPAWN, KIND_SPAWN, KIND_DESPAWN):
            out.append(int(ev.get("tick", 0)))
    return out


def continuity(samples, max_speed, lifecycle=()):
    """Checks adjacent-sample continuity over the full record. Returns
    (anomalies, lifecycle_jumps, max_normal_step)."""
    anomalies, channel = [], []
    max_step = 0.0
    for i in range(1, len(samples)):
        t0, x0, y0, z0 = samples[i - 1]
        t1, x1, y1, z1 = samples[i]
        dt = t1 - t0
        if dt <= 0 or dt > 6:
            continue
        # Horizontal displacement against the walk/run speed: the guards
        # never move horizontally faster than their movement speed, while a
        # step off a walkway/ramp can fall far in Y (gravity) and a wall
        # push-out can eject the capsule up to ~2 radii.
        step = math.hypot(x1 - x0, z1 - z0)
        dy = abs(y1 - y0)
        allowed = max_speed * (dt / 60.0) + PUSH_TOL
        vert_allowed = 15.0 * (dt / 60.0) + 0.6
        if step > allowed or dy > vert_allowed:
            rec = {"tick": t1, "prev_tick": t0, "step": round(step, 3),
                   "dy": round(y1 - y0, 3),
                   "from": [round(x0, 2), round(y0, 2), round(z0, 2)],
                   "to": [round(x1, 2), round(y1, 2), round(z1, 2)],
                   "allowed": round(allowed, 3)}
            if any(abs(t1 - lt) <= 3 or abs(t0 - lt) <= 3 for lt in lifecycle):
                channel.append(rec)
            else:
                anomalies.append(rec)
        elif dt == 2:
            max_step = max(max_step, step)
    return anomalies, channel, max_step


def route_visits(samples, route):
    out = []
    last = -1
    for t, x, y, z in samples:
        for i, p in enumerate(route):
            if i == last:
                continue
            if math.hypot(x - p[0], z - p[2]) <= ROUTE_ARRIVE and abs(y - ROUTE_HEIGHTS[i]) <= ROUTE_HEIGHT_TOL:
                out.append({"point": i, "tick": t, "pos": [round(x, 2), round(y, 2), round(z, 2)]})
                last = i
                break
    return out


def pattern_covered(visits):
    pts = [v["point"] for v in visits]
    for i in range(0, len(pts) - 3):
        w = pts[i:i + 4]
        if w in ([0, 1, 2, 1], [2, 1, 0, 1]):
            return True, i
    return False, -1


def _stats(vals):
    if not vals:
        return {"n": 0, "max": None, "p95": None, "max_tick": None}
    ds = sorted(v for _, v in vals)
    p95 = ds[min(len(ds) - 1, int(0.95 * len(ds)))]
    mx_tick, mx = max(vals, key=lambda v: v[1])
    return {"n": len(ds), "max": round(mx, 4), "p95": round(p95, 4), "max_tick": mx_tick}


def compare_pair(ref, query):
    """Exact-tick, +/-2 neighbour and continuous-interpolation comparison
    between two sample lists (tick-sorted). Interpolation runs only between
    consecutive reference samples <= 2 ticks apart that are themselves
    continuous (no jump)."""
    rt = [s[0] for s in ref]
    rmap = {s[0]: s[1:] for s in ref}
    qmap = {s[0]: s[1:] for s in query}
    common = set(rmap) & set(qmap)
    exact = [(t, math.dist(rmap[t], qmap[t])) for t in sorted(common)]
    neigh = []
    for t, q in qmap.items():
        if t in common:
            continue
        best = None
        for dt in (-2, -1, 1, 2):
            r = rmap.get(t + dt)
            if r is None:
                continue
            d = math.dist(r, q)
            if best is None or d < best:
                best = d
        if best is not None:
            neigh.append((t, best))
    interp = []
    for t, q in qmap.items():
        if t in common:
            continue
        j = bisect.bisect_left(rt, t)
        if j == 0 or j >= len(rt):
            continue
        t0, t1 = rt[j - 1], rt[j]
        if t1 - t0 > 2 or t1 - t0 <= 0:
            continue
        r0, r1 = rmap[t0], rmap[t1]
        if math.hypot(r1[0] - r0[0], r1[2] - r0[2]) > GUARD_MAX_SPEED * ((t1 - t0) / 60.0) + PUSH_TOL:
            continue  # never interpolate across a jump
        f = (t - t0) / float(t1 - t0)
        p = tuple(r0[k] + (r1[k] - r0[k]) * f for k in range(3))
        interp.append((t, math.dist(p, q)))
    return {"exact": _stats(exact), "neighbor": _stats(neigh), "interp": _stats(interp)}


def check(res_dir):
    """Runs every check. Returns (ok, lines, failures)."""
    lines, fails = [], []

    def say(msg):
        lines.append(msg)

    def fail(msg):
        fails.append(msg)

    # --- 0. run identity and final metrics ---------------------------------------
    meta_path = os.path.join(res_dir, "run_meta.json")
    meta = {}
    if not os.path.isfile(meta_path):
        fail("missing run_meta.json (run identity: run_id, zone, build, observers)")
    else:
        try:
            meta = _read_json(meta_path)
        except Exception as exc:  # noqa: BLE001
            fail("run_meta.json unreadable: %s" % exc)
        for key in ("run_id", "zone", "build_version", "observers", "observe_mode"):
            if not meta.get(key):
                fail("run_meta.json missing %r" % key)
    run_id = str(meta.get("run_id", ""))
    meta_zone = str(meta.get("zone", ""))
    build_version = str(meta.get("build_version", ""))
    exp_obs = meta.get("observers") or {}
    observe_mode = str(meta.get("observe_mode", ""))
    if observe_mode and observe_mode not in OBSERVE_MODES:
        fail("run_meta.json observe_mode = %r, want one of %s" % (observe_mode, OBSERVE_MODES))
    say("observe mode: %s" % (observe_mode or "missing"))

    live_path = os.path.join(res_dir, "live-observer.json")
    if not os.path.isfile(live_path):
        fail("missing live-observer.json")
        return False, ["FAIL missing live-observer.json"], fails
    live = _read_json(live_path)
    f = live.get("findings", {}) or {}
    live_s = _samples_of(live)
    live_ids = sorted(live_s.keys())
    say("live observer: guards=%d ids=%s" % (len(live_ids), live_ids))
    say("live findings: %s" % f)

    live_inst = str(live.get("instance_id", ""))
    if not run_id:
        pass  # already reported via run_meta
    elif str(live.get("run_id", "")) != run_id:
        fail("live report run_id = %r, want %r (stale/other batch)" % (live.get("run_id"), run_id))
    if meta_zone and str(live.get("zone", "")) != meta_zone:
        fail("live report zone = %r, want %r" % (live.get("zone"), meta_zone))
    if build_version and str(live.get("build_version", "")) != build_version:
        fail("live report build_version = %r, want %r" % (live.get("build_version"), build_version))
    if not live_inst:
        fail("live report has no zone instance_id (cannot bind the run to the zone process)")
    live_ident = exp_obs.get("live") or {}
    for key in ("role", "device_id", "display_name"):
        if live_ident.get(key) and str(live.get(key, "")) != str(live_ident[key]):
            fail("live report %s = %r, want %r" % (key, live.get(key), live_ident[key]))

    metrics_path = os.path.join(res_dir, "metrics.txt")
    mm, mv = {}, {}
    if not os.path.isfile(metrics_path):
        fail("missing metrics.txt (final /metrics scrape after the observers exited)")
    else:
        try:
            mm, mv = _read_metrics(metrics_path)
        except Exception as exc:  # noqa: BLE001
            fail("metrics.txt unreadable: %s" % exc)
        missing = [k for k in REQUIRED_METRICS if k not in mv]
        if missing:
            fail("metrics.txt missing required counters: %s" % ", ".join(missing))
        for k in METRICS_META:
            if not mm.get(k):
                fail("metrics.txt missing identity meta %r" % k)
        if meta_zone and mm.get("zone_id") and mm["zone_id"] != meta_zone:
            fail("metrics zone_id = %r, want %r" % (mm.get("zone_id"), meta_zone))
        if run_id and mm.get("run_id") and mm["run_id"] != run_id:
            fail("metrics run_id = %r, want %r (scrape from another run)" % (mm.get("run_id"), run_id))
        if build_version and mm.get("version") and mm["version"] != build_version:
            fail("metrics version = %r, want %r" % (mm.get("version"), build_version))
        if live_inst and mm.get("instance_id") != live_inst:
            fail("metrics instance_id = %r != live zone instance_id %r (not the same process)" % (
                mm.get("instance_id"), live_inst))
        if not missing:
            if int(mv["game_nav_teleports"]) != 0:
                fail("final metrics game_nav_teleports = %d, want 0" % int(mv["game_nav_teleports"]))
            if int(mv["game_patrol_stuck"]) != 0:
                fail("final metrics game_patrol_stuck = %d, want 0" % int(mv["game_patrol_stuck"]))
            if int(mv["game_nav_failures"]) != 0:
                fail("final metrics game_nav_failures = %d, want 0" % int(mv["game_nav_failures"]))
            if int(mv["game_nav_stalls"]) != 0:
                fail("final metrics game_nav_stalls = %d, want 0" % int(mv["game_nav_stalls"]))
            if int(mv["game_nav_searches"]) <= 0:
                fail("final metrics game_nav_searches = %d, want > 0 (real searches)" % int(mv["game_nav_searches"]))
            if int(mv["game_nav_search_us_total"]) <= 0:
                fail("final metrics game_nav_search_us_total = %d with searches=%d (timer/export bug: "
                     "zero search time is not zero cost)" % (
                         int(mv["game_nav_search_us_total"]), int(mv["game_nav_searches"])))
            if int(mv["game_nav_search_zero_samples"]) != 0:
                fail("final metrics game_nav_search_zero_samples = %d, want 0 (high-resolution timer)" % (
                    int(mv["game_nav_search_zero_samples"])))
            if int(mv["game_tick_samples"]) <= 0:
                fail("final metrics game_tick_samples = %d, want > 0 (valid high-resolution tick samples)" % (
                    int(mv["game_tick_samples"])))
            if int(mv["game_tick_zero_samples"]) != 0:
                fail("final metrics game_tick_zero_samples = %d, want 0 (high-resolution clock)" % (
                    int(mv["game_tick_zero_samples"])))
            if float(mv["game_tick_mean_us"]) <= 0:
                fail("final metrics game_tick_mean_us = %s, want > 0" % mv["game_tick_mean_us"])
            say("final metrics: searches=%s failures=%s replans=%s stalls=%s teleports=%s patrol_stuck=%s "
                "search_us_total=%s search_us_max=%s search_zero=%s tiles_built=%s tick_samples=%s "
                "tick_zero=%s tick_mean_us=%s tick_p95_us=%s tick_p99_us=%s tick_max_us=%s" % (
                    mv.get("game_nav_searches"), mv.get("game_nav_failures"), mv.get("game_nav_replans"),
                    mv.get("game_nav_stalls"), mv.get("game_nav_teleports"), mv.get("game_patrol_stuck"),
                    mv.get("game_nav_search_us_total"), mv.get("game_nav_search_us_max"),
                    mv.get("game_nav_search_zero_samples"), mv.get("game_nav_tiles_built"),
                    mv.get("game_tick_samples"), mv.get("game_tick_zero_samples"),
                    mv.get("game_tick_mean_us"), mv.get("game_tick_p95_us"),
                    mv.get("game_tick_p99_us"), mv.get("game_tick_max_us")))
        say("metrics identity: zone=%s run=%s instance=%s version=%s" % (
            mm.get("zone_id"), mm.get("run_id"), mm.get("instance_id"), mm.get("version")))

    # --- 1. continuity over the full record of every source --------------------
    life = {gid: _lifecycle_ticks(live, gid) for gid in live_ids}
    for gid in live_ids:
        an, lc, _ = continuity(live_s[gid][1], GUARD_MAX_SPEED, life[gid])
        if an:
            fail("live guard %d: %d movement anomalies (max step %.3f m) e.g. %s" % (
                gid, len(an), max(a["step"] for a in an), an[:3]))
        if lc:
            say("live guard %d: %d jumps explained by lifecycle events" % (gid, len(lc)))
    own_an, _, _ = continuity(_own_samples(live), PLAYER_MAX_SPEED)
    if own_an:
        fail("live observer body: %d movement anomalies e.g. %s" % (len(own_an), own_an[:3]))
    live_own = _own_samples(live)
    live_end = live_own[-1][0] if live_own else 0
    live_start = live_own[0][0] if live_own else 0

    # --- 2. route coverage and fixed posts --------------------------------------
    home = {int(k): v for k, v in (live.get("home_posts") or {}).items()}
    route_of = {int(k): v for k, v in (live.get("route_of") or {}).items()}
    if not home:
        fail("live report has no home_posts (cannot verify posts/routes)")
    if not route_of:
        fail("live report has no route_of map (cannot bind guards to their routes)")
    for rname, route in ROUTES.items():
        owners = [gid for gid in live_ids if route_of.get(gid) == rname and live_s[gid][0] == "Hollow Guard"]
        if not owners:
            fail("route %s has no guard bound to it (route_of=%s)" % (rname, route_of))
            continue
        ok_all = True
        for gid in owners:
            visits = route_visits(live_s[gid][1], route)
            ok, at = pattern_covered(visits)
            seq = [v["point"] for v in visits]
            say("route %s guard %d: visits=%s" % (rname, gid, seq))
            if not ok:
                ok_all = False
                continue
            end_tick = visits[at + 3]["tick"]
            say("route %s guard %d: bounce pattern %s complete at tick %d" % (
                rname, gid, [v["point"] for v in visits[at:at + 4]], end_tick))
            ramp = sum(1 for _, _, y, _ in live_s[gid][1] if RAMP_BAND[0] < y < RAMP_BAND[1])
            if ramp == 0:
                fail("route %s guard %d: no ramp-band samples (10.8 < y < 13.3): "
                     "the guard did not walk between the yard and the walkway" % (rname, gid))
            else:
                say("route %s guard %d: %d ramp-band samples (walked the ramp)" % (rname, gid, ramp))
            # If the guard goes back to its post after the pattern it must
            # resume patrol (leave the post again). The chased guard's
            # return + resume is required separately in the chase section.
            hp = home.get(gid)
            if hp is not None:
                back_tick = next((t for t, x, y, z in live_s[gid][1] if t > end_tick and
                                  math.hypot(x - hp[0], z - hp[1]) <= POST_ARRIVE), None)
                if back_tick is not None:
                    left = any(t > back_tick and math.hypot(x - hp[0], z - hp[1]) > 4.0
                               for t, x, y, z in live_s[gid][1])
                    if not left:
                        fail("route %s guard %d: returned to its post at tick %d but did not resume patrol" % (
                            rname, gid, back_tick))
                    else:
                        say("route %s guard %d: back at post tick %d and resumed patrol" % (rname, gid, back_tick))
        if not ok_all:
            fail("route %s is not covered by any bound guard (needs points 0,1,2,1 or 2,1,0,1 on the expected heights)"
                 % rname)
    fixed = f.get("fixed_post_drift") or {}
    for gid in live_ids:
        if route_of.get(gid) in ROUTES:
            continue
        pid = str(gid)
        if pid in fixed:
            drift = float(fixed[pid])
        elif gid in home:
            hp = home[gid]
            drift = max((math.hypot(x - hp[0], z - hp[1]) for _, x, _, z in live_s[gid][1]), default=0.0)
        else:
            drift = 0.0
        if drift > FIXED_POST_DRIFT:
            fail("fixed-post guard %d drifted %.2f m from its post (> %.1f)" % (gid, drift, FIXED_POST_DRIFT))
        else:
            say("fixed post guard %d: max drift %.2f m" % (gid, drift))

    # --- 3. chase from the server state machine + trajectory --------------------
    # A guard noticing the observer from beyond its leash and immediately
    # leashing back is not a chase. Each COMBAT episode (state COMBAT with
    # target == own net id) is evaluated: the one that counts must bring
    # the guard within 4 m of the observer while in COMBAT; that same guard
    # must then enter RETURN, reach REST at its post and resume PATROL, and
    # its trajectory must agree (approach, back within 3 m of the post,
    # leave again > 4 m).
    own_net = int(live.get("own_net") or f.get("chase_target_net") or 0)
    states = live.get("npc_states") or []
    if not states:
        fail("live report has no server NPC state log (npc_states); cannot verify the chase state machine")
    if own_net == 0:
        fail("live report has no own_net / chase target identity")
    own_map = {t: (x, z) for t, x, y, z in live_own}
    by_net = {}
    for rec in states:
        by_net.setdefault(int(rec.get("net_id", 0)), []).append(rec)
    best_ep = None
    ep_notes = []
    for gid in sorted(by_net):
        recs = sorted(by_net[gid], key=lambda r: int(r.get("tick", 0)))
        guard_s = live_s.get(gid, ("", []))[1]
        for i, rec in enumerate(recs):
            if int(rec.get("state", -1)) != STATE_COMBAT or int(rec.get("target_id", 0)) != own_net:
                continue
            t_combat = int(rec.get("tick", 0))
            t_ret = next((int(r["tick"]) for r in recs[i + 1:] if int(r["state"]) == STATE_RETURN), None)
            t_rest = next((int(r["tick"]) for r in recs[i + 1:] if int(r["state"]) == STATE_REST and
                           t_ret is not None and int(r["tick"]) > t_ret), None)
            t_pat = next((int(r["tick"]) for r in recs[i + 1:] if int(r["state"]) == STATE_PATROL and
                          t_rest is not None and int(r["tick"]) > t_rest), None)
            end = t_ret if t_ret is not None else t_combat + 600
            min_d = None
            for t, x, y, z in guard_s:
                if t < t_combat - 120 or t > end + 60:
                    continue
                o = own_map.get(t)
                if o is None:
                    continue
                d = math.hypot(x - o[0], z - o[1])
                if min_d is None or d < min_d:
                    min_d = d
            ep = (gid, t_combat, t_ret, t_rest, t_pat, min_d)
            ep_notes.append((gid, t_combat, t_ret, t_rest, t_pat, None if min_d is None else round(min_d, 2)))
            if best_ep is None and min_d is not None and min_d <= 4.0:
                best_ep = ep
    if states and own_net:
        say("server COMBAT episodes (guard, combat, return, rest, patrol, min_dist): %s" % ep_notes)
        if not any(int(r.get("state", -1)) == STATE_COMBAT and int(r.get("target_id", 0)) == own_net for r in states):
            fail("server never reported COMBAT against the observer (target_id=%d); a pass-by is not a chase" % own_net)
        elif best_ep is None:
            fail("no server COMBAT episode brought a guard within 4 m of the observer (not a chase)")
    if best_ep is not None:
        gid, t_combat, t_ret, t_rest, t_pat, min_d = best_ep
        say("server chase: guard=%d target=%d combat_tick=%d return_tick=%s rest_tick=%s patrol_tick=%s min_dist=%s" % (
            gid, own_net, t_combat, t_ret, t_rest, t_pat, round(min_d, 2)))
        if t_ret is None:
            fail("guard %d never entered RETURN after the COMBAT episode at tick %d" % (gid, t_combat))
        elif t_rest is None:
            fail("guard %d never reached REST at its post after RETURN" % gid)
        elif t_pat is None:
            fail("guard %d never resumed PATROL after resting at its post" % gid)
        if "chase_guard" in f and int(f.get("chase_guard", 0)) != gid:
            fail("trajectory chase_guard %s != server chase guard %d" % (f.get("chase_guard"), gid))
        hp = home.get(gid)
        if hp is None:
            fail("no home post for chase guard %d" % gid)
        else:
            guard_s = live_s.get(gid, ("", []))[1]
            back = next((t for t, x, y, z in guard_s if t_ret is not None and t > t_ret and
                         math.hypot(x - hp[0], z - hp[1]) <= POST_ARRIVE), None)
            if back is None:
                fail("guard %d did not walk back within 3 m of its post after RETURN" % gid)
            else:
                left = any(t > back and math.hypot(x - hp[0], z - hp[1]) > 4.0 for t, x, y, z in guard_s)
                if not left:
                    fail("guard %d did not leave its post again after returning (patrol not resumed)" % gid)
                else:
                    say("chase return: guard %d back at post tick %d and left again" % (gid, back))

    # --- 4. server counters: mid-run (live report) and final metrics -------------
    sc = live.get("server_counters") or {}
    if sc:
        if int(sc.get("teleports", 0)) != 0:
            fail("server forced resets (teleports) = %d, want 0" % int(sc.get("teleports", 0)))
        if int(sc.get("patrol_stuck", 0)) != 0:
            fail("server patrol stuck events = %d, want 0" % int(sc.get("patrol_stuck", 0)))
        if int(sc.get("nav_failures", 0)) != 0:
            fail("server navigation failures = %d, want 0" % int(sc.get("nav_failures", 0)))
        if int(sc.get("nav_stalls", 0)) != 0:
            fail("server navigation progress stalls = %d, want 0" % int(sc.get("nav_stalls", 0)))
        if int(sc.get("nav_searches", 0)) <= 0:
            fail("server navigation searches = %d, want > 0" % int(sc.get("nav_searches", 0)))
        say("server counters (mid-run): teleports=%s patrol_stuck=%s nav_searches=%s nav_failures=%s nav_replans=%s nav_stalls=%s" % (
            sc.get("teleports"), sc.get("patrol_stuck"), sc.get("nav_searches"),
            sc.get("nav_failures"), sc.get("nav_replans"), sc.get("nav_stalls")))
        if mv and not [k for k in REQUIRED_METRICS if k not in mv]:
            for key, metric in (("teleports", "game_nav_teleports"),
                                ("patrol_stuck", "game_patrol_stuck"),
                                ("nav_failures", "game_nav_failures"),
                                ("nav_stalls", "game_nav_stalls"),
                                ("nav_searches", "game_nav_searches"),
                                ("nav_replans", "game_nav_replans")):
                if key in sc and int(sc[key]) > int(mv[metric]):
                    fail("final metrics %s = %d is below the mid-run value %d (different process or "
                         "counter reset)" % (metric, int(mv[metric]), int(sc[key])))
    else:
        fail("live report has no server_counters (mid-run /debug/npcs counters)")
    for key in ("server_teleports", "server_patrol_stuck", "nav_failures", "nav_stalls", "jumps"):
        if key in f and int(f.get(key, 0)) != 0:
            fail("live finding %s = %s, want 0" % (key, f.get(key)))
    if "nav_searches" in f and int(f.get("nav_searches", 0)) <= 0:
        fail("live finding nav_searches = %s, want > 0" % f.get("nav_searches"))
    for key in ("chased", "back_at_post", "resumed_patrol", "server_combat", "server_return",
                "server_home", "server_resume", "south_route_covered", "north_route_covered"):
        if key in f and f.get(key) is not True:
            fail("live finding %s = %r, want true" % (key, f.get(key)))

    # --- 5. graphical observers: identity, exit codes, continuity, tail ----------
    sources = {"live": live_s}
    hold_tick = int(f.get("hold_tick", 0) or 0)
    identities = {}
    for tag in ("observer_a", "observer_b"):
        path = os.path.join(res_dir, tag, "report.json")
        if not os.path.isfile(path):
            fail("%s: missing report.json" % tag)
            continue
        try:
            rep = _read_json(path)
        except Exception as exc:  # noqa: BLE001
            fail("%s: report.json unreadable: %s" % (tag, exc))
            continue
        if rep.get("probe") != "npc_observe" or rep.get("ok") is not True:
            fail("%s: probe/ok = %r/%r" % (tag, rep.get("probe"), rep.get("ok")))
        if rep.get("errors"):
            fail("%s: probe reported errors: %s" % (tag, rep.get("errors")))
        exp = exp_obs.get(tag) or {}
        for key in ("role", "device_id", "display_name"):
            want = str(exp.get(key, ""))
            got = str(rep.get(key, ""))
            if not want:
                if not got:
                    fail("%s: report has no %s" % (tag, key))
            elif got != want:
                fail("%s: %s = %r, want %r (wrong client / duplicated report)" % (tag, key, got, want))
        if rep.get("character") is not None and exp.get("display_name"):
            if str(rep.get("character")) != str(exp["display_name"]):
                fail("%s: character = %r, want %r" % (tag, rep.get("character"), exp["display_name"]))
        if run_id and str(rep.get("run_id", "")) != run_id:
            fail("%s: report run_id = %r, want %r (stale/other batch)" % (tag, rep.get("run_id"), run_id))
        if meta_zone and str(rep.get("zone", "")) != meta_zone:
            fail("%s: report zone = %r, want %r" % (tag, rep.get("zone"), meta_zone))
        if build_version and str(rep.get("build_version", "")) != build_version:
            fail("%s: report build_version = %r, want %r" % (tag, rep.get("build_version"), build_version))
        if observe_mode and str(rep.get("mode", "")) != observe_mode:
            fail("%s: report mode = %r, want %r (observation mode mismatch)" % (tag, rep.get("mode"), observe_mode))
        obs_net = rep.get("own_net")
        if not isinstance(obs_net, int) or obs_net <= 0:
            fail("%s: report own_net = %r, want the client's net id > 0" % (tag, obs_net))
        final_pos = rep.get("final_pos")
        if not (isinstance(final_pos, (list, tuple)) and len(final_pos) == 3):
            fail("%s: report has no final_pos [x,y,z] (the real observation position)" % tag)
        identities[tag] = (str(rep.get("device_id", "")), str(rep.get("display_name", "")), obs_net)
        if rep.get("spot_ok") is not True:
            fail("%s: did not reach its safe observation spot (%r %r)" % (tag, rep.get("spot"), rep.get("spot_ok")))
        spot = rep.get("spot")
        if observe_mode == "control":
            if not (isinstance(spot, (list, tuple)) and len(spot) == 2 and
                    math.hypot(float(spot[0]) - KEEP_SPOT[0], float(spot[1]) - KEEP_SPOT[1]) <= SAFE_SPOT_TOL):
                fail("%s: control mode requires both graphical observers at KEEP_SPOT %s, got spot %r" % (
                    tag, KEEP_SPOT, spot))
        elif not (isinstance(spot, (list, tuple)) and len(spot) == 2 and
                any(math.hypot(float(spot[0]) - sx, float(spot[1]) - sz) <= SAFE_SPOT_TOL for sx, sz in SAFE_SPOTS)):
            fail("%s: observation spot %r is not one of the safe spots %s" % (tag, spot, SAFE_SPOTS))
        if isinstance(final_pos, (list, tuple)) and len(final_pos) == 3 and isinstance(spot, (list, tuple)) and len(spot) == 2:
            fdx = float(final_pos[0]) - float(spot[0])
            fdz = float(final_pos[2]) - float(spot[1])
            if math.hypot(fdx, fdz) > FINAL_POS_TOL:
                fail("%s: actual observation position (%.2f, %.2f, %.2f) is %.2f m from the declared spot %r" % (
                    tag, float(final_pos[0]), float(final_pos[1]), float(final_pos[2]),
                    math.hypot(fdx, fdz), spot))
        spawn = rep.get("spawn")
        say("%s: mode=%s own_net=%s spawn=%s spot=%s final_pos=%s" % (
            tag, rep.get("mode"), obs_net,
            [round(float(v), 2) for v in spawn] if isinstance(spawn, (list, tuple)) and len(spawn) == 3 else spawn,
            [round(float(v), 2) for v in spot] if isinstance(spot, (list, tuple)) and len(spot) == 2 else spot,
            [round(float(v), 2) for v in final_pos] if isinstance(final_pos, (list, tuple)) and len(final_pos) == 3 else final_pos))
        # process exit code and ready marker
        rc_path = os.path.join(res_dir, "exit", tag + ".txt")
        if not os.path.isfile(rc_path):
            fail("%s: missing exit code file exit/%s.txt" % (tag, tag))
        else:
            try:
                rc = int(open(rc_path, encoding="utf-8-sig").read().strip())
            except ValueError:
                fail("%s: exit code file unreadable: %r" % (tag, open(rc_path, encoding="utf-8-sig").read()))
                rc = None
            if rc is not None and rc != 0:
                fail("%s: process exit code %d (abnormal exit)" % (tag, rc))
        ready_path = os.path.join(res_dir, tag, "ready")
        if not os.path.isfile(ready_path) or os.path.getsize(ready_path) == 0:
            fail("%s: missing ready marker %s/ready" % (tag, tag))
        gs = _samples_of(rep)
        sources[tag] = gs
        ids = sorted(gs.keys())
        if ids != live_ids:
            fail("%s: guard net ids %s != live %s (same zone instance expected)" % (tag, ids, live_ids))
        if observe_mode == "control" and isinstance(final_pos, (list, tuple)) and len(final_pos) == 3:
            # the control observer must not attract any guard: no guard may
            # come within CONTROL_MIN_GUARD_DIST of its real position
            closest, closest_gid, closest_tick = None, None, None
            for gid in ids:
                for t, x, y, z in gs[gid][1]:
                    d = math.hypot(x - float(final_pos[0]), z - float(final_pos[2]))
                    if closest is None or d < closest:
                        closest, closest_gid, closest_tick = d, gid, t
            if closest is not None:
                if closest < CONTROL_MIN_GUARD_DIST:
                    fail("%s: guard %d came within %.2f m (< %.1f m) of the control observer at tick %d "
                         "(observer position interfered with the patrol)" % (
                             tag, closest_gid, closest, CONTROL_MIN_GUARD_DIST, closest_tick))
                else:
                    say("%s: closest guard distance %.2f m (>= %.1f m; observer not approached)" % (
                        tag, closest, CONTROL_MIN_GUARD_DIST))
        for gid in ids:
            an, lc, _ = continuity(gs[gid][1], GUARD_MAX_SPEED, life.get(gid, ()))
            if an:
                fail("%s guard %d: %d movement anomalies (max step %.3f m) e.g. %s" % (
                    tag, gid, len(an), max(a["step"] for a in an), an[:3]))
            if lc:
                say("%s guard %d: %d jumps explained by lifecycle events" % (tag, gid, len(lc)))
        all_t = sorted({s[0] for _, sm in gs.values() for s in sm})
        first_t = all_t[0] if all_t else 0
        last_t = all_t[-1] if all_t else 0
        tail = last_t - live_end
        say("%s: tick range %d..%d (live ended at %d, tail %d ticks)" % (tag, first_t, last_t, live_end, tail))
        if last_t < live_end:
            fail("%s: record %d..%d ends before the live record (%d)" % (tag, first_t, last_t, live_end))
        if hold_tick > 0 and first_t > hold_tick:
            fail("%s: joined at tick %d after the chase hold tick %d (not present for the chase)" % (
                tag, first_t, hold_tick))
        # complete tail after the protocol observer exited: starts promptly,
        # no gap, continuity (checked above) and continued patrol movement.
        if tail < TAIL_MIN_TICKS:
            fail("%s: tail after the protocol observer exited is only %d ticks (want >= %d)" % (
                tag, tail, TAIL_MIN_TICKS))
        else:
            tail_ticks = [t for t in all_t if t > live_end]
            if not tail_ticks or tail_ticks[0] - live_end > TAIL_MAX_START_DELAY:
                fail("%s: tail coverage starts %s ticks after the live observer exited (want <= %d)" % (
                    tag, (tail_ticks[0] - live_end) if tail_ticks else "?", TAIL_MAX_START_DELAY))
            gaps = [tail_ticks[i] - tail_ticks[i - 1] for i in range(1, len(tail_ticks))]
            if gaps and max(gaps) > TAIL_MAX_GAP:
                fail("%s: tail record has a gap of %d ticks (> %d)" % (tag, max(gaps), TAIL_MAX_GAP))
            for gid in live_ids:
                if route_of.get(gid) not in ROUTES:
                    continue
                ta = [s for s in gs[gid][1] if s[0] > live_end]
                span = sum(math.hypot(ta[i][1] - ta[i - 1][1], ta[i][3] - ta[i - 1][3]) for i in range(1, len(ta)))
                if span < 4.0:
                    fail("%s guard %d: no patrol movement in the tail after the live observer exited (path %.2f m)" % (
                        tag, gid, span))
                else:
                    say("%s guard %d: tail path %.1f m over %d samples (still patrolling)" % (tag, gid, span, len(ta)))
            say("%s: tail %d..%d complete (%d ticks, max gap %s)" % (
                tag, tail_ticks[0] if tail_ticks else 0, last_t, tail,
                max(gaps) if gaps else 0))
        shots = [n for n in os.listdir(os.path.join(res_dir, tag)) if n.endswith(".png")]
        valid = 0
        for n in shots:
            try:
                with open(os.path.join(res_dir, tag, n), "rb") as fh:
                    valid += 1 if fh.read(8) == b"\x89PNG\r\n\x1a\n" else 0
            except OSError:
                pass
        say("%s: samples=%d shots=%d valid_png=%d fps_avg=%.1f fps_min=%.1f" % (
            tag, sum(len(sm) for _, sm in gs.values()), len(shots), valid,
            float(rep.get("fps_avg", 0.0)), float(rep.get("fps_min", 0.0))))
        if valid < 3:
            fail("%s: valid PNG screenshots = %d, want >= 3" % (tag, valid))
        if float(rep.get("snap_samples", 0)) <= 0:
            fail("%s: snap_samples = %r, want > 0" % (tag, rep.get("snap_samples")))
        if float(rep.get("fps_avg", 0.0)) <= 0:
            fail("%s: fps_avg = %r, want > 0" % (tag, rep.get("fps_avg")))
    if len(identities) == 2:
        if identities["observer_a"][0] == identities["observer_b"][0] or \
                identities["observer_a"][1] == identities["observer_b"][1]:
            fail("observer_a and observer_b are not independent clients: a=%r b=%r" % (
                identities["observer_a"], identities["observer_b"]))
        if isinstance(identities["observer_a"][2], int) and identities["observer_a"][2] == identities["observer_b"][2]:
            fail("observer_a and observer_b report the same own_net %r (duplicated observer)" % (
                identities["observer_a"][2]))
        for tag in ("observer_a", "observer_b"):
            on = identities[tag][2]
            if isinstance(on, int) and own_net and on == own_net:
                fail("%s own_net %d equals the live observer's own_net (not independent clients)" % (tag, on))
    if observe_mode == "control":
        # No guard may target a control observer (ALERT/COMBAT with the
        # observer's net id), while the protocol observer still triggers the
        # chase (checked in the chase section above against own_net).
        control_nets = {}
        for tag in ("observer_a", "observer_b"):
            if tag in identities and isinstance(identities[tag][2], int):
                control_nets[identities[tag][2]] = tag
        if control_nets:
            say("control observers own_net: %s (live observer own_net=%d)" % (control_nets, own_net))
            attracted = []
            for rec in states:
                if int(rec.get("state", -1)) in (STATE_ALERT, STATE_COMBAT) and int(rec.get("target_id", 0)) in control_nets:
                    attracted.append((control_nets[int(rec["target_id"])], int(rec.get("net_id", 0)),
                                      int(rec.get("state", -1)), int(rec.get("tick", 0))))
            if attracted:
                fail("control group: a guard locked onto a control observer (ALERT/COMBAT with the observer's net id): %s" % (
                    attracted[:4],))
            else:
                say("control group: no guard entered ALERT/COMBAT against either control observer")
    # live observer process exit code
    live_rc_path = os.path.join(res_dir, "exit", "live_observer.txt")
    if not os.path.isfile(live_rc_path):
        fail("missing exit code file exit/live_observer.txt")
    else:
        try:
            live_rc = int(open(live_rc_path, encoding="utf-8-sig").read().strip())
        except ValueError:
            fail("exit/live_observer.txt unreadable")
            live_rc = None
        if live_rc is not None and live_rc != 0:
            fail("live observer process exit code %d (abnormal exit)" % live_rc)

    # --- 6. cross-source agreement (exact / neighbour / interpolation) -----------
    for a, b in (("live", "observer_a"), ("live", "observer_b"), ("observer_a", "observer_b")):
        if a not in sources or b not in sources:
            continue
        for gid in live_ids:
            if gid not in sources[a] or gid not in sources[b]:
                fail("%s vs %s: guard %d missing from one source" % (a, b, gid))
                continue
            st = compare_pair(sources[a][gid][1], sources[b][gid][1])
            say("%s vs %s guard %d: exact=%s neighbor=%s interp=%s" % (a, b, gid, st["exact"], st["neighbor"], st["interp"]))
            total = st["exact"]["n"] + st["neighbor"]["n"] + st["interp"]["n"]
            if total < 50:
                fail("%s vs %s guard %d: too few comparable samples (%d)" % (a, b, gid, total))
            if st["exact"]["n"] and st["exact"]["max"] > 0.05:
                fail("%s vs %s guard %d: exact-tick mismatch %.4f m (> 0.05)" % (a, b, gid, st["exact"]["max"]))
            if st["neighbor"]["n"] and st["neighbor"]["max"] > 0.30:
                fail("%s vs %s guard %d: neighbour mismatch %.4f m (> 0.30)" % (a, b, gid, st["neighbor"]["max"]))
            if st["interp"]["n"] and (st["interp"]["max"] > 0.30 or st["interp"]["p95"] > 0.08):
                fail("%s vs %s guard %d: interpolation mismatch max=%s p95=%s (> 0.30 / 0.08)" % (
                    a, b, gid, st["interp"]["max"], st["interp"]["p95"]))

    ok = not fails
    if fails:
        say("NPC_PATROL_CHECK FAILURES:")
        for x in fails:
            say(" - " + x)
    else:
        say("NPC_PATROL_CHECK=PASS")
    return ok, lines, fails


def main(argv):
    if len(argv) >= 3 and argv[1] == "--selftest":
        sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
        import m6_npc_patrol_check_selftest as st
        return st.run(argv[2])
    if len(argv) < 2:
        print("usage: m6_npc_patrol_check.py <run-dir> | --selftest <m6-3a-run-dir>")
        return 2
    ok, lines, _ = check(argv[1])
    for ln in lines:
        print(ln)
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
