#!/usr/bin/env python3
"""M7-01 §H: compare two m7_perf_matrix JSON output directories.

Usage: m7_perf_compare.py --base DIR --current DIR [--fail-on-over-budget]
Prints per-scenario high-resolution game_tick deltas and fails if the current
run has over-budget ticks or (optional) p99 regressions beyond the threshold.
Same-process fixture numbers are not production capacity proofs.
"""
import argparse
import glob
import json
import os
import sys


def load_dir(path):
    out = {}
    for f in sorted(glob.glob(os.path.join(path, "load_*.json"))):
        with open(f, encoding="utf-8") as fh:
            d = json.load(fh)
        out[os.path.basename(f)] = d
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", required=True)
    ap.add_argument("--current", required=True)
    ap.add_argument("--p99-limit-pct", type=float, default=50.0,
                    help="optional regression threshold for p99 vs baseline (default 50%%; 0 disables)")
    ap.add_argument("--fail-on-over-budget", action="store_true")
    args = ap.parse_args()
    base = load_dir(args.base)
    cur = load_dir(args.current)
    failed = False
    print(f"{'report':28s} {'base_p99':>9s} {'cur_p99':>9s} {'delta%':>7s} {'cur_max':>9s} {'over':>4s} {'snapHz':>7s}")
    for name, d in cur.items():
        g = d.get("game_tick", {})
        b = base.get(name, {}).get("game_tick", {})
        p99 = float(g.get("p99_us", 0))
        bp99 = float(b.get("p99_us", 0))
        delta = ((p99 - bp99) / bp99 * 100.0) if bp99 > 0 else 0.0
        over = d.get("window", {}).get("over_budget", 0)
        snap = d.get("window", {}).get("snapshot_hz_per_client", 0)
        print(f"{name:28s} {bp99:9.2f} {p99:9.2f} {delta:7.1f} {float(g.get('max_us', 0)):9.2f} {over:4d} {snap:7.2f}")
        if args.fail_on_over_budget and over > 0:
            failed = True
        if args.p99_limit_pct > 0 and bp99 > 0 and delta > args.p99_limit_pct:
            failed = True
            print(f"REGRESSION {name}: p99 +{delta:.1f}% > {args.p99_limit_pct:.0f}%")
    if failed:
        print("M7_PERF_COMPARE=FAIL")
        sys.exit(1)
    print(f"M7_PERF_COMPARE_OK reports={len(cur)}")


if __name__ == "__main__":
    main()
