#!/usr/bin/env python3
"""M7-02 §B live Nakama/PostgreSQL player persistence probe.

Drives the production RPCs over real HTTP against an isolated compose stack.
Phases:
  phase1  create accounts/characters, equip/unequip + combat snapshot, signed
          settle + level up, merchant buy/sell/buyback, signed consume, quests
          + signed progress events, daily reward, same-name/multi-character
          isolation, concurrent purchases, and an old-format save written
          directly to Nakama Storage. Writes sanitized expectations to --state.
  phase2  (after Nakama/PostgreSQL restart on the same volume) fresh login,
          re-read + compare every character, old save and quest state, verify
          idempotent duplicates are still duplicates and conflicts still fail,
          and buy back a pre-restart buyback entry.

No secrets or tokens are written to stdout or the state file.
"""
import argparse
import base64
import hashlib
import hmac
import json
import os
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request


def b64url(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()


def sign(key: bytes, text: str) -> str:
    return b64url(hmac.new(key, text.encode(), hashlib.sha256).digest())


def sign_settle(key, grant_id, char_id, user_id, xp, gold):
    return sign(key, f"{grant_id}|{char_id}|{user_id}|{xp}|{gold}")


def sign_consume(key, event_id, user_id, char_id, def_id, count):
    return sign(key, f"consume|{event_id}|{user_id}|{char_id}|{def_id}|{count}")


def sign_gameplay(key, event_id, ev_type, target, participants):
    parts = ",".join(f"{p['user_id']}:{p['character_id']}" for p in participants)
    return sign(key, f"evt|{event_id}|{ev_type}|{target}|{parts}")


def sign_snapshot(key, user_id, char_id, char_ref):
    return sign(key, f"snap|{user_id}|{char_id}|{char_ref}")


def jwt_uid(token: str) -> str:
    try:
        part = token.split(".")[1]
        part += "=" * (-len(part) % 4)
        return json.loads(base64.urlsafe_b64decode(part)).get("uid", "")
    except Exception:  # noqa: BLE001
        return ""


class RpcError(Exception):
    def __init__(self, code, message, status=0):
        super().__init__(f"rpc error code={code} status={status}: {message[:200]}")
        self.code = code
        self.status = status
        self.message = message


class Nakama:
    def __init__(self, base, server_key):
        self.base = base.rstrip("/")
        self.server_key = server_key

    def _post(self, path, body, token=None, basic=False, timeout=20):
        data = json.dumps(body).encode()
        headers = {"Content-Type": "application/json"}
        if basic:
            headers["Authorization"] = "Basic " + base64.b64encode((self.server_key + ":").encode()).decode()
        elif token:
            headers["Authorization"] = "Bearer " + token
        req = urllib.request.Request(self.base + path, data=data, headers=headers, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                return resp.status, resp.read().decode()
        except urllib.error.HTTPError as exc:
            return exc.code, exc.read().decode()

    def auth(self, device_id):
        status, raw = self._post("/v2/account/authenticate/device?create=true", {"id": device_id}, basic=True)
        if status != 200:
            raise RuntimeError(f"device auth status={status} body={raw[:200]}")
        out = json.loads(raw)
        token = out.get("token", "")
        uid = out.get("user_id") or jwt_uid(token)
        if not token or not uid:
            raise RuntimeError("device auth returned no token/user id")
        return token, uid

    def rpc(self, token, rpc_id, payload, timeout=20):
        inner = json.dumps(payload, separators=(",", ":"))
        status, raw = self._post("/v2/rpc/" + rpc_id, inner, token=token, timeout=timeout)
        if status != 200:
            code = 0
            msg = raw
            try:
                parsed = json.loads(raw)
                code = int(parsed.get("code") or 0)
                msg = str(parsed.get("message") or raw)
            except ValueError:
                pass
            if code == 0:
                raise RpcError(-1, f"http status {status}: {raw}", status)
            raise RpcError(code, msg, status)
        try:
            env = json.loads(raw)
        except ValueError as exc:
            raise RuntimeError(f"rpc {rpc_id}: invalid JSON envelope: {raw[:160]}") from exc
        inner_raw = env.get("payload") if isinstance(env, dict) else None
        if isinstance(inner_raw, str) and inner_raw:
            return json.loads(inner_raw)
        if isinstance(inner_raw, dict):
            return inner_raw
        if isinstance(env, dict):
            return env
        raise RuntimeError(f"rpc {rpc_id}: unexpected response {raw[:160]}")

    def storage_put(self, collection, key, value_str, user_id, permission_read=1, permission_write=0, version=""):
        body = {"objects": [{
            "collection": collection, "key": key, "value": value_str,
            "version": version, "permission_read": permission_read,
            "permission_write": permission_write, "user_id": user_id,
        }]}
        data = json.dumps(body).encode()
        headers = {
            "Content-Type": "application/json",
            "Authorization": "Basic " + base64.b64encode((self.server_key + ":").encode()).decode(),
        }
        last = (0, "")
        for method in ("PUT", "POST"):
            req = urllib.request.Request(self.base + "/v2/storage", data=data, headers=headers, method=method)
            try:
                with urllib.request.urlopen(req, timeout=20) as resp:
                    return resp.status, resp.read().decode()
            except urllib.error.HTTPError as exc:
                last = (exc.code, exc.read().decode())
                if exc.code not in (404, 405):
                    break
        return last


# --- assertion helpers -------------------------------------------------------

def check(cond, label, detail=""):
    if not cond:
        raise AssertionError(f"{label}: {detail}")
    print(f"OK   {label}{(' ' + detail) if detail else ''}")


def expect_code(fn, want, label):
    try:
        fn()
    except RpcError as exc:
        if exc.code != want:
            raise AssertionError(f"{label}: got code {exc.code}, want {want} ({exc.message})")
        print(f"OK   {label} (code={want})")
        return
    raise AssertionError(f"{label}: expected RPC code {want}, call succeeded")


def profile_brief(p):
    items = []
    counts = {}
    equipped = []
    for it in p.get("items") or []:
        counts[it["def_id"]] = counts.get(it["def_id"], 0) + int(it["count"])
        items.append({
            "uid": int(it["uid"]), "def_id": it["def_id"], "count": int(it["count"]),
            "container": int(it["container"]), "slot": int(it["slot"]), "bound": bool(it.get("bound")),
        })
        if int(it["container"]) == 1:
            equipped.append(it["def_id"])
    items.sort(key=lambda x: (x["uid"], x["def_id"], x["container"], x["slot"]))
    return {
        "character_id": p["character_id"], "name": p.get("name", ""), "realm": int(p.get("realm", 0)),
        "char_ref": p.get("char_ref", ""), "xp_total": int(p["xp_total"]), "gold": int(p["gold"]),
        "level": int(p["level"]), "bag_slots": int(p["bag_slots"]),
        "items": items, "counts": counts, "equipped": sorted(equipped),
    }


def quests_brief(q):
    active = []
    for a in q.get("active") or []:
        active.append({
            "quest_id": a["quest_id"], "complete": bool(a.get("complete")),
            "progress": a.get("progress") or {},
        })
    active.sort(key=lambda x: x["quest_id"])
    completed = sorted(x["quest_id"] for x in (q.get("completed") or []))
    return {"active": active, "completed": completed}


def get_profile(n, token, char_id, name="", realm=0):
    payload = {"character_id": char_id}
    if name:
        payload["character_name"] = name
    if realm:
        payload["realm"] = realm
    return n.rpc(token, "get_profile", payload)


def snapshot(n, token, key, actor):
    ref = actor["char_ref"]
    sig = sign_snapshot(key, actor["uid"], actor["char_id"], ref)
    return n.rpc(token, "zone_combat_snapshot", {
        "user_id": actor["uid"], "character_id": actor["char_id"],
        "char_ref": ref, "sig": sig,
    })


def do_settle(n, token, key, grant_id, actor, xp, gold, sig=None):
    if sig is None:
        sig = sign_settle(key, grant_id, actor["char_id"], actor["uid"], xp, gold)
    return n.rpc(token, "settle_combat", {
        "grant_id": grant_id, "character_id": actor["char_id"], "user_id": actor["uid"],
        "xp": xp, "gold": gold, "sig": sig,
    })


def do_consume(n, token, key, event_id, actor, def_id, count=1, sig=None):
    if sig is None:
        sig = sign_consume(key, event_id, actor["uid"], actor["char_id"], def_id, count)
    return n.rpc(token, "zone_consume_item", {
        "event_id": event_id, "user_id": actor["uid"], "character_id": actor["char_id"],
        "item_def_id": def_id, "count": count, "sig": sig,
    })


def do_event(n, token, key, event_id, ev_type, target, uid, char_id, sig=None):
    participants = [{"user_id": uid, "character_id": char_id}]
    if sig is None:
        sig = sign_gameplay(key, event_id, ev_type, target, participants)
    return n.rpc(token, "progress_event", {
        "event_id": event_id, "type": ev_type, "target": target,
        "participants": participants, "sig": sig,
    })


def uid_of(profile, def_id, container=None, bound=None):
    for it in profile.get("items") or []:
        if it["def_id"] != def_id:
            continue
        if container is not None and int(it["container"]) != container:
            continue
        if bound is not None and bool(it.get("bound")) != bound:
            continue
        return int(it["uid"])
    return 0


def item_details(profile, uid):
    for it in profile.get("items") or []:
        if int(it["uid"]) == uid:
            return it
    return None


def concurrent_buys(n, token, char_id, req_ids, merchant="vado_provisioner", def_id="potion_health"):
    results = [None] * len(req_ids)

    def worker(i, rid):
        for attempt in range(12):
            try:
                r = n.rpc(token, "merchant_buy", {
                    "character_id": char_id, "request_id": rid, "merchant_id": merchant,
                    "item_def_id": def_id, "count": 1,
                })
                results[i] = ("ok", r)
                return
            except RpcError as exc:
                if exc.code == 10 and attempt < 11:
                    time.sleep(0.02 * (attempt + 1))
                    continue
                results[i] = ("err", exc.code)
                return

    threads = [threading.Thread(target=worker, args=(i, rid)) for i, rid in enumerate(req_ids)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    return results


# --- phase 1 -----------------------------------------------------------------

def phase1(args):
    key = args.ticket_key.encode()
    n = Nakama(args.base, args.server_key)
    run = args.run_id

    tok1, uid1 = n.auth(f"m7-p1-{run}")
    tok2, uid2 = n.auth(f"m7-p2-{run}")
    check(uid1 and uid2 and uid1 != uid2, "accounts-created", f"p1={uid1[:8]}.. p2={uid2[:8]}..")

    actors = {
        "p1a": {"device": "p1", "uid": uid1, "char_id": f"a-{run}", "name": "Alex"},
        "p1b": {"device": "p1", "uid": uid1, "char_id": f"b-{run}", "name": "Alex"},
        "p2a": {"device": "p2", "uid": uid2, "char_id": f"a-{run}", "name": "Alex"},
        "p2c": {"device": "p2", "uid": uid2, "char_id": f"c-{run}", "name": "Alex"},
    }
    tokens = {"p1": tok1, "p2": tok2}

    # 1/2: create accounts/characters and read profiles
    for name, a in actors.items():
        p = get_profile(n, tokens[a["device"]], a["char_id"], a["name"], 1)
        brief = profile_brief(p)
        a["char_ref"] = brief["char_ref"]
        a["token"] = tokens[a["device"]]
        check(brief["level"] == 1 and brief["xp_total"] == 0 and brief["gold"] == 0,
              f"fresh-profile-{name}", f"level=1 xp=0 gold=0")
        check(brief["counts"] == {"rusty_sword": 1, "cloth_vest": 1, "cloth_helm": 1,
                                  "potion_health": 3, "potion_stamina": 2},
              f"starter-items-{name}", str(brief["counts"]))
        check(brief["char_ref"].startswith("cr_"), f"charref-minted-{name}", brief["char_ref"])
    refs = [a["char_ref"] for a in actors.values()]
    check(len(set(refs)) == 4, "charref-unique-four-actors", f"unique={len(set(refs))}")
    a = actors["p1a"]

    # identity conflicts / stolen user id
    expect_code(lambda: get_profile(n, tok1, a["char_id"], "Bob", 0), 9, "identity-name-conflict")
    expect_code(lambda: get_profile(n, tok1, a["char_id"], "", 2), 9, "identity-realm-conflict")
    expect_code(lambda: n.rpc(tok1, "get_profile", {"character_id": a["char_id"], "user_id": uid2}),
                7, "stolen-user-id-rejected")

    # 3/4/5: equip, unequip, authoritative combat snapshot
    p = get_profile(n, tok1, a["char_id"])
    sword_uid = uid_of(p, "rusty_sword", container=0)
    vest_uid = uid_of(p, "cloth_vest", container=0)
    helm_uid = uid_of(p, "cloth_helm", container=0)
    check(sword_uid and vest_uid and helm_uid, "bag-items-readable", f"uids={sword_uid}/{vest_uid}/{helm_uid}")
    for uid in (sword_uid, vest_uid, helm_uid):
        n.rpc(tok1, "equip_item", {"character_id": a["char_id"], "item_uid": uid})
    p = get_profile(n, tok1, a["char_id"])
    check(profile_brief(p)["equipped"] == ["cloth_helm", "cloth_vest", "rusty_sword"],
          "equipped-three-items", str(profile_brief(p)["equipped"]))
    snap1 = snapshot(n, tok1, key, a)
    check(int(snap1["primary_weapon"]) == 6 and int(snap1["alt_weapon"]) == 0
          and int(snap1["stats"]["physical_armor"]) == 484
          and int(snap1["stats"]["elemental_armor"]) == 493
          and [int(x) for x in snap1["consumables"]] == [3, 2]
          and int(snap1["level"]) == 1,
          "combat-snapshot-equipped", json.dumps({
              "weapon": snap1["primary_weapon"], "phys": snap1["stats"]["physical_armor"],
              "elem": snap1["stats"]["elemental_armor"], "cons": snap1["consumables"]}))
    n.rpc(tok1, "unequip_item", {"character_id": a["char_id"], "item_uid": helm_uid})
    snap_u = snapshot(n, tok1, key, a)
    check(int(snap_u["stats"]["physical_armor"]) == 457 and int(snap_u["stats"]["elemental_armor"]) == 449,
          "combat-snapshot-after-unequip", f"phys={snap_u['stats']['physical_armor']} elem={snap_u['stats']['elemental_armor']}")
    n.rpc(tok1, "equip_item", {"character_id": a["char_id"], "item_uid": helm_uid})
    snap_eq = snapshot(n, tok1, key, a)
    check(int(snap_eq["stats"]["physical_armor"]) == 484, "re-equipped-helm", "phys=484")

    # 13/14: signed XP/gold settle, duplicate, conflict, bad signature, level up
    grant_main = f"grant-main-{run}"
    r = do_settle(n, tok1, key, grant_main, a, 3000, 100)
    check(r.get("applied") is True and r.get("duplicate") is False
          and int(r["level"]) == 3 and int(r["xp_total"]) == 3000 and int(r["gold"]) == 100,
          "settle-level-up", f"level={r['level']} xp={r['xp_total']} gold={r['gold']}")
    rev_before = int(snapshot(n, tok1, key, a)["revision"])
    r = do_settle(n, tok1, key, grant_main, a, 3000, 100)
    rev_after = int(snapshot(n, tok1, key, a)["revision"])
    check(r.get("applied") is False and r.get("duplicate") is True
          and int(r["xp_total"]) == 3000 and int(r["gold"]) == 100 and rev_after == rev_before,
          "settle-duplicate-no-revision", f"revision={rev_before}->{rev_after}")
    expect_code(lambda: do_settle(n, tok1, key, grant_main, a, 3001, 100), 9, "settle-reused-id-different-params")
    expect_code(lambda: do_settle(n, tok1, key, f"grant-bad-{run}", a, 1, 1, sig="AAAA"), 16,
                "settle-bad-signature")

    # 6/7/10: merchant buy / sell / buyback / idempotency / conflicts / no client price
    buy1 = f"buy1-{run}"
    r = n.rpc(tok1, "merchant_buy", {
        "character_id": a["char_id"], "request_id": buy1, "merchant_id": "vado_provisioner",
        "item_def_id": "potion_health", "count": 1, "price": 1, "buy_price": 1,
    })
    check(r.get("duplicate") is False and int(r["gold"]) == 94 and int(r["total"]) == 6,
          "merchant-buy-server-price", f"gold=94 total=6 (client price ignored)")
    r_dup = n.rpc(tok1, "merchant_buy", {
        "character_id": a["char_id"], "request_id": buy1, "merchant_id": "vado_provisioner",
        "item_def_id": "potion_health", "count": 1,
    })
    check(r_dup.get("duplicate") is True and int(r_dup["gold"]) == 94, "merchant-buy-duplicate")
    expect_code(lambda: n.rpc(tok1, "merchant_buy", {
        "character_id": a["char_id"], "request_id": buy1, "merchant_id": "vado_provisioner",
        "item_def_id": "potion_health", "count": 2,
    }), 9, "merchant-buy-reused-id-conflict")
    p = get_profile(n, tok1, a["char_id"])
    check(profile_brief(p)["counts"]["potion_health"] == 4, "merchant-buy-inventory-increase", "potion_health=4")
    unbound_uid = uid_of(p, "potion_health", container=0, bound=False)
    check(unbound_uid > 0, "bought-stack-unbound", f"uid={unbound_uid}")

    sell1 = f"sell1-{run}"
    r = n.rpc(tok1, "merchant_sell", {
        "character_id": a["char_id"], "request_id": sell1, "merchant_id": "vado_provisioner",
        "item_uid": unbound_uid, "count": 1, "price": 999,
    })
    check(r.get("duplicate") is False and int(r["gold"]) == 95 and int(r["total"]) == 1
          and int(r["buyback_id"]) == 1,
          "merchant-sell-server-price", f"gold=95 total=1 buyback_id=1")
    r_dup = n.rpc(tok1, "merchant_sell", {
        "character_id": a["char_id"], "request_id": sell1, "merchant_id": "vado_provisioner",
        "item_uid": unbound_uid, "count": 1,
    })
    check(r_dup.get("duplicate") is True and int(r_dup["gold"]) == 95, "merchant-sell-duplicate")
    expect_code(lambda: n.rpc(tok1, "merchant_sell", {
        "character_id": a["char_id"], "request_id": sell1, "merchant_id": "vado_provisioner",
        "item_uid": unbound_uid, "count": 2,
    }), 9, "merchant-sell-reused-id-conflict")

    buyback1 = f"buyback1-{run}"
    r = n.rpc(tok1, "merchant_buyback", {
        "character_id": a["char_id"], "request_id": buyback1, "merchant_id": "vado_provisioner",
        "buyback_id": 1, "count": 1,
    })
    check(r.get("duplicate") is False and int(r["gold"]) == 94, "merchant-buyback", "gold=94")
    r_dup = n.rpc(tok1, "merchant_buyback", {
        "character_id": a["char_id"], "request_id": buyback1, "merchant_id": "vado_provisioner",
        "buyback_id": 1, "count": 1,
    })
    check(r_dup.get("duplicate") is True and int(r_dup["gold"]) == 94, "merchant-buyback-duplicate")
    expect_code(lambda: n.rpc(tok1, "merchant_buyback", {
        "character_id": a["char_id"], "request_id": buyback1, "merchant_id": "vado_provisioner",
        "buyback_id": 1, "count": 2,
    }), 9, "merchant-buyback-reused-id-conflict")

    buy2, sell2 = f"buy2-{run}", f"sell2-{run}"
    n.rpc(tok1, "merchant_buy", {
        "character_id": a["char_id"], "request_id": buy2, "merchant_id": "vado_provisioner",
        "item_def_id": "potion_health", "count": 1,
    })
    p = get_profile(n, tok1, a["char_id"])
    unbound_uid = uid_of(p, "potion_health", container=0, bound=False)
    r = n.rpc(tok1, "merchant_sell", {
        "character_id": a["char_id"], "request_id": sell2, "merchant_id": "vado_provisioner",
        "item_uid": unbound_uid, "count": 1,
    })
    check(int(r["gold"]) == 89 and int(r["buyback_id"]) == 2 and r.get("duplicate") is False,
          "merchant-second-sell-buyback-left", f"gold=89 buyback_id=2")
    p = get_profile(n, tok1, a["char_id"])
    check(profile_brief(p)["counts"]["potion_health"] == 4, "merchant-after-buyback-count", "potion_health=4")

    # 9: signed consumable decrement, duplicates, conflicts, bad signature
    consume1 = f"consume1-{run}"
    r = do_consume(n, tok1, key, consume1, a, "potion_health", 1)
    check(r.get("applied") is True and r.get("duplicate") is False and int(r["remaining"]) == 3
          and int(r.get("revision", 0)) > 0,
          "consume-applied", f"remaining=3 revision={r.get('revision')}")
    r = do_consume(n, tok1, key, consume1, a, "potion_health", 1)
    check(r.get("applied") is False and r.get("duplicate") is True and int(r["remaining"]) == 3,
          "consume-duplicate")
    expect_code(lambda: do_consume(n, tok1, key, consume1, a, "potion_stamina", 1), 9,
                "consume-reused-id-conflict")
    expect_code(lambda: do_consume(n, tok1, key, f"consume-bad-{run}", a, "potion_health", 1, sig="AAAA"), 16,
                "consume-bad-signature")
    p = get_profile(n, tok1, a["char_id"])
    check(profile_brief(p)["counts"]["potion_health"] == 3, "consume-inventory-decrement", "potion_health=3")

    # 11/12: quests accept/prereq/progress/claim/duplicate
    n.rpc(tok1, "accept_quest", {"character_id": a["char_id"], "quest_id": "ford_captain_felled"})
    expect_code(lambda: n.rpc(tok1, "accept_quest", {"character_id": a["char_id"], "quest_id": "fort_conquer"}),
                9, "quest-prereq-enforced")
    n.rpc(tok1, "accept_quest", {"character_id": a["char_id"], "quest_id": "daily_patrol"})
    ev1 = f"evt-kill1-{run}"
    r = do_event(n, tok1, key, ev1, "kill_npc", "Bandit Swordsman", uid1, a["char_id"])
    check(int(r.get("applied", 0)) == 1 and int(r.get("duplicates", 0)) == 0, "quest-event-advance")
    r = do_event(n, tok1, key, ev1, "kill_npc", "Bandit Swordsman", uid1, a["char_id"])
    check(int(r.get("applied", 0)) == 0 and int(r.get("duplicates", 0)) == 1, "quest-event-duplicate")
    do_event(n, tok1, key, f"evt-kill2-{run}", "kill_npc", "Bandit Swordsman", uid1, a["char_id"])
    do_event(n, tok1, key, f"evt-captain-{run}", "kill_npc", "Ford Captain", uid1, a["char_id"])
    qs = quests_brief(n.rpc(tok1, "get_quests", {"character_id": a["char_id"]}))
    active_map = {x["quest_id"]: x for x in qs["active"]}
    check(active_map.get("daily_patrol", {}).get("complete") is True
          and active_map.get("ford_captain_felled", {}).get("complete") is True,
          "quest-objectives-complete-from-signed-events", str(sorted(active_map)))
    r = n.rpc(tok1, "claim_quest", {"character_id": a["char_id"], "quest_id": "daily_patrol"})
    check(int(r["xp_gained"]) == 60 and int(r["gold_gained"]) == 10 and int(r["xp_total"]) == 3060
          and int(r["gold"]) == 99, "claim-daily-patrol", f"xp=3060 gold=99 level={r['level']}")
    r = n.rpc(tok1, "claim_quest", {"character_id": a["char_id"], "quest_id": "ford_captain_felled"})
    check(int(r["xp_gained"]) == 100 and int(r["gold_gained"]) == 20 and int(r["xp_total"]) == 3160
          and int(r["gold"]) == 119, "claim-ford-captain", f"xp=3160 gold=119 level={r['level']}")
    expect_code(lambda: n.rpc(tok1, "claim_quest", {"character_id": a["char_id"], "quest_id": "ford_captain_felled"}),
                6, "quest-claim-duplicate")
    n.rpc(tok1, "accept_quest", {"character_id": a["char_id"], "quest_id": "fort_conquer"})
    qs = quests_brief(n.rpc(tok1, "get_quests", {"character_id": a["char_id"]}))
    check("ford_captain_felled" in qs["completed"] and "daily_patrol" in qs["completed"]
          and any(x["quest_id"] == "fort_conquer" for x in qs["active"]),
          "quest-chain-completed-and-next-active", str(qs["completed"]))

    # 11: daily claim reward + duplicate
    r = n.rpc(tok1, "claim_reward", {"character_id": a["char_id"], "kind": "daily"})
    check(int(r["xp_gained"]) == 432 and int(r["xp_total"]) == 3592 and int(r["level"]) == 3
          and int(r["gold"]) == 119, "daily-reward-claim", f"xp=3592 level=3")
    expect_code(lambda: n.rpc(tok1, "claim_reward", {"character_id": a["char_id"], "kind": "daily"}),
                6, "daily-reward-duplicate")

    snap2 = snapshot(n, tok1, key, a)
    check(int(snap2["level"]) == 3 and int(snap2["stats"]["physical_armor"]) == 484
          and [int(x) for x in snap2["consumables"]] == [3, 2]
          and int(snap2["revision"]) > rev_after,
          "combat-snapshot-final", f"level=3 armor=484 consumables=[3,2] rev={snap2['revision']}")

    # 16/17: same-name different character / same account multi-character isolation
    b, p2a, p2c = actors["p1b"], actors["p2a"], actors["p2c"]
    do_settle(n, tok1, key, f"grant-b-{run}", b, 50, 7)
    do_settle(n, tok2, key, f"grant-p2a-{run}", p2a, 9, 80)
    do_settle(n, tok2, key, f"grant-p2c-{run}", p2c, 11, 15)
    pa = profile_brief(get_profile(n, tok1, a["char_id"]))
    pb = profile_brief(get_profile(n, tok1, b["char_id"]))
    p2ab = profile_brief(get_profile(n, tok2, p2a["char_id"]))
    p2cb = profile_brief(get_profile(n, tok2, p2c["char_id"]))
    check(pa["xp_total"] == 3592 and pa["gold"] == 119, "multi-char-main-unchanged", "xp=3592 gold=119")
    check(pb["xp_total"] == 50 and pb["gold"] == 7 and pb["counts"]["potion_health"] == 3
          and pb["char_ref"] != pa["char_ref"], "same-account-second-character-isolated",
          f"xp={pb['xp_total']} gold={pb['gold']} ref={pb['char_ref']}")
    check(p2ab["xp_total"] == 9 and p2ab["gold"] == 80 and p2ab["char_ref"] != pa["char_ref"]
          and p2ab["items"] != pa["items"], "same-char-id-other-account-isolated",
          f"xp={p2ab['xp_total']} gold={p2ab['gold']}")
    check(p2cb["xp_total"] == 11 and p2cb["gold"] == 15 and p2cb["char_ref"] not in
          {pa["char_ref"], pb["char_ref"], p2ab["char_ref"]}, "same-name-other-account-isolated")
    check(profile_brief(get_profile(n, tok2, p2a["char_id"]))["gold"] == 80,
          "other-account-reads-own-same-key-character")

    # 18: old save compatibility via a legacy record written directly to Storage
    old_char = f"old-{run}"
    old_name = "OldHero"
    old_record = {
        "format": 1, "user_id": uid1, "character_id": old_char, "name": old_name, "realm": 1,
        "xp_total": 1234, "level": 1, "gold": 77, "bag_slots": 20, "updated_at": 1700000000,
        "items": [
            {"uid": 1, "def_id": "rusty_sword", "count": 1, "container": 0, "slot": 0, "bound": True},
            {"uid": 2, "def_id": "potion_health", "count": 2, "container": 0, "slot": -1, "bound": True},
            {"uid": 3, "def_id": "cloth_helm", "count": 1, "container": 0, "slot": 2, "bound": True},
        ],
    }
    old_value = json.dumps(old_record, separators=(",", ":"))
    psql_wrapper = os.environ.get("M7_OLD_SAVE_PSQL", "")
    if psql_wrapper:
        # The Nakama server HTTP API cannot set an object owner (its
        # WriteStorageObject has no user_id), so the isolated acceptance run
        # seeds this legacy fixture directly into its throwaway PostgreSQL
        # storage table; every read and mutation below still goes through the
        # real Nakama runtime RPCs.
        def sql_lit(text: str) -> str:
            return "'" + text.replace("'", "''") + "'"
        version = hashlib.md5(old_value.encode()).hexdigest()
        sql = (
            "INSERT INTO storage (collection, key, user_id, value, version, read, write, create_time, update_time) VALUES ("
            + sql_lit("eldmark") + ", " + sql_lit("progress:" + old_char) + ", " + sql_lit(uid1) + ", "
            + sql_lit(old_value) + ", " + sql_lit(version) + ", 1, 0, now(), now()) "
            "ON CONFLICT (collection, key, user_id) DO UPDATE SET value = EXCLUDED.value, "
            "version = EXCLUDED.version, update_time = now();"
        )
        proc = subprocess.run(["bash", psql_wrapper], input=sql, text=True, capture_output=True, timeout=30)
        status = 200 if proc.returncode == 0 else 400
        raw = (proc.stdout + proc.stderr)[:160]
        mode = "isolated-pg-sql"
    else:
        status, raw = n.storage_put("eldmark", "progress:" + old_char, old_value, uid1)
        mode = "http"
    check(status == 200, "old-save-storage-write", f"mode={mode} status={status} body={raw[:160]}")
    oldp = get_profile(n, tok1, old_char)
    oldb = profile_brief(oldp)
    check(oldb["xp_total"] == 1234 and oldb["level"] == 2 and oldb["gold"] == 77
          and oldb["bag_slots"] == 20 and oldb["counts"] == {"rusty_sword": 1, "potion_health": 2, "cloth_helm": 1}
          and oldb["char_ref"].startswith("cr_"),
          "old-save-loaded-derived-level-and-normalized",
          f"level={oldb['level']} xp={oldb['xp_total']} gold={oldb['gold']} potions={oldb['counts'].get('potion_health')}")
    old_actor = {"uid": uid1, "char_id": old_char, "char_ref": oldb["char_ref"]}
    consume_old = f"consume-old-{run}"
    r = do_consume(n, tok1, key, consume_old, old_actor, "potion_health", 1)
    check(r.get("applied") is True and int(r["remaining"]) == 1, "old-save-new-consume-works", "remaining=1")
    oldb = profile_brief(get_profile(n, tok1, old_char))
    check(oldb["counts"]["potion_health"] == 1, "old-save-after-consume", "potion_health=1")

    # 8: concurrent purchases on real PostgreSQL (OCC + client retry on code 10)
    race = {"uid": uid1, "char_id": f"race-{run}", "name": "Alex"}
    rp = get_profile(n, tok1, race["char_id"], race["name"], 1)
    race["char_ref"] = profile_brief(rp)["char_ref"]
    do_settle(n, tok1, key, f"grant-race-{run}", race, 0, 30)
    race_results = concurrent_buys(n, tok1, race["char_id"], [f"race-{run}-{i}" for i in range(8)])
    applied = sum(1 for kind, body in race_results if kind == "ok" and body.get("duplicate") is False)
    insufficient = sum(1 for kind, body in race_results if kind == "err" and body == 9)
    other = len(race_results) - applied - insufficient
    racep = profile_brief(get_profile(n, tok1, race["char_id"]))
    check(applied == 5 and insufficient == 3 and other == 0
          and racep["gold"] == 0 and racep["counts"].get("potion_health") == 8,
          "concurrent-buys-exact-budget", f"applied={applied} insufficient={insufficient} other={other} gold={racep['gold']} potions={racep['counts'].get('potion_health')}")

    dupe = {"uid": uid1, "char_id": f"dupe-{run}", "name": "Alex"}
    up = get_profile(n, tok1, dupe["char_id"], dupe["name"], 1)
    dupe["char_ref"] = profile_brief(up)["char_ref"]
    do_settle(n, tok1, key, f"grant-dupe-{run}", dupe, 0, 100)
    dupe_results = concurrent_buys(n, tok1, dupe["char_id"], [f"samebuy-{run}"] * 8)
    applied = sum(1 for kind, body in dupe_results if kind == "ok" and body.get("duplicate") is False)
    dup = sum(1 for kind, body in dupe_results if kind == "ok" and body.get("duplicate") is True)
    errors = sum(1 for kind, _ in dupe_results if kind == "err")
    dupep = profile_brief(get_profile(n, tok1, dupe["char_id"]))
    check(applied == 1 and dup == 7 and errors == 0 and dupep["gold"] == 94
          and dupep["counts"].get("potion_health") == 4 and dupep["counts"].get("potion_stamina") == 2,
          "concurrent-same-request-id-once", f"applied={applied} duplicate={dup} errors={errors} gold={dupep['gold']}")

    # save sanitized expectations for phase 2
    actors_state = {}
    for name, act in actors.items():
        p = profile_brief(get_profile(n, tokens[act["device"]], act["char_id"]))
        actors_state[name] = {
            "device": act["device"], "uid": act["uid"], "char_id": act["char_id"],
            "name": act["name"], "char_ref": act["char_ref"], "profile": p,
        }
    for name, act in (("race", race), ("dupe", dupe)):
        p = profile_brief(get_profile(n, tok1, act["char_id"]))
        actors_state[name] = {
            "device": "p1", "uid": uid1, "char_id": act["char_id"],
            "name": act["name"], "char_ref": act["char_ref"], "profile": p,
        }
    quests_main = quests_brief(n.rpc(tok1, "get_quests", {"character_id": a["char_id"]}))
    state = {
        "run_id": run, "utc_date": time.strftime("%Y-%m-%d", time.gmtime()),
        "users": {"p1": uid1, "p2": uid2},
        "actors": actors_state,
        "old": {"char_id": old_char, "name": old_name, "uid": uid1,
                "profile": profile_brief(get_profile(n, tok1, old_char))},
        "quests_main": quests_main,
        "ids": {
            "grant_main": grant_main, "buy1": buy1, "sell1": sell1, "buyback1": buyback1,
            "buy2": buy2, "sell2": sell2, "consume1": consume1, "consume_old": consume_old,
            "buyback_after_restart": f"buyback2-{run}", "buyback_after_restart_id": 2,
        },
        "expected": {
            "gold": 119, "xp": 3592, "level": 3, "potion_health": 3,
        },
    }
    with open(args.state, "w", encoding="utf-8") as fh:
        json.dump(state, fh, indent=2, sort_keys=True)
    print(f"PLAYER_PHASE1_OK actors={len(actors_state)} old_save=compat concurrent=5/3+1/7 state={args.state}")


# --- phase 2 -----------------------------------------------------------------

def phase2(args):
    key = args.ticket_key.encode()
    n = Nakama(args.base, args.server_key)
    with open(args.state, "r", encoding="utf-8") as fh:
        state = json.load(fh)
    run = state["run_id"]

    tokens = {}
    for dev in ("p1", "p2"):
        token, uid = n.auth(f"m7-{dev}-{run}")
        check(uid == state["users"][dev], f"relogin-same-account-{dev}", uid[:8] + "..")
        tokens[dev] = token

    # 15/17/19: fresh login read-back of every character after DB/Nakama restart
    for name, act in state["actors"].items():
        p = profile_brief(get_profile(n, tokens[act["device"]], act["char_id"]))
        check(p == act["profile"], f"restart-profile-{name}",
              f"xp={p['xp_total']} gold={p['gold']} level={p['level']} potions={p['counts'].get('potion_health', 0)}")
        check(p["char_ref"] == act["char_ref"], f"restart-charref-{name}", act["char_ref"])

    q = quests_brief(n.rpc(tokens["p1"], "get_quests", {"character_id": state["actors"]["p1a"]["char_id"]}))
    check(q == state["quests_main"], "restart-quests-persisted",
          f"completed={q['completed']} active={[x['quest_id'] for x in q['active']]}")

    old = state["old"]
    oldp = profile_brief(get_profile(n, tokens["p1"], old["char_id"]))
    check(oldp == old["profile"], "restart-old-save-persisted",
          f"xp={oldp['xp_total']} level={oldp['level']} gold={oldp['gold']}")
    old_actor = {"uid": old["uid"], "char_id": old["char_id"], "char_ref": oldp["char_ref"]}
    ids = state["ids"]
    r = do_consume(n, tokens["p1"], key, ids["consume_old"], old_actor, "potion_health", 1)
    check(r.get("duplicate") is True and r.get("applied") is False and int(r["remaining"]) == 1,
          "restart-old-save-duplicate-consume")
    expect_code(lambda: do_consume(n, tokens["p1"], key, ids["consume_old"], old_actor, "potion_stamina", 1),
                9, "restart-old-save-consume-conflict")

    a = state["actors"]["p1a"]
    a_actor = {"uid": a["uid"], "char_id": a["char_id"], "char_ref": a["char_ref"]}
    # idempotency survives restart (fingerprints are persisted)
    r = do_settle(n, tokens["p1"], key, ids["grant_main"], a_actor, 3000, 100)
    check(r.get("duplicate") is True and r.get("applied") is False, "restart-settle-duplicate")
    expect_code(lambda: do_settle(n, tokens["p1"], key, ids["grant_main"], a_actor, 2999, 100),
                9, "restart-settle-conflict")
    r = n.rpc(tokens["p1"], "merchant_buy", {
        "character_id": a["char_id"], "request_id": ids["buy1"], "merchant_id": "vado_provisioner",
        "item_def_id": "potion_health", "count": 1,
    })
    check(r.get("duplicate") is True and int(r["gold"]) == 119, "restart-buy-duplicate")
    expect_code(lambda: n.rpc(tokens["p1"], "merchant_buy", {
        "character_id": a["char_id"], "request_id": ids["buy1"], "merchant_id": "vado_provisioner",
        "item_def_id": "potion_health", "count": 2,
    }), 9, "restart-buy-conflict")
    r = do_consume(n, tokens["p1"], key, ids["consume1"], a_actor, "potion_health", 1)
    check(r.get("duplicate") is True and r.get("applied") is False and int(r["remaining"]) == 3,
          "restart-consume-duplicate")
    expect_code(lambda: do_consume(n, tokens["p1"], key, ids["consume1"], a_actor, "potion_stamina", 1),
                9, "restart-consume-conflict")
    expect_code(lambda: n.rpc(tokens["p1"], "claim_quest", {
        "character_id": a["char_id"], "quest_id": "ford_captain_felled"}), 6, "restart-quest-claim-duplicate")
    if state.get("utc_date") == time.strftime("%Y-%m-%d", time.gmtime()):
        expect_code(lambda: n.rpc(tokens["p1"], "claim_reward", {
            "character_id": a["char_id"], "kind": "daily"}), 6, "restart-daily-reward-duplicate")
    else:
        print("SKIP restart-daily-reward-duplicate (UTC date rolled over since phase 1)")

    # buyback entry recorded before the restart is still available afterwards
    r = n.rpc(tokens["p1"], "merchant_buyback", {
        "character_id": a["char_id"], "request_id": ids["buyback_after_restart"],
        "merchant_id": "vado_provisioner", "buyback_id": ids["buyback_after_restart_id"], "count": 1,
    })
    check(r.get("duplicate") is False and int(r["gold"]) == 118, "restart-buyback-entry-persisted", "gold=118")
    r = n.rpc(tokens["p1"], "merchant_buyback", {
        "character_id": a["char_id"], "request_id": ids["buyback_after_restart"],
        "merchant_id": "vado_provisioner", "buyback_id": ids["buyback_after_restart_id"], "count": 1,
    })
    check(r.get("duplicate") is True and int(r["gold"]) == 118, "restart-buyback-duplicate")
    p = profile_brief(get_profile(n, tokens["p1"], a["char_id"]))
    check(p["gold"] == 118 and p["counts"]["potion_health"] == 4 and p["xp_total"] == 3592,
          "restart-final-profile", f"gold={p['gold']} potions={p['counts']['potion_health']} xp={p['xp_total']}")
    print("PLAYER_PHASE2_OK restart_persistence=all idempotency=persisted buyback=survived")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("mode", choices=["phase1", "phase2"])
    ap.add_argument("--base", required=True)
    ap.add_argument("--server-key", default="defaultkey")
    ap.add_argument("--ticket-key", required=True)
    ap.add_argument("--state", required=True)
    ap.add_argument("--run-id", default=f"{int(time.time())}-{os.getpid()}")
    args = ap.parse_args()
    if args.mode == "phase1":
        phase1(args)
    else:
        phase2(args)


if __name__ == "__main__":
    try:
        main()
    except AssertionError as exc:
        print(f"PLAYER_PROBE_FAIL: {exc}", file=sys.stderr)
        sys.exit(1)
    except Exception as exc:  # noqa: BLE001
        print(f"PLAYER_PROBE_ERROR: {type(exc).__name__}: {exc}", file=sys.stderr)
        sys.exit(2)
