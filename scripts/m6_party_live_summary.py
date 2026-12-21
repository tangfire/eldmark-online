#!/usr/bin/env python3
"""M6-2C-06 section2 / M6-3A sectionA - merge graphical party-live role
reports into one traceable summary and decide the acceptance verdict.

Usage:
  python scripts/m6_party_live_summary.py --run-id <batch> --build <build id> \
         --version <git commit> --out <summary.json> <dir> [<dir> ...]
  python scripts/m6_party_live_summary.py --self-test

Each <dir> is scanned recursively for report.json files written by
godot-client/scripts/client/party/party_live_probe.gd (probe="party_live").
The slot of a report is its parent directory name (inviter/, invitee/ ...).

Rules (positive AND negative cases are exercised by --self-test):
  * the COMPLETE acceptance needs exactly the seven slots: inviter,
    invitee, invitee-rejoin, third, inviter2, sam1 and sam2 (both
    role=samedup) - a missing report fails even when every remaining item
    is covered by the others; optional partial supplements never replace it;
  * identity: invitee and invitee-rejoin are the SAME character (same
    char_ref, device_id, display_name); the seven reports hold six
    distinct char_refs and six distinct devices; sam1 and sam2 are two
    different characters/devices with the SAME display name;
  * a report is REJECTED when its run_id differs (stale evidence), its
    build differs (wrong version), its slot/role is unknown or wrong, it
    carries errors/conflicts/failed/missing items, its ok is not true, or
    its own required items are not all PASS with no FAIL/BLOCKED finding;
  * a required item with a FAIL or BLOCKED finding anywhere fails the
    item (FAIL dominates BLOCKED dominates PASS); legitimate repeats
    (several PASS for one item) are not conflicts;
  * every item 1..19 must be PASS across the merged reports - a missing
    item fails the verdict exactly like a FAIL;
  * empty run_id or build fails; the exit code is 0 only on PASS.
"""

import argparse
import collections
import json
import os
import sys
import time

ALL_ITEMS = list(range(1, 20))
# Mirrors REQUIRED_ITEMS in party_live_probe.gd (the probe enforces it per
# report; the summary re-checks so a hand-edited report cannot slip in).
REQUIRED_ITEMS = {
    "inviter": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 17, 19],
    "invitee": [1, 2, 3, 4, 5, 6, 7, 8, 15, 19],
    "invitee-rejoin": [1, 9, 11, 12, 19],
    "third": [1, 11, 12, 13, 14, 16, 17, 19],
    "inviter2": [1, 18, 19],
    "samedup": [1, 18],
    "friend-inviter": [1, 17, 19],
    "friend-accept": [1, 17, 19],
}
# The COMPLETE acceptance slot manifest (M6-3A sectionA): slot dir -> role.
# inviter/invitee/invitee-rejoin/third come from attempt-journey, inviter2 +
# the two same-name samedup clients from attempt-item18.
SLOTS = {
    "inviter": "inviter",
    "invitee": "invitee",
    "invitee-rejoin": "invitee-rejoin",
    "third": "third",
    "inviter2": "inviter2",
    "sam1": "samedup",
    "sam2": "samedup",
}
IDENTITY_FIELDS = ("device_id", "display_name", "char_ref")


def _slot_of(path):
    return os.path.basename(os.path.dirname(path))


def _validate_report(path, rep, run_id, build):
    """Re-checks one role report. Returns (role, reasons) - reasons empty
    means the report is valid evidence for this run batch."""
    reasons = []
    if not isinstance(rep, dict):
        return "", ["not a JSON object"]
    role = str(rep.get("role", ""))
    slot = _slot_of(path)
    if rep.get("probe") != "party_live":
        reasons.append("probe != party_live: %r" % rep.get("probe"))
    if slot not in SLOTS:
        reasons.append("unexpected slot %r (not one of the seven acceptance slots)" % slot)
    elif role != SLOTS[slot]:
        reasons.append("wrong role %r for slot %r (want %r)" % (role, slot, SLOTS[slot]))
    elif role not in REQUIRED_ITEMS:
        reasons.append("unknown role %r" % role)
    if str(rep.get("run_id", "")) != run_id:
        reasons.append("stale run_id %r != %r" % (rep.get("run_id"), run_id))
    if build and str(rep.get("build", "")) != build:
        reasons.append("version mismatch build %r != %r" % (rep.get("build"), build))
    if rep.get("ok") is not True:
        reasons.append("report ok != true")
    for key in ("errors", "conflicts", "failed_items", "missing_items"):
        val = rep.get(key)
        if val:
            reasons.append("report has %s: %r" % (key, val))
    for field in IDENTITY_FIELDS:
        val = rep.get(field)
        if not isinstance(val, str) or not val.strip():
            reasons.append("missing identity field %s" % field)
    findings = rep.get("findings")
    if not isinstance(findings, list):
        reasons.append("findings missing")
        return role, reasons
    per = {}
    for f in findings:
        if not isinstance(f, dict):
            continue
        per.setdefault(int(f.get("item", 0)), []).append(str(f.get("verdict", "")))
    for item in REQUIRED_ITEMS.get(role, []):
        vs = per.get(item, [])
        if "PASS" not in vs:
            reasons.append("required item %d has no PASS (%r)" % (item, vs))
        if any(v != "PASS" for v in vs):
            reasons.append("item %d has a non-PASS finding %r" % (item, vs))
    return role, reasons


def _identity_problems(by_slot):
    """Cross-report identity rules over the seven valid slot reports."""
    problems = []
    for field in IDENTITY_FIELDS:
        if by_slot["invitee"][field] != by_slot["invitee-rejoin"][field]:
            problems.append("rejoin mismatch: invitee and invitee-rejoin differ in %s" % field)
    for field in ("char_ref", "device_id"):
        if len({r[field] for r in by_slot.values()}) != 6:
            problems.append("duplicate identity: the seven reports must hold 6 distinct %s" % field)
    if by_slot["sam1"]["display_name"] != by_slot["sam2"]["display_name"]:
        problems.append("same-name pair differs in display_name: %r vs %r"
                        % (by_slot["sam1"]["display_name"], by_slot["sam2"]["display_name"]))
    return problems


def evaluate_merge(reports, run_id, build):
    """Pure merge: reports = [(path, dict), ...]. Returns the summary dict;
    summary["verdict"] is "PASS" only when every rule holds."""
    sources = []
    rejected = []
    valid = []
    problems = []
    if not run_id or not build:
        problems.append("empty run_id or build")
    for path, rep in reports:
        role, reasons = _validate_report(path, rep, run_id, build)
        if reasons:
            rejected.append({"path": path, "slot": _slot_of(path), "role": role,
                             "reasons": reasons})
            continue
        valid.append((path, rep))
        sources.append({
            "path": path, "slot": _slot_of(path), "role": role, "ok": True,
            "run_id": str(rep.get("run_id", "")),
            "build": str(rep.get("build", "")),
            "display_name": str(rep.get("display_name", "")),
            "char_ref": str(rep.get("char_ref", "")),
            "device_id": str(rep.get("device_id", "")),
            "findings": len(rep.get("findings", [])),
        })
    # --- slot coverage: exactly the seven acceptance slots, one each -------
    slot_counts = collections.Counter(_slot_of(p) for p, _ in valid)
    missing_slots = sorted(set(SLOTS) - set(slot_counts))
    duplicate_slots = sorted(s for s, n in slot_counts.items() if n > 1)
    if missing_slots:
        problems.append("missing role reports: %s" % ", ".join(missing_slots))
    if duplicate_slots:
        problems.append("duplicate role reports: %s" % ", ".join(duplicate_slots))
    by_slot = {}
    if not missing_slots and not duplicate_slots:
        by_slot = {_slot_of(p): r for p, r in valid}
        problems.extend(_identity_problems(by_slot))
    # merge per item: PASS evidence counts only from VALID reports, while a
    # FAIL/BLOCKED finding anywhere (even in a rejected report) keeps the
    # failure visible on that item instead of hiding it behind a drop
    valid_paths = {path for path, _rep in valid}
    items = []
    counts = {"PASS": 0, "FAIL": 0, "BLOCKED": 0, "MISSING": 0}
    for item in ALL_ITEMS:
        ev = []
        for path, rep in reports:
            if not isinstance(rep, dict) or not isinstance(rep.get("findings"), list):
                continue
            for f in rep["findings"]:
                if isinstance(f, dict) and int(f.get("item", 0)) == item:
                    ev.append({
                        "role": str(rep.get("role", "")),
                        "verdict": str(f.get("verdict", "")),
                        "note": str(f.get("note", "")),
                        "report": path,
                        "valid": path in valid_paths,
                    })
        vs = [e["verdict"] for e in ev]
        pass_valid = any(e["verdict"] == "PASS" and e["valid"] for e in ev)
        if "FAIL" in vs or any(v not in ("PASS", "FAIL", "BLOCKED") for v in vs):
            verdict = "FAIL"
        elif "BLOCKED" in vs:
            verdict = "BLOCKED"
        elif pass_valid:
            verdict = "PASS"
        else:
            verdict = "MISSING"
        counts[verdict] += 1
        items.append({"id": item, "verdict": verdict,
                      "roles": sorted({e["role"] for e in ev}), "evidence": ev})
    verdict = "PASS" if (not rejected and not problems and valid
                         and counts["PASS"] == len(ALL_ITEMS)) else "FAIL"
    return {
        "run_id": run_id,
        "build": build,
        "generated_at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "verdict": verdict,
        "counts": counts,
        "roles": [s["role"] for s in sources],
        "slots": [s["slot"] for s in sources],
        "sources": sources,
        "rejected": rejected,
        "problems": problems,
        "items": items,
    }


def collect_reports(dirs):
    out = []
    for d in dirs:
        for root, _dirs, files in os.walk(d):
            for name in sorted(files):
                if name != "report.json":
                    continue
                path = os.path.join(root, name)
                try:
                    with open(path, encoding="utf-8-sig") as fh:
                        out.append((path, json.load(fh)))
                except Exception as exc:  # noqa: BLE001 - unreadable evidence is rejected
                    out.append((path, {"__unreadable__": str(exc)}))
    return out


# --- self-test: positive AND negative cases per rule -----------------------------

def _rep(role, run_id, build, items, ok=True, extra=None, device="", name="", ref=""):
    findings = [{"item": i, "verdict": v, "note": "self-test"} for i, v in items]
    if extra:
        findings.extend(extra)
    return {"probe": "party_live", "role": role, "run_id": run_id,
            "build": build, "ok": ok, "findings": findings,
            "device_id": device or ("dev-" + role), "display_name": name or role,
            "char_ref": ref or ("cr_" + role),
            "errors": [], "conflicts": [], "failed_items": [], "missing_items": []}


# slot dir -> (role, device, display_name, char_ref): the seven-slot fixture
# (invitee and invitee-rejoin are the SAME character; sam1/sam2 are two
# different characters/devices sharing the display name GraphSam).
_SLOT_FIXTURE = {
    "inviter": ("inviter", "d-ana", "GraphAna", "cr_ana"),
    "invitee": ("invitee", "d-bruno", "GraphBruno", "cr_bruno"),
    "invitee-rejoin": ("invitee-rejoin", "d-bruno", "GraphBruno", "cr_bruno"),
    "third": ("third", "d-cato", "GraphCatoD", "cr_cato"),
    "inviter2": ("inviter2", "d-ivar", "GraphIvar", "cr_ivar"),
    "sam1": ("samedup", "d-sam1", "GraphSam", "cr_sam1"),
    "sam2": ("samedup", "d-sam2", "GraphSam", "cr_sam2"),
}


def _full_roles(run_id, build, drop=None, override=None):
    """The seven complete-acceptance slot reports covering items 1..19."""
    override = override or {}
    reps = []
    for slot, (role, device, name, ref) in _SLOT_FIXTURE.items():
        fs = []
        for i in REQUIRED_ITEMS[role]:
            if drop and (slot, i) in drop:
                continue
            fs.append((i, override.get((slot, i), "PASS")))
        reps.append(("x/attempt/%s/report.json" % slot,
                     _rep(role, run_id, build, fs, device=device, name=name, ref=ref)))
    return reps


def self_test():
    fails = []

    def check(name, cond, detail=""):
        if not cond:
            fails.append("%s: %s" % (name, detail))
        else:
            print("PASS %s" % name)

    rid, build = "run-1", "eldmark-0.1.0-p9+dev"
    # 1. positive control: the seven slots -> PASS
    s = evaluate_merge(_full_roles(rid, build), rid, build)
    check("complete run passes", s["verdict"] == "PASS" and s["counts"]["PASS"] == 19,
          "%s %s" % (s["counts"], s.get("problems")))
    # 2. missing required item fails (item 16 only ever comes from third)
    reps = _full_roles(rid, build, drop={("third", 16)})
    reps = [(p, r) for p, r in reps if _slot_of(p) != "third"]
    s = evaluate_merge(reps, rid, build)
    check("missing item fails", s["verdict"] == "FAIL"
          and s["items"][15]["verdict"] == "MISSING", str(s["counts"]))
    # 3. FAIL finding fails
    reps = _full_roles(rid, build, override={("inviter", 15): "FAIL"})
    s = evaluate_merge(reps, rid, build)
    check("FAIL finding fails", s["verdict"] == "FAIL"
          and s["items"][14]["verdict"] == "FAIL"
          and any(r["slot"] == "inviter" for r in s["rejected"]))
    # 4. BLOCKED finding fails
    reps = _full_roles(rid, build, override={("invitee", 5): "BLOCKED"})
    s = evaluate_merge(reps, rid, build)
    check("BLOCKED finding fails", s["verdict"] == "FAIL"
          and s["items"][4]["verdict"] == "BLOCKED")
    # 5. stale run_id rejected -> its items missing -> FAIL
    reps = _full_roles(rid, build)
    reps = [(p, dict(r, run_id="old-run")) if _slot_of(p) == "third" else (p, r)
            for p, r in reps]
    s = evaluate_merge(reps, rid, build)
    check("stale run_id rejected", s["verdict"] == "FAIL"
          and any("stale run_id" in " ".join(r["reasons"]) for r in s["rejected"]))
    # 6. build mismatch rejected
    reps = _full_roles(rid, build)
    reps = [(p, dict(r, build="other-build")) if _slot_of(p) == "invitee" else (p, r)
            for p, r in reps]
    s = evaluate_merge(reps, rid, build)
    check("build mismatch rejected", s["verdict"] == "FAIL"
          and any("version mismatch" in " ".join(r["reasons"]) for r in s["rejected"]))
    # 7. report ok=false rejected
    reps = _full_roles(rid, build)
    reps = [(p, dict(r, ok=False)) if _slot_of(p) == "inviter" else (p, r)
            for p, r in reps]
    s = evaluate_merge(reps, rid, build)
    check("ok=false report rejected", s["verdict"] == "FAIL"
          and any("ok != true" in " ".join(r["reasons"]) for r in s["rejected"]))
    # 8. conflict across roles: inviter 15 PASS + invitee 15 FAIL -> FAIL
    reps = _full_roles(rid, build, override={("invitee", 15): "FAIL"})
    s = evaluate_merge(reps, rid, build)
    check("cross-role conflict fails", s["verdict"] == "FAIL"
          and s["items"][14]["verdict"] == "FAIL")
    # 9. legitimate repeats (several PASS on one item) are not conflicts
    reps = _full_roles(rid, build)
    new_reps = []
    for p, r in reps:
        if _slot_of(p) == "third":
            role, device, name, ref = _SLOT_FIXTURE["third"]
            r = _rep(role, rid, build,
                     [(int(f["item"]), f["verdict"]) for f in r["findings"]],
                     extra=[{"item": 19, "verdict": "PASS", "note": "repeat"}],
                     device=device, name=name, ref=ref)
        new_reps.append((p, r))
    s = evaluate_merge(new_reps, rid, build)
    check("legit repeats pass", s["verdict"] == "PASS" and s["counts"]["PASS"] == 19,
          str(s.get("problems")))
    # 10. a role's own required item missing (hidden in a report claiming ok)
    reps = _full_roles(rid, build)
    reps = [(p, dict(r, ok=True, findings=[f for f in r["findings"]
                                          if not (r["role"] == "inviter" and f["item"] == 7)]))
            if _slot_of(p) == "inviter" else (p, r) for p, r in reps]
    s = evaluate_merge(reps, rid, build)
    check("required item missing in role report rejected", s["verdict"] == "FAIL"
          and any(r["slot"] == "inviter" for r in s["rejected"]))
    # 11. unknown slot/role rejected
    reps = _full_roles(rid, build) + [("x/attempt/ghost/report.json",
                                        _rep("ghost", rid, build, [(1, "PASS")]))]
    s = evaluate_merge(reps, rid, build)
    check("unknown role rejected", s["verdict"] == "FAIL"
          and any(r["slot"] == "ghost" for r in s["rejected"]))
    # 12. no reports at all fails
    s = evaluate_merge([], rid, build)
    check("empty evidence fails", s["verdict"] == "FAIL" and s["counts"]["MISSING"] == 19)

    # --- 14 counterexamples from the independent review (M6-3A sectionA) --------
    def rejected(name, reps, want):
        out = evaluate_merge(reps, rid, build)
        blob = " ".join(" ".join(r["reasons"]) for r in out["rejected"]) + " " + \
            " ".join(out.get("problems", []))
        check("reject " + name, out["verdict"] == "FAIL" and want in blob, blob[:200])

    base = _full_roles(rid, build)
    for slot in SLOTS:  # 7: one report missing
        rejected("missing " + slot, [(p, r) for p, r in base if _slot_of(p) != slot],
                 "missing role reports: " + slot)
    rejected("extra copy", base + [base[0]], "duplicate role reports")
    reps = [(p, dict(r, display_name="Different")) if _slot_of(p) == "sam2" else (p, r)
            for p, r in base]
    rejected("sam2 display_name", reps, "same-name pair differs in display_name")
    reps = [(p, dict(r, char_ref="cr_changed")) if _slot_of(p) == "invitee-rejoin" else (p, r)
            for p, r in base]
    rejected("invitee-rejoin char_ref", reps, "rejoin mismatch")
    reps = [(p, dict(r, run_id="stale-run")) if _slot_of(p) == "inviter" else (p, r)
            for p, r in base]
    rejected("inviter stale run_id", reps, "stale run_id")
    reps = [(p, dict(r, build="bad-build")) if _slot_of(p) == "third" else (p, r)
            for p, r in base]
    rejected("third build", reps, "version mismatch")
    reps = [(p, dict(r, errors=["test"])) if _slot_of(p) == "inviter2" else (p, r)
            for p, r in base]
    rejected("inviter2 errors", reps, "report has errors")
    reps = []
    for p, r in base:
        if _slot_of(p) == "sam2":
            r = dict(r, device_id="d-sam1", char_ref="cr_sam1")  # copied sam1 identity
        reps.append((p, r))
    rejected("duplicate same-name player", reps, "duplicate identity")

    if fails:
        for f in fails:
            print("FAIL %s" % f)
        return 1
    print("SELFTEST PASS")
    return 0


def main(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("--self-test", action="store_true")
    ap.add_argument("--run-id", default="")
    ap.add_argument("--build", default="")
    ap.add_argument("--version", default="")
    ap.add_argument("--out", default="")
    ap.add_argument("dirs", nargs="*")
    args = ap.parse_args(argv)
    if args.self_test:
        return self_test()
    if not args.run_id or not args.dirs:
        ap.error("--run-id and at least one evidence dir are required")
    reports = collect_reports(args.dirs)
    summary = evaluate_merge(reports, args.run_id, args.build)
    summary["version"] = args.version
    if args.out:
        with open(args.out, "w", encoding="utf-8") as fh:
            json.dump(summary, fh, indent=2, ensure_ascii=False)
    print("verdict=%s counts=%s slots=%s rejected=%d problems=%s" % (
        summary["verdict"], summary["counts"], summary.get("slots"),
        len(summary["rejected"]), summary.get("problems")))
    for r in summary["rejected"]:
        print("REJECTED %s: %s" % (r["path"], "; ".join(r["reasons"])))
    for p in summary.get("problems", []):
        print("PROBLEM %s" % p)
    for it in summary["items"]:
        if it["verdict"] != "PASS":
            print("ITEM %d %s" % (it["id"], it["verdict"]))
    return 0 if summary["verdict"] == "PASS" else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
