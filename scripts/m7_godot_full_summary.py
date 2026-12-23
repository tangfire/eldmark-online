#!/usr/bin/env python3
"""M7-02 §C: summarize sharded full Godot regression logs (no reliance on 184-item filter)."""
import argparse
import glob
import json
import os
import re
import sys
from collections import Counter

RESUMEN = re.compile(r"^Resumen: (\d+) pruebas, (?:(todas correctas)|(\d+) correctas, (\d+) fallidas) \(([0-9.]+) s\)")
CASE = re.compile(r"^(PASS|FAIL) (\S+::\S+)(?: \(([0-9.]+) ms\))?(.*)$")
WARN = re.compile(r"^(WARNING|ERROR): (.*)$")


def parse_log(path):
    info = {
        "file": os.path.basename(path),
        "summary": None,
        "passed": 0, "failed": 0, "elapsed_s": 0.0,
        "tests": {}, "fail_names": [], "zero_assertion": [],
        "warnings": 0, "errors": 0, "warn_categories": {},
        "resource_leaks": [],
    }
    cats = Counter()
    with open(path, "r", encoding="utf-8", errors="replace") as fh:
        for raw in fh:
            line = raw.rstrip("\r\n")
            m = RESUMEN.match(line)
            if m:
                total = int(m.group(1))
                failed = int(m.group(4) or 0)
                correct = int(m.group(3) or total)
                info["summary"] = line
                info["total"] = total
                info["passed"] = correct
                info["failed"] = failed
                info["elapsed_s"] = float(m.group(5))
                continue
            m = CASE.match(line)
            if m:
                status, name, ms, rest = m.group(1), m.group(2), m.group(3), m.group(4)
                info["tests"][name] = status
                if status == "FAIL":
                    info["fail_names"].append(name)
                if "(aviso:" in rest:
                    info["zero_assertion"].append(name)
                continue
            m = WARN.match(line)
            if m:
                kind, msg = m.group(1), m.group(2)
                if kind == "WARNING":
                    info["warnings"] += 1
                else:
                    info["errors"] += 1
                key = msg
                for prefix in ("ObjectDB instances were leaked", "resources still in use",
                               "Pages in use exist", "Navigation region synchronization",
                               "instance_reset_physics_interpolation", "Couldn't find the given section",
                               "More than 2 edges"):
                    if prefix in msg:
                        key = prefix
                        break
                else:
                    key = re.sub(r"[0-9]+", "N", key)[:90]
                cats[key] += 1
                if "leaked at exit" in msg or "still in use at exit" in msg or "Pages in use" in msg:
                    info["resource_leaks"].append(msg[:140])
    info["warn_categories"] = dict(cats.most_common())
    return info


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", required=True)
    args = ap.parse_args()
    logs = sorted(glob.glob(os.path.join(args.dir, "shard-*-of-*.log")),
                  key=lambda p: int(re.search(r"shard-(\d+)-of-", os.path.basename(p)).group(1)))
    if not logs:
        print("no shard logs found", file=sys.stderr)
        sys.exit(2)
    shards = [parse_log(p) for p in logs]
    all_tests = {}
    duplicates = []
    per_shard_sum = 0
    all_fail = {}
    files = set()
    zero_assert = []
    warn_cats = Counter()
    for s in shards:
        per_shard_sum += len(s["tests"])
        for name, status in s["tests"].items():
            if name in all_tests:
                duplicates.append({"test": name, "shard": s["file"]})
            else:
                all_tests[name] = status
            if "::" in name:
                files.add(name.split("::", 1)[0])
            if status == "FAIL":
                all_fail.setdefault(name, []).append(s["file"])
        zero_assert.extend({"test": n, "shard": s["file"]} for n in s["zero_assertion"])
        for k, v in s["warn_categories"].items():
            warn_cats[k] += v
    keywords = {
        "arrows/projectiles": ["arrow", "projectile", "bow_volley", "volley"],
        "six_skills": ["shield_bash", "shield_rush", "shield_wall", "bow_evasive", "bow_slowing", "bow_volley", "ability"],
        "status": ["status", "slow", "bleed", "stun"],
        "heal/health": ["heal", "health"],
        "death/respawn": ["death", "dead", "respawn", "corpse"],
        "zone_switch": ["zone_switch", "switch", "handoff"],
        "out_of_order": ["order", "reorder", "duplicate", "stale", "lost_parts", "playout", "retransmit"],
        "recycle/resource_cleanup": ["recycle", "pool", "cleanup", "leak", "leftover", "free"],
        "npc/boss": ["npc", "boss", "captain", "guard"],
        "stamina/cooldown/prediction": ["stamina", "cooldown", "prediction", "predict"],
        "go_bridge": ["go_"],
    }
    coverage = {}
    for label, words in keywords.items():
        matched = sorted(n for n in all_tests if any(w in n.lower() for w in words))
        coverage[label] = {"count": len(matched), "examples": matched[:6]}
    summary = {
        "shards": shards,
        "total_executed": len(all_tests),
        "sum_per_shard": per_shard_sum,
        "unique_test_methods": len(all_tests),
        "duplicates": duplicates,
        "unique_test_files": len(files),
        "passed": sum(1 for v in all_tests.values() if v == "PASS"),
        "failed": len(all_fail),
        "failed_names": sorted(all_fail),
        "skipped": 0,
        "skip_note": "run_tests.gd has no skip mechanism; all discovered test_* methods execute",
        "zero_assertion_tests": zero_assert,
        "elapsed_per_shard_s": {s["file"]: s["elapsed_s"] for s in shards},
        "elapsed_sum_s": round(sum(s["elapsed_s"] for s in shards), 2),
        "warnings_total": sum(s["warnings"] for s in shards),
        "errors_total": sum(s["errors"] for s in shards),
        "warning_categories": dict(warn_cats.most_common()),
        "resource_leaks": [x for s in shards for x in s["resource_leaks"]],
        "coverage": coverage,
    }
    summary["verdict"] = "PASS" if summary["failed"] == 0 and len(shards) == 8 else "FAIL"
    with open(os.path.join(args.dir, "full-summary.json"), "w", encoding="utf-8") as fh:
        json.dump(summary, fh, indent=2, sort_keys=True)
    print(f"GODOT_FULL verdict={summary['verdict']} shards={len(shards)} "
          f"executed_unique={summary['unique_test_methods']} sum={summary['sum_per_shard']} "
          f"files={summary['unique_test_files']} passed={summary['passed']} failed={summary['failed']} "
          f"duplicates={len(duplicates)} skipped=0 elapsed_sum={summary['elapsed_sum_s']}s")
    for s in shards:
        print(f"  {s['file']}: {s.get('total', 0)} tests, passed={s['passed']} failed={s['failed']} "
              f"elapsed={s['elapsed_s']}s warnings={s['warnings']} errors={s['errors']}")
    if summary["failed_names"]:
        print("FAILED:")
        for n in summary["failed_names"]:
            print(f"  {n} ({','.join(all_fail[n])})")
    print("warning_categories:")
    for k, v in warn_cats.most_common(12):
        print(f"  {v}x {k}")
    print("coverage:")
    for k, v in coverage.items():
        print(f"  {k}: {v['count']} tests (e.g. {', '.join(v['examples'][:2])})")
    if zero_assert:
        print(f"zero-assertion warnings: {len(zero_assert)}")
        for z in zero_assert[:10]:
            print(f"  {z['test']} ({z['shard']})")
    if duplicates:
        print(f"duplicates: {len(duplicates)}")
        for d in duplicates[:10]:
            print(f"  {d}")
    if summary["verdict"] != "PASS":
        sys.exit(1)


if __name__ == "__main__":
    main()
