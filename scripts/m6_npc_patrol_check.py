#!/usr/bin/env python3
"""M6-3A §C cross-check of the NPC patrol live run:
  live-observer.json (real protocol client) findings + both graphical
  observers' reports: same guard net_ids, matching positions at common
  server ticks, screenshots present. Exit 0 only when everything holds."""
import json
import os
import sys


def main(res):
    fails = []
    live_path = os.path.join(res, "live-observer.json")
    if not os.path.isfile(live_path):
        print("FAIL missing live-observer.json")
        return 1
    live = json.load(open(live_path, encoding="utf-8"))
    f = live.get("findings", {})
    live_ids = sorted(int(k) for k in live.get("guards", {}).keys())
    print("live observer: guards=%d ids=%s" % (len(live_ids), live_ids))
    print("live findings:", f)
    for key in ("chased", "back_at_post", "resumed_patrol"):
        if f.get(key) is not True:
            fails.append("live observer finding %s != true" % key)
    if int(f.get("south_route_points_visited", 0)) < 2:
        fails.append("south route points visited < 2")
    if int(f.get("north_route_points_visited", 0)) < 2:
        fails.append("north route points visited < 2")
    # both routes must show real walkway samples (y above the yard floor)
    ws = f.get("walkway_samples", {})
    for key in ("south_guard_net", "north_guard_net"):
        gid = str(int(f.get(key, 0)))
        n = int(ws.get(gid, 0))
        print("  %s=%s walkway_samples=%d" % (key, gid, n))
        if n < 100:
            fails.append("%s %s walkway samples = %d, want >= 100 (route on the real walkway)" % (key, gid, n))

    def samples_of(rep):
        """Normalizes guards to {net_id: [(tick, x, y, z), ...]}. The live
        report stores guards as a dict and samples as objects; the graphical
        reports store a list of guards and array samples."""
        out = {}
        guards = rep.get("guards", [])
        if isinstance(guards, dict):
            items = [(k, g) for k, g in guards.items()]
        else:
            items = [(g["net_id"], g) for g in guards]
        for k, g in items:
            arr = []
            for s in g.get("samples", []):
                if isinstance(s, dict):
                    arr.append((int(s["tick"]), float(s["x"]), float(s["y"]), float(s["z"])))
                else:
                    arr.append((int(s[0]), float(s[1]), float(s[2]), float(s[3])))
            out[int(k)] = arr
        return out

    live_s = samples_of(live)
    for tag, sub in (("observer_a", "observer_a"), ("observer_b", "observer_b")):
        path = os.path.join(res, sub, "report.json")
        if not os.path.isfile(path):
            fails.append("%s: missing report.json" % tag)
            continue
        rep = json.load(open(path, encoding="utf-8"))
        if rep.get("probe") != "npc_observe" or rep.get("ok") is not True:
            fails.append("%s: probe/ok = %r/%r" % (tag, rep.get("probe"), rep.get("ok")))
        if rep.get("spot_ok") is not True:
            fails.append("%s: did not reach its safe observation spot (%r %r)" % (tag, rep.get("spot"), rep.get("spot_ok")))
        gs = samples_of(rep)
        ids = sorted(gs.keys())
        if ids != live_ids:
            fails.append("%s: guard net ids %s != live %s (same zone instance expected)" % (tag, ids, live_ids))
        # position agreement at common server ticks (exact tick or nearest ±2)
        matched = 0
        max_diff = 0.0
        for nid in ids:
            a = {t: (x, y, z) for (t, x, y, z) in live_s.get(nid, [])}
            b = {t: (x, y, z) for (t, x, y, z) in gs.get(nid, [])}
            for t, p in b.items():
                if t in a:
                    q = a[t]
                    matched += 1
                else:
                    cand = [a[tt] for tt in (t - 2, t - 1, t + 1, t + 2) if tt in a]
                    if not cand:
                        continue
                    q = min(cand, key=lambda c: (c[0] - p[0]) ** 2 + (c[1] - p[1]) ** 2 + (c[2] - p[2]) ** 2)
                    matched += 1
                d = max(abs(p[i] - q[i]) for i in range(3))
                if d > max_diff:
                    max_diff = d
        shots = [n for n in os.listdir(os.path.join(res, sub)) if n.endswith(".png")]
        print("%s: guards=%d samples=%d matched=%d max_diff=%.3f m shots=%d fps_avg=%.1f fps_min=%.1f" % (
            tag, len(ids), sum(len(v) for v in gs.values()), matched, max_diff, len(shots),
            float(rep.get("fps_avg", 0.0)), float(rep.get("fps_min", 0.0))))
        if matched < 50:
            fails.append("%s: too few common-tick comparisons (%d)" % (tag, matched))
        if max_diff > 0.25:
            fails.append("%s: position mismatch %.3f m against the live observer (> 0.25 m)" % (tag, max_diff))
        if len(shots) < 3:
            fails.append("%s: screenshots = %d, want >= 3" % (tag, len(shots)))
    if fails:
        print("NPC_PATROL_CHECK FAILURES:")
        for x in fails:
            print(" -", x)
        return 1
    print("NPC_PATROL_CHECK=PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1]))
