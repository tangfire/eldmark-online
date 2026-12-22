#!/usr/bin/env python3
"""M6-3B cross-check of the NPC patrol live run (also runs on M6-3A data as
a negative case).

Validates, for a run directory with live-observer.json (real protocol
client) and observer_a/report.json + observer_b/report.json (two normal
graphical clients):

  1. per-entity movement continuity over the FULL record of every source:
     adjacent samples (tick gap <= 6) may not move further than the
     maximum walk/run speed allows; jumps explained by a guard lifecycle
     event (death/respawn/spawn/despawn within +/-3 ticks) are classified
     separately, everything else is an anomaly (teleports are never
     excused);
  2. route coverage per patrolling guard: bound to its scene route, all
     three route points on the expected surface heights, the bounce order
     (0,1,2,1 or 2,1,0,1), at least one reversal, then back to the post and
     resumed; fixed posts stay within 1.5 m of their post;
  3. chase from the server's NPC state machine (/debug/npcs): the SAME
     guard entered COMBAT with target_id == the observer's net id, then
     RETURN, then REST at its post, then PATROL; the trajectory agrees
     (approached the observer within 4 m while chasing, walked back within
     3 m of its post, left again > 4 m);
  4. cross-client agreement: same guard net ids, exact-tick matches,
     +/-2 neighbour matches and linear interpolation over continuous short
     intervals (<= 2 ticks, never across a jump) reported separately;
  5. the observers' tail after the protocol observer exited: continuity
     and continued patrol activity;
  6. server counters: zero forced resets, zero patrol stuck; navigation
     searches > 0 and no failures.

A client or the whole harness seeing the same wrong trajectory (e.g. the
M6-3A north-guard teleport) fails: continuity is checked per entity per
source before any cross-client agreement is considered.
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
POST_ARRIVE = 3.0
FIXED_POST_DRIFT = 1.5
STATE_REST, STATE_PATROL, STATE_ALERT, STATE_COMBAT, STATE_RETURN = 0, 1, 2, 3, 4
# protocol.Event* values (tickfire/protocol): SPAWN, DEATH, RESPAWN, DESPAWN
KIND_SPAWN, KIND_DEATH, KIND_RESPAWN, KIND_DESPAWN = 1, 2, 3, 4


def _read_json(path):
    with open(path, encoding="utf-8-sig") as fh:
        return json.load(fh)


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
        ok_any = False
        for gid in owners:
            visits = route_visits(live_s[gid][1], route)
            ok, at = pattern_covered(visits)
            seq = [v["point"] for v in visits]
            say("route %s guard %d: visits=%s" % (rname, gid, seq))
            if ok:
                ok_any = True
                end_tick = visits[at + 3]["tick"]
                say("route %s guard %d: bounce pattern %s complete at tick %d" % (
                    rname, gid, [v["point"] for v in visits[at:at + 4]], end_tick))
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
                break
        if not ok_any:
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

    # --- 4. server counters ------------------------------------------------------
    sc = live.get("server_counters") or {}
    if sc:
        if int(sc.get("teleports", 0)) != 0:
            fail("server forced resets (teleports) = %d, want 0" % int(sc.get("teleports", 0)))
        if int(sc.get("patrol_stuck", 0)) != 0:
            fail("server patrol stuck events = %d, want 0" % int(sc.get("patrol_stuck", 0)))
        if int(sc.get("nav_failures", 0)) != 0:
            fail("server navigation failures = %d, want 0" % int(sc.get("nav_failures", 0)))
        if int(sc.get("nav_searches", 0)) <= 0:
            fail("server navigation searches = %d, want > 0" % int(sc.get("nav_searches", 0)))
        say("server counters: teleports=%s patrol_stuck=%s nav_searches=%s nav_failures=%s nav_replans=%s" % (
            sc.get("teleports"), sc.get("patrol_stuck"), sc.get("nav_searches"),
            sc.get("nav_failures"), sc.get("nav_replans")))
    for key in ("server_teleports", "server_patrol_stuck", "nav_failures", "jumps"):
        if key in f and int(f.get(key, 0)) != 0:
            fail("live finding %s = %s, want 0" % (key, f.get(key)))
    if "nav_searches" in f and int(f.get("nav_searches", 0)) <= 0:
        fail("live finding nav_searches = %s, want > 0" % f.get("nav_searches"))
    for key in ("chased", "back_at_post", "resumed_patrol", "server_combat", "server_return",
                "server_home", "server_resume", "south_route_covered", "north_route_covered"):
        if key in f and f.get(key) is not True:
            fail("live finding %s = %r, want true" % (key, f.get(key)))

    # --- 5. graphical observers: continuity, agreement, tail ---------------------
    sources = {"live": live_s}
    for tag in ("observer_a", "observer_b"):
        path = os.path.join(res_dir, tag, "report.json")
        if not os.path.isfile(path):
            fail("%s: missing report.json" % tag)
            continue
        rep = _read_json(path)
        if rep.get("probe") != "npc_observe" or rep.get("ok") is not True:
            fail("%s: probe/ok = %r/%r" % (tag, rep.get("probe"), rep.get("ok")))
        if rep.get("spot_ok") is not True:
            fail("%s: did not reach its safe observation spot (%r %r)" % (tag, rep.get("spot"), rep.get("spot_ok")))
        gs = _samples_of(rep)
        sources[tag] = gs
        ids = sorted(gs.keys())
        if ids != live_ids:
            fail("%s: guard net ids %s != live %s (same zone instance expected)" % (tag, ids, live_ids))
        for gid in ids:
            an, lc, _ = continuity(gs[gid][1], GUARD_MAX_SPEED, life.get(gid, ()))
            if an:
                fail("%s guard %d: %d movement anomalies (max step %.3f m) e.g. %s" % (
                    tag, gid, len(an), max(a["step"] for a in an), an[:3]))
            if lc:
                say("%s guard %d: %d jumps explained by lifecycle events" % (tag, gid, len(lc)))
        first_t = min(s[0] for _, sm in gs.values() for s in sm) if gs else 0
        last_t = max(s[0] for _, sm in gs.values() for s in sm) if gs else 0
        tail = last_t - live_end
        say("%s: tick range %d..%d (live ended at %d, tail %d ticks)" % (tag, first_t, last_t, live_end, tail))
        if last_t < live_end:
            fail("%s: record %d..%d ends before the live record (%d)" % (tag, first_t, last_t, live_end))
        if tail < 600:
            fail("%s: tail after the protocol observer exited is only %d ticks (want >= 600)" % (tag, tail))
        else:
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
