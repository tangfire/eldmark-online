#!/usr/bin/env python3
"""M7-01 §E live Nakama fortress Storage probe (server-to-server contract).

Used by scripts/m7_real_nakama_e2e.sh against an ISOLATED compose project. It uses the
shared zone service device identity ("zone-fortress"), the same Nakama user the Go Zone
NakamaStore uses, because Nakama runtime Storage ownership defaults to the RPC caller.
Speaks the production RPCs fortress_state_load/get/put with the same HMAC
canonical strings as go-zone-server/internal/fortressstore and
nakama-server/fortress_state.go.

Usage:
  m7_real_nakama_probe.py seed   --base=http://127.0.0.1:18450 --server-key=defaultkey --ticket-key=KEY
  m7_real_nakama_probe.py verify --base=... --server-key=... --ticket-key=... --version=N --owner=2 --gate=2600
"""
import argparse
import base64
import hashlib
import hmac
import json
import sys
import time
import urllib.error
import urllib.request


def sign(inp: str, key: bytes) -> str:
    mac = hmac.new(key, inp.encode(), hashlib.sha256).digest()
    return base64.urlsafe_b64encode(mac).rstrip(b"=").decode()


def load_sig(zone: str, ts: int, key: bytes) -> str:
    return sign(f"fortress_load|{zone}|{ts}", key)


def get_sig(fid: str, ts: int, key: bytes) -> str:
    return sign(f"fortress_get|{fid}|{ts}", key)


def put_sig(fid: str, expected: int, ts: int, raw: bytes, key: bytes) -> str:
    digest = hashlib.sha256(raw).hexdigest()
    return sign(f"fortress_put|{fid}|{expected}|{ts}|{digest}", key)


class Nakama:
    def __init__(self, base: str, server_key: str):
        self.base = base.rstrip("/")
        self.server_key = server_key
        self.token = ""
        self.auth()

    def auth(self):
        req = urllib.request.Request(
            self.base + "/v2/account/authenticate/device?create=true",
            data=json.dumps({"id": "zone-fortress"}).encode(),
            headers={"Content-Type": "application/json",
                     "Authorization": "Basic " + base64.b64encode((self.server_key + ":").encode()).decode()},
            method="POST")
        with urllib.request.urlopen(req, timeout=10) as resp:
            body = json.loads(resp.read().decode())
        self.token = body["token"]

    def rpc(self, rpc_id: str, payload: dict):
        return self.rpc_raw(rpc_id, json.dumps(payload))

    def rpc_raw(self, rpc_id: str, inner_text: str):
        """Send an exact inner JSON payload string (needed for signed RawMessage bytes)."""
        body = json.dumps(inner_text).encode()
        req = urllib.request.Request(
            self.base + "/v2/rpc/" + rpc_id, data=body,
            headers={"Content-Type": "application/json",
                     "Authorization": "Bearer " + self.token},
            method="POST")
        try:
            with urllib.request.urlopen(req, timeout=10) as resp:
                raw = resp.read().decode()
                status = resp.status
        except urllib.error.HTTPError as exc:
            return exc.code, exc.read().decode()
        try:
            env = json.loads(raw)
            inner = env.get("payload") if isinstance(env, dict) else None
            if isinstance(inner, str) and inner:
                return status, json.loads(inner)
        except ValueError:
            pass
        return status, json.loads(raw)


def load_entries(n: Nakama, key: bytes, zone: str):
    ts = int(time.time())
    status, body = n.rpc("fortress_state_load",
                         {"zone_id": zone, "ts": ts, "sig": load_sig(zone, ts, key)})
    if status != 200:
        raise AssertionError(f"load status={status} body={body}")
    return body.get("entries", [])


def find_entry(entries, fid: str):
    for e in entries:
        if e.get("fortress_id") == fid:
            return e
    return None


def put(n: Nakama, key: bytes, fid: str, record: dict, expected: int, tamper_sig: bool = False):
    ts = int(time.time())
    raw = json.dumps(record, separators=(",", ":")).encode()
    sig = put_sig(fid, expected, ts, raw, key)
    if tamper_sig:
        sig = "tampered"
    # Embed the exact signed record bytes: the production handler unmarshals
    # record into json.RawMessage and verifies sha256 over those bytes. A
    # default json.dumps(payload) would add spaces and break the signature.
    payload_text = (
        '{"fortress_id":' + json.dumps(fid) +
        ',"record":' + raw.decode() +
        ',"expected_version":' + str(expected) +
        ',"ts":' + str(ts) +
        ',"sig":' + json.dumps(sig) + '}'
    )
    status, body = n.rpc_raw("fortress_state_put", payload_text)
    return status, body


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("mode", choices=["seed", "verify", "inspect"])
    ap.add_argument("--base", required=True)
    ap.add_argument("--server-key", default="defaultkey")
    ap.add_argument("--ticket-key", required=True)
    ap.add_argument("--zone", default="vado_gris")
    ap.add_argument("--fortress", default="vado_gris_fort")
    ap.add_argument("--version", type=int, default=0)
    ap.add_argument("--owner", type=int, default=0)
    ap.add_argument("--gate", type=int, default=0)
    args = ap.parse_args()
    key = args.ticket_key.encode()
    n = Nakama(args.base, args.server_key)
    entries = load_entries(n, key, args.zone)
    entry = find_entry(entries, args.fortress)

    if args.mode == "inspect":
        if entry is None:
            raise AssertionError("fortress entry missing after initial zone write")
        rec = entry["record"]
        for key in ("schema", "owner", "phase", "gate_health", "captain_alive", "last_reset_at_unix"):
            if key not in rec:
                raise AssertionError(f"fortress record missing field {key}: {rec}")
        if int(rec["schema"]) != 1 or int(rec["gate_health"]) <= 0 or not str(rec.get("phase", "")):
            raise AssertionError(f"fortress initial record invalid: {rec}")
        print(f"PROBE_INSPECT_OK version={entry['version']} phase={rec['phase']} "
              f"owner={rec['owner']} gate={rec['gate_health']} captain_alive={rec['captain_alive']} "
              f"phase_ends_at={rec.get('phase_ends_at_unix')}")
        return

    if args.mode == "verify":
        if entry is None:
            raise AssertionError("fortress entry missing after restart")
        rec = entry["record"]
        if int(entry["version"]) != args.version or int(rec.get("owner", -1)) != args.owner \
                or int(rec.get("gate_health", -1)) != args.gate:
            raise AssertionError(
                f"entry mismatch: version={entry['version']} owner={rec.get('owner')} gate={rec.get('gate_health')}")
        print(f"PROBE_VERIFY_OK version={entry['version']} owner={rec.get('owner')} gate={rec.get('gate_health')}")
        return

    current = int(entry["version"]) if entry else 0
    now = int(time.time())
    record = {
        "schema": 1, "owner": 2, "phase": "consolidating",
        "phase_ends_at_unix": now + 3600, "captain_alive": False,
        "captain_respawn_at_unix": None, "gate_health": 2600,
        "capture_realm": 0, "capture_progress": 0, "last_reset_at_unix": now,
    }
    status, body = put(n, key, args.fortress, record, current)
    if status != 200 or body.get("ok") is not True or body.get("conflict") is not False:
        raise AssertionError(f"update put failed status={status} body={body}")
    new_version = int(body["entry"]["version"])
    if new_version != current + 1:
        raise AssertionError(f"expected version {current + 1}, got {new_version}")

    # A stale zone instance (same old expected_version) must conflict and
    # never overwrite the newer record.
    stale = dict(record)
    stale["owner"] = 3
    stale["gate_health"] = 100
    status, body = put(n, key, args.fortress, stale, current)
    if status != 200 or body.get("ok") is not False or body.get("conflict") is not True:
        raise AssertionError(f"stale put not rejected as conflict: status={status} body={body}")
    if int(body.get("entry", {}).get("version", -1)) != new_version:
        raise AssertionError(f"conflict did not return current version {new_version}: {body}")

    # Bad signature is rejected by the production handler.
    status, _ = put(n, key, args.fortress, stale, new_version, tamper_sig=True)
    if status == 200:
        raise AssertionError("tampered fortress put accepted")

    entries = load_entries(n, key, args.zone)
    entry = find_entry(entries, args.fortress)
    if entry is None or int(entry["version"]) != new_version \
            or int(entry["record"].get("owner", -1)) != 2 \
            or int(entry["record"].get("gate_health", -1)) != 2600:
        raise AssertionError(f"stored record mismatch after conflict: {entry}")
    print(f"PROBE_SEED_OK version={new_version} owner=2 gate=2600 bad_sig_status={status}")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:  # noqa: BLE001 - script reports and exits non-zero
        print(f"PROBE_FAIL: {exc}", file=sys.stderr)
        sys.exit(1)
